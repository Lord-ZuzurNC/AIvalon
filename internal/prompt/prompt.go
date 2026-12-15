// Package prompt builds narrator requests and guards replies for chat and benchmarks.
package prompt

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
	"github.com/Lord-ZuzurNC/AIvalon/internal/llmclient"
)

// Reserve room for output and chat formatting, estimating three characters
// per token to stay conservative for French text.
func ModelContextBudget(params map[string]float64, fallback int) int {
	size := int(params["context_size"])
	if size <= 0 {
		return fallback
	}
	output := int(params["max_tokens"])
	if output <= 0 {
		output = 1024
	}
	return max(1000, (size-output-256)*3)
}

// BuildNarratorMessages maps the session into the backend API shape: a
// system prompt built from the user-editable template (Settings → System
// prompt; see BuildNarratorPrompt) plus history with past "character"
// lines re-prefixed by their speaker's name (characters may be nil for a
// session with none attached — no prefix is added then, there's nothing
// to resolve against) and past "narrator" lines passed through as-is,
// since each already reads as one coherent passage with names naturally
// in the prose.
//
// budgetChars (0 = unlimited) caps the
// total size — see TruncateHistoryToBudget. The second return value is
// how many of the oldest history messages were left out to fit.
func BuildNarratorMessages(template string, persona db.Persona, characters []db.CharacterCard, lorebookContent, summary string, state db.GameState, history []db.ChatMessage, budgetChars int, language string) ([]llmclient.Message, int, bool) {
	system := llmclient.Message{Role: "system", Content: BuildNarratorPrompt(template, persona, characters, lorebookContent, summary, state, language)}
	mapped := make([]llmclient.Message, 0, len(history))
	for _, m := range history {
		if m.Role == "image" {
			continue // a picture the user generated, not something the narrator said
		}
		mapped = append(mapped, llmclient.Message{Role: HistoryRole(m), Content: NamePrefixed(m, characters)})
	}
	kept, dropped, stillOverBudget := TruncateHistoryToBudget(mapped, utf8.RuneCountInString(system.Content), budgetChars)
	return append([]llmclient.Message{system}, kept...), dropped, stillOverBudget
}

// SceneStartPlaceholder opens the conversation when it would otherwise
// start with the narrator (the opening greeting, or history trimmed down
// to an assistant turn).
const SceneStartPlaceholder = "[Start of the scene]"

// AlternateRoles makes the turns after the system prompt strictly
// user/assistant/user/...: consecutive same-role messages are merged and a
// placeholder user turn goes before a leading assistant one. Strict chat
// templates (Mistral-based models like Rocinante) raise otherwise.
func AlternateRoles(msgs []llmclient.Message) []llmclient.Message {
	out := make([]llmclient.Message, 0, len(msgs)+1)
	for _, m := range msgs {
		last := len(out) - 1
		switch {
		case m.Role != "system" && (last < 0 || out[last].Role == "system") && m.Role != "user":
			out = append(out, llmclient.Message{Role: "user", Content: SceneStartPlaceholder}, m)
		case last >= 0 && out[last].Role == m.Role:
			out[last].Content += "\n\n" + m.Content
		default:
			out = append(out, m)
		}
	}
	return out
}

// TruncateHistoryToBudget drops the OLDEST history messages, one at a
// time, until system prompt + history fits in budgetChars characters
// (runes; ~4 per token — a deliberate approximation, real tokenizers
// differ per backend/model). It works on the already-mapped messages
// so the "Name: " prefixes NamePrefixed adds are counted too.
//
//   - budgetChars <= 0: no limit, nothing dropped.
//   - the system prompt is never dropped or cut, even if it alone is
//     over budget — it's curated persona/lorebook/character content,
//     not disposable history (shrinking it is the user's call).
//   - the most recent message (the turn being answered) is always kept,
//     so the model is never sent a prompt with nothing to reply to.
func TruncateHistoryToBudget(history []llmclient.Message, systemChars, budgetChars int) ([]llmclient.Message, int, bool) {
	if budgetChars <= 0 {
		return history, 0, false
	}
	total := systemChars
	for _, m := range history {
		total += utf8.RuneCountInString(m.Content)
	}
	dropped := 0
	for total > budgetChars && len(history)-dropped > 1 {
		total -= utf8.RuneCountInString(history[dropped].Content)
		dropped++
	}
	// Even after dropping every message but the last, the system
	// prompt (persona + character cards + lorebook — e.g. a long
	// world/lore card) can alone exceed budgetChars; that's never
	// trimmed (see the doc comment above), so this reports it rather
	// than silently sending an oversized prompt that the LLM backend
	// then has to cope with on its own (commonly by context-shifting,
	// which can corrupt the exchange's structure and degenerate into
	// repetition — Lord: "l'App enchaîne les World: World: World:").
	return history[dropped:], dropped, total > budgetChars
}

// RunawayPeriodMin/Max bound the length (in runes) of the repeating
// unit RepeatedTailRun looks for; RunawayMinRepeats is how many times
// in a row it must repeat, back-to-back with no gap, before streamWorldReply
// cuts the generation off. Picked to catch the observed failure (a short
// phrase like "World: " looping dozens of times after context overflow/
// corruption) without ever tripping on legitimate prose, which doesn't
// repeat an exact short span 8+ times consecutively.
const (
	RunawayPeriodMin  = 2
	RunawayPeriodMax  = 40
	RunawayMinRepeats = 8
)

// LastRunes returns the trailing n runes of s (or all of s if shorter)
// — used to bound RepeatedTailRun's input to a fixed-size window so
// it stays cheap to call on every streamed token regardless of how
// long the reply has grown so far.
func LastRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

// RepeatedTailRun reports whether s ends in some substring of length
// [minPeriod, maxPeriod] runes repeated at least minRepeats times with
// no gap — e.g. "...World: World: World: World: World: World: World:
// World: " for period≈8 ("World: "), repeats=8. Returns ("", 0) if no
// such run is found. Only the tail matters (a runaway loop keeps
// growing from the end), so callers should pass a bounded suffix of
// the full buffer, not the whole thing, to keep this cheap to call on
// every streamed token.
func RepeatedTailRun(s string, minPeriod, maxPeriod, minRepeats int) (string, int) {
	r := []rune(s)
	n := len(r)
	for period := minPeriod; period <= maxPeriod; period++ {
		need := period * minRepeats
		if n < need {
			continue
		}
		pattern := string(r[n-period:])
		repeats := 1
		for i := 2; i*period <= n; i++ {
			if string(r[n-i*period:n-(i-1)*period]) != pattern {
				break
			}
			repeats = i
		}
		if repeats >= minRepeats {
			return pattern, repeats
		}
	}
	return "", 0
}

// StripTrailingRepeats removes every trailing exact, back-to-back
// occurrence of pattern from s — used once a generation is cut off
// for repeating, so the saved message keeps the real reply (if any)
// without the garbage loop that triggered the cutoff.
func StripTrailingRepeats(s, pattern string) string {
	for pattern != "" && strings.HasSuffix(s, pattern) {
		s = s[:len(s)-len(pattern)]
	}
	return s
}

// BuildNarratorPrompt fills in the user-editable system prompt template
// (Settings → System prompt, stored as AppSettings.SystemPromptTemplate)
// with the live session state. Plain named placeholders, not Go's
// text/template — Lord edits this by hand and isn't a programmer (see
// USER.md), so there's no loop/conditional syntax to get wrong; an
// unrecognized or deleted placeholder just stays literal or disappears,
// it can never fail to render.
//
// {{lorebook}} resolves to whichever of the session's attached
// Lorebook's entries are active this turn (see ResolveLorebookContent),
// or "" for a session with none attached. {{summary}} and {{game_state}}
// include their headings only when they have content.
//
// language (AppSettings.Language) prepends LanguageInstruction ahead
// of the whole template — see that function's own doc comment for why
// it's a preamble rather than a template placeholder.
func BuildNarratorPrompt(template string, persona db.Persona, characters []db.CharacterCard, lorebookContent, summary string, state db.GameState, language string) string {
	names := make([]string, 0, len(characters))
	for _, card := range characters {
		names = append(names, card.Name)
	}
	var cast string
	switch len(names) {
	case 0:
	case 1:
		cast = names[0]
	default:
		cast = strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
	}
	summary = strings.TrimSpace(summary)
	if summary != "" {
		summary = "Story so far:\n" + summary
	}
	values := map[string]string{
		"{{summary}}":    summary,
		"{{game_state}}": renderGameState(state),
		"{{user}}":       persona.Name, "{{persona_name}}": persona.Name,
		"{{user_description}}": persona.Description, "{{persona_description}}": persona.Description,
		"{{char}}":       cast,
		"{{characters}}": RenderCharactersBlock(characters, persona.Name),
		"{{lorebook}}":   lorebookContent,
	}
	prompt := db.SystemPromptWithPersonaRule(template)
	return LanguageInstruction(language) + systemPromptMacros.ReplaceAllStringFunc(prompt, func(token string) string {
		if value, ok := values[strings.ToLower(token)]; ok {
			return value
		}
		return token
	})
}

// LanguageInstruction is task t_424b1a52 part B: push the backend
// model to actually reply in whichever language the user picked in
// the nav switcher, since nothing about an OpenAI-compatible
// chat/completions call does that on its own — a model left to its
// own devices defaults to whatever language dominates its training
// data (usually English) regardless of AIvalon's own UI language.
//
// A PREAMBLE, not a new {{language}} placeholder inside
// SystemPromptTemplate: Lord's own custom template (and anyone else's,
// written before this feature existed) has no such placeholder and
// was never meant to need one — a preamble applies uniformly whether
// the template is the default or hand-edited, with zero risk of
// silently doing nothing on an old/custom template that's missing a
// placeholder it doesn't know about. Documented as the chosen
// approach (preamble vs. per-language template duplicates) in
// docs/DESIGN.md.
//
// code == "" or "en" returns "" — not just "no-op instruction", an
// actually EMPTY string — so an install that never touches the
// language switcher gets byte-for-byte the same prompt as before this
// feature shipped. The instruction names the language by its own
// display name (internal/i18n's "_name", e.g. "Français"), never a
// hardcoded per-language sentence, so a new web/static/i18n/<code>.json
// dropped in later needs no Go change here either — the N-language
// requirement from the task applies to this too, not just the UI.
func LanguageInstruction(code string) string {
	if code == "" || code == "en" {
		return ""
	}
	name := code
	for _, l := range i18n.Default().Languages() {
		if l.Code == code {
			name = l.Name
			break
		}
	}
	return fmt.Sprintf(
		"Respond only in %s. All narration, dialogue, and every character's voice must be written in %s — never switch to another language, even if another instruction or piece of context below is itself written in a different one.\n\n",
		name, name,
	)
}

var (
	systemPromptMacros = regexp.MustCompile(`\{\{[a-zA-Z_]+\}\}`)
	cardMacros         = regexp.MustCompile(`(?i)\{\{(?:user|char|character)\}\}|<(?:user|bot)>`)
)

// SubstituteCardMacros uses the current card's name, even in a group chat.
func SubstituteCardMacros(text, personaName, charName string) string {
	return cardMacros.ReplaceAllStringFunc(text, func(token string) string {
		if strings.EqualFold(token, "{{user}}") || strings.EqualFold(token, "<user>") {
			return personaName
		}
		return charName
	})
}

// RenderCharactersBlock is the only part of the prompt still built in Go
// rather than the editable template — the per-character loop needs real
// code, not a placeholder, and the empty case (act as GM, invent
// characters) only makes sense as a substitute for an actual character
// list, not something to leave as a template edit.
func RenderCharactersBlock(characters []db.CharacterCard, personaName string) string {
	if len(characters) == 0 {
		return "No characters are predefined for this session. Act as the game master: " +
			"introduce and voice whichever characters the scene naturally calls for, inventing " +
			"names and personalities as you go, and keep each one consistent once introduced " +
			"rather than reinventing them from one reply to the next."
	}
	macro := func(c db.CharacterCard, text string) string { return SubstituteCardMacros(text, personaName, c.Name) }
	var b strings.Builder
	b.WriteString("These are the fixed characters who live in this world, as described by their character cards:")
	for _, c := range characters {
		fmt.Fprintf(&b, "\n%s: %s", c.Name, macro(c, c.Description))
		if c.Personality != "" {
			fmt.Fprintf(&b, "\nPersonality: %s", macro(c, c.Personality))
		}
		if c.Scenario != "" {
			fmt.Fprintf(&b, "\nScenario: %s", macro(c, c.Scenario))
		}
		if c.AuthorNote != "" {
			fmt.Fprintf(&b, "\nAuthor's note on how to play %s: %s", c.Name, macro(c, c.AuthorNote))
		}
	}
	return b.String()
}

func HistoryRole(m db.ChatMessage) string {
	if m.Role == "user" {
		return "user"
	}
	return "assistant"
}

// NamePrefixed prefixes a past "character" message with its speaker's
// name (characters may be nil when there's no group context to resolve
// against) so the model can tell whose line was whose; "narrator" and
// other roles pass through unchanged.
func NamePrefixed(m db.ChatMessage, characters []db.CharacterCard) string {
	if m.Role != "character" {
		return m.Content
	}
	if name := CharacterName(characters, m.CharacterCardID); name != "" {
		return name + ": " + m.Content
	}
	return m.Content
}

func CharacterName(characters []db.CharacterCard, id int64) string {
	for _, c := range characters {
		if c.ID == id {
			return c.Name
		}
	}
	return ""
}

// StripLeadingLabel defends against a known LLM habit: having seen
// "Name:" prefixes in the history we feed it, a model will sometimes echo
// one back at the start of its own reply even when told not to — the
// interface already shows the real speaker, so a leading "Label:"
// matching any of labels (after stray leading whitespace/asterisks, e.g.
// a "***" scene-break the model also likes to add) is stripped before
// persisting.
func StripLeadingLabel(content string, labels []string) string {
	trimmed := strings.TrimLeft(content, " \t\r\n*")
	for _, label := range labels {
		if label == "" {
			continue
		}
		prefix := label + ":"
		if len(trimmed) >= len(prefix) && strings.EqualFold(trimmed[:len(prefix)], prefix) {
			return strings.TrimLeft(trimmed[len(prefix):], " \t")
		}
	}
	return content
}

func renderGameState(state db.GameState) string {
	var b strings.Builder
	for _, cat := range db.StateCategories {
		rows := *state.Entries(cat)
		if len(rows) == 0 {
			continue
		}
		if b.Len() == 0 {
			b.WriteString("Game state:")
		}
		b.WriteString("\n" + strings.ToUpper(cat[:1]) + cat[1:] + ":")
		for _, row := range rows {
			b.WriteString("\n- " + row.Name)
			if row.Value != "" {
				b.WriteString(": " + row.Value)
			}
		}
	}
	return b.String()
}
