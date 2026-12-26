package web

import (
	"context"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/airena"
	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
)

func renderBench(t *testing.T, p benchPage) string {
	t.Helper()
	var b strings.Builder
	if err := imageBenchPage(p).Render(i18n.WithLang(context.Background(), "en"), &b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func benchFixture(votes ...int) benchPage {
	p := benchPage{RunID: 7, Series: "sfw", Total: 3}
	for i, v := range votes {
		style := "anime"
		if i == 1 {
			style = "noir"
		}
		p.Items = append(p.Items, benchItem{ID: int64(40 + i), Seed: 1234, Style: style, Context: "synthetic context", Prompt: "synthetic prompt", Model: "model.safetensors", LLM: "local llm", Vote: v})
	}
	return p
}

func wantAll(t *testing.T, html string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(html, w) {
			t.Errorf("missing %q", w)
		}
	}
}

func wantNone(t *testing.T, html string, unwanted ...string) {
	t.Helper()
	for _, w := range unwanted {
		if strings.Contains(html, w) {
			t.Errorf("unexpected %q", w)
		}
	}
}

func TestImageBenchSelectionIsSafe(t *testing.T) {
	benchCatalogue(t)
	html := renderBench(t, benchPage{
		LLMs:   []db.BackendProfile{{ID: 1, Name: "Local LLM"}},
		Models: []db.BackendProfile{{ID: 2, Name: "Anime", Model: "anime.safetensors"}, {ID: 3, Name: "Photo", Model: "real.safetensors"}},
		Runs:   []benchRun{{ID: 9, Series: "nsfw", Model: "Anime", Rated: 2, Total: 8}},
	})
	wantAll(t, html, `action="/airena/images/start"`, `value="nsfw"`, `name="adult"`, "I am an adult", "without encryption", "sent to the chosen LLM",
		`name="llm_id"`, `name="model_id"`, `href="/airena/images/9"`, "2/8", `value="2" data-adult`, "submit.disabled = unavailable || !first")
	wantNone(t, html, "<img", "/airena/images/output/", "nude", `value="3" data-adult`, "bench-adult-none")
	for _, c := range benchCases("nsfw") {
		wantNone(t, html, c.Context, c.Suffix)
	}
}

func TestImageBenchSelectionWithoutAdultCheckpoint(t *testing.T) {
	benchCatalogue(t)
	html := renderBench(t, benchPage{
		LLMs:   []db.BackendProfile{{ID: 1, Name: "Local LLM"}},
		Models: []db.BackendProfile{{ID: 3, Name: "Photo", Model: "real.safetensors"}},
	})
	wantAll(t, html, "bench-adult-none", "No allowed checkpoint", `name="adult"`)
	wantNone(t, html, `value="3" data-adult`)
}

func TestImageBenchPendingVote(t *testing.T) {
	p := benchFixture(1, 0)
	p.Items[1].Context = "line one\nline two"
	p.Auto = true
	html := renderBench(t, p)
	wantAll(t, html, `src="/airena/images/output/41"`, `action="/airena/images/7/vote"`, `name="item_id" value="41"`, `name="vote" value="1"`, `name="vote" value="-1"`,
		"synthetic prompt", "line one\nline two", `class="bench-text"`, "1234", "model.safetensors", "local llm", "1/3", "Film noir",
		"Images already processed (1)", `src="/airena/images/output/40"`, `loading="lazy"`)
	wantNone(t, html, "/generate", "requestSubmit", "/skip", `loading="lazy" src="/airena/images/output/41"`)
	// The current image is shown once, eagerly, and its context is not hidden in a closed disclosure.
	if strings.Count(html, `/airena/images/output/41"`) != 1 || strings.Index(html, "line one") > strings.Index(html, "bench-history") {
		t.Error("current image context must be visible above the history")
	}
	// Votes follow the image directly, before the metadata and prompts.
	img, vote, meta := strings.Index(html, `/airena/images/output/41"`), strings.Index(html, `class="bench-vote"`), strings.Index(html, `class="bench-meta"`)
	if img < 0 || vote < img || meta < vote || strings.Contains(html[img:vote], "synthetic prompt") {
		t.Error("votes must sit right under the image, before its metadata")
	}
}

func TestImageBenchSkipAfterError(t *testing.T) {
	p := benchFixture(1)
	p.Error = "generation failed"
	html := renderBench(t, p)
	wantAll(t, html, `action="/airena/images/7/skip"`, `name="case_index" value="1"`, "Skip this image", "Try again")
	wantNone(t, html, "requestSubmit")

	if html := renderBench(t, benchFixture(1)); strings.Contains(html, "/skip") {
		t.Error("skip must only appear after a generation error")
	}
}

func TestImageBenchSkippedItem(t *testing.T) {
	p := benchFixture(1, 0)
	p.Items[1].Skipped = true
	p.Auto = true
	html := renderBench(t, p)
	wantAll(t, html, "2/3", "Skipped, no image", `action="/airena/images/7/generate"`, "requestSubmit")
	wantNone(t, html, "/vote", `/airena/images/output/41"`)
}

func TestImageBenchAutoGenerate(t *testing.T) {
	p := benchFixture(1)
	p.Auto = true
	html := renderBench(t, p)
	wantAll(t, html, `action="/airena/images/7/generate"`, "requestSubmit", "keep this page open")
}

func TestImageBenchContinueWithoutAuto(t *testing.T) {
	html := renderBench(t, benchFixture(1))
	wantAll(t, html, `action="/airena/images/7/generate"`, "Continue", `href="/airena/images"`)
	wantNone(t, html, "requestSubmit")
}

func TestImageBenchErrorStopsAuto(t *testing.T) {
	p := benchFixture(1)
	p.Auto, p.Error = true, "backend offline"
	html := renderBench(t, p)
	wantAll(t, html, `role="alert"`, "backend offline", "Try again")
	wantNone(t, html, "requestSubmit")
}

func TestImageBenchFinishedSummary(t *testing.T) {
	p := benchFixture(1, -1, -1)
	p.Auto = true
	html := renderBench(t, p)
	wantAll(t, html, "Results by style", "<td>Anime</td><td>1</td><td>1</td>", "<td>Film noir</td><td>0</td><td>1</td>",
		`href="/airena/images/7/export"`, `action="/airena/images/7/delete"`, "data-delete-excerpt", "bench-delete-dialog",
		"Images already processed (3)", `src="/airena/images/output/42"`, "3/3")
	wantNone(t, html, "/generate", "/vote", "Skipped, excluded")
}

func TestImageBenchFinishedWithSkipped(t *testing.T) {
	p := benchFixture(1, 0, -1)
	p.Items[1].Skipped = true
	html := renderBench(t, p)
	wantAll(t, html, "3/3", "<td>Anime</td><td>1</td><td>1</td>", "Skipped, excluded from votes:", "Skipped, no image", "Images already processed (3)")
	wantNone(t, html, "<td>Film noir</td>", "/vote", "/generate", `/airena/images/output/41"`)
}

func TestImageBenchFrenchCopy(t *testing.T) {
	ctx := i18n.WithLang(context.Background(), "fr")
	var b strings.Builder
	if err := imageBenchPage(benchPage{}).Render(ctx, &b); err != nil {
		t.Fatal(err)
	}
	wantAll(t, b.String(), "Comparaison d’images", "sans chiffrement")
	styles := map[string]bool{}
	for _, series := range []string{"sfw", "nsfw"} {
		for _, c := range benchCases(series) {
			styles[c.Style] = true
		}
	}
	keys := []string{"bench.adultRequired", "bench.animeOnly", "bench.llmMissing", "bench.modelMissing", "bench.profileChanged", "bench.noSubject"}
	for s := range styles {
		keys = append(keys, "bench.style."+s)
	}
	for _, k := range keys {
		for _, lang := range []string{"en", "fr"} {
			if got := i18n.T(i18n.WithLang(context.Background(), lang), k); strings.HasPrefix(got, "[") {
				t.Errorf("%s missing %s", lang, k)
			}
		}
	}
}

func TestAIrenaLinksToImageBench(t *testing.T) {
	var b strings.Builder
	if err := arenaPage(nil, nil, airena.Job{}, nil, nil, ReferenceResults{}).Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	wantAll(t, b.String(), `href="/airena/images"`)
}
