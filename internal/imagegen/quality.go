package imagegen

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math"
)

// Visual checks for a ComfyUI result before the job saves it. Each rule only
// catches an obvious technical failure; none of them judges the content.
const (
	maxImagePixels      = 4096 * 4096
	transparentAlpha    = 128  // alpha below this counts as transparent
	maxTransparentShare = 0.5  // reject when more pixels than this are transparent
	minChannelStdDev    = 3.0  // reject when every channel is flatter than this (0-255)
	seamTolerance       = 3    // pixels searched on each side of a region edge
	seamMinStep         = 24.0 // mean RGB step across the edge (0-255)
	seamContrast        = 4.0  // edge step must exceed nearby steps this many times
	seamMinRows         = 0.85 // share of rows that must show the step
	qualitySamples      = 256  // grid size per axis for whole-image statistics
)

// errVisual marks failures where another seed can produce a usable image.
var errVisual = errors.New("ComfyUI image failed the visual check")

func checkImage(data []byte, sc Scene, st Settings) error {
	if len(data) == 0 {
		return fmt.Errorf("%w: empty image", errVisual)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("ComfyUI image is not a valid PNG: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxImagePixels/cfg.Height {
		return fmt.Errorf("ComfyUI image size %dx%d is out of bounds", cfg.Width, cfg.Height)
	}
	// ComfyUI renders at the latent size BuildWorkflow requested.
	if wantW, wantH := latentSize(st.Width), latentSize(st.Height); st.Width > 0 && st.Height > 0 && (cfg.Width != wantW || cfg.Height != wantH) {
		return fmt.Errorf("ComfyUI image is %dx%d, want %dx%d", cfg.Width, cfg.Height, wantW, wantH)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("ComfyUI image is not a valid PNG: %w", err)
	}

	b := img.Bounds()
	var count, transparent int
	var sum, sumSq [3]float64
	for sy := range qualitySamples {
		y := b.Min.Y + sy*b.Dy()/qualitySamples
		for sx := range qualitySamples {
			p := rgba(img, b.Min.X+sx*b.Dx()/qualitySamples, y)
			count++
			if p[3] < transparentAlpha {
				transparent++
			}
			for c := range 3 {
				sum[c] += p[c]
				sumSq[c] += p[c] * p[c]
			}
		}
	}
	if share := float64(transparent) / float64(count); share > maxTransparentShare {
		return fmt.Errorf("%w: %.0f%% of the image is transparent", errVisual, share*100)
	}
	var spread float64
	for c := range 3 {
		mean := sum[c] / float64(count)
		spread = max(spread, math.Sqrt(max(0, sumSq[c]/float64(count)-mean*mean)))
	}
	if spread < minChannelStdDev {
		return fmt.Errorf("%w: the image is nearly a single color (spread %.1f)", errVisual, spread)
	}

	// Inspect the same crop edges the workflow refined and blended back.
	_, regions := regionalLayout(sc, st)
	for _, r := range regions {
		x, w := regionPixels(r, b.Dx())
		for _, edge := range []int{x, x + w} {
			if share := seamShare(img, edge); share >= seamMinRows {
				return fmt.Errorf("%w: hard vertical seam at x=%d across %.0f%% of rows", errVisual, edge, share*100)
			}
		}
	}
	return nil
}

// seamShare returns the largest share of rows, among columns near edge, where
// the step between two columns dwarfs the steps a few pixels away.
func seamShare(img image.Image, edge int) float64 {
	b := img.Bounds()
	reach := seamTolerance + 4
	var best float64
	for c := edge - seamTolerance; c <= edge+seamTolerance; c++ {
		if c-reach-1 < 0 || c+reach >= b.Dx() {
			continue
		}
		hits := 0
		for y := b.Min.Y; y < b.Max.Y; y++ {
			x := b.Min.X + c
			s := step(img, x, y)
			var nearby float64
			for k := seamTolerance + 1; k <= reach; k++ {
				nearby += step(img, x-k, y) + step(img, x+k, y)
			}
			nearby /= float64(2 * (reach - seamTolerance))
			if s >= seamMinStep && s >= seamContrast*nearby {
				hits++
			}
		}
		best = max(best, float64(hits)/float64(b.Dy()))
	}
	return best
}

// step is the mean RGB difference between columns x-1 and x.
func step(img image.Image, x, y int) float64 {
	a, b := rgba(img, x-1, y), rgba(img, x, y)
	return (math.Abs(a[0]-b[0]) + math.Abs(a[1]-b[1]) + math.Abs(a[2]-b[2])) / 3
}

func rgba(img image.Image, x, y int) [4]float64 {
	r, g, b, a := img.At(x, y).RGBA()
	return [4]float64{float64(r >> 8), float64(g >> 8), float64(b >> 8), float64(a >> 8)}
}
