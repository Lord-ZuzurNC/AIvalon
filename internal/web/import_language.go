package web

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/gpulock"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
	"github.com/Lord-ZuzurNC/AIvalon/internal/langdetect"
	"github.com/Lord-ZuzurNC/AIvalon/internal/llmclient"
)

// translateFieldTimeoutDefault (task t_45a55587) replaces the
// original 45s: Lord's real llama.cpp server log (pasted verbatim
// into this task) showed a translation call STILL actively
// generating — "tg = 44.53 t/s", 1878 tokens already produced, 3570
// tokens of context — when translateFieldTimeout cut the client-side
// HTTP connection ("http client error: Failed to read connection" /
// "cancel task" on the server). That is not a stuck model; it is a
// healthy local 12B model that simply hadn't finished yet. At ~44
// tok/s, translateTextMaxTokens's own 1024-token cap alone can take
// up to ~23s of pure generation — before counting prompt processing
// of a multi-thousand-token system+field prompt, which on a loaded
// local box is not instant either. 200s leaves roughly 9x that
// generation-only estimate as headroom, enough for a slow
// prompt-processing pass plus a near-full 1024-token generation on
// hardware meaningfully slower than the 44 tok/s observed here,
// while still bounding a single field's wait to a few minutes rather
// than hanging the import request forever on a genuinely wedged
// backend.
const translateFieldTimeoutDefault = 200 * time.Second

// translateFieldTimeoutEnvVar lets Lord tune this per his own
// hardware (a faster/slower local model, or a remote backend with
// different latency characteristics) without recompiling — task
// t_45a55587 point 2. Seconds, positive integer; anything else
// (unset, non-numeric, zero or negative) falls back to
// translateFieldTimeoutDefault, logged once at startup so a typo
// doesn't silently produce an unexpected timeout.
const translateFieldTimeoutEnvVar = "AIVALON_TRANSLATE_TIMEOUT_SECONDS"

// translateFieldTimeout bounds a single field/entry's translation
// call to the local LLM backend — generous for a local model under
// load, short enough that one stuck field doesn't hang the whole
// import request indefinitely. Each field/entry gets its own fresh
// timeout (not one shared budget for the whole card/lorebook), since
// a lorebook's entry count is unbounded and translating them is
// inherently sequential (see translateLorebookEntries) — one call at
// a time, no batching, documented trade-off in docs/DESIGN.md.
//
// A var, not a const: task t_3a415d4d's own test for the "backend
// never responds, client falls back to VO-only" path needs to shrink
// this well below the real value (saved/restored around the test)
// rather than actually waiting out the real timeout — see
// TestConfirmLanguageImport_Character_FallsBackOnTranslationTimeout.
// Production code never reassigns it directly; it is seeded once at
// package init from translateFieldTimeoutFromEnv (see
// translateFieldTimeoutDefault's doc comment for the 45s→200s
// justification and translateFieldTimeoutEnvVar for the override).
var translateFieldTimeout = translateFieldTimeoutFromEnv()

// translateFieldTimeoutFromEnv reads translateFieldTimeoutEnvVar at
// package init time. A plain os.Getenv + strconv read, not shared
// with cmd/aivalon/main.go's own envOr (different package, and that
// helper only ever returns strings — this one needs int parsing and
// a log line on a bad value, which main.go's dbPath/addr don't need).
func translateFieldTimeoutFromEnv() time.Duration {
	raw := os.Getenv(translateFieldTimeoutEnvVar)
	if raw == "" {
		return translateFieldTimeoutDefault
	}
	secs, err := strconv.Atoi(raw)
	if err != nil || secs <= 0 {
		log.Printf("aivalon: ignoring invalid %s=%q (must be a positive integer number of seconds), using default %s", translateFieldTimeoutEnvVar, raw, translateFieldTimeoutDefault)
		return translateFieldTimeoutDefault
	}
	return time.Duration(secs) * time.Second
}

// classifyTranslationError labels WHY a translation call failed, for
// the server log only (task t_45a55587 point 3) — never surfaced in
// the UI, which keeps the existing single "translation unavailable"
// message regardless of cause. Before this, diagnosing a failure
// meant Lord pulling raw llama.cpp server logs off his own machine
// (exactly what happened for this task); now `go run ./cmd/aivalon`'s
// own stdout says which of the three it was.
//
// Checking fieldCtx.Err() rather than pattern-matching err's text for
// the timeout case is deliberate: it is the one signal that can't be
// fooled by a backend whose own error message happens to contain a
// misleading word, and it is exactly the context this file itself
// created with context.WithTimeout — no guessing needed. The
// "backend returned <status>: ..." prefix is llmclient.StreamChat's
// own literal wording for a non-200 HTTP response (see client.go) —
// matched as a string rather than a typed/sentinel error so this
// stays a translation-path-only classification with zero change to
// llmclient itself. Anything else (connection refused, DNS failure,
// TLS error, reset mid-stream, ...) is "network" — the common
// "backend simply isn't reachable or dropped the connection" bucket.
func classifyTranslationError(fieldCtx context.Context, err error) string {
	if errors.Is(fieldCtx.Err(), context.DeadlineExceeded) {
		return "timeout"
	}
	if strings.HasPrefix(err.Error(), "backend returned ") {
		return "http_status"
	}
	return "network"
}

// translateTextMaxTokens / translateKeywordMaxTokens cap how many
// tokens a single translation call may generate — see
// docs/DESIGN.md's "Translation backend and fallback" section for the
// full incident this fixes (task t_3a415d4d): a local "abliterated"
// fine-tune kept streaming past 1878+ tokens for what should have
// been a one-field/one-keyword translation, with nothing but
// translateFieldTimeout (45s) ever cutting it off — by then the
// client had already waited out almost the whole budget. Neither
// value touches profile.ModelParams itself nor llmclient.StreamChat —
// see withMaxTokens, which builds a per-call copy instead.
const (
	// translateTextMaxTokens covers a prose field (description,
	// personality, first_message, ...): large enough for any
	// realistic card field, with a wide safety margin under the 45s
	// timeout at the ~44 tok/s llama.cpp throughput observed in
	// Lord's own logs (~23s for 1024 tokens).
	translateTextMaxTokens = 1024
	// translateKeywordMaxTokens covers a single trigger
	// keyword/short phrase: a correct translation never approaches
	// even this, so hitting the cap at all is itself a sign the
	// model stopped following the "stay short" instruction.
	translateKeywordMaxTokens = 64
)

// withMaxTokens returns a copy of profile whose ModelParams carries
// an explicit "max_tokens" — the original profile (and its
// ModelParams map) is never mutated, so the SAME BackendProfile row
// used for normal chat keeps whatever max_tokens setting (or lack of
// one) Lord configured there; only this one translation call gets
// the cap. If ModelParams already has a "max_tokens" key (Lord's own
// chat setting), it is replaced for this call only.
func withMaxTokens(profile db.BackendProfile, maxTokens float64) db.BackendProfile {
	params := make(map[string]float64, len(profile.ModelParams)+1)
	for k, v := range profile.ModelParams {
		params[k] = v
	}
	params["max_tokens"] = maxTokens
	profile.ModelParams = params
	return profile
}

// languageDisplayName prefers the installed i18n registry's own
// self-name for code (Language.Name — the exact string the nav
// switcher already shows, e.g. "Français" not "French") when code
// matches one of the UI languages actually shipped with this
// install. fallback (whatlanggo's own English name, via
// langdetect.Result.Name) covers every other detected language this
// install has no UI translation file for at all (e.g. Chinese with
// no zh.json) — the point being AIvalon never maintains its own
// hardcoded code→name table either way, per Lord's own ask.
func languageDisplayName(code, fallback string) string {
	for _, l := range i18n.Default().Languages() {
		if l.Code == code {
			return l.Name
		}
	}
	if fallback != "" {
		return fallback
	}
	return strings.ToUpper(code)
}

// vfSuffix is the name tag the translated copy gets: "VF" for French
// (Lord's own literal ask), the uppercased language code otherwise
// (e.g. "DE") — never a hardcoded per-language word list beyond this
// one French-specific exception, which Lord's own wording called out
// by name.
func vfSuffix(targetCode string) string {
	if targetCode == "fr" {
		return "VF"
	}
	return strings.ToUpper(targetCode)
}

// cardLanguageText uses the card's descriptive fields and greetings for detection.
func cardLanguageText(c db.CharacterCard) string {
	fields := []string{c.Description, c.Personality, c.Scenario, c.FirstMessage}
	return strings.Join(append(fields, c.AlternateGreetings...), "\n")
}

// lorebookLanguageText concatenates every entry's Content (never
// Keys — trigger keys are matched verbatim against the user's own
// messages, see db.LorebookEntry's doc comment, so they carry no
// useful signal about the book's prose language and must never be
// fed to translation either, per Lord's explicit call).
func lorebookLanguageText(entries []db.LorebookEntry) string {
	parts := make([]string, 0, len(entries))
	for _, e := range entries {
		parts = append(parts, e.Content)
	}
	return strings.Join(parts, "\n")
}

// languageMismatch is the one decision point both importers gate on:
// does text's own detected language (see internal/langdetect, which
// already refuses to guess on short/ambiguous input) differ from
// AppSettings.Language? ok=false means there is nothing to flag —
// either detection didn't clear its confidence bar, or it matched the
// target already — and mismatch handling must be skipped entirely.
func languageMismatch(sqlDB *sql.DB, text string) (detected langdetect.Result, targetCode, targetName string, mismatch bool, err error) {
	settings, err := db.GetAppSettings(sqlDB)
	if err != nil {
		return langdetect.Result{}, "", "", false, err
	}
	targetCode = settings.Language
	if targetCode == "" {
		targetCode = "en"
	}
	targetName = languageDisplayName(targetCode, "")
	res, ok := langdetect.Detect(text)
	if !ok || res.Code == targetCode {
		return res, targetCode, targetName, false, nil
	}
	return res, targetCode, targetName, true, nil
}

// pickTranslationBackend picks the backend profile the VF copy's
// translation calls go through: the first kind="llm" profile found
// (db.ListBackendProfiles already orders by name) — AppSettings has
// no separate "default backend" concept to prefer instead, so "the
// first configured chat-capable backend" is the simplest rule that
// needs no new setting of its own. hasProfile=false (not an error)
// means none exists yet — the caller's own fallback path, never a
// crash.
func pickTranslationBackend(sqlDB *sql.DB) (profile db.BackendProfile, hasProfile bool, err error) {
	profiles, err := db.ListBackendProfiles(sqlDB)
	if err != nil {
		return db.BackendProfile{}, false, err
	}
	for _, p := range profiles {
		if p.Kind == "llm" {
			return p, true, nil
		}
	}
	return db.BackendProfile{}, false, nil
}

// translateText sends text to profile with an instruction to
// translate it into targetLangName, via the same llmclient.StreamChat
// the chat feature already uses — no third-party translation API,
// consistent with AIvalon's local-first principle. Empty input is
// returned as-is without a wasted round trip.
func translateText(ctx context.Context, profile db.BackendProfile, text, targetLangName string) (string, error) {
	if strings.TrimSpace(text) == "" {
		return "", nil
	}
	sys := fmt.Sprintf(
		"You are a translation engine embedded in a roleplay app. Translate the user's message into %s. "+
			"Preserve the original formatting exactly: *asterisks* for actions, \"quotes\" for spoken dialogue, "+
			"line breaks, and any {{placeholder}} tokens left untranslated. "+
			"Output ONLY the translated text — no preamble, no explanation, no quotation marks wrapped around it.",
		targetLangName,
	)
	return translateWithPrompt(ctx, withMaxTokens(profile, translateTextMaxTokens), sys, text)
}

// translateKeywordText mirrors translateText but with a system prompt
// dedicated to short trigger keywords/phrases rather than prose — see
// task t_166318f0/D: a lorebook entry's Keys are now translated too
// (reversing Part C's original "never the keys" call, see this
// file's own lorebookLanguageText doc comment for why DETECTION still
// skips them — only translation changed). Reusing translateText's own
// prose-translation prompt on a 1-3 word key risked the model
// "helpfully" expanding a bare noun into a descriptive sentence (a
// real failure mode observed while testing this against a local
// model) — a short, directive instruction that explicitly forbids
// adding words keeps the output the same shape as the input.
func translateKeywordText(ctx context.Context, profile db.BackendProfile, text, targetLangName string) (string, error) {
	if strings.TrimSpace(text) == "" {
		return "", nil
	}
	sys := fmt.Sprintf(
		"You are a translation engine embedded in a roleplay app. The user will send ONE short trigger "+
			"keyword or short phrase (not a sentence) used to match against chat messages. Translate it into "+
			"%s, keeping it just as short — a single word stays a single word, a short phrase stays a short "+
			"phrase of the same length. Never turn it into a sentence or add any explanation. Keep any "+
			"{{placeholder}} tokens untranslated. Output ONLY the translated keyword/phrase itself — no "+
			"preamble, no explanation, no quotation marks, no trailing punctuation.",
		targetLangName,
	)
	return translateWithPrompt(ctx, withMaxTokens(profile, translateKeywordMaxTokens), sys, text)
}

func translateWithPrompt(ctx context.Context, profile db.BackendProfile, sys, text string) (string, error) {
	if db.IsBundledLlama(profile) {
		release, err := gpulock.Shared(ctx)
		if err != nil {
			return "", err
		}
		defer release()
	}
	var buf strings.Builder
	err := llmclient.StreamChat(ctx, profile, []llmclient.Message{
		{Role: "system", Content: sys},
		{Role: "user", Content: text},
	}, func(tok string) { buf.WriteString(tok) })
	if err != nil {
		return "", err
	}
	out := strings.TrimSpace(buf.String())
	if out == "" {
		return "", fmt.Errorf("translation returned empty output")
	}
	return out, nil
}

// translateCardFields attempts to translate exactly the fields
// cardLanguageText looked at, plus AuthorNote (task t_166318f0/E —
// AuthorNote stays excluded from DETECTION, see cardLanguageText's
// own doc comment, which is unchanged; this is purely about what the
// VF copy ends up with). AuthorNote ends up injected into the system
// prompt for the character (see handlers_chat.go's
// substituteCardMacros) — leaving it in the VO's original language on
// the VF copy would hand the model a system prompt mixing two
// languages, undermining the whole point of a translated copy. All-
// or-nothing: if any single field's call fails, the whole attempt is
// abandoned (ok=false) rather than landing a partially-translated VF
// copy — the caller then falls back to VO-only, same as "no backend
// configured" (see import.translation_unavailable_failed).
func translateCardFields(ctx context.Context, profile db.BackendProfile, c db.CharacterCard, targetLangName string) (db.CharacterCard, bool) {
	out := c
	out.AlternateGreetings = slices.Clone(c.AlternateGreetings)
	fields := []*string{&out.Description, &out.Personality, &out.Scenario, &out.FirstMessage, &out.AuthorNote}
	for i := range out.AlternateGreetings {
		fields = append(fields, &out.AlternateGreetings[i])
	}
	for _, f := range fields {
		if *f == "" {
			continue
		}
		fieldCtx, cancel := context.WithTimeout(ctx, translateFieldTimeout)
		translated, err := translateText(fieldCtx, profile, *f, targetLangName)
		if err != nil {
			log.Printf("aivalon: character field translation failed (%s): %v", classifyTranslationError(fieldCtx, err), err)
			cancel()
			return c, false
		}
		cancel()
		*f = translated
	}
	return out, true
}

// translateLorebookEntries mirrors translateCardFields for a
// lorebook's entries: both Content AND each of Keys are translated
// (task t_166318f0/D — see translateKeywordText's own doc comment
// for why Keys get a dedicated prompt rather than reusing
// translateText). Reversed from this file's original design (Part
// C): Keys used to ride through byte-for-byte on the theory that
// trigger keys are matched verbatim and translating them was
// pointless risk — Lord's real-world test of that design showed the
// opposite: a VF lorebook with English keys never triggers for a
// player typing in French, defeating the whole point of a translated
// copy (see docs/DESIGN.md's "Import language detection" section for
// the full reasoning this replaces). All-or-nothing across every
// entry/key, same reasoning as translateCardFields.
func translateLorebookEntries(ctx context.Context, profile db.BackendProfile, entries []db.LorebookEntry, targetLangName string) ([]db.LorebookEntry, bool) {
	out := make([]db.LorebookEntry, len(entries))
	copy(out, entries)
	for i := range out {
		if out[i].Content != "" {
			entryCtx, cancel := context.WithTimeout(ctx, translateFieldTimeout)
			translated, err := translateText(entryCtx, profile, out[i].Content, targetLangName)
			if err != nil {
				log.Printf("aivalon: lorebook entry content translation failed (%s): %v", classifyTranslationError(entryCtx, err), err)
				cancel()
				return entries, false
			}
			cancel()
			out[i].Content = translated
		}
		if len(out[i].Keys) > 0 {
			translatedKeys := make([]string, len(out[i].Keys))
			for j, k := range out[i].Keys {
				if k == "" {
					continue
				}
				keyCtx, cancel := context.WithTimeout(ctx, translateFieldTimeout)
				translatedKey, err := translateKeywordText(keyCtx, profile, k, targetLangName)
				if err != nil {
					log.Printf("aivalon: lorebook entry key translation failed (%s): %v", classifyTranslationError(keyCtx, err), err)
					cancel()
					return entries, false
				}
				cancel()
				translatedKeys[j] = translatedKey
			}
			out[i].Keys = translatedKeys
		}
	}
	return out, true
}

// ConfirmLanguageImport (Character) is ImportLanguageConfirmPage's
// Confirm button target — redeems the token importCharacterUpload
// stashed (same ImportCache as the cross-confirm flow) and performs
// the actual VO+VF double import.
func (h CharacterHandlers) ConfirmLanguageImport(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	raw, filename, vaulted, ok := h.Cache.Take(r.FormValue("token"))
	if !ok {
		http.Error(w, "this import link expired — upload the file again", http.StatusBadRequest)
		return
	}
	h.importCharacterDual(w, r, raw, filename, vaulted)
}

// importCharacterDual re-parses raw (the user already confirmed the
// language-mismatch warning) and creates two character cards — the
// untouched original suffixed " (VO)", and a translated copy suffixed
// " (VF)"/" (<CODE>)" (see vfSuffix) — plus, for each, their own copy
// of any embedded lorebook. Falls back to VO-only (never a crash, see
// docs/DESIGN.md) when no kind="llm" backend is configured or the
// translation attempt fails; ImportLanguageResultPage always reports
// which happened instead of a bare redirect, since the fallback case
// has no other way to tell the user the VF copy wasn't made.
func (h CharacterHandlers) importCharacterDual(w http.ResponseWriter, r *http.Request, raw []byte, filename string, vaulted bool) {
	if refuseKeylessVaultImport(w, r, h.DB, h.Gate, vaulted) {
		return
	}
	h.importKey = h.textKey(r)
	voName, vfName, warning, voOnly, _, err := h.importCharacterDualCore(r.Context(), raw, filename, vaulted)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// task t_6fe4805d/4: Lord's own ask — land back on the list (both
	// VO and VF just got created there), not either copy's own edit
	// page — the VO id importCharacterDualCore returns (ignored
	// above, `_`) is no longer needed now that the href is a fixed
	// list route instead of being built from it.
	render(w, r, ImportLanguageResultPage("characters", voName, vfName, warning, voOnly, "/characters"))
}

// importCharacterDualCore is importCharacterDual's actual logic,
// pulled out so the batch importer (see import_batch.go) can run the
// exact same VO+VF pipeline per confirmed file without an
// http.ResponseWriter to render into — it returns everything the
// caller needs (names, warning, voOnly, the VO's id) and a plain
// error instead of writing one. The single-file path above is the
// only caller that still renders ImportLanguageResultPage directly;
// the batch path (ConfirmLanguageImportBatch) folds the same return
// values into one combined report instead.
func (h CharacterHandlers) importCharacterDualCore(ctx context.Context, raw []byte, filename string, vaulted bool) (voName, vfName, warning string, voOnly bool, voID int64, err error) {
	originalRaw := raw
	raw, err = extractJSONFromUpload(raw)
	if err != nil {
		return "", "", "", false, 0, err
	}
	card, book, ok := parseCharacterJSON(raw)
	if !ok {
		return "", "", "", false, 0, fmt.Errorf("unrecognized character JSON — expected a Character Card V2/V3 file")
	}
	if card.Name == "" {
		card.Name = nameFromUpload(filename)
	}

	settings, err := db.GetAppSettings(h.DB)
	if err != nil {
		return "", "", "", false, 0, err
	}
	targetCode := settings.Language
	if targetCode == "" {
		targetCode = "en"
	}
	targetName := languageDisplayName(targetCode, "")

	taken, err := existingCharacterNames(h.DB)
	if err != nil {
		return "", "", "", false, 0, err
	}
	isPNG := bytes.HasPrefix(originalRaw, pngSignature)
	voCard := card
	voCard.Name = uniqueName(card.Name+" (VO)", taken)
	taken[voCard.Name] = true
	voCard.IsVaulted = vaulted
	voID, err = db.CreateCharacterCard(h.DB, h.importKey, voCard)
	if err != nil {
		return "", "", "", false, 0, err
	}
	if isPNG {
		_ = h.saveImageFromBytes(originalRaw, voID)
	}
	if book != nil && len(book.Entries) > 0 {
		if err := h.createEmbeddedBookCopy(originalRaw, book, card.Name, "VO", vaulted, isPNG); err != nil {
			return "", "", "", false, 0, fmt.Errorf("imported %q (VO) but its embedded lorebook failed: %w", voCard.Name, err)
		}
	}

	// --- VF: best-effort translated copy ---
	profile, hasProfile, err := pickTranslationBackend(h.DB)
	if err != nil {
		return "", "", "", false, 0, err
	}
	if !hasProfile {
		return voCard.Name, "", i18n.T(ctx, "import.translation_unavailable_no_backend"), true, voID, nil
	}
	translated, tOK := translateCardFields(ctx, profile, card, targetName)
	if !tOK {
		return voCard.Name, "", i18n.T(ctx, "import.translation_unavailable_failed"), true, voID, nil
	}
	translated.Name = uniqueName(card.Name+" ("+vfSuffix(targetCode)+")", taken)
	taken[translated.Name] = true
	translated.IsVaulted = vaulted
	vfID, err := db.CreateCharacterCard(h.DB, h.importKey, translated)
	if err != nil {
		return "", "", "", false, 0, err
	}
	vfName = translated.Name
	if isPNG {
		_ = h.saveImageFromBytes(originalRaw, vfID)
	}
	if book != nil && len(book.Entries) > 0 {
		srcEntries := lorebookEntriesFromCharacterBook(*book)
		translatedEntries, eOK := translateLorebookEntries(ctx, profile, srcEntries, targetName)
		if !eOK {
			// The character itself translated fine; only its book
			// didn't — still a degraded-but-real VF character, worth
			// keeping rather than discarding.
			warning = i18n.T(ctx, "import.translation_unavailable_failed")
		} else if err := h.createTranslatedBookCopy(originalRaw, book.Name, card.Name, translatedEntries, targetCode, vaulted, isPNG); err != nil {
			return "", "", "", false, 0, fmt.Errorf("imported %q's translation but its lorebook failed: %w", translated.Name, err)
		}
	}

	return voCard.Name, vfName, warning, false, voID, nil
}

// createEmbeddedBookCopy creates one lorebook copy (VO or VF, per
// suffix) from book's own untranslated entries — the VO half of a
// character's embedded book; createTranslatedBookCopy is its VF
// counterpart since the entries there are a distinct, already-
// translated slice rather than a fresh re-derivation from book.
func (h CharacterHandlers) createEmbeddedBookCopy(originalRaw []byte, book *characterBookJSON, cardName, suffix string, vaulted, isPNG bool) error {
	bookName := book.Name
	if bookName == "" {
		bookName = cardName + " lorebook"
	}
	taken, err := existingLorebookNames(h.DB)
	if err != nil {
		return err
	}
	name := uniqueName(bookName+" ("+suffix+")", taken)
	id, err := createLorebookWithEntries(h.DB, h.importKey, name, lorebookEntriesFromCharacterBook(*book), vaulted)
	if err != nil {
		return err
	}
	if isPNG {
		if imagePath, err := saveImageBytes(originalRaw, "lorebooks", id); err == nil {
			_ = db.UpdateLorebookImagePath(h.DB, id, imagePath)
		}
	}
	return nil
}

// createTranslatedBookCopy is createEmbeddedBookCopy's VF half: same
// shape, but entries already carry translated Content (Keys
// untouched) rather than being re-derived from the raw JSON.
func (h CharacterHandlers) createTranslatedBookCopy(originalRaw []byte, bookName, cardName string, entries []db.LorebookEntry, targetCode string, vaulted, isPNG bool) error {
	if bookName == "" {
		bookName = cardName + " lorebook"
	}
	taken, err := existingLorebookNames(h.DB)
	if err != nil {
		return err
	}
	name := uniqueName(bookName+" ("+vfSuffix(targetCode)+")", taken)
	id, err := createLorebookWithEntries(h.DB, h.importKey, name, entries, vaulted)
	if err != nil {
		return err
	}
	if isPNG {
		if imagePath, err := saveImageBytes(originalRaw, "lorebooks", id); err == nil {
			_ = db.UpdateLorebookImagePath(h.DB, id, imagePath)
		}
	}
	return nil
}

// ConfirmLanguageImport (World) mirrors CharacterHandlers' own —
// ImportLanguageConfirmPage's Confirm button target for a bare
// lorebook import.
func (h WorldHandlers) ConfirmLanguageImport(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	raw, filename, vaulted, ok := h.Cache.Take(r.FormValue("token"))
	if !ok {
		http.Error(w, "this import link expired — upload the file again", http.StatusBadRequest)
		return
	}
	h.importLorebookDual(w, r, raw, filename, vaulted)
}

// importLorebookDual mirrors importCharacterDual for a bare lorebook
// import: VO (untouched, " (VO)") + best-effort VF (translated
// Content only, Keys untouched, " (VF)"/" (<CODE>)"), same fallback
// contract on no backend/failed translation.
func (h WorldHandlers) importLorebookDual(w http.ResponseWriter, r *http.Request, raw []byte, filename string, vaulted bool) {
	if refuseKeylessVaultImport(w, r, h.DB, h.Gate, vaulted) {
		return
	}
	h.importKey = h.textKey(r)
	voName, vfName, warning, voOnly, _, err := h.importLorebookDualCore(r.Context(), raw, filename, vaulted)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// task t_6fe4805d/4: Lord's own ask — land back on the list (both
	// VO and VF just got created there), not either copy's own page.
	render(w, r, ImportLanguageResultPage("worlds", voName, vfName, warning, voOnly, "/world"))
}

// importLorebookDualCore is importLorebookDual's logic without an
// http.ResponseWriter — see importCharacterDualCore's doc comment for
// why (the batch importer, import_batch.go, is the other caller).
func (h WorldHandlers) importLorebookDualCore(ctx context.Context, raw []byte, filename string, vaulted bool) (voName, vfName, warning string, voOnly bool, voID int64, err error) {
	originalRaw := raw
	raw, err = extractJSONFromUpload(raw)
	if err != nil {
		return "", "", "", false, 0, err
	}
	name, entries, ok := parseLorebookJSON(raw)
	if !ok {
		return "", "", "", false, 0, fmt.Errorf("unrecognized lorebook JSON — expected a SillyTavern World Info export, or a Character Card V2/V3 file with an embedded character_book")
	}
	if name == "" {
		name = nameFromUpload(filename)
	}

	settings, err := db.GetAppSettings(h.DB)
	if err != nil {
		return "", "", "", false, 0, err
	}
	targetCode := settings.Language
	if targetCode == "" {
		targetCode = "en"
	}
	targetName := languageDisplayName(targetCode, "")

	taken, err := existingLorebookNames(h.DB)
	if err != nil {
		return "", "", "", false, 0, err
	}
	isPNG := bytes.HasPrefix(originalRaw, pngSignature)

	voName = uniqueName(name+" (VO)", taken)
	taken[voName] = true
	voID, err = createLorebookWithEntries(h.DB, h.importKey, voName, entries, vaulted)
	if err != nil {
		return "", "", "", false, 0, err
	}
	if isPNG {
		_ = h.saveImageFromBytes(originalRaw, voID)
	}

	profile, hasProfile, err := pickTranslationBackend(h.DB)
	if err != nil {
		return "", "", "", false, 0, err
	}
	if !hasProfile {
		return voName, "", i18n.T(ctx, "import.translation_unavailable_no_backend"), true, voID, nil
	}
	translatedEntries, eOK := translateLorebookEntries(ctx, profile, entries, targetName)
	if !eOK {
		return voName, "", i18n.T(ctx, "import.translation_unavailable_failed"), true, voID, nil
	}
	vfName = uniqueName(name+" ("+vfSuffix(targetCode)+")", taken)
	vfID, err := createLorebookWithEntries(h.DB, h.importKey, vfName, translatedEntries, vaulted)
	if err != nil {
		return "", "", "", false, 0, err
	}
	if isPNG {
		_ = h.saveImageFromBytes(originalRaw, vfID)
	}
	return voName, vfName, "", false, voID, nil
}
