package web

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/airena"
	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
)

var contextSizes = []int{4096, 8192, 16384, 32768}

func arenaLabel(ctx context.Context, value, fallback string) string {
	key := "arena." + value
	if label := i18n.T(ctx, key); label != "["+key+"]" {
		return label
	}
	return fallback
}

func contextLabel(n int) string {
	if n%1024 == 0 {
		return fmt.Sprintf("%dK", n/1024)
	}
	return strconv.Itoa(n)
}

func arenaElapsed(elapsed time.Duration) string {
	seconds := max(0, int64(elapsed/time.Second))
	return fmt.Sprintf("%02d:%02d", seconds/60, seconds%60)
}

func arenaBarWidth(points float64, maximum int) float64 {
	if maximum <= 0 || math.IsNaN(points) {
		return 0
	}
	return 100 * min(1, max(0, points/float64(maximum)))
}

type arenaModel struct {
	ID, Value, Card string
	Limit           int
}
type arenaBackend struct {
	Profile db.BackendProfile
	Models  []arenaModel
	Offline bool
}

func (h SettingsHandlers) arenaBackends() ([]arenaBackend, error) {
	profiles, err := db.ListBackendProfiles(h.DB)
	if err != nil {
		return nil, err
	}
	var backends []arenaBackend
	for _, p := range profiles {
		if p.Kind == "llm" {
			backends = append(backends, arenaBackend{Profile: p})
		}
	}
	var wg sync.WaitGroup
	for i := range backends {
		wg.Go(func() {
			b := &backends[i]
			limits := map[string]int{}
			ids, err := probeModels(b.Profile, pingTimeout, limits)
			b.Offline = err != nil
			for _, id := range ids {
				limit, ok := limits[id]
				if !ok {
					continue
				}
				delete(limits, id)
				m := arenaModel{ID: id, Value: fmt.Sprintf("%d:%s", b.Profile.ID, id), Limit: limit}
				if card, _ := h.Catalogue.Match(id); card != nil {
					m.Card = card.Name
				}
				b.Models = append(b.Models, m)
			}
		})
	}
	wg.Wait()
	return backends, nil
}

func arenaScenarios() []airena.Scenario {
	scenarios, err := airena.LoadScenarios(airena.ScenarioDir)
	if err != nil {
		log.Printf("AIrena scenarios: %v", err)
	}
	return scenarios
}

func (h SettingsHandlers) AIrena(w http.ResponseWriter, r *http.Request) {
	backends, err := h.arenaBackends()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	current, pending := airena.Queue()
	runs, err := db.ListRuns(h.DB)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	render(w, r, arenaPage(backends, arenaScenarios(), current, pending, groupRuns(runs), h.Reference))
}

func (h SettingsHandlers) AIrenaStart(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	backends, err := h.arenaBackends()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	settings, err := db.GetAppSettings(h.DB)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	scenarios := arenaScenarios()
	lang := r.PostForm.Get("language")
	var jobs []airena.Request
	for _, b := range backends {
		for _, m := range b.Models {
			if !slices.Contains(r.PostForm["model"], m.Value) {
				continue
			}
			p := b.Profile
			p.Model = m.ID
			for _, size := range contextSizes {
				if !slices.Contains(r.PostForm["size"], strconv.Itoa(size)) || m.Limit > 0 && size > m.Limit {
					continue
				}
				for _, s := range scenarios {
					if (lang == "both" || lang == s.Language) && slices.Contains(r.PostForm["scenario"], s.ID) {
						jobs = append(jobs, airena.Request{Profile: p, Size: size, Scenario: s, Template: settings.SystemPromptTemplate})
					}
				}
			}
		}
	}
	if err := airena.Enqueue(h.DB, jobs); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	h.arenaUpdate(w, r, i18n.T(r.Context(), "arena.added", "count", strconv.Itoa(len(jobs))))
}

func (h SettingsHandlers) AIrenaCancel(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("id") == "all" {
		airena.CancelAll()
	} else {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		airena.Cancel(id)
	}
	h.arenaUpdate(w, r, "")
}

func (h SettingsHandlers) AIrenaProgress(w http.ResponseWriter, r *http.Request) {
	h.arenaUpdate(w, r, "")
}

func (h SettingsHandlers) arenaUpdate(w http.ResponseWriter, r *http.Request, message string) {
	current, pending := airena.Queue()
	// Keep expanded results intact on ordinary progress ticks.
	refresh := r.URL.Query().Get("current") != strconv.FormatInt(current.ID, 10)
	var groups []arenaGroup
	if refresh {
		runs, err := db.ListRuns(h.DB)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		groups = groupRuns(runs)
	}
	render(w, r, arenaProgress(current, pending, message))
	if refresh {
		render(w, r, arenaResults(groups, true))
	}
}

func (h SettingsHandlers) AIrenaRun(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	run, err := db.GetRun(h.DB, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var turns []airena.Turn
	for _, s := range arenaScenarios() {
		if s.ID == run.ScenarioID {
			turns = s.Turns
			break
		}
	}
	var backends []arenaBackend
	if run.Status == "done" {
		backends, err = h.arenaBackends()
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
	}
	render(w, r, arenaDetail(run, turns, backends))
}

func (h SettingsHandlers) AIrenaDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if r.PostFormValue("confirm") != "1" {
		run, err := db.GetRun(h.DB, id)
		if err != nil || run.Status == "running" {
			http.NotFound(w, r)
			return
		}
		render(w, r, deleteConfirmDialog("airena", run.ScenarioTitle, i18n.T(r.Context(), "arena.delete"), fmt.Sprintf("/airena/runs/%d/delete", id), "/airena#results", nil, "arena.confirm"))
		return
	}
	if err := db.DeleteRun(h.DB, id); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	http.Redirect(w, r, "/airena#results", http.StatusSeeOther)
}

type arenaKey struct {
	Model    string `json:"model"`
	Language string `json:"language"`
	Size     int    `json:"context_size"`
}
type arenaGroup struct {
	arenaKey
	Runs    []db.Run      `json:"-"`
	Scores  airena.Scores `json:"-"`
	Percent float64       `json:"-"`
	Count   int           `json:"runs"`
	Judge   *judgeResult  `json:"judge"`
	Total   *float64      `json:"total_95"`
}

func groupRuns(runs []db.Run) []arenaGroup {
	index := map[arenaKey]int{}
	var groups []arenaGroup
	for _, r := range runs {
		k := arenaKey{r.Model, r.Language, r.ContextSize}
		i, ok := index[k]
		if !ok {
			i = len(groups)
			index[k] = i
			groups = append(groups, arenaGroup{arenaKey: k, Percent: -1})
		}
		groups[i].Runs = append(groups[i].Runs, r)
	}
	for i := range groups {
		g := &groups[i]
		var scores []airena.Scores
		var judged int
		var first *airena.Judgement
		for _, r := range g.Runs {
			var s airena.Scores
			if r.Status != "done" {
				continue
			}
			g.Count++
			if j := airena.ReadJudgement(r.Judge); j != nil && j.Error == "" {
				if first == nil {
					first = j
					g.Judge = &judgeResult{Name: j.Profile + " · " + j.Model}
				} else if first.Profile != j.Profile || first.Model != j.Model {
					g.Judge.Name = airena.MixedJudgesName
				}
				points := j.Points()
				g.Judge.Coherence += points[0]
				g.Judge.Fidelity += points[1]
				g.Judge.Creativity += points[2]
				judged++
			}
			if json.Unmarshal([]byte(r.Scores), &s) == nil {
				scores = append(scores, s)
			}
		}
		g.Scores = airena.Aggregate(scores)
		if j := g.Judge; j != nil {
			j.Coherence /= float64(judged)
			j.Fidelity /= float64(judged)
			j.Creativity /= float64(judged)
			if g.Scores.AutomaticMax > 0 {
				total := g.Scores.AutomaticTotal + j.Coherence + j.Fidelity + j.Creativity
				g.Total = &total
			}
		}
		g.setPercent()
	}
	slices.SortStableFunc(groups, func(a, b arenaGroup) int { return cmp.Compare(b.Percent, a.Percent) })
	return groups
}

func (g *arenaGroup) setPercent() {
	g.Percent = -1
	if g.Scores.AutomaticMax > 0 {
		g.Percent = 100 * g.Scores.AutomaticTotal / float64(g.Scores.AutomaticMax)
	}
}

type judgeResult struct {
	Name       string  `json:"name"`
	Coherence  float64 `json:"coherence"`
	Fidelity   float64 `json:"fidelity"`
	Creativity float64 `json:"creativity"`
}

func (h SettingsHandlers) AIrenaJudge(w http.ResponseWriter, r *http.Request) {
	backends, err := h.arenaBackends()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	var p db.BackendProfile
	for _, b := range backends {
		for _, m := range b.Models {
			if m.Value == r.PostFormValue("judge") {
				p = b.Profile
				p.Model = m.ID
			}
		}
	}
	if p.Model == "" {
		http.Error(w, i18n.T(r.Context(), "arena.chooseJudge"), 400)
		return
	}
	runs, err := db.ListRuns(h.DB)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	scenarios := map[string]airena.Scenario{}
	for _, s := range arenaScenarios() {
		scenarios[s.ID] = s
	}
	var jobs []airena.Request
	target := r.PathValue("id")
	for _, run := range runs {
		if run.Status != "done" || target != "" && target != strconv.FormatInt(run.ID, 10) {
			continue
		}
		if airena.AlreadyJudged(run.Judge, p) {
			continue
		}
		s := scenarios[run.ScenarioID]
		if s.ID == "" {
			s.Title = run.ScenarioTitle
		}
		jobs = append(jobs, airena.Request{Profile: p, Size: int(p.ModelParams["context_size"]), Scenario: s, JudgeRunID: run.ID})
	}
	if err := airena.Enqueue(h.DB, jobs); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if target != "" {
		http.Redirect(w, r, "/airena#arena-progress", http.StatusSeeOther)
		return
	}
	h.arenaUpdate(w, r, i18n.T(r.Context(), "arena.judgesAdded", "count", strconv.Itoa(len(jobs))))
}
