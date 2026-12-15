package airena

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

func TestRecordUserResults(t *testing.T) {
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	UserResults = filepath.Join(dir, "airena-user-results.json")
	defer func() { UserResults = "" }()
	id, err := db.CreateRun(d, db.Run{ScenarioID: "memory-en", Language: "en", Model: "m", ContextSize: 8192})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.FinishRun(d, id, "done", "", Scores{AutomaticTotal: 5, AutomaticMax: 10}); err != nil {
		t.Fatal(err)
	}
	record(d, id)
	f, err := ReadResults(UserResults)
	if err != nil || len(f.Results) != 1 || f.Results[0].RunID != id || string(f.Results[0].Judge) != "null" || f.Results[0].Machine.OS == "" {
		t.Fatal(f, err)
	}
	if err = db.SaveJudgement(d, id, Judgement{Profile: "p", Model: "j"}); err != nil {
		t.Fatal(err)
	}
	record(d, id)
	f, err = ReadResults(UserResults)
	if err != nil || len(f.Results) != 1 || string(f.Results[0].Judge) == "null" {
		t.Fatal(f, err)
	}
	// A file we cannot read is user data: leave it alone.
	os.WriteFile(UserResults, []byte("not json"), 0600)
	record(d, id)
	if data, _ := os.ReadFile(UserResults); string(data) != "not json" {
		t.Fatal(string(data))
	}
}
