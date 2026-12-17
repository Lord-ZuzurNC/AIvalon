package imagegen

import (
	"encoding/json"
	"errors"
	"strings"
)

type Character struct {
	Name       string `json:"name"`
	Appearance string `json:"appearance"`
	Clothing   string `json:"clothing"`
	Action     string `json:"action"`
	Position   string `json:"position"`
}

type Scene struct {
	Background string      `json:"background"`
	Shot       string      `json:"shot"`
	Characters []Character `json:"characters"`
}

type Settings struct {
	Checkpoint, Family, NegativePrompt, StyleSuffix, Sampler, Scheduler string
	Steps, Width, Height                                                int
	CFG                                                                 float64
	Seed                                                                int64
}

// ParseScene decodes a scene from a chat model's reply.
func ParseScene(text string) (Scene, error) {
	text = strings.TrimSpace(text)
	if body, ok := strings.CutPrefix(text, "```json"); ok {
		if body, ok := strings.CutSuffix(body, "```"); ok {
			text = strings.TrimSpace(body)
		}
	}

	var scene *Scene
	if err := json.Unmarshal([]byte(text), &scene); err != nil {
		return Scene{}, err
	}
	if scene == nil {
		return Scene{}, errors.New("expected a scene object")
	}

	characters := scene.Characters[:0]
	for _, c := range scene.Characters {
		c.Appearance = strings.TrimSpace(c.Appearance)
		if c.Appearance == "" {
			continue
		}
		switch c.Position {
		case "left", "center", "right":
		default:
			c.Position = "center"
		}
		characters = append(characters, c)
	}
	scene.Characters = characters
	return *scene, nil
}

// FlattenScene describes the scene in order, omitting character names.
func FlattenScene(sc Scene) string {
	parts := []string{sc.Background, sc.Shot}
	for _, c := range sc.Characters {
		parts = append(parts, c.Appearance, c.Clothing, c.Action, c.Position)
	}
	return joinPrompt(parts...)
}
