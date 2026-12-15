package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/airena"
	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

type ReferenceResults struct {
	Version    int            `json:"version"`
	ExportedAt time.Time      `json:"exported_at"`
	Machine    string         `json:"machine"`
	Results    []referenceRow `json:"results"`
}

type referenceRow struct {
	arenaGroup
	CatalogueID    string                       `json:"catalogue_id"`
	Quantization   string                       `json:"quantization"`
	Automatic      map[string]*airena.Criterion `json:"automatic"`
	AutomaticTotal float64                      `json:"automatic_total"`
	AutomaticMax   int                          `json:"automatic_max"`
	MedianTPS      float64                      `json:"median_tokens_per_s"`
	MedianTTFT     float64                      `json:"median_ttft_ms"`
}

func (h SettingsHandlers) AIrenaExport(w http.ResponseWriter, r *http.Request) {
	runs, err := db.ListRuns(h.DB)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	file := ReferenceResults{Version: 1, ExportedAt: time.Now().UTC(), Machine: r.URL.Query().Get("machine"), Results: []referenceRow{}}
	for _, g := range groupRuns(runs) {
		s := g.Scores
		card, quant := h.Catalogue.Match(g.Model)
		row := referenceRow{
			arenaGroup: g, Quantization: quant,
			AutomaticTotal: s.AutomaticTotal, AutomaticMax: s.AutomaticMax,
			MedianTPS: s.MedianTPS, MedianTTFT: s.MedianTTFT,
			Automatic: map[string]*airena.Criterion{
				"autonomy": s.Autonomy, "memory": s.Memory, "lore": s.Lore,
				"npcs": s.NPCs, "language": s.Language, "speed": s.Speed,
			},
		}
		if card != nil {
			row.CatalogueID = card.ID
		}
		file.Results = append(file.Results, row)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="airena-results.json"`)
	json.NewEncoder(w).Encode(file)
}

// LoadReference attaches the best measured score to each matching catalogue card.
func (h *SettingsHandlers) LoadReference(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var file ReferenceResults
	if err = json.Unmarshal(data, &file); err != nil {
		return err
	}
	if file.Version != 1 || file.Results == nil {
		return fmt.Errorf("expected version 1 and a results array")
	}
	best := map[string]*referenceRow{}
	for i := range file.Results {
		row := &file.Results[i]
		if row.Model == "" || row.Size <= 0 || (row.Language != "en" && row.Language != "fr") || row.Count < 0 {
			return fmt.Errorf("invalid reference result %d", i)
		}
		if row.AutomaticMax < 0 || row.AutomaticMax > 50 || row.AutomaticTotal < 0 || row.AutomaticTotal > float64(row.AutomaticMax)+1e-8 {
			return fmt.Errorf("invalid automatic score in result %d", i)
		}
		if j := row.Judge; j != nil && (j.Name == "" || j.Coherence < 0 || j.Coherence > 20 || j.Fidelity < 0 || j.Fidelity > 15 || j.Creativity < 0 || j.Creativity > 10) {
			return fmt.Errorf("invalid judge score in result %d", i)
		}
		if row.Total != nil && (*row.Total < 0 || *row.Total > 95+1e-8) {
			return fmt.Errorf("invalid total in result %d", i)
		}
		a := row.Automatic
		for _, c := range a {
			if c != nil && (c.Max <= 0 || c.Points < 0 || c.Points > float64(c.Max)) {
				return fmt.Errorf("invalid criterion in result %d", i)
			}
		}
		row.Scores = airena.Scores{
			Autonomy: a["autonomy"], Memory: a["memory"], Lore: a["lore"],
			NPCs: a["npcs"], Language: a["language"], Speed: a["speed"],
			AutomaticTotal: row.AutomaticTotal, AutomaticMax: row.AutomaticMax,
			MedianTPS: row.MedianTPS, MedianTTFT: row.MedianTTFT,
		}
		row.setPercent()
		old := best[row.CatalogueID]
		if row.Total != nil {
			if old == nil || old.Total == nil || *row.Total > *old.Total {
				best[row.CatalogueID] = row
			}
		} else if row.Percent >= 0 && (old == nil || old.Total == nil && row.Percent > old.Percent) {
			best[row.CatalogueID] = row
		}
	}
	for i := range h.Catalogue.Models {
		card := &h.Catalogue.Models[i]
		card.Benchmark = ""
		if row := best[card.ID]; row != nil {
			score := fmt.Sprintf("%.1f%%", row.Percent)
			if row.Total != nil {
				score = fmt.Sprintf("%.1f / 95", *row.Total)
			}
			card.Benchmark = fmt.Sprintf("%s · %s · %s", score, contextLabel(row.Size), row.Language)
		}
	}
	h.Reference = file
	return nil
}

func (f ReferenceResults) groups() []arenaGroup {
	groups := make([]arenaGroup, len(f.Results))
	for i, r := range f.Results {
		groups[i] = r.arenaGroup
	}
	return groups
}
