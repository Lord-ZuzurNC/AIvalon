package db

import (
	"path/filepath"
	"testing"
)

func TestImageBenchPersistence(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	id, err := CreateImageBenchRun(d, ImageBenchRun{Series: "sfw", LLMName: "l", ModelName: "m"})
	if err != nil {
		t.Fatal(err)
	}
	item := ImageBenchItem{RunID: id, Style: "s", Context: "c", Prompt: "p", Model: "m", LLM: "l", Seed: 7, Image: []byte("img")}
	if err := AddImageBenchItem(d, item); err != nil {
		t.Fatal(err)
	}
	if AddImageBenchItem(d, item) == nil {
		t.Fatal("duplicate case accepted")
	}
	items, _ := ListImageBenchItems(d, id)
	if len(items) != 1 || items[0].Vote != 0 {
		t.Fatalf("items = %+v", items)
	}
	if ok, _ := VoteImageBenchItem(d, id, items[0].ID, 1); !ok {
		t.Fatal("first vote refused")
	}
	if ok, _ := VoteImageBenchItem(d, id, items[0].ID, -1); ok {
		t.Fatal("second vote accepted")
	}
	run, _ := GetImageBenchRun(d, id)
	if run.Rated != 1 || run.Count != 1 {
		t.Fatalf("run = %+v", run)
	}
	if img, _ := GetImageBenchImage(d, items[0].ID); string(img) != "img" {
		t.Fatalf("image = %q", img)
	}
	skip := ImageBenchItem{RunID: id, CaseIndex: 1, Seed: 8, Skipped: true, SkipReason: "boom", Settings: `{"Steps":4}`}
	if err := AddImageBenchItem(d, skip); err != nil {
		t.Fatal(err)
	}
	items, _ = ListImageBenchItems(d, id)
	if len(items) != 2 || !items[1].Skipped || items[1].SkipReason != "boom" || items[1].Settings != `{"Steps":4}` {
		t.Fatalf("skipped item = %+v", items)
	}
	if ok, _ := VoteImageBenchItem(d, id, items[1].ID, 1); ok {
		t.Fatal("skipped case accepted a vote")
	}
	if _, err := d.Exec(`UPDATE image_bench_items SET vote = 1 WHERE id = ?`, items[1].ID); err == nil {
		t.Fatal("schema let a skipped case hold a vote")
	}
	if _, err := GetImageBenchImage(d, items[1].ID); err == nil {
		t.Fatal("skipped case served an image")
	}
	if err := DeleteImageBenchRun(d, id); err != nil {
		t.Fatal(err)
	}
	var n int
	d.QueryRow(`SELECT COUNT(*) FROM image_bench_items`).Scan(&n)
	if n != 0 {
		t.Fatal("items survived run deletion")
	}
}
