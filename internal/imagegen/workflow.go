package imagegen

import (
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
)

// Region describes a full-height area as fractions of the canvas width.
type Region struct{ X, Width float64 }

// Regions returns up to three overlapping horizontal areas for characters.
func Regions(n int) []Region {
	switch {
	case n <= 0:
		return nil
	case n == 1:
		return []Region{{0.2, 0.6}}
	case n == 2:
		return []Region{{0, 0.55}, {0.45, 0.55}}
	default:
		return []Region{{0, 0.4}, {0.3, 0.4}, {0.6, 0.4}}
	}
}

// BuildWorkflow builds a ComfyUI API-format prompt graph using core nodes.
func BuildWorkflow(sc Scene, st Settings) map[string]any {
	graph := make(map[string]any)
	add := func(class string, inputs map[string]any) string {
		id := strconv.Itoa(len(graph) + 1)
		graph[id] = map[string]any{"class_type": class, "inputs": inputs}
		return id
	}

	checkpoint := add("CheckpointLoaderSimple", map[string]any{"ckpt_name": st.Checkpoint})
	encode := func(text string) []any {
		id := add("CLIPTextEncode", map[string]any{"clip": []any{checkpoint, 1}, "text": text})
		return []any{id, 0}
	}

	regionalCharacters, regions := regionalLayout(sc, st)
	background := []string{sc.Background, sc.Shot, st.StyleSuffix}
	negativePrompt := st.NegativePrompt
	if len(regions) > 0 {
		// Name the head count up front so SD15/SDXL stop inventing an extra person.
		background = append([]string{peopleCount(len(sc.Characters))}, background...)
		negativePrompt = joinPrompt(negativePrompt, extraPeopleNegative)
	}
	for _, character := range sc.Characters[len(regions):] {
		background = append(background, character.Appearance, character.Clothing, character.Action)
		if st.Family == "flux" {
			background = append(background, character.Position)
		}
	}
	positive := encode(joinPrompt(background...))

	for i, character := range regionalCharacters {
		region := regions[i]
		area := add("ConditioningSetAreaPercentage", map[string]any{
			"conditioning": encode(joinPrompt(singlePerson, characterPrompt(character))),
			"x":            region.X, "width": region.Width,
			"y": 0.0, "height": 1.0, "strength": 1.0,
		})
		combined := add("ConditioningCombine", map[string]any{
			"conditioning_1": positive, "conditioning_2": []any{area, 0},
		})
		positive = []any{combined, 0}
	}

	negative := encode(negativePrompt)
	// Latent nodes work in 8-pixel steps; keep every crop inside this canvas.
	width, height := latentSize(st.Width), latentSize(st.Height)
	latent := add("EmptyLatentImage", map[string]any{
		"width": width, "height": height, "batch_size": 1,
	})
	seed := st.Seed
	if seed == -1 {
		seed = rand.Int64()
	}
	sampled := add("KSampler", map[string]any{
		"model": []any{checkpoint, 0}, "positive": positive, "negative": negative,
		"latent_image": []any{latent, 0}, "seed": seed, "steps": st.Steps, "cfg": st.CFG,
		"sampler_name": st.Sampler, "scheduler": st.Scheduler, "denoise": 1.0,
	})

	// Refine each character in its own crop of the base latent, then blend it back.
	// Low denoise keeps the base light and layout; crops keep CPU cost below a full pass.
	scenePrompt := joinPrompt(sc.Background, st.StyleSuffix)
	localSteps := min(max(st.Steps/2, 4), 12)
	for i, character := range regionalCharacters {
		x, w := regionPixels(regions[i], width)
		crop := add("LatentCrop", map[string]any{
			"samples": []any{sampled, 0}, "width": w, "height": height, "x": x, "y": 0,
		})
		local := add("KSampler", map[string]any{
			"model": []any{checkpoint, 0}, "negative": negative,
			"positive":     encode(joinPrompt(singlePerson, characterPrompt(character), scenePrompt)),
			"latent_image": []any{crop, 0}, "seed": (seed + int64(i) + 1) & math.MaxInt64,
			"steps": localSteps, "cfg": st.CFG, "sampler_name": st.Sampler,
			"scheduler": st.Scheduler, "denoise": localDenoise,
		})
		feather := min(w/4, 64)
		left, right := feather, feather
		if x == 0 {
			left = 0
		}
		if x+w >= width {
			right = 0
		}
		solid := add("SolidMask", map[string]any{"value": 1.0, "width": w, "height": height})
		mask := add("FeatherMask", map[string]any{
			"mask": []any{solid, 0}, "left": left, "top": 0, "right": right, "bottom": 0,
		})
		sampled = add("LatentCompositeMasked", map[string]any{
			"destination": []any{sampled, 0}, "source": []any{local, 0},
			"x": x, "y": 0, "resize_source": false, "mask": []any{mask, 0},
		})
	}

	decoded := add("VAEDecode", map[string]any{
		"samples": []any{sampled, 0}, "vae": []any{checkpoint, 2},
	})
	add("SaveImage", map[string]any{"images": []any{decoded, 0}, "filename_prefix": "aivalon"})
	return graph
}

const (
	localDenoise = 0.4
	// singlePerson leads every regional and local prompt: each area holds one person.
	singlePerson        = "solo, one person"
	extraPeopleNegative = "extra people, duplicate person, crowd, split screen, panels"
)

// peopleCount spells the scene's head count in English for the global prompt.
func peopleCount(n int) string {
	if n == 1 {
		return singlePerson
	}
	words := []string{"", "", "two", "three", "four", "five", "six", "seven", "eight", "nine"}
	word := strconv.Itoa(n)
	if n < len(words) {
		word = words[n]
	}
	return "exactly " + word + " people"
}

// latentSize rounds a requested dimension to the 8-pixel latent grid, at least 64.
func latentSize(n int) int { return max(n/8*8, 64) }

// regionalLayout returns the characters drawn in their own area, in canvas
// order, and the regions BuildWorkflow gives them. Flux gets none.
func regionalLayout(sc Scene, st Settings) ([]Character, []Region) {
	if st.Family == "flux" {
		return nil, nil
	}
	regions := Regions(len(sc.Characters))
	characters := slices.Clone(sc.Characters[:len(regions)])
	slices.SortStableFunc(characters, func(a, b Character) int {
		return positionOrder(a.Position) - positionOrder(b.Position)
	})
	if len(characters) == 1 {
		regions = []Region{soloRegion(characters[0].Position)}
	}
	return characters, regions
}

// soloRegion places a single character where the scene asks for it.
func soloRegion(position string) Region {
	switch position {
	case "left":
		return Region{0, 0.6}
	case "right":
		return Region{0.4, 0.6}
	default:
		return Region{0.2, 0.6}
	}
}

// regionPixels converts a region to an 8-aligned crop of at least 64 pixels inside width.
func regionPixels(region Region, width int) (x, w int) {
	x = max(int(math.Round(region.X*float64(width)))/8*8, 0)
	end := min((int(math.Round((region.X+region.Width)*float64(width)))+7)/8*8, width)
	w = max(end-x, 64)
	return min(x, width-w), w
}

func characterPrompt(c Character) string {
	return joinPrompt(c.Appearance, c.Clothing, c.Action)
}

func positionOrder(position string) int {
	switch position {
	case "left":
		return 0
	case "right":
		return 2
	default:
		return 1
	}
}

func joinPrompt(parts ...string) string {
	var prompt strings.Builder
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			if prompt.Len() > 0 {
				prompt.WriteString(", ")
			}
			prompt.WriteString(part)
		}
	}
	return prompt.String()
}
