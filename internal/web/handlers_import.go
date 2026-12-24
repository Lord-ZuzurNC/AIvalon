package web

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
	"github.com/a-h/templ"
)

// importURLTimeout bounds the "From URL" tab's server-side fetch —
// generous enough for a slow host, short enough that a stalled or
// hanging remote doesn't tie up the request indefinitely.
const importURLTimeout = 20 * time.Second

// uniqueName appends " (n)" (n starting at 2) until name isn't already
// in taken — Lord's call: importing the same character/lorebook twice
// should never silently overwrite or error, just land as a numbered
// copy, the same way "Duplicate" already works for sessions.
func uniqueName(name string, taken map[string]bool) string {
	if !taken[name] {
		return name
	}
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s (%d)", name, n)
		if !taken[candidate] {
			return candidate
		}
	}
}

// nameFromUpload is the fallback name when the JSON itself doesn't
// carry one (true of SillyTavern's standalone World Info export,
// which has no top-level "name" field at all) — the uploaded
// filename, minus its extension.
func nameFromUpload(filename string) string {
	return strings.TrimSuffix(filename, filepath.Ext(filename))
}

// --- Character Card V2/V3 shapes (shared by the character importer
// and, for its embedded book, the lorebook importer) ---

type charaCardFile struct {
	Data charaCardData `json:"data"`
}

type charaCardData struct {
	Name               string             `json:"name"`
	Description        string             `json:"description"`
	Personality        string             `json:"personality"`
	Scenario           string             `json:"scenario"`
	FirstMes           string             `json:"first_mes"`
	AlternateGreetings []string           `json:"alternate_greetings"`
	MesExample         string             `json:"mes_example"`
	CreatorNotes       string             `json:"creator_notes"`
	CharacterBook      *characterBookJSON `json:"character_book"`
}

// characterBookJSON is the Character Card V2/V3 spec's own embedded
// World Info format (an array of entries) — close enough to
// db.LorebookEntry's own fields to map almost 1:1. It can arrive
// nested inside a full character card, or on its own if someone
// exported just the book.
type characterBookJSON struct {
	Name    string                   `json:"name"`
	Entries []characterBookEntryJSON `json:"entries"`
}

type characterBookEntryJSON struct {
	Keys           []string `json:"keys"`
	Content        string   `json:"content"`
	Enabled        bool     `json:"enabled"`
	Constant       bool     `json:"constant"`
	InsertionOrder int      `json:"insertion_order"`
	Probability    int      `json:"probability"`
}

// silWorldInfoJSON is SillyTavern's own standalone "World Info"
// export — describes the same kind of data as characterBookJSON but
// in a completely incompatible shape: entries keyed by a string index
// instead of an array, and every field under a different name (key vs
// keys, comment vs name, disable vs !enabled, order vs
// insertion_order). Both of Lord's example lorebooks (Solo Leveling,
// World of Aedros) are this format.
type silWorldInfoJSON struct {
	Entries map[string]silWorldInfoEntryJSON `json:"entries"`
	// SillyTavern exports carry no name; ST's converted imports (Botbooru's
	// download.json) keep the source book's name here.
	OriginalData struct {
		Name string `json:"name"`
	} `json:"originalData"`
}

type silWorldInfoEntryJSON struct {
	Key         []string `json:"key"`
	Content     string   `json:"content"`
	Constant    bool     `json:"constant"`
	Disable     bool     `json:"disable"`
	Order       int      `json:"order"`
	Probability int      `json:"probability"`
}

func lorebookEntriesFromCharacterBook(book characterBookJSON) []db.LorebookEntry {
	entries := make([]db.LorebookEntry, 0, len(book.Entries))
	for _, e := range book.Entries {
		entries = append(entries, db.LorebookEntry{
			Keys:            e.Keys,
			Content:         e.Content,
			TriggerStrategy: triggerStrategy(e.Constant),
			InsertionOrder:  e.InsertionOrder,
			Probability:     orDefault(e.Probability, 100),
			Enabled:         e.Enabled,
		})
	}
	return entries
}

func lorebookEntriesFromSillyTavern(book silWorldInfoJSON) []db.LorebookEntry {
	// Map iteration order is random in Go; sort by the entry's own
	// numeric key so import at least preserves the source file's
	// original order as a tiebreaker when "order" doesn't distinguish
	// two entries.
	keys := make([]string, 0, len(book.Entries))
	for k := range book.Entries {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		ni, _ := strconv.Atoi(keys[i])
		nj, _ := strconv.Atoi(keys[j])
		return ni < nj
	})
	entries := make([]db.LorebookEntry, 0, len(book.Entries))
	for _, k := range keys {
		e := book.Entries[k]
		entries = append(entries, db.LorebookEntry{
			Keys:            e.Key,
			Content:         e.Content,
			TriggerStrategy: triggerStrategy(e.Constant),
			InsertionOrder:  e.Order,
			Probability:     orDefault(e.Probability, 100),
			Enabled:         !e.Disable,
		})
	}
	return entries
}

func triggerStrategy(constant bool) string {
	if constant {
		return "constant"
	}
	return "selective"
}

func orDefault(n, fallback int) int {
	if n == 0 {
		return fallback
	}
	return n
}

// parseLorebookJSON tries each known lorebook shape in turn and
// returns the book's own name (empty if the format doesn't carry one
// — see nameFromUpload) plus its entries converted to db.LorebookEntry.
// ok is false if raw didn't match any recognized shape, so the caller
// can report a clear error instead of silently importing zero entries.
func parseLorebookJSON(raw []byte) (name string, entries []db.LorebookEntry, ok bool) {
	var chara charaCardFile
	if err := json.Unmarshal(raw, &chara); err == nil && chara.Data.CharacterBook != nil && len(chara.Data.CharacterBook.Entries) > 0 {
		return chara.Data.CharacterBook.Name, lorebookEntriesFromCharacterBook(*chara.Data.CharacterBook), true
	}
	var book characterBookJSON
	if err := json.Unmarshal(raw, &book); err == nil && len(book.Entries) > 0 {
		return book.Name, lorebookEntriesFromCharacterBook(book), true
	}
	var sil silWorldInfoJSON
	if err := json.Unmarshal(raw, &sil); err == nil && len(sil.Entries) > 0 {
		return sil.OriginalData.Name, lorebookEntriesFromSillyTavern(sil), true
	}
	return "", nil, false
}

// parseCharacterJSON extracts the character-card fields from a
// chara_card_v2/v3 wrapper. ok is false if raw doesn't look like a
// character at all (most likely a bare lorebook JSON dropped into the
// wrong importer by mistake).
func parseCharacterJSON(raw []byte) (card db.CharacterCard, book *characterBookJSON, ok bool) {
	var root struct {
		Data      json.RawMessage `json:"data"`
		Character json.RawMessage `json:"character"`
	}
	if err := json.Unmarshal(raw, &root); err != nil {
		return db.CharacterCard{}, nil, false
	}
	// The root may be a card itself, or a service may wrap the card
	// in "character" (Pygmalion) or an extra "data" envelope.
	for _, candidate := range []json.RawMessage{raw, root.Character, root.Data} {
		var parsed charaCardFile
		if err := json.Unmarshal(candidate, &parsed); err != nil {
			continue
		}
		data := parsed.Data
		if data.Name == "" && data.Description == "" && data.FirstMes == "" && len(data.AlternateGreetings) == 0 {
			continue
		}
		card = db.CharacterCard{
			Name:               data.Name,
			Description:        data.Description,
			Personality:        data.Personality,
			Scenario:           data.Scenario,
			FirstMessage:       data.FirstMes,
			AlternateGreetings: data.AlternateGreetings,
			ExampleMessages:    data.MesExample,
			AuthorNote:         data.CreatorNotes,
		}
		return card, data.CharacterBook, true
	}
	return db.CharacterCard{}, nil, false
}

// readUploadOrURL accepts either tab of ImportModal: a multipart
// "file" field (the "From your Computer" tab, capped at
// maxImportSize), or a plain
// "url" field (the "From URL" tab) that gets fetched server-side —
// see fetchImportURL. Either way the caller gets the same (raw,
// filename) shape back and never needs to know which tab was used.
func readUploadOrURL(w http.ResponseWriter, r *http.Request, sqlDB *sql.DB, kind string) (raw []byte, filename string, err error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxImportSize)
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseMultipartForm(maxUploadSize); err != nil { // memory bound only; larger files spill to disk
			return nil, "", fmt.Errorf("file too large or not a valid upload")
		}
		if file, header, ferr := r.FormFile("file"); ferr == nil {
			defer file.Close()
			raw, err = io.ReadAll(file)
			if err != nil {
				return nil, "", err
			}
			return raw, header.Filename, nil
		}
		// A multipart POST without a "file" field falls through to
		// the "url" field below rather than failing outright — lets
		// both of ImportModal's tabs genuinely share one <form
		// enctype> if a future tweak ever merges them.
	} else if err := r.ParseForm(); err != nil {
		return nil, "", fmt.Errorf("invalid form")
	}
	rawURL := strings.TrimSpace(r.FormValue("url"))
	if rawURL == "" {
		return nil, "", importSourceError{key: "import.missing_reference", message: "Upload a file or enter a URL or source ID."}
	}
	settings, err := db.GetAppSettings(sqlDB)
	if err != nil {
		return nil, "", err
	}
	return fetchImportSource(r.FormValue("source"), rawURL, kind, settings.PNGImportWhitelist)
}

// isLoopbackHost: the only hosts the URL import trusts unconditionally
// — this machine itself, where a user is most
// likely serving their own card files from.
func isLoopbackHost(host string) bool { return loopbackLiteral(host) != "" }

// loopbackLiteral returns the program's own constant for an allowed
// loopback host, so the dialed URL never carries the caller's spelling.
func loopbackLiteral(host string) string {
	switch strings.ToLower(host) {
	case "127.0.0.1":
		return "127.0.0.1"
	case "localhost":
		return "localhost"
	case "::1":
		return "::1"
	}
	return ""
}

// checkImportHost is the SSRF gate for "From URL" imports, applied
// before any connection is made (and again to every redirect hop):
// loopback always passes; any other host must exactly match (case-
// insensitive, port ignored — u.Hostname() already strips both port
// and IPv6 brackets) an entry in Settings' import whitelist.
//
// ponytail: matches the hostname only, not its resolved IP — a
// whitelisted name whose DNS points at a LAN address would still be
// fetched. Pin/validate the dialed IP (net.Dialer.Control) if the
// whitelist ever holds hosts that aren't trusted public sites.
func checkImportHost(u *url.URL, whitelist []string) error {
	_, err := allowedImportHost(u, whitelist)
	return err
}

// allowedImportHost is checkImportHost returning the trusted host
// string itself: a loopback literal or the matching whitelist entry.
func allowedImportHost(u *url.URL, whitelist []string) (string, error) {
	host := strings.ToLower(u.Hostname())
	if lit := loopbackLiteral(host); lit != "" {
		return lit, nil
	}
	for _, allowed := range whitelist {
		if entry := strings.ToLower(allowed); host == entry {
			return entry, nil
		}
	}
	return "", importSourceError{
		key:     "import.url_host_denied",
		message: fmt.Sprintf("imports from %q aren't allowed. Allowed hosts are loopback and the domains listed in Settings → Imports.", host),
		params:  []string{"{{host}}", host},
	}
}

// trustedImportURL rebuilds the gated URL from trusted parts: a literal
// scheme, the allowed host string, a re-formatted numeric port, and the
// caller's path and query (which can't change where the request goes).
func trustedImportURL(u *url.URL, host string) (*url.URL, error) {
	scheme := "http"
	if u.Scheme == "https" {
		scheme = "https"
	}
	hostport := host
	if strings.Contains(host, ":") {
		hostport = "[" + host + "]" // IPv6 literal
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil {
			return nil, importSourceError{key: "import.url_invalid", message: "Enter an HTTP or HTTPS link to a JSON or PNG file."}
		}
		hostport = net.JoinHostPort(host, strconv.FormatUint(n, 10))
	}
	return &url.URL{Scheme: scheme, Host: hostport, Path: u.Path, RawPath: u.RawPath, RawQuery: u.RawQuery}, nil
}

func checkImportBody(raw []byte) error {
	if bytes.HasPrefix(raw, pngSignature) || json.Valid(raw) {
		return nil
	}
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("<")) || strings.HasPrefix(http.DetectContentType(raw), "text/html") {
		return importSourceError{key: "import.url_web_page", message: "This URL returned a web page, not a card file."}
	}
	return importSourceError{key: "import.url_invalid_body", message: "This URL did not return valid JSON or a Character Card PNG."}
}

// importHTTPClient is the "From URL" fetcher. CheckRedirect re-runs the
// host gate on every hop, so a whitelisted host can't bounce the
// request onward to some internal address. A package var (not built
// per call) only so tests can point its Transport at a local server.
var importHTTPClient = &http.Client{
	Timeout: importURLTimeout,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("stopped after 10 redirects")
		}
		if (req.URL.Scheme != "http" && req.URL.Scheme != "https") || req.URL.User != nil {
			return importSourceError{key: "import.url_invalid", message: "Enter an HTTP or HTTPS link to a JSON or PNG file."}
		}
		// Loopback is trusted only when the user typed it: a remote host
		// must not bounce the fetch onto this machine's own services.
		if isLoopbackHost(req.URL.Hostname()) && !isLoopbackHost(via[0].URL.Hostname()) {
			return fmt.Errorf("redirect to loopback host %q refused", req.URL.Hostname())
		}
		whitelist, _ := req.Context().Value(importWhitelistKey{}).([]string)
		return checkImportHost(req.URL, whitelist)
	},
}

// importWhitelistKey carries the whitelist into CheckRedirect, which
// only sees the request, not fetchImportURL's arguments.
type importWhitelistKey struct{}

func parseImportHTTPURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(rawURL)
	// Credentials in the URL are refused: they would be sent on and echoed in errors.
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil, importSourceError{key: "import.url_invalid", message: "Enter an HTTP or HTTPS link to a JSON or PNG file."}
	}
	return u, nil
}

// fetchImportURL downloads a JSON or Character Card PNG file from an allowed host.
func fetchImportURL(rawURL string, whitelist []string) (raw []byte, filename string, err error) {
	u, err := parseImportHTTPURL(rawURL)
	if err != nil {
		return nil, "", err
	}
	host, err := allowedImportHost(u, whitelist)
	if err != nil {
		return nil, "", err
	}
	target, err := trustedImportURL(u, host)
	if err != nil {
		return nil, "", err
	}
	ctx := context.WithValue(context.Background(), importWhitelistKey{}, whitelist)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, "", fmt.Errorf("invalid URL: %w", err)
	}
	resp, err := importHTTPClient.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("fetching URL: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("URL returned HTTP %d", resp.StatusCode)
	}
	raw, err = io.ReadAll(io.LimitReader(resp.Body, maxImportSize+1))
	if err != nil {
		return nil, "", fmt.Errorf("reading URL response: %w", err)
	}
	if len(raw) > maxImportSize {
		return nil, "", fmt.Errorf("file at URL is too large (over %d MiB)", maxImportSize>>20)
	}
	if err := checkImportBody(raw); err != nil {
		return nil, "", err
	}
	filename = path.Base(u.Path)
	if filename == "" || filename == "/" || filename == "." {
		filename = "import"
	}
	return raw, filename, nil
}

// createLorebookWithEntries is shared by both importers: makes the
// Lorebook row (name must already be de-duplicated by the caller —
// see uniqueName), then inserts every entry under it. On a mid-loop
// failure it stops rather than leaving a silent partial import; the
// lorebook itself still exists with whatever got in before the error,
// enough to retry (delete and re-import) rather than losing nothing
// at all. vaulted mirrors the Vault's own "+" (see WorldHandlers.Create):
// an import triggered from inside the Vault lands already hidden.
//
// key seals a vaulted import's entries; a vaulted import without one is
// refused before the lorebook row exists.
func createLorebookWithEntries(sqlDB *sql.DB, key []byte, name string, entries []db.LorebookEntry, vaulted bool) (int64, error) {
	if vaulted && key == nil {
		return 0, db.ErrVaultKeyRequired
	}
	id, err := db.CreateLorebook(sqlDB, db.Lorebook{Name: name, IsVaulted: vaulted})
	if err != nil {
		return 0, err
	}
	for _, e := range entries {
		e.LorebookID = id
		if _, err := db.CreateLorebookEntry(sqlDB, key, e); err != nil {
			return id, fmt.Errorf("stopped partway through its entries: %w", err)
		}
	}
	return id, nil
}

func existingLorebookNames(sqlDB *sql.DB) (map[string]bool, error) {
	books, err := db.ListLorebooks(sqlDB, -1, 0)
	if err != nil {
		return nil, err
	}
	taken := make(map[string]bool, len(books))
	for _, b := range books {
		taken[b.Name] = true
	}
	return taken, nil
}

func existingCharacterNames(sqlDB *sql.DB) (map[string]bool, error) {
	cards, err := db.ListCharacterCards(sqlDB, -1, 0)
	if err != nil {
		return nil, err
	}
	taken := make(map[string]bool, len(cards))
	for _, c := range cards {
		taken[c.Name] = true
	}
	return taken, nil
}

// ImportLorebookJSON (World) accepts an uploaded lorebook JSON in any
// of the shapes parseLorebookJSON recognizes and creates a new
// Lorebook plus all its entries. If the upload actually parses as a
// Character Card instead, it offers to finish the import in
// Character rather than just failing (see ImportCrossConfirmPage).
// vault=1 (the Vault page's own import dialog) lands the new lorebook
// already hidden, same convention as every other create-from-the-
// vault form (see WorldHandlers.Create).
//
// Multi-file: see ImportCharacterJSON's own doc comment — same
// branch, same single-file behavior preserved untouched.
func (h WorldHandlers) ImportLorebookJSON(w http.ResponseWriter, r *http.Request) {
	headers, isMultipart, err := parseMultipartFileHeaders(w, r)
	if err != nil {
		writeImportError(w, r, err.Error(), http.StatusBadRequest)
		return
	}
	vaulted := r.FormValue("vault") == "1"
	if isMultipart && len(headers) > 1 {
		h.importLorebookBatch(w, r, headers, vaulted)
		return
	}
	raw, filename, err := readUploadOrURL(w, r, h.DB, importLorebook)
	if err != nil {
		writeImportError(w, r, importRequestError(r, err), http.StatusBadRequest)
		return
	}
	h.importLorebookUpload(w, r, raw, filename, vaulted)
}

// ResumeCharacterImport finishes, as a Character, an upload that was
// first dropped into World's lorebook importer by mistake.
func (h CharacterHandlers) ResumeCharacterImport(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	raw, filename, vaulted, ok := h.Cache.Take(r.FormValue("token"))
	if !ok {
		http.Error(w, "this import link expired — upload the file again", http.StatusBadRequest)
		return
	}
	h.importCharacterUpload(w, r, raw, filename, vaulted)
}

func (h WorldHandlers) importLorebookUpload(w http.ResponseWriter, r *http.Request, raw []byte, filename string, vaulted bool) {
	if refuseKeylessVaultImport(w, r, h.DB, h.Gate, vaulted) {
		return
	}
	h.importKey = h.textKey(r)
	originalRaw := raw // kept in case it's a PNG — reused as the lorebook's own cover, see below
	raw, err := extractJSONFromUpload(raw)
	if err != nil {
		writeImportError(w, r, importMessage(r, "import.png_no_card", err.Error()), http.StatusBadRequest)
		return
	}
	name, entries, ok := parseLorebookJSON(raw)
	if !ok {
		if card, _, charOK := parseCharacterJSON(raw); charOK {
			token, err := h.Cache.Stash(originalRaw, filename, vaulted)
			if err != nil {
				writeImportError(w, r, err.Error(), http.StatusInternalServerError)
				return
			}
			who := card.Name
			if who == "" {
				who = nameFromUpload(filename)
			}
			renderImportOutcome(w, r, ImportCrossConfirmPage(
				"worlds",
				i18n.T(r.Context(), "import.cross_character", "name", who),
				"/characters/import/resume", vaultHome("worlds", vaulted), token,
			))
			return
		}
		writeImportError(w, r, importMessage(r, "import.invalid_lorebook", "unrecognized lorebook JSON — expected a SillyTavern World Info export, or a Character Card V2/V3 file with an embedded character_book"), http.StatusBadRequest)
		return
	}
	if name == "" {
		name = nameFromUpload(filename)
	}

	// Language mismatch gate: warn and offer the VO/VF double import
	// before anything is created — see docs/DESIGN.md's "Import
	// language detection" section and ImportLanguageConfirmPage.
	if detected, _, targetName, mismatch, err := languageMismatch(h.DB, lorebookLanguageText(entries)); err != nil {
		writeImportError(w, r, err.Error(), http.StatusInternalServerError)
		return
	} else if mismatch {
		token, err := h.Cache.Stash(originalRaw, filename, vaulted)
		if err != nil {
			writeImportError(w, r, err.Error(), http.StatusInternalServerError)
			return
		}
		detectedName := languageDisplayName(detected.Code, detected.Name)
		renderImportOutcome(w, r, ImportLanguageConfirmPage("worlds", detectedName, targetName, "/world/import/confirm-language", vaultHome("worlds", vaulted), token))
		return
	}

	taken, err := existingLorebookNames(h.DB)
	if err != nil {
		writeImportError(w, r, err.Error(), http.StatusInternalServerError)
		return
	}
	id, err := createLorebookWithEntries(h.DB, h.importKey, uniqueName(name, taken), entries, vaulted)
	if err != nil {
		writeImportError(w, r, err.Error(), http.StatusInternalServerError)
		return
	}
	if bytes.HasPrefix(originalRaw, pngSignature) {
		// The source PNG is itself the card's own art — use it as the
		// lorebook's cover too. A failure here doesn't undo the import
		// that already succeeded; the lorebook just keeps no image.
		_ = h.saveImageFromBytes(originalRaw, id)
	}
	if vaulted {
		redirectAfterImport(w, r, vaultHome("worlds", true))
		return
	}
	// task t_6fe4805d/4: Lord's own ask — land back on the list, not
	// the just-created item's own page, after a plain import.
	redirectAfterImport(w, r, "/world")
}

// ImportCharacterJSON (Character) accepts an uploaded Character Card
// V2/V3 JSON and creates the character; if it carries a non-empty
// embedded character_book, that's imported too as a separate
// Lorebook (AIvalon has no "character's own book" link, so this just
// makes both and leaves attaching the lorebook to a session as usual,
// same as any other independently-created book). If the upload
// actually parses as a bare lorebook instead, it offers to finish the
// import in World (see ImportCrossConfirmPage). vault=1 (the Vault
// page's own import dialog) lands the new character — and its
// embedded lorebook, if any — already hidden.
//
// Multi-file: ImportModal's "From your Computer" file input accepts
// more than one file (see docs/DESIGN.md's "Multi-file import"
// section); if more than one was actually submitted under the "file"
// field, this delegates to importCharacterBatch instead and the rest
// of this function's single-file behavior (including the
// cross-confirm detour) is untouched — a single file, or the "From
// URL" tab, behaves exactly as before.
func (h CharacterHandlers) ImportCharacterJSON(w http.ResponseWriter, r *http.Request) {
	headers, isMultipart, err := parseMultipartFileHeaders(w, r)
	if err != nil {
		writeImportError(w, r, err.Error(), http.StatusBadRequest)
		return
	}
	vaulted := r.FormValue("vault") == "1"
	if isMultipart && len(headers) > 1 {
		h.importCharacterBatch(w, r, headers, vaulted)
		return
	}
	raw, filename, err := readUploadOrURL(w, r, h.DB, importCharacter)
	if err != nil {
		writeImportError(w, r, importRequestError(r, err), http.StatusBadRequest)
		return
	}
	h.importCharacterUpload(w, r, raw, filename, vaulted)
}

// ResumeLorebookImport finishes, as a Lorebook, an upload that was
// first dropped into Character's importer by mistake.
func (h WorldHandlers) ResumeLorebookImport(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	raw, filename, vaulted, ok := h.Cache.Take(r.FormValue("token"))
	if !ok {
		http.Error(w, "this import link expired — upload the file again", http.StatusBadRequest)
		return
	}
	h.importLorebookUpload(w, r, raw, filename, vaulted)
}

func (h CharacterHandlers) importCharacterUpload(w http.ResponseWriter, r *http.Request, raw []byte, filename string, vaulted bool) {
	if refuseKeylessVaultImport(w, r, h.DB, h.Gate, vaulted) {
		return
	}
	h.importKey = h.textKey(r)
	originalRaw := raw // kept in case it's a PNG — reused as the character's (and its embedded lorebook's) own image, see below
	raw, err := extractJSONFromUpload(raw)
	if err != nil {
		writeImportError(w, r, importMessage(r, "import.png_no_card", err.Error()), http.StatusBadRequest)
		return
	}
	card, book, ok := parseCharacterJSON(raw)
	if !ok {
		if _, entries, lbOK := parseLorebookJSON(raw); lbOK {
			token, err := h.Cache.Stash(originalRaw, filename, vaulted)
			if err != nil {
				writeImportError(w, r, err.Error(), http.StatusInternalServerError)
				return
			}
			who := nameFromUpload(filename)
			renderImportOutcome(w, r, ImportCrossConfirmPage(
				"characters",
				i18n.T(r.Context(), "import.cross_lorebook", "entries", entryCountLabel(r.Context(), len(entries)), "name", who),
				"/world/import/resume", vaultHome("characters", vaulted), token,
			))
			return
		}
		writeImportError(w, r, importMessage(r, "import.invalid_character", "unrecognized character JSON — expected a Character Card V2/V3 file"), http.StatusBadRequest)
		return
	}
	if card.Name == "" {
		card.Name = nameFromUpload(filename)
	}
	card.IsVaulted = vaulted

	// Language mismatch gate: warn and offer the VO/VF double import
	// before anything is created — see docs/DESIGN.md's "Import
	// language detection" section and ImportLanguageConfirmPage.
	if detected, _, targetName, mismatch, err := languageMismatch(h.DB, cardLanguageText(card)); err != nil {
		writeImportError(w, r, err.Error(), http.StatusInternalServerError)
		return
	} else if mismatch {
		token, err := h.Cache.Stash(originalRaw, filename, vaulted)
		if err != nil {
			writeImportError(w, r, err.Error(), http.StatusInternalServerError)
			return
		}
		detectedName := languageDisplayName(detected.Code, detected.Name)
		renderImportOutcome(w, r, ImportLanguageConfirmPage("characters", detectedName, targetName, "/characters/import/confirm-language", vaultHome("characters", vaulted), token))
		return
	}

	takenCards, err := existingCharacterNames(h.DB)
	if err != nil {
		writeImportError(w, r, err.Error(), http.StatusInternalServerError)
		return
	}
	card.Name = uniqueName(card.Name, takenCards)
	charID, err := db.CreateCharacterCard(h.DB, h.importKey, card)
	if err != nil {
		writeImportError(w, r, err.Error(), http.StatusInternalServerError)
		return
	}
	isPNG := bytes.HasPrefix(originalRaw, pngSignature)
	if isPNG {
		// The source PNG is itself the card's own art — use it as the
		// character's portrait too. A failure here doesn't undo the
		// import that already succeeded; the character just keeps no
		// picture.
		_ = h.saveImageFromBytes(originalRaw, charID)
	}
	if book != nil && len(book.Entries) > 0 {
		bookName := book.Name
		if bookName == "" {
			bookName = card.Name + " lorebook"
		}
		taken, err := existingLorebookNames(h.DB)
		if err != nil {
			writeImportError(w, r, err.Error(), http.StatusInternalServerError)
			return
		}
		lorebookID, err := createLorebookWithEntries(h.DB, h.importKey, uniqueName(bookName, taken), lorebookEntriesFromCharacterBook(*book), vaulted)
		if err != nil {
			writeImportError(w, r, fmt.Sprintf("imported character %q but its embedded lorebook failed: %v", card.Name, err), http.StatusInternalServerError)
			return
		}
		if isPNG {
			// Same source PNG, same art — the embedded lorebook gets
			// a cover too rather than only the character it came
			// bundled with.
			if imagePath, err := saveImageBytes(originalRaw, "lorebooks", lorebookID); err == nil {
				_ = db.UpdateLorebookImagePath(h.DB, lorebookID, imagePath)
			}
		}
	}
	if vaulted {
		redirectAfterImport(w, r, vaultHome("characters", true))
		return
	}
	// task t_6fe4805d/4: Lord's own ask — land back on the list, not
	// the just-created character's own edit page, after a plain
	// import.
	redirectAfterImport(w, r, "/characters")
}

func isHTMX(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true"
}

func importMessage(r *http.Request, key, fallback string) string {
	if isHTMX(r) {
		return i18n.T(r.Context(), key)
	}
	return fallback
}

func importRequestError(r *http.Request, err error) string {
	var sourceErr importSourceError
	if isHTMX(r) && errors.As(err, &sourceErr) {
		return i18n.T(r.Context(), sourceErr.key, sourceErr.params...)
	}
	return err.Error()
}

func writeImportError(w http.ResponseWriter, r *http.Request, message string, status int) {
	if !isHTMX(r) {
		http.Error(w, message, status)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Import-Error", "true")
	w.WriteHeader(status)
	_ = modalError(message).Render(r.Context(), w)
}

func renderImportOutcome(w http.ResponseWriter, r *http.Request, component templ.Component) {
	if isHTMX(r) {
		w.Header().Set("HX-Retarget", "main")
		w.Header().Set("HX-Reselect", "main")
		w.Header().Set("HX-Reswap", "outerHTML show:top")
	}
	render(w, r, component)
}

func redirectAfterImport(w http.ResponseWriter, r *http.Request, location string) {
	if isHTMX(r) {
		w.Header().Set("HX-Redirect", location)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, location, http.StatusSeeOther)
}
