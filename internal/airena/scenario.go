// Package airena runs scripted narrator benchmarks against a chat backend.
package airena

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const ScenarioDir = "web/static/airena/scenarios"

type Scenario struct {
	ID, Title, Language, Description string
	Persona                          struct{ Name, Description string }
	Characters                       []Character
	World                            *World
	Turns                            []Turn
}
type Character struct {
	Name, Description, Personality, Scenario string
	FirstMessage                             string `json:"first_message"`
}
type World struct {
	Name    string
	Entries []struct {
		Keys     []string
		Content  string
		Constant bool
	}
}
type Turn struct {
	User   string
	Checks []Check
}
type Check struct {
	Kind         string
	Any, Allowed []string
}

// LoadScenarios returns usable scenarios even when individual files fail.
func LoadScenarios(dir string) ([]Scenario, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var scenarios []Scenario
	var errs []error
	seen := map[string]bool{}
	for _, f := range files {
		if f.IsDir() || filepath.Ext(f.Name()) != ".json" {
			continue
		}
		path := filepath.Join(dir, f.Name())
		data, err := os.ReadFile(path)
		var s Scenario
		if err == nil {
			err = json.Unmarshal(data, &s)
		}
		if err == nil {
			err = s.Validate()
		}
		if err == nil && seen[s.ID] {
			err = fmt.Errorf("duplicate scenario id %q", s.ID)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", path, err))
			continue
		}
		seen[s.ID] = true
		scenarios = append(scenarios, s)
	}
	return scenarios, errors.Join(errs...)
}

func populated(values ...string) bool {
	for _, v := range values {
		if strings.TrimSpace(v) == "" {
			return false
		}
	}
	return len(values) > 0
}

func (s Scenario) Validate() error {
	if !populated(s.ID, s.Title, s.Description, s.Persona.Name, s.Persona.Description) || (s.Language != "en" && s.Language != "fr") {
		return errors.New("missing scenario or persona details, or invalid language")
	}
	if len(s.Characters) == 0 || len(s.Turns) == 0 {
		return errors.New("characters and turns required")
	}
	for i, c := range s.Characters {
		if !populated(c.Name, c.Description, c.Personality, c.Scenario, c.FirstMessage) || strings.EqualFold(c.Name, s.Persona.Name) {
			return fmt.Errorf("invalid character %d", i+1)
		}
	}
	if s.World != nil {
		if !populated(s.World.Name) || len(s.World.Entries) == 0 {
			return errors.New("invalid world")
		}
		for i, e := range s.World.Entries {
			if !populated(e.Content) || (!e.Constant && !populated(e.Keys...)) {
				return fmt.Errorf("invalid world entry %d", i+1)
			}
		}
	}
	for i, t := range s.Turns {
		if !populated(t.User) {
			return fmt.Errorf("empty turn %d", i+1)
		}
		for _, c := range t.Checks {
			switch c.Kind {
			case "recall", "require", "forbid":
				if populated(c.Any...) && len(c.Allowed) == 0 {
					continue
				}
			case "speakers":
				if populated(c.Allowed...) && len(c.Any) == 0 {
					continue
				}
			}
			return fmt.Errorf("turn %d: invalid %q check", i+1, c.Kind)
		}
	}
	return nil
}
