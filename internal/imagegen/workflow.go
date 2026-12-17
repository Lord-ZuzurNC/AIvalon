package imagegen

import (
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

	regions := Regions(len(sc.Characters))
	if st.Family == "flux" {
		regions = nil
	}
	background := []string{sc.Background, sc.Shot, st.StyleSuffix}
	for _, character := range sc.Characters[len(regions):] {
		background = append(background, character.Appearance, character.Clothing, character.Action)
		if st.Family == "flux" {
			background = append(background, character.Position)
		}
	}
	positive := encode(joinPrompt(background...))

	regionalCharacters := slices.Clone(sc.Characters[:len(regions)])
	slices.SortStableFunc(regionalCharacters, func(a, b Character) int {
		return positionOrder(a.Position) - positionOrder(b.Position)
	})
	for i, character := range regionalCharacters {
		region := regions[i]
		area := add("ConditioningSetAreaPercentage", map[string]any{
			"conditioning": encode(joinPrompt(character.Appearance, character.Clothing, character.Action)),
			"x":            region.X, "width": region.Width,
			"y": 0.0, "height": 1.0, "strength": 1.0,
		})
		combined := add("ConditioningCombine", map[string]any{
			"conditioning_to": positive, "conditioning_from": []any{area, 0},
		})
		positive = []any{combined, 0}
	}

	negative := encode(st.NegativePrompt)
	latent := add("EmptyLatentImage", map[string]any{
		"width": st.Width, "height": st.Height, "batch_size": 1,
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
	decoded := add("VAEDecode", map[string]any{
		"samples": []any{sampled, 0}, "vae": []any{checkpoint, 2},
	})
	add("SaveImage", map[string]any{"images": []any{decoded, 0}, "filename_prefix": "aivalon"})
	return graph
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
