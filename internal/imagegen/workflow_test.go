package imagegen

import (
	"encoding/json"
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
	sampler := onlyWorkflowNode(t, nodes, "KSampler")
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
	if len(areas) != 2 || areas[0] != "silver hair" || areas[0.45] != "dark hair" {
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
	sampler := onlyWorkflowNode(t, nodes, "KSampler")
	positive := inputLink(t, sampler, "positive")
	if areas := conditioningAreas(nodes, positive); len(areas) != 3 {
		t.Errorf("sampler receives %d areas, want 3", len(areas))
	}
	for nodes[positive].Class == "ConditioningCombine" {
		positive = inputLink(t, nodes[positive], "conditioning_to")
	}
	if want := "market, wide, soft lighting, red hair, green coat, waving"; nodes[positive].Inputs["text"] != want {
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
	for _, seed := range []int64{-1, 0, 42} {
		workflow := BuildWorkflow(Scene{}, Settings{Seed: seed})
		for _, node := range workflow {
			node := node.(map[string]any)
			if node["class_type"] != "KSampler" {
				continue
			}
			got, ok := node["inputs"].(map[string]any)["seed"].(int64)
			if !ok || got < 0 || (seed >= 0 && got != seed) {
				t.Fatalf("KSampler seed = %v for settings seed %d", node["inputs"], seed)
			}
			break
		}
		data, err := json.Marshal(workflow)
		if err != nil || !strings.Contains(string(data), `"class_type":"KSampler"`) {
			t.Fatalf("workflow lacks a serializable KSampler: %s (%v)", data, err)
		}
	}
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
		to := node.Inputs["conditioning_to"].([]any)[0].(string)
		from := node.Inputs["conditioning_from"].([]any)[0].(string)
		return append(conditioningAreas(nodes, to), conditioningAreas(nodes, from)...)
	default:
		return nil
	}
}
