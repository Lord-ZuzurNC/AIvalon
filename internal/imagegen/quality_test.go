package imagegen

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/imageclient"
)

// testImage returns a textured image with no seams.
func testImage(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	rng := rand.New(rand.NewPCG(1, 2))
	for y := range h {
		for x := range w {
			n := uint8(rng.IntN(20))
			img.SetNRGBA(x, y, color.NRGBA{uint8(40 + x*120/w + int(n)), uint8(60 + y*100/h), uint8(90 + int(n)), 255})
		}
	}
	return img
}

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func testPNG(t *testing.T, w, h int) []byte { return encodePNG(t, testImage(w, h)) }

func solidPNG(t *testing.T, w, h int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, c)
		}
	}
	return encodePNG(t, img)
}

// seamPNG shifts every pixel right of edge by a flat color offset.
func seamPNG(t *testing.T, w, h, edge int) []byte {
	img := testImage(w, h)
	for y := range h {
		for x := edge; x < w; x++ {
			p := img.NRGBAAt(x, y)
			p.R, p.B = p.R+80, p.B+80
			img.SetNRGBA(x, y, p)
		}
	}
	return encodePNG(t, img)
}

func TestCheckImage(t *testing.T) {
	two := Scene{Characters: []Character{{Appearance: "a"}, {Appearance: "b"}}}
	st := Settings{Width: 256, Height: 128}
	// Two regions end at 0.55 and start at 0.45: edges at 144 and 112 (latent-snapped).
	transparent := testImage(256, 128)
	for i := 3; i < len(transparent.Pix); i += 4 {
		transparent.Pix[i] = 0
	}
	for _, tc := range []struct {
		name   string
		data   []byte
		sc     Scene
		st     Settings
		visual bool
		ok     bool
	}{
		{name: "textured", data: testPNG(t, 256, 128), sc: two, st: st, ok: true},
		{name: "size rounded to latent", data: testPNG(t, 256, 128), st: Settings{Width: 260, Height: 130}, ok: true},
		{name: "unknown size", data: testPNG(t, 64, 64), ok: true},
		{name: "empty", data: nil, st: st, visual: true},
		{name: "not png", data: []byte("image"), st: st},
		{name: "wrong size", data: testPNG(t, 128, 128), st: st},
		{name: "transparent", data: encodePNG(t, transparent), st: st, visual: true},
		{name: "black", data: solidPNG(t, 256, 128, color.NRGBA{A: 255}), st: st, visual: true},
		{name: "seam at region edge", data: seamPNG(t, 256, 128, 144), sc: two, st: st, visual: true},
		{name: "seam near region edge", data: seamPNG(t, 256, 128, 114), sc: two, st: st, visual: true},
		{name: "edge away from regions", data: seamPNG(t, 256, 128, 200), sc: two, st: st, ok: true},
		{name: "edge without regions", data: seamPNG(t, 256, 128, 144), st: st, ok: true},
		// Solo crops: left {0,0.6} ends at 160, right {0.4,0.6} starts at 96 (regionPixels).
		{name: "seam at solo left crop edge", data: seamPNG(t, 256, 128, 160), sc: Scene{Characters: []Character{{Appearance: "a", Position: "left"}}}, st: st, visual: true},
		{name: "seam at solo right crop edge", data: seamPNG(t, 256, 128, 96), sc: Scene{Characters: []Character{{Appearance: "a", Position: "right"}}}, st: st, visual: true},
		{name: "solo center ignores left crop edge", data: seamPNG(t, 256, 128, 160), sc: Scene{Characters: []Character{{Appearance: "a"}}}, st: st, ok: true},
		{name: "flux has no regions", data: seamPNG(t, 256, 128, 144), sc: two, st: Settings{Family: "flux", Width: 256, Height: 128}, ok: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkImage(tc.data, tc.sc, tc.st)
			if (err == nil) != tc.ok || errors.Is(err, errVisual) != tc.visual {
				t.Errorf("checkImage() = %v, want ok=%v visual=%v", err, tc.ok, tc.visual)
			}
		})
	}
}

// Every crop edge the workflow blends back must be one checkImage inspects.
func TestCheckImageInspectsWorkflowCropEdges(t *testing.T) {
	st := Settings{Family: "sdxl", Width: 260, Height: 130, Steps: 8, Seed: 1}
	c := func(pos string) Character { return Character{Appearance: "a", Position: pos} }
	for _, chars := range [][]Character{
		{c("left")}, {c("right")}, {c("")},
		{c("right"), c("left")},
		{c("left"), c("center"), c("right")},
	} {
		sc := Scene{Characters: chars}
		edges := 0
		for _, n := range workflowNodes(t, sc, st) {
			if n.Class != "LatentCrop" {
				continue
			}
			x, w := int(n.Inputs["x"].(float64)), int(n.Inputs["width"].(float64))
			for _, edge := range []int{x, x + w} {
				if edge == 0 || edge == 256 {
					continue
				}
				edges++
				if err := checkImage(seamPNG(t, 256, 128, edge), sc, st); !errors.Is(err, errVisual) {
					t.Errorf("%d characters: seam at crop edge %d passed: %v", len(chars), edge, err)
				}
			}
		}
		if edges == 0 {
			t.Errorf("%d characters: no inner crop edge", len(chars))
		}
	}
}

func TestCheckImageRejectsHugeImageBeforeDecoding(t *testing.T) {
	// A tiny PNG header can claim a huge size; DecodeConfig must stop it.
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	// IHDR 4097x4097: just over the bound, yet small enough for png on 32-bit.
	copy(data[16:24], []byte{0, 0, 0x10, 0x01, 0, 0, 0x10, 0x01})
	binary.BigEndian.PutUint32(data[29:33], crc32.ChecksumIEEE(data[12:29]))
	if err := checkImage(data, Scene{}, Settings{}); err == nil || !strings.Contains(err.Error(), "out of bounds") {
		t.Errorf("checkImage() = %v, want out of bounds", err)
	}
}

type fakeComfy struct {
	mu      sync.Mutex
	images  [][]byte // returned by /view in order
	seeds   []int64
	deleted []string
	removed []string
	onView  func()
}

func (f *fakeComfy) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.URL.Path == "/prompt":
			var body struct {
				Prompt map[string]struct {
					Class  string `json:"class_type"`
					Inputs struct{ Seed int64 }
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			for _, node := range body.Prompt {
				if node.Class == "KSampler" {
					f.seeds = append(f.seeds, node.Inputs.Seed)
				}
			}
			fmt.Fprintf(w, `{"prompt_id":"p%d"}`, len(f.seeds))
		case strings.HasPrefix(r.URL.Path, "/history/"):
			id := strings.TrimPrefix(r.URL.Path, "/history/")
			fmt.Fprintf(w, `{%q:{"outputs":{"9":{"images":[{"filename":"%s.png","type":"output"}]}}}}`, id, id)
		case r.URL.Path == "/view":
			if f.onView != nil {
				f.onView()
			}
			if len(f.images) == 0 {
				t.Error("unexpected extra fetch")
				http.NotFound(w, r)
				return
			}
			w.Write(f.images[0])
			f.images = f.images[1:]
		case r.URL.Path == "/history":
			var body map[string][]string
			json.NewDecoder(r.Body).Decode(&body)
			f.deleted = append(f.deleted, body["delete"]...)
		default:
			t.Errorf("unexpected ComfyUI request: %s", r.URL)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (f *fakeComfy) provider(srv *httptest.Server) *comfyProvider {
	return NewComfyProviderWithOutputCleanup(func(context.Context) (string, error) { return srv.URL, nil }, nil,
		func(o imageclient.Output) error {
			f.removed = append(f.removed, o.Filename)
			return nil
		}, nil).(*comfyProvider)
}

func TestComfyRetriesBrokenImageOnceWithNewSeed(t *testing.T) {
	good := testPNG(t, 64, 64)
	f := &fakeComfy{images: [][]byte{solidPNG(t, 64, 64, color.NRGBA{A: 255}), good}}
	p := f.provider(f.server(t))
	img, seed, err := p.Generate(t.Context(), Scene{}, Settings{Width: 64, Height: 64, Seed: -1}, nil)
	if err != nil || !bytes.Equal(img, good) {
		t.Fatalf("Generate() = %d bytes, %v", len(img), err)
	}
	if len(f.seeds) != 2 || f.seeds[0] == f.seeds[1] || seed != f.seeds[1] || seed < 0 {
		t.Errorf("returned seed %d, submitted %v", seed, f.seeds)
	}
	if !slices.Equal(f.deleted, []string{"p1"}) || !slices.Equal(f.removed, []string{"p1.png"}) {
		t.Errorf("before job cleanup: deleted %v, removed %v", f.deleted, f.removed)
	}
	if err := p.cleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.deleted, []string{"p1", "p2"}) || !slices.Equal(f.removed, []string{"p1.png", "p2.png"}) {
		t.Errorf("after job cleanup: deleted %v, removed %v", f.deleted, f.removed)
	}
}

func TestComfyRetryLimits(t *testing.T) {
	black := color.NRGBA{A: 255}
	for _, tc := range []struct {
		name    string
		seed    int64
		images  func(t *testing.T) [][]byte
		submits int
		visual  bool
	}{
		{"fixed seed is not retried", 42, func(t *testing.T) [][]byte { return [][]byte{solidPNG(t, 64, 64, black)} }, 1, true},
		{"second failure is final", -1, func(t *testing.T) [][]byte {
			return [][]byte{solidPNG(t, 64, 64, black), solidPNG(t, 64, 64, black)}
		}, 2, true},
		{"wrong size is not retried", -1, func(t *testing.T) [][]byte { return [][]byte{testPNG(t, 32, 32)} }, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeComfy{images: tc.images(t)}
			p := f.provider(f.server(t))
			img, seed, err := p.Generate(t.Context(), Scene{}, Settings{Width: 64, Height: 64, Seed: tc.seed}, nil)
			if err == nil || img != nil || errors.Is(err, errVisual) != tc.visual {
				t.Errorf("Generate() = %d bytes, %v", len(img), err)
			}
			if len(f.seeds) != tc.submits || seed != f.seeds[len(f.seeds)-1] || (tc.seed >= 0 && seed != tc.seed) {
				t.Errorf("returned seed %d, submitted %v", seed, f.seeds)
			}
			if err := p.cleanup(t.Context()); err != nil {
				t.Fatal(err)
			}
			if len(f.deleted) != tc.submits || len(f.removed) != tc.submits {
				t.Errorf("deleted %v, removed %v, want %d each", f.deleted, f.removed, tc.submits)
			}
		})
	}
}

func TestComfyRetryRespectsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	f := &fakeComfy{images: [][]byte{solidPNG(t, 64, 64, color.NRGBA{A: 255})}, onView: cancel}
	p := f.provider(f.server(t))
	_, _, err := p.Generate(ctx, Scene{}, Settings{Width: 64, Height: 64, Seed: -1}, nil)
	if !errors.Is(err, context.Canceled) || len(f.seeds) != 1 {
		t.Errorf("Generate() error %v after %d submits, want cancellation after 1", err, len(f.seeds))
	}
	// The job's cleanup still owns the cancelled prompt.
	if p.promptID != "p1" {
		t.Errorf("promptID = %q, want p1 for interrupt and cleanup", p.promptID)
	}
}
