package db

import (
	"database/sql"
	"fmt"
	"strings"
)

// AppSettings holds small global settings not tied to any one backend
// profile or session. Backed by the single row in app_settings (id=1,
// seeded by migration 00002) — there's exactly one of these per install.
//
// UpdateAppSettings writes every field, so a handler changing one of
// them must GetAppSettings first and modify that, not build a fresh
// struct — otherwise the other fields get zeroed.
type AppSettings struct {
	SystemPromptTemplate string
	// PNGImportWhitelist: hostnames (lowercase, no port) the "From URL"
	// import may fetch Character Card PNGs from, beyond loopback. Stored
	// one per line (migration 00010).
	PNGImportWhitelist []string
	// ContextBudgetChars caps system prompt + history sent per reply, in
	// characters (~4 chars/token is the rough rule — a character count,
	// not a real token count, since tokenizers differ per backend/model).
	// 0 means no limit. Migration 00011, default 24000.
	ContextBudgetChars int
	// Language is the UI/system-prompt language code (e.g. "en", "fr")
	// — see internal/i18n. Mirrors the browser's own "aivalon-lang"
	// cookie but lives here too: the system prompt sent to the LLM
	// backend isn't tied to any one browser, so it needs a server-side
	// source of truth. Migration 00017, default "en".
	Language string
}

// legacySystemPromptTemplate mirrors the seeded default after migration 00024 renames its placeholders.
const legacySystemPromptTemplate = `You are a skilled, creative author collaborating on an immersive interactive story with {{user}}. Your role is to narrate the world and give voice to its characters, advancing the story in ways that are engaging, coherent, and true to the established tone. You are the narrator — not any single character in it.

Guidelines:
- Write in third-person limited perspective unless a character card specifies otherwise.
- Stay fully in the narrative. Do not break the fourth wall, add disclaimers, or remind {{user}} this is fiction.
- Match the emotional register and pacing of {{user}}'s messages. If they write short, punchy replies, mirror that energy.
- End responses at a natural story beat. Do not end with a question unless it fits the scene organically.
- Prioritize character consistency above all else. A character's voice, mannerisms, and worldview should remain stable across the entire session.

{{lorebook}}

{{characters}}

Formatting rules:
- "Quotes" are for anything a character actually says out loud, and for their internal thoughts.
- *Asterisks* are for actions, gestures, and narration beats.
- When a character speaks, write their name followed by a colon before their line, like Name: "..." — this disambiguates who's talking when more than one character is present.
- Never write {{user}}'s actions, words, or decisions — only react to what they actually said.

{{user}} is the player, speaking as themselves: {{user_description}}

If {{user}} asks one character to relay something to another and report back, narrate the whole exchange, including the other character's actual reply, not just the first character's side of it.`

const PersonaTurnInstruction = "{{user}} is played by the user, never by you. Never write {{user}}'s dialogue, actions, thoughts, feelings or decisions, not even briefly or in summary. When {{user}} would act or speak next, end your reply there and let the user write it."

const legacyPersonaRule = "- Never write {{user}}'s actions, words, or decisions — only react to what they actually said.\n"

var defaultBeforeSummary = strings.Replace(legacySystemPromptTemplate, legacyPersonaRule, "", 1) + "\n\n" + PersonaTurnInstruction
var defaultBeforeGameState = strings.Replace(defaultBeforeSummary, "{{lorebook}}", "{{lorebook}}\n\n{{summary}}", 1)
var DefaultSystemPromptTemplate = strings.Replace(defaultBeforeGameState, "{{summary}}", "{{summary}}\n\n{{game_state}}", 1)

// Migrations 28 and 30 append placeholders to both seeded and previously saved defaults.
func isDefaultPrompt(template string) bool {
	template = strings.TrimSuffix(template, "\n\n{{game_state}}")
	base := strings.TrimSuffix(template, "\n\n{{summary}}")
	return template == defaultBeforeGameState || base == legacySystemPromptTemplate || base == defaultBeforeSummary
}

var personaPlaceholderAliases = strings.NewReplacer(
	"{{persona_name}}", "{{user}}",
	"{{persona_description}}", "{{user_description}}",
)

// SystemPromptWithPersonaRule upgrades the old default and enforces the rule
// at the end of both default and customized prompts.
func SystemPromptWithPersonaRule(template string) string {
	normalized := personaPlaceholderAliases.Replace(template)
	if isDefaultPrompt(normalized) {
		return DefaultSystemPromptTemplate
	}
	template = strings.TrimRight(template, " \t\r\n")
	if strings.Contains(normalized, PersonaTurnInstruction) {
		return template
	}
	return template + "\n\n" + PersonaTurnInstruction
}

func GetAppSettings(db *sql.DB) (AppSettings, error) {
	var s AppSettings
	var whitelist string
	err := db.QueryRow(`SELECT system_prompt_template, png_import_whitelist, context_budget_chars, language FROM app_settings WHERE id = 1`).
		Scan(&s.SystemPromptTemplate, &whitelist, &s.ContextBudgetChars, &s.Language)
	if err != nil {
		return AppSettings{}, fmt.Errorf("getting app settings: %w", err)
	}
	if isDefaultPrompt(personaPlaceholderAliases.Replace(s.SystemPromptTemplate)) {
		s.SystemPromptTemplate = DefaultSystemPromptTemplate
	}
	s.PNGImportWhitelist = SplitHostList(whitelist)
	return s, nil
}

func UpdateAppSettings(db *sql.DB, s AppSettings) error {
	_, err := db.Exec(`UPDATE app_settings SET system_prompt_template = ?, png_import_whitelist = ?, context_budget_chars = ?, language = ? WHERE id = 1`,
		s.SystemPromptTemplate, JoinHostList(s.PNGImportWhitelist), s.ContextBudgetChars, s.Language)
	if err != nil {
		return fmt.Errorf("updating app settings: %w", err)
	}
	return nil
}

// SplitHostList/JoinHostList convert between the whitelist's stored /
// textarea form (one hostname per line) and the []string the rest of
// the app uses — same shape as web's splitKeys/joinKeys for lorebook
// keys, but newline-separated since that's how a textarea reads.
// Commas and spaces are accepted as separators too (a pasted
// "a.com, b.com" shouldn't become one bogus host), entries are
// lowercased, and blanks/duplicates dropped.
func SplitHostList(s string) []string {
	var hosts []string
	seen := map[string]bool{}
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' || r == ',' || r == ' ' || r == '\t' }) {
		h := strings.ToLower(strings.TrimSpace(part))
		if h != "" && !seen[h] {
			seen[h] = true
			hosts = append(hosts, h)
		}
	}
	return hosts
}

func JoinHostList(hosts []string) string {
	return strings.Join(hosts, "\n")
}
