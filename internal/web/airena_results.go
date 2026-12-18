package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/airena"
	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/machine"
)

// ReferenceResults is our measured results, grouped for the page.
type ReferenceResults struct {
	Machines []string
	Groups   []arenaGroup
}

// AIrenaExport downloads every finished run with this machine's specs.
func (h SettingsHandlers) AIrenaExport(w http.ResponseWriter, r *http.Request) {
	runs, err := db.ListRuns(h.DB)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	file := airena.ResultsFile{Version: 2, ExportedAt: time.Now().UTC(), Results: []airena.Row{}}
	for _, run := range runs {
		if run.Status == "done" {
			file.Results = append(file.Results, airena.NewRow(run, machine.Detect()))
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="airena-results.json"`)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(file)
}

// LoadReference reads our results and attaches the best group score to each
// matching catalogue card.
func (h *SettingsHandlers) LoadReference(path string) error {
	file, err := airena.ReadResults(path)
	if err != nil {
		return err
	}
	var ref ReferenceResults
	runs := make([]db.Run, len(file.Results))
	for i, row := range file.Results {
		var s airena.Scores
		if row.Model == "" || row.ContextSize <= 0 || (row.Language != "en" && row.Language != "fr") || json.Unmarshal(row.Scores, &s) != nil {
			return fmt.Errorf("invalid reference result %d", i)
		}
		if s.AutomaticMax < 0 || s.AutomaticMax > 50 || s.AutomaticTotal < 0 || s.AutomaticTotal > float64(s.AutomaticMax)+1e-8 {
			return fmt.Errorf("invalid automatic score in result %d", i)
		}
		for _, c := range []*airena.Criterion{s.Autonomy, s.Memory, s.Lore, s.NPCs, s.Language, s.Speed} {
			if c != nil && (c.Max < 0 || c.Points < 0 || c.Max > 0 && c.Points > float64(c.Max) || c.Passed < 0 || c.Passed > c.Total) {
				return fmt.Errorf("invalid criterion in result %d", i)
			}
		}
		if m := row.Machine.String(); m != "" && !slices.Contains(ref.Machines, m) {
			ref.Machines = append(ref.Machines, m)
		}
		runs[i] = row.Run()
	}
	// shortcut: groups merge runs from different machines; split by machine if the reference ever mixes them.
	ref.Groups = groupRuns(runs)
	best := map[string]*arenaGroup{}
	for i := range ref.Groups {
		g := &ref.Groups[i]
		if g.Total != nil && (*g.Total < 0 || *g.Total > 95+1e-8) {
			return fmt.Errorf("invalid total for %s", g.Model)
		}
		g.Runs = nil // our runs are not in the user's database: no links
		card, _ := h.Catalogue.Match(g.Model)
		if card == nil {
			continue
		}
		old := best[card.ID]
		if g.Total != nil {
			if old == nil || old.Total == nil || *g.Total > *old.Total {
				best[card.ID] = g
			}
		} else if g.Percent >= 0 && (old == nil || old.Total == nil && g.Percent > old.Percent) {
			best[card.ID] = g
		}
	}
	for i := range h.Catalogue.Models {
		card := &h.Catalogue.Models[i]
		card.Benchmark = ""
		if g := best[card.ID]; g != nil {
			score := fmt.Sprintf("%.1f%%", g.Percent)
			if g.Total != nil {
				score = fmt.Sprintf("%.1f / 95", *g.Total)
			}
			card.Benchmark = fmt.Sprintf("%s · %s · %s", score, contextLabel(g.Size), languageDisplayName(g.Language, ""))
		}
	}
	h.Reference = ref
	return nil
}

// sortValue and criterionSort give table cells a number to sort on; -1 sorts missing scores last.
func sortValue(v *float64) string {
	if v == nil {
		return "-1"
	}
	return fmt.Sprint(*v)
}

func criterionSort(c *airena.Criterion) string {
	if c == nil {
		return "-1"
	}
	return fmt.Sprint(c.Points)
}
