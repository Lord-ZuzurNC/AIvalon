package airena

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

func TestJudge(t *testing.T) {
	const good = `{"coherence":{"score":8,"reason":"ok"},"fidelity":{"score":7,"reason":"ok"},"creativity":{"score":0,"reason":"flat"}}`
	for _, raw := range []string{good, "Here is JSON:\n```json\n" + good + "\n```"} {
		grades, err := parseGrades(raw)
		if err != nil || grades.Points() != [3]float64{16, 10.5, 0} {
			t.Fatal(grades, err)
		}
	}
	for _, raw := range []string{"garbage", "{}", strings.Replace(good, "8", "11", 1), strings.Replace(good, `"score":0,`, "", 1)} {
		if _, err := parseGrades(raw); err == nil {
			t.Fatal(raw)
		}
	}
	s := Scenario{Title: "Story", Turns: []Turn{{User: "Hello"}}}
	msg, err := judgePrompt(s, []db.Reply{{Turn: 1, Text: "start" + strings.Repeat("é", 5000) + "end"}}, 1200)
	if err != nil || len([]rune(msg)) > 1200 || !strings.Contains(msg, "start") || !strings.Contains(msg, "end") || !strings.HasSuffix(msg, rubric) {
		t.Fatal(msg, err)
	}
}

func TestCancelJudge(t *testing.T) {
	d := openDB(t, t.TempDir()+"/judge.db")
	s := shipped(t)[0]
	id, err := db.CreateRun(d, db.Run{ScenarioID: s.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.FinishRun(d, id, "done", "", Scores{}); err != nil {
		t.Fatal(err)
	}
	if err = db.SaveJudgement(d, id, Judgement{Profile: "previous", Model: "original", Error: "previous error"}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	fake(t, func(r *http.Request) (*http.Response, error) {
		close(started)
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	req := Request{JudgeRunID: id, Scenario: s, Profile: db.BackendProfile{Name: "Expert", Model: "judge", BaseURL: "http://fake"}}
	if err = Enqueue(d, []Request{req, req}); err != nil {
		t.Fatal(err)
	}
	defer CancelAll()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("judge did not start")
	}
	active, pending := Queue()
	if !active.Judging || active.ID >= 0 || len(pending) != 1 || !pending[0].Judging || !Cancel(pending[0].ID) || !Cancel(active.ID) {
		t.Fatal(active, pending)
	}
	deadline := time.Now().Add(5 * time.Second)
	for current, _ := Queue(); current.ID != 0; current, _ = Queue() {
		if time.Now().After(deadline) {
			t.Fatal("judge did not stop")
		}
		time.Sleep(time.Millisecond)
	}
	run, err := db.GetRun(d, id)
	if j := ReadJudgement(run.Judge); err != nil || run.Status != "done" || j == nil || j.Profile != "previous" {
		t.Fatal(run, err)
	}
}
