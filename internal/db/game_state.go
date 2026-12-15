package db

import (
	"database/sql"
	"encoding/json"
)

type StateEntry struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type GameState struct {
	Quests        []StateEntry `json:"quests"`
	Inventory     []StateEntry `json:"inventory"`
	Relationships []StateEntry `json:"relationships"`
	Notes         []StateEntry `json:"notes"`
}

type StateChange struct {
	Op       string `json:"op"`
	Category string `json:"category"`
	StateEntry
}

var StateCategories = []string{"quests", "inventory", "relationships", "notes"}

func (s *GameState) Entries(category string) *[]StateEntry {
	switch category {
	case "quests":
		return &s.Quests
	case "inventory":
		return &s.Inventory
	case "relationships":
		return &s.Relationships
	case "notes":
		return &s.Notes
	}
	return nil
}

func (s GameState) JSON() string {
	for _, category := range StateCategories {
		rows := s.Entries(category)
		if *rows == nil {
			*rows = []StateEntry{}
		}
	}
	data, _ := json.Marshal(s)
	return string(data)
}

func (s GameState) stored() string {
	if len(s.Quests)+len(s.Inventory)+len(s.Relationships)+len(s.Notes) == 0 {
		return ""
	}
	return s.JSON()
}

func (s *Session) parseGameState() error {
	state, pending := s.gameStateJSON, s.suggestionsJSON
	if state != "" {
		if err := json.Unmarshal([]byte(state), &s.GameState); err != nil {
			return err
		}
	}
	if pending != "" {
		return json.Unmarshal([]byte(pending), &s.GameStateSuggestions)
	}
	return nil
}

func SetGameState(db *sql.DB, id int64, state GameState) error {
	_, err := db.Exec("UPDATE sessions SET game_state=? WHERE id=?", state.stored(), id)
	return err
}

func SetGameStateSuggest(db *sql.DB, id int64, on bool) error {
	_, err := db.Exec("UPDATE sessions SET game_state_suggest=? WHERE id=?", on, id)
	return err
}

func pendingJSON(changes []StateChange) string {
	if len(changes) == 0 {
		return ""
	}
	data, _ := json.Marshal(changes)
	return string(data)
}

func SetSuggestions(db *sql.DB, id int64, changes []StateChange) error {
	_, err := db.Exec("UPDATE sessions SET game_state_suggestions=? WHERE id=?", pendingJSON(changes), id)
	return err
}

// Commit both fields together unless another edit or suggestion job won the race.
func ReviewSuggestions(db *sql.DB, previous Session, state GameState, pending []StateChange) (bool, error) {
	result, err := db.Exec("UPDATE sessions SET game_state=?, game_state_suggestions=? WHERE id=? AND game_state=? AND game_state_suggestions=?", state.stored(), pendingJSON(pending), previous.ID, previous.gameStateJSON, previous.suggestionsJSON)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}
