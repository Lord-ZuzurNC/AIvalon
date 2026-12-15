package airena

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/machine"
)

// ResultsFile is the shared format of the reference results, the user's
// results file and the export: one row per finished run.
type ResultsFile struct {
	Version    int       `json:"version"`
	ExportedAt time.Time `json:"exported_at"`
	Results    []Row     `json:"results"`
}

type Row struct {
	RunID         int64           `json:"run_id"`
	RecordedAt    time.Time       `json:"recorded_at"`
	Machine       machine.Specs   `json:"machine"`
	ScenarioID    string          `json:"scenario_id"`
	ScenarioTitle string          `json:"scenario_title"`
	Language      string          `json:"language"`
	ProfileName   string          `json:"profile_name"`
	Model         string          `json:"model"`
	ContextSize   int             `json:"context_size"`
	Scores        json.RawMessage `json:"scores"`
	Judge         json.RawMessage `json:"judge"`
}

func NewRow(r db.Run, m machine.Specs) Row {
	row := Row{RunID: r.ID, RecordedAt: time.Now().UTC(), Machine: m, ScenarioID: r.ScenarioID, ScenarioTitle: r.ScenarioTitle, Language: r.Language, ProfileName: r.ProfileName, Model: r.Model, ContextSize: r.ContextSize, Scores: raw(r.Scores), Judge: raw(r.Judge)}
	if r.FinishedAt != nil {
		row.RecordedAt = r.FinishedAt.UTC()
	}
	return row
}

func raw(s string) json.RawMessage {
	if s == "" || !json.Valid([]byte(s)) {
		return json.RawMessage("null")
	}
	return json.RawMessage(s)
}

// Run turns a row back into a finished run so the page can group it.
func (r Row) Run() db.Run {
	run := db.Run{ID: r.RunID, ScenarioID: r.ScenarioID, ScenarioTitle: r.ScenarioTitle, Language: r.Language, ProfileName: r.ProfileName, Model: r.Model, ContextSize: r.ContextSize, Status: "done", Scores: string(r.Scores)}
	if j := string(r.Judge); j != "null" && j != "" {
		run.Judge = j
	}
	return run
}

func ReadResults(path string) (ResultsFile, error) {
	var f ResultsFile
	data, err := os.ReadFile(path)
	if err != nil {
		return f, err
	}
	if err = json.Unmarshal(data, &f); err != nil {
		return f, err
	}
	if f.Version != 2 || f.Results == nil {
		return f, fmt.Errorf("expected version 2 and a results array")
	}
	return f, nil
}

// UserResults is the file next to the database that every finished or
// judged run is written to. Empty disables it (tests).
var (
	UserResults string
	userMu      sync.Mutex
)

// record writes run id to UserResults, replacing an earlier row of the same
// run. Failures are logged: the run itself is already saved in the database.
func record(d *sql.DB, id int64) {
	if UserResults == "" {
		return
	}
	userMu.Lock()
	defer userMu.Unlock()
	if err := recordLocked(d, id); err != nil {
		log.Printf("AIrena results file %s: %v", UserResults, err)
	}
}

func recordLocked(d *sql.DB, id int64) error {
	r, err := db.GetRun(d, id)
	if err != nil || r.Status != "done" {
		return err
	}
	f, err := ReadResults(UserResults)
	if errors.Is(err, os.ErrNotExist) {
		f, err = ResultsFile{Version: 2, Results: []Row{}}, nil
	}
	if err != nil {
		return fmt.Errorf("left untouched: %w", err)
	}
	row := NewRow(r, machine.Detect())
	replaced := false
	for i := range f.Results {
		if f.Results[i].RunID == id {
			row.Machine, row.RecordedAt = f.Results[i].Machine, f.Results[i].RecordedAt
			f.Results[i], replaced = row, true
		}
	}
	if !replaced {
		f.Results = append(f.Results, row)
	}
	f.ExportedAt = time.Now().UTC()
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(UserResults), ".airena-results-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Close()
	} else {
		tmp.Close()
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), UserResults)
}
