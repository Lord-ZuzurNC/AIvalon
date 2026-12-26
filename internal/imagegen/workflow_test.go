package imagegen

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestRegionsByCount(t *testing.T) {
	for n, want := range [][]Region{
		nil,
		{{X: 0.2, Width: 0.6}},
		{{X: 0, Width: 0.55}, {X: 0.45, Width: 0.55}},
		{{X: 0, Width: 0.4}, {X: 0.3, Width: 0.4}, {X: 0.6, Width: 0.4}},
	} {
		if got := Regions(n); !reflect.DeepEqual(got, want) {
			t.Errorf("Regions(%d) = %v, want %v", n, got, want)
		}
	}
}

func TestBuildWorkflowTwoCharacters(t *testing.T) {
	scene := Scene{Characters: []Character{
		{Appearance: "dark hair", Position: "right"},
		{Appearance: "silver hair", Position: "left"},
	}}
	nodes := workflowNodes(t, scene, Settings{Checkpoint: "test.safetensors", Family: "sdxl", Width: 832, Height: 1216})
	sampler := baseSampler(t, nodes)
	areas := make(map[float64]string)
	for _, id := range conditioningAreas(nodes, inputLink(t, sampler, "positive")) {
		area := nodes[id]
		x, ok := area.Inputs["x"].(float64)
		if !ok {
			t.Fatalf("area %s has invalid x: %v", id, area.Inputs["x"])
		}
		text := nodes[inputLink(t, area, "conditioning")]
		areas[x], _ = text.Inputs["text"].(string)
	}
	if len(areas) != 2 || areas[0] != "solo, one person, silver hair" || areas[0.45] != "solo, one person, dark hair" {
		t.Errorf("sampler areas = %v, want silver hair at 0 and dark hair at 0.45", areas)
	}
	count := 0
	for _, node := range nodes {
		if node.Class == "ConditioningSetAreaPercentage" {
			count++
		}
	}
	if count != 2 {
		t.Errorf("workflow has %d area nodes, want 2", count)
	}
	if scene.Characters[0].Position != "right" {
		t.Error("BuildWorkflow reordered the input scene")
	}
}

func TestBuildWorkflowNeverUsesNames(t *testing.T) {
	scene := Scene{Characters: []Character{{Name: "Mira", Appearance: "silver hair"}}}
	for _, family := range []string{"sd15", "sdxl", "flux"} {
		for _, node := range workflowNodes(t, scene, Settings{Family: family}) {
			data, err := json.Marshal(node.Inputs)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), "Mira") {
				t.Errorf("%s input contains the character name: %s", node.Class, data)
			}
		}
	}
}

func TestBuildWorkflowFourCharactersFoldsFourth(t *testing.T) {
	scene := Scene{Background: "market", Shot: "wide", Characters: []Character{
		{Appearance: "black hair", Position: "right"},
		{Appearance: "silver hair", Position: "left"},
		{Appearance: "brown hair", Position: "center"},
		{Name: "Mira", Appearance: "red hair", Clothing: "green coat", Action: "waving", Position: "left"},
	}}
	nodes := workflowNodes(t, scene, Settings{Family: "sd15", StyleSuffix: "soft lighting"})
	sampler := baseSampler(t, nodes)
	positive := inputLink(t, sampler, "positive")
	if areas := conditioningAreas(nodes, positive); len(areas) != 3 {
		t.Errorf("sampler receives %d areas, want 3", len(areas))
	}
	for nodes[positive].Class == "ConditioningCombine" {
		positive = inputLink(t, nodes[positive], "conditioning_1")
	}
	if want := "exactly four people, market, wide, soft lighting, red hair, green coat, waving"; nodes[positive].Inputs["text"] != want {
		t.Errorf("background prompt = %q, want %q", nodes[positive].Inputs["text"], want)
	}
}

func TestBuildWorkflowFluxNoAreas(t *testing.T) {
	scene := Scene{Background: "market", Shot: "wide", Characters: []Character{
		{Appearance: "silver hair", Clothing: "green coat", Action: "waving", Position: "left"},
		{Appearance: "dark hair", Clothing: "red coat", Action: "running", Position: "right"},
	}}
	nodes := workflowNodes(t, scene, Settings{Family: "flux", StyleSuffix: "soft lighting"})
	for _, node := range nodes {
		if node.Class == "ConditioningSetAreaPercentage" || node.Class == "ConditioningCombine" {
			t.Errorf("Flux workflow has a %s node", node.Class)
		}
	}
	sampler := onlyWorkflowNode(t, nodes, "KSampler")
	prompt := nodes[inputLink(t, sampler, "positive")]
	text, _ := prompt.Inputs["text"].(string)
	for _, fragment := range []string{"market", "wide", "soft lighting", "silver hair, green coat, waving, left", "dark hair, red coat, running, right"} {
		if !strings.Contains(text, fragment) {
			t.Errorf("Flux prompt %q is missing %q", text, fragment)
		}
	}
}

func TestBuildWorkflowResolvesRandomSeed(t *testing.T) {
	scene := Scene{Characters: []Character{{Appearance: "a", Position: "left"}, {Appearance: "b", Position: "right"}}}
	for _, seed := range []int64{-1, 0, 42, math.MaxInt64} {
		seeds := make(map[int64]bool)
		var base int64
		for _, node := range BuildWorkflow(scene, Settings{Family: "sd15", Seed: seed}) {
			node := node.(map[string]any)
			if node["class_type"] != "KSampler" {
				continue
			}
			inputs := node["inputs"].(map[string]any)
			got, ok := inputs["seed"].(int64)
			if !ok || got < 0 {
				t.Fatalf("KSampler seed = %v for settings seed %d", inputs["seed"], seed)
			}
			seeds[got] = true
			if inputs["denoise"] == 1.0 {
				base = got
			}
		}
		if seed >= 0 && base != seed {
			t.Errorf("base seed = %d, want %d", base, seed)
		}
		if len(seeds) != 3 {
			t.Errorf("settings seed %d gave samplers seeds %v, want 3 distinct", seed, seeds)
		}
	}
}

func TestBuildWorkflowReproducible(t *testing.T) {
	scene := Scene{Background: "inn", Characters: []Character{{Appearance: "a"}, {Appearance: "b", Position: "left"}}}
	settings := Settings{Family: "sdxl", Seed: 7, Steps: 30, Width: 1024, Height: 1024}
	first, _ := json.Marshal(BuildWorkflow(scene, settings))
	second, _ := json.Marshal(BuildWorkflow(scene, settings))
	if string(first) != string(second) {
		t.Error("same scene and seed built different workflows")
	}
}

func TestBuildWorkflowLocalPasses(t *testing.T) {
	scene := Scene{Background: "tavern", Characters: []Character{
		{Appearance: "dark hair", Position: "right"},
		{Appearance: "silver hair", Position: "left"},
	}}
	settings := Settings{Family: "sdxl", StyleSuffix: "warm candlelight", Steps: 30, CFG: 6, Width: 832, Height: 1216, Seed: 5}
	nodes := workflowNodes(t, scene, settings)
	save := onlyWorkflowNode(t, nodes, "SaveImage")
	decode := nodes[inputLink(t, save, "images")]
	if decode.Class != "VAEDecode" || onlyWorkflowNode(t, nodes, "VAEDecode").Class == "" {
		t.Fatalf("SaveImage reads %s, want the only VAEDecode", decode.Class)
	}

	// Walk the composite chain back from the decoder to the base sampler.
	var passes []workflowNode
	current := inputLink(t, decode, "samples")
	for nodes[current].Class == "LatentCompositeMasked" {
		composite := nodes[current]
		if composite.Inputs["y"] != float64(0) || composite.Inputs["resize_source"] != false {
			t.Errorf("composite inputs = %v", composite.Inputs)
		}
		local := nodes[inputLink(t, composite, "source")]
		if local.Class != "KSampler" || local.Inputs["denoise"] != localDenoise || local.Inputs["steps"] != float64(12) {
			t.Fatalf("composite source = %+v, want a low-denoise local KSampler", local)
		}
		crop := nodes[inputLink(t, local, "latent_image")]
		destination := inputLink(t, composite, "destination")
		if crop.Class != "LatentCrop" || inputLink(t, crop, "samples") != destination {
			t.Fatalf("local pass crops %v, want the composite destination %s", crop.Inputs, destination)
		}
		if crop.Inputs["x"] != composite.Inputs["x"] || crop.Inputs["y"] != float64(0) || crop.Inputs["height"] != float64(1216) {
			t.Errorf("crop %v and composite %v disagree", crop.Inputs, composite.Inputs)
		}
		feather := nodes[inputLink(t, composite, "mask")]
		if feather.Class != "FeatherMask" || feather.Inputs["top"] != float64(0) || feather.Inputs["bottom"] != float64(0) {
			t.Fatalf("composite mask = %+v, want a FeatherMask", feather)
		}
		solid := nodes[inputLink(t, feather, "mask")]
		if solid.Class != "SolidMask" || solid.Inputs["value"] != 1.0 ||
			solid.Inputs["width"] != crop.Inputs["width"] || solid.Inputs["height"] != crop.Inputs["height"] {
			t.Fatalf("feather source = %+v, want a SolidMask sized like crop %v", solid, crop.Inputs)
		}
		text, _ := nodes[inputLink(t, local, "positive")].Inputs["text"].(string)
		if !strings.Contains(text, "tavern") || !strings.Contains(text, "warm candlelight") {
			t.Errorf("local prompt %q lacks the shared scene and light", text)
		}
		passes = append([]workflowNode{crop, feather, {Inputs: map[string]any{"text": text}}}, passes...)
		current = destination
	}
	if nodes[current].Inputs["denoise"] != 1.0 {
		t.Fatalf("composite chain starts at %+v, want the base sampler", nodes[current])
	}
	if len(passes) != 6 {
		t.Fatalf("got %d local passes, want 2", len(passes)/3)
	}
	left, leftMask, leftText := passes[0], passes[1], passes[2].Inputs["text"].(string)
	right, rightMask, rightText := passes[3], passes[4], passes[5].Inputs["text"].(string)
	if left.Inputs["x"] != float64(0) || !strings.HasPrefix(leftText, "solo, one person, silver hair") {
		t.Errorf("first pass = %v %q, want silver hair at x 0", left.Inputs, leftText)
	}
	if right.Inputs["x"] != float64(368) || right.Inputs["width"] != float64(464) || !strings.HasPrefix(rightText, "solo, one person, dark hair") {
		t.Errorf("second pass = %v %q, want dark hair at x 368", right.Inputs, rightText)
	}
	// Soft edges only where a crop meets the rest of the image.
	if leftMask.Inputs["left"] != float64(0) || leftMask.Inputs["right"] != float64(64) ||
		rightMask.Inputs["left"] != float64(64) || rightMask.Inputs["right"] != float64(0) {
		t.Errorf("feathers = %v / %v", leftMask.Inputs, rightMask.Inputs)
	}
}

func TestBuildWorkflowSoloPosition(t *testing.T) {
	for position, want := range map[string][2]float64{"left": {0, 0}, "center": {0.2, 200}, "right": {0.4, 400}} {
		scene := Scene{Characters: []Character{{Appearance: "red hair", Position: position}}}
		nodes := workflowNodes(t, scene, Settings{Family: "sd15", Width: 1000, Height: 512})
		area := onlyWorkflowNode(t, nodes, "ConditioningSetAreaPercentage")
		crop := onlyWorkflowNode(t, nodes, "LatentCrop")
		if area.Inputs["x"] != want[0] || crop.Inputs["x"] != want[1] || crop.Inputs["width"] != float64(600) {
			t.Errorf("%s: area x %v, crop %v, want %v", position, area.Inputs["x"], crop.Inputs, want)
		}
		if latent := onlyWorkflowNode(t, nodes, "EmptyLatentImage"); latent.Inputs["width"] != float64(1000) {
			t.Errorf("latent width = %v", latent.Inputs["width"])
		}
	}
}

func TestBuildWorkflowLocalPassBounds(t *testing.T) {
	scene := Scene{Characters: []Character{{Appearance: "a"}, {Appearance: "b"}, {Appearance: "c"}, {Appearance: "d"}}}
	nodes := workflowNodes(t, scene, Settings{Family: "sd15", Steps: 2, Width: 203, Height: 0})
	crops, samplers := 0, 0
	for _, node := range nodes {
		switch node.Class {
		case "LatentCrop":
			crops++
			x, w := node.Inputs["x"].(float64), node.Inputs["width"].(float64)
			if int(x)%8 != 0 || w < 64 || x+w > 200 {
				t.Errorf("crop %v leaves the 200x64 canvas", node.Inputs)
			}
		case "KSampler":
			samplers++
			if node.Inputs["denoise"] == localDenoise && node.Inputs["steps"] != float64(4) {
				t.Errorf("local steps = %v, want 4", node.Inputs["steps"])
			}
		case "EmptyLatentImage":
			if node.Inputs["width"] != float64(200) || node.Inputs["height"] != float64(64) {
				t.Errorf("latent = %v, want 200x64", node.Inputs)
			}
		}
	}
	if crops != 3 || samplers != 4 {
		t.Errorf("got %d crops and %d samplers, want 3 and 4", crops, samplers)
	}
}

func TestBuildWorkflowNoLocalPass(t *testing.T) {
	flux := Scene{Characters: []Character{{Appearance: "a"}, {Appearance: "b"}}}
	for name, nodes := range map[string]map[string]workflowNode{
		"flux":  workflowNodes(t, flux, Settings{Family: "flux"}),
		"empty": workflowNodes(t, Scene{Background: "forest"}, Settings{Family: "sdxl"}),
	} {
		decode := onlyWorkflowNode(t, nodes, "VAEDecode")
		if nodes[inputLink(t, decode, "samples")].Class != "KSampler" {
			t.Errorf("%s: decoder does not read the base sampler", name)
		}
		for _, node := range nodes {
			switch node.Class {
			case "LatentCrop", "LatentCompositeMasked", "SolidMask", "FeatherMask":
				t.Errorf("%s workflow has a %s node", name, node.Class)
			}
		}
	}
}

func TestBuildWorkflowPeopleCount(t *testing.T) {
	for n, count := range map[int]string{1: "solo, one person", 2: "exactly two people", 3: "exactly three people", 5: "exactly five people"} {
		for _, family := range []string{"sd15", "sdxl"} {
			scene := Scene{Background: "inn"}
			for range n {
				scene.Characters = append(scene.Characters, Character{Appearance: "red hair", Position: "left"})
			}
			nodes := workflowNodes(t, scene, Settings{Family: family, NegativePrompt: "blurry"})
			sampler := baseSampler(t, nodes)
			positive := inputLink(t, sampler, "positive")
			for nodes[positive].Class == "ConditioningCombine" {
				positive = inputLink(t, nodes[positive], "conditioning_1")
			}
			if text, _ := nodes[positive].Inputs["text"].(string); !strings.HasPrefix(text, count+", inn") {
				t.Errorf("%s/%d: global prompt %q, want %q first", family, n, text, count)
			}
			wantNegative := "blurry, " + extraPeopleNegative
			for _, node := range nodes {
				if node.Class != "KSampler" {
					continue
				}
				if got := nodes[inputLink(t, node, "negative")].Inputs["text"]; got != wantNegative {
					t.Errorf("%s/%d: negative %q, want %q", family, n, got, wantNegative)
				}
				if node.Inputs["denoise"] != localDenoise || n == 1 {
					continue
				}
				// Local passes target one person and never repeat the group count.
				text, _ := nodes[inputLink(t, node, "positive")].Inputs["text"].(string)
				if !strings.HasPrefix(text, singlePerson+", red hair") || strings.Contains(text, "people") {
					t.Errorf("%s/%d: local prompt %q", family, n, text)
				}
			}
		}
	}
}

func TestBuildWorkflowPeopleCountSkipsFluxAndEmpty(t *testing.T) {
	two := Scene{Background: "inn", Characters: []Character{{Appearance: "a"}, {Appearance: "b"}}}
	for name, nodes := range map[string]map[string]workflowNode{
		"flux":  workflowNodes(t, two, Settings{Family: "flux", NegativePrompt: "blurry"}),
		"empty": workflowNodes(t, Scene{Background: "inn"}, Settings{Family: "sdxl", NegativePrompt: "blurry"}),
	} {
		sampler := onlyWorkflowNode(t, nodes, "KSampler")
		if got := nodes[inputLink(t, sampler, "negative")].Inputs["text"]; got != "blurry" {
			t.Errorf("%s: negative %q, want the custom one only", name, got)
		}
		if text, _ := nodes[inputLink(t, sampler, "positive")].Inputs["text"].(string); strings.Contains(text, "people") || strings.Contains(text, "solo") {
			t.Errorf("%s: prompt %q gained a head count", name, text)
		}
	}
}

func baseSampler(t *testing.T, nodes map[string]workflowNode) workflowNode {
	t.Helper()
	latent := onlyWorkflowNode(t, nodes, "EmptyLatentImage")
	for _, node := range nodes {
		if node.Class == "KSampler" && reflect.DeepEqual(nodes[inputLink(t, node, "latent_image")], latent) {
			return node
		}
	}
	t.Fatal("workflow has no base KSampler")
	return workflowNode{}
}

type workflowNode struct {
	Class  string         `json:"class_type"`
	Inputs map[string]any `json:"inputs"`
}

func workflowNodes(t *testing.T, scene Scene, settings Settings) map[string]workflowNode {
	t.Helper()
	data, err := json.Marshal(BuildWorkflow(scene, settings))
	if err != nil {
		t.Fatal(err)
	}
	var nodes map[string]workflowNode
	if err := json.Unmarshal(data, &nodes); err != nil {
		t.Fatal(err)
	}
	return nodes
}

func onlyWorkflowNode(t *testing.T, nodes map[string]workflowNode, class string) workflowNode {
	t.Helper()
	var result workflowNode
	for _, node := range nodes {
		if node.Class == class {
			if result.Class != "" {
				t.Fatalf("workflow has more than one %s", class)
			}
			result = node
		}
	}
	if result.Class == "" {
		t.Fatalf("workflow has no %s", class)
	}
	return result
}

func inputLink(t *testing.T, node workflowNode, input string) string {
	t.Helper()
	link, ok := node.Inputs[input].([]any)
	if !ok || len(link) != 2 || link[1] != float64(0) {
		t.Fatalf("invalid %s link: %v", input, node.Inputs[input])
	}
	id, ok := link[0].(string)
	if !ok {
		t.Fatalf("invalid node ID in %s link: %v", input, link)
	}
	return id
}

func conditioningAreas(nodes map[string]workflowNode, id string) []string {
	node := nodes[id]
	switch node.Class {
	case "ConditioningSetAreaPercentage":
		return []string{id}
	case "ConditioningCombine":
		to := node.Inputs["conditioning_1"].([]any)[0].(string)
		from := node.Inputs["conditioning_2"].([]any)[0].(string)
		return append(conditioningAreas(nodes, to), conditioningAreas(nodes, from)...)
	default:
		return nil
	}
}
