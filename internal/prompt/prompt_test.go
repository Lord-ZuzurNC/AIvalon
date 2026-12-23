package prompt

import (
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/llmclient"
)

func TestKeysMatchWholeWordsWithAccents(t *testing.T) {
	for _, tc := range []struct {
		key, msg string
		want     bool
	}{
		{"café", "Le café est froid.", true},
		{"élan", "Un élan traverse la forêt.", true},
		{"Forêt", "dans la FORÊT", true},
		{"mer", "La Merlinette chante.", false},
		{"mer", "Émeraude", false},
		{"Mer", "la mer.", true},
		{"C++", "I code C++ daily", true},
		{"", "anything", false},
	} {
		if got := KeysMatch([]string{tc.key}, tc.msg); got != tc.want {
			t.Errorf("KeysMatch(%q, %q) = %v, want %v", tc.key, tc.msg, got, tc.want)
		}
	}
}

func TestResolveLorebookContentLimits(t *testing.T) {
	entries := []db.LorebookEntry{
		{Keys: []string{"tour"}, Content: "B", TriggerStrategy: "selective", Enabled: true, Probability: 100, InsertionOrder: 2},
		{Content: "A", TriggerStrategy: "constant", Enabled: true, Probability: 100, InsertionOrder: 1},
		{Content: "off", TriggerStrategy: "constant", Enabled: false, Probability: 100},
		{Content: "never", TriggerStrategy: "constant", Enabled: true, Probability: 0, InsertionOrder: 3},
	}
	history := []db.ChatMessage{{Content: "la tour"}, {Content: "rien"}}
	roll := func(p int) bool { return p > 0 }
	if got := ResolveLorebookContent(entries, history, 2, 0, roll); got != "A\n\nB" {
		t.Fatalf("depth 2 = %q", got)
	}
	if got := ResolveLorebookContent(entries, history, 1, 0, roll); got != "A" {
		t.Fatalf("depth 1 = %q", got)
	}
	if got := ResolveLorebookContent(entries, history, 50, 0, roll); got != "A\n\nB" {
		t.Fatalf("depth beyond history = %q", got)
	}
	if got := ResolveLorebookContent(entries, nil, 4, 0, roll); got != "A" {
		t.Fatalf("empty history = %q", got)
	}
}

func TestAlternateRoles(t *testing.T) {
	got := AlternateRoles([]llmclient.Message{
		{Role: "system", Content: "s"},
		{Role: "assistant", Content: "a1"},
		{Role: "assistant", Content: "a2"},
		{Role: "user", Content: "u1"},
		{Role: "user", Content: "u2"},
	})
	want := []llmclient.Message{
		{Role: "system", Content: "s"},
		{Role: "user", Content: SceneStartPlaceholder},
		{Role: "assistant", Content: "a1\n\na2"},
		{Role: "user", Content: "u1\n\nu2"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("msg %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if got := AlternateRoles(nil); len(got) != 0 {
		t.Fatalf("nil input = %+v", got)
	}
}

func TestTruncateHistoryKeepsLastTurnAndReportsOverflow(t *testing.T) {
	h := []llmclient.Message{{Content: "aaaa"}, {Content: "bbbb"}, {Content: "cc"}}
	if kept, dropped, over := TruncateHistoryToBudget(h, 2, 0); len(kept) != 3 || dropped != 0 || over {
		t.Fatalf("unlimited: %v %d %v", kept, dropped, over)
	}
	if kept, dropped, over := TruncateHistoryToBudget(h, 2, 8); len(kept) != 2 || dropped != 1 || over {
		t.Fatalf("fit: %v %d %v", kept, dropped, over)
	}
	if kept, dropped, over := TruncateHistoryToBudget(h, 100, 8); len(kept) != 1 || kept[0].Content != "cc" || dropped != 2 || !over {
		t.Fatalf("system over budget: %v %d %v", kept, dropped, over)
	}
}

func TestBuildNarratorMessagesSkipsImagesAndPrefixesCharacters(t *testing.T) {
	chars := []db.CharacterCard{{ID: 7, Name: "Aria"}}
	history := []db.ChatMessage{
		{Role: "user", Content: "hi"},
		{Role: "image", Content: "/img.png"},
		{Role: "character", CharacterCardID: 7, Content: "hello"},
		{Role: "character", CharacterCardID: 99, Content: "ghost"},
	}
	msgs, dropped, over := BuildNarratorMessages("{{char}} / {{user}}", db.Persona{Name: "Lord"}, chars, "", "", db.GameState{}, history, 0, "")
	if dropped != 0 || over || len(msgs) != 4 {
		t.Fatalf("got %d msgs, dropped %d, over %v: %+v", len(msgs), dropped, over, msgs)
	}
	if !strings.HasPrefix(msgs[0].Content, "Aria / Lord") {
		t.Fatalf("system = %q", msgs[0].Content)
	}
	if msgs[2] != (llmclient.Message{Role: "assistant", Content: "Aria: hello"}) || msgs[3].Content != "ghost" {
		t.Fatalf("history = %+v", msgs[1:])
	}
}

func TestModelContextBudget(t *testing.T) {
	if got := ModelContextBudget(nil, 123); got != 123 {
		t.Fatalf("fallback = %d", got)
	}
	if got := ModelContextBudget(map[string]float64{"context_size": 4096, "max_tokens": 512}, 0); got != (4096-512-256)*3 {
		t.Fatalf("budget = %d", got)
	}
	if got := ModelContextBudget(map[string]float64{"context_size": 1000}, 0); got != 1000 {
		t.Fatalf("floor = %d", got)
	}
}

func TestCutAtPersonaLine(t *testing.T) {
	for _, tc := range []struct {
		text, kept, label string
	}{
		{"The door opens.\n**Lord Zuzur**: I enter.", "The door opens.", "Lord Zuzur"},
		{"Rain.\r\nLord: wait", "Rain.", "Lord"},
		{"Rain.\nuser: wait", "Rain.", "user"},
		{"She said: Lord is late.", "She said: Lord is late.", ""},
		{"Lord: first line", "", "Lord"},
		{"Aria: hello", "Aria: hello", ""},
	} {
		kept, label := CutAtPersonaLine(tc.text, "Lord Zuzur")
		if kept != tc.kept || label != tc.label {
			t.Errorf("CutAtPersonaLine(%q) = %q, %q; want %q, %q", tc.text, kept, label, tc.kept, tc.label)
		}
	}
	// A short first name (< 3 letters) must not become a label.
	if _, label := CutAtPersonaLine("Al: hi", "Al Capone"); label != "" {
		t.Fatalf("short first name matched %q", label)
	}
}

func TestRepetitionGuard(t *testing.T) {
	loop := "Real reply. " + strings.Repeat("World: ", RunawayMinRepeats)
	pattern, repeats := RepeatedTailRun(loop, RunawayPeriodMin, RunawayPeriodMax, RunawayMinRepeats)
	if repeats < RunawayMinRepeats || pattern == "" {
		t.Fatalf("loop not detected: %q %d", pattern, repeats)
	}
	if got := strings.TrimSpace(StripTrailingRepeats(loop, pattern)); !strings.HasPrefix(got, "Real reply.") || strings.Count(got, "World:") > 1 {
		t.Fatalf("stripped = %q", got)
	}
	short := strings.Repeat("World: ", RunawayMinRepeats-1)
	if _, n := RepeatedTailRun(short, RunawayPeriodMin, RunawayPeriodMax, RunawayMinRepeats); n != 0 {
		t.Fatalf("7 repeats tripped the guard")
	}
	if got := StripTrailingRepeats("abc", ""); got != "abc" {
		t.Fatalf("empty pattern = %q", got)
	}
	if got := LastRunes("éàü", 2); got != "àü" {
		t.Fatalf("LastRunes = %q", got)
	}
}

func TestStripLeadingLabel(t *testing.T) {
	labels := []string{"World", "Narrator"}
	for in, want := range map[string]string{
		"*** world: The rain falls.": "The rain falls.",
		"Narrator:\tHi":              "Hi",
		"Worldwide news":             "Worldwide news",
		"  The World: a place":       "  The World: a place",
	} {
		if got := StripLeadingLabel(in, labels); got != want {
			t.Errorf("StripLeadingLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildNarratorPromptMacrosAndLanguage(t *testing.T) {
	chars := []db.CharacterCard{{Name: "A"}, {Name: "B"}, {Name: "C"}}
	got := BuildNarratorPrompt("{{CHAR}}|{{summary}}|{{unknown}}|{{user_description}}", db.Persona{Name: "P", Description: "has {{char}}"}, chars, "", "  ", db.GameState{}, "en")
	if !strings.HasPrefix(got, "A, B and C||{{unknown}}|has {{char}}") {
		t.Fatalf("prompt = %q", got)
	}
	if LanguageInstruction("") != "" || LanguageInstruction("en") != "" {
		t.Fatal("English must add no preamble")
	}
	if !strings.Contains(LanguageInstruction("xx"), "Respond only in xx") {
		t.Fatalf("unknown code = %q", LanguageInstruction("xx"))
	}
}
