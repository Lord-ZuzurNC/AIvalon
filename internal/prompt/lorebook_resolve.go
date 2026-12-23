package prompt

import (
	"math/rand"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

// ResolveLorebookContent decides which of a lorebook's entries are active
// for this turn and joins their content in insertion order. "constant"
// entries are always active; "selective" entries need at least one of
// their Keys to appear as a whole word in recent messages (case-
// insensitive) — same word-boundary reasoning addressedCharacters used in
// an earlier build of this app: a plain substring check would let a
// short key false-positive inside an unrelated longer word (e.g. key
// "Mer" matching inside "Merlinette"). Probability further dampens an
// already-triggered entry: 100 (the default) always passes without
// calling roll at all, which is what keeps the boundary cases
// deterministic and testable; roll is only ever consulted below 100.
func ResolveLorebookContent(entries []db.LorebookEntry, history []db.ChatMessage, depth, budget int, roll func(probability int) bool) string {
	sorted := make([]db.LorebookEntry, len(entries))
	copy(sorted, entries)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].InsertionOrder < sorted[j].InsertionOrder })

	history = history[max(0, len(history)-depth):]
	var active []db.LorebookEntry
	for _, e := range sorted {
		if !e.Enabled {
			continue
		}
		triggered := e.TriggerStrategy == "constant"
		for i := len(history) - 1; !triggered && i >= 0; i-- {
			triggered = KeysMatch(e.Keys, history[i].Content)
		}
		if !triggered {
			continue
		}
		if e.Probability < 100 && !roll(e.Probability) {
			continue
		}
		active = append(active, e)
	}
	return joinLore(active, budget)
}

// Reserve space for constants first, then emit the selected entries in insertion order.
func joinLore(active []db.LorebookEntry, budget int) string {
	keep := make([]bool, len(active))
	remaining := budget / 4
	separator := 0
	for _, constant := range []bool{true, false} {
		for i, e := range active {
			if (e.TriggerStrategy == "constant") != constant {
				continue
			}
			cost := utf8.RuneCountInString(e.Content) + separator
			if budget > 0 && cost > remaining {
				continue
			}
			keep[i] = true
			remaining -= cost
			separator = 2
		}
	}
	var parts []string
	for i, e := range active {
		if keep[i] {
			parts = append(parts, e.Content)
		}
	}
	return strings.Join(parts, "\n\n")
}

func KeysMatch(keys []string, message string) bool {
	for _, k := range keys {
		if k == "" {
			continue
		}
		// Go's \b is ASCII-only, so keys like "café" or "élan" would never match.
		pattern := `(?i)(?:^|[^\p{L}\p{N}_])` + regexp.QuoteMeta(k) + `(?:$|[^\p{L}\p{N}_])`
		if matched, err := regexp.MatchString(pattern, message); err == nil && matched {
			return true
		}
	}
	return false
}

func DefaultProbabilityRoll(probability int) bool {
	return rand.Intn(100) < probability
}
