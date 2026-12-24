package web

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
)

type WorldHandlers struct {
	DB    *sql.DB
	Cache *ImportCache
	Gate  *VaultGate
	// importKey: see CharacterHandlers.importKey.
	importKey []byte
}

func (h WorldHandlers) List(w http.ResponseWriter, r *http.Request) {
	total, err := db.CountLorebooks(h.DB)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	pager := newPager(r, "/world", total, viewPageSize(r, "world"))
	books, err := db.ListLorebooks(h.DB, pager.Size, pager.Offset())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	render(w, r, WorldPage(books, pager))
}

func (h WorldHandlers) Create(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)
	r.ParseMultipartForm(maxUploadSize)
	vaulted := r.FormValue("vault") == "1"
	id, err := db.CreateLorebook(h.DB, db.Lorebook{Name: r.FormValue("name"), IsVaulted: vaulted})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := h.saveImage(w, r, id); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if vaulted {
		http.Redirect(w, r, vaultHome("worlds", true), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/world/%d", id), http.StatusSeeOther)
}

func (h WorldHandlers) Show(w http.ResponseWriter, r *http.Request) {
	book, entries, err := h.loadBook(r)
	if vaultTextRefused(w, r, h.DB, err) {
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if book.IsVaulted && !h.Gate.Unlocked(r) {
		renderVaultLocked(w, r, h.DB)
		return
	}
	renderBook(w, r, book, entries, nil, newPager(r, fmt.Sprintf("/world/%d", book.ID), len(entries), listPageSize))
}

func (h WorldHandlers) Update(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	// Same reasoning as CharacterHandlers.Update: the GET-side page
	// (Show) already refuses a vaulted book without the vault
	// unlocked — its SAVE route needs the identical check, or hiding
	// it from the list/page is cosmetic only.
	existing, err := db.GetLorebook(h.DB, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if existing.IsVaulted && !h.Gate.Unlocked(r) {
		renderVaultLocked(w, r, h.DB)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)
	r.ParseMultipartForm(maxUploadSize)
	existing.Name = r.FormValue("name")
	if raw := r.FormValue("scan_depth"); raw != "" {
		existing.ScanDepth, err = strconv.Atoi(raw)
		if err != nil || existing.ScanDepth < 1 || existing.ScanDepth > 20 {
			http.Error(w, "invalid scan depth", http.StatusBadRequest)
			return
		}
	}
	if err := db.UpdateLorebook(h.DB, existing); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := h.saveImage(w, r, id); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/world/%d", id), http.StatusSeeOther)
}

// saveImage is a no-op (no error, no write) when the form's "image"
// field was left empty — see saveUploadedImage.
//
// A vaulted lorebook's cover is encrypted at rest (saveImageForEntity)
// — and since a fresh upload always lands at a brand new path (the
// cache-busting "?v=" query differs every time, and plaintext vs
// uploads/vault/ are different directories), the previous file is
// explicitly removed after a successful save rather than relying on
// writeImageToDisk's same-directory "<id>.*" cleanup, which can't see
// across that directory switch.
func (h WorldHandlers) saveImage(w http.ResponseWriter, r *http.Request, id int64) error {
	raw, err := readUploadedImageBytes(w, r, "image")
	if err != nil || raw == nil {
		return err
	}
	book, err := db.GetLorebook(h.DB, id)
	if err != nil {
		return err
	}
	imagePath, err := saveImageForEntity(h.Gate, r, book.IsVaulted, raw, "lorebooks", id)
	if err != nil {
		return err
	}
	if err := db.UpdateLorebookImagePath(h.DB, id, imagePath); err != nil {
		return err
	}
	// Only remove the old file if it's actually a DIFFERENT disk path
	// than the new one (strip the cache-busting "?v=" before
	// comparing) — same plaintext dir/id/ext re-upload resolves to
	// the identical path, and removing "the old one" would delete the
	// file just written.
	if stripQuery(book.ImagePath) != stripQuery(imagePath) {
		removeUploadedFile(book.ImagePath)
	}
	return nil
}

// saveImageFromBytes is saveImage's counterpart for an image that
// didn't arrive as a multipart form field — the PNG a lorebook import
// uploaded, reused as its own cover rather than leaving it blank just
// because the bytes came from a Character Card PNG with an embedded
// character_book, not a plain <input type=file name=image> post.
func (h WorldHandlers) saveImageFromBytes(raw []byte, id int64) error {
	imagePath, err := saveImageBytes(stripPNGTextChunks(raw), "lorebooks", id)
	if err != nil {
		return err
	}
	return db.UpdateLorebookImagePath(h.DB, id, imagePath)
}

func (h WorldHandlers) Delete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	book, err := db.GetLorebook(h.DB, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if book.IsVaulted && !h.Gate.Unlocked(r) {
		renderVaultLocked(w, r, h.DB)
		return
	}
	sessions, err := db.ListSessionsUsingLorebook(h.DB, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if len(sessions) > 0 && r.FormValue("confirm") != "1" {
		render(w, r, DeleteConfirmPage("worlds", book.Name, fmt.Sprintf("/world/%d/delete", id), vaultHome("worlds", book.IsVaulted), sessions))
		return
	}
	orphanedImages, err := db.DeleteLorebook(h.DB, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	removeUploadedFile(book.ImagePath)
	for _, p := range orphanedImages {
		removeUploadedFile(p)
	}
	http.Redirect(w, r, vaultHome("worlds", book.IsVaulted), http.StatusSeeOther)
}

func (h WorldHandlers) EntryEditForm(w http.ResponseWriter, r *http.Request) {
	book, entries, err := h.loadBook(r)
	if vaultTextRefused(w, r, h.DB, err) {
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if book.IsVaulted && !h.Gate.Unlocked(r) {
		renderVaultLocked(w, r, h.DB)
		return
	}
	entryID, err := strconv.ParseInt(r.PathValue("entryID"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	entry, err := db.GetLorebookEntry(h.DB, h.textKey(r), entryID)
	if vaultTextRefused(w, r, h.DB, err) {
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if entry.LorebookID != book.ID {
		http.Error(w, "entry does not belong to this lorebook", http.StatusBadRequest)
		return
	}
	// The edit URL carries no ?page=, so land on whichever page the
	// entry being edited lives on — the table behind the modal then
	// shows the row being edited rather than always page 1.
	pager := newPager(r, fmt.Sprintf("/world/%d", book.ID), len(entries), listPageSize)
	for i, e := range entries {
		if e.ID == entry.ID {
			pager.Page = i/listPageSize + 1
			break
		}
	}
	renderBook(w, r, book, entries, &entry, pager)
}

func renderBook(w http.ResponseWriter, r *http.Request, book db.Lorebook, entries []db.LorebookEntry, editing *db.LorebookEntry, pager Pager) {
	w.Header().Add("Vary", "HX-Request")
	if isHTMX(r) {
		render(w, r, lorebookDialogContent(book, entries, editing, pager))
		return
	}
	render(w, r, LorebookPage(book, entries, editing, pager))
}

// redirectToBookPage sends the browser back to the lorebook, carrying
// forward whatever ?page= the triggering request itself carried —
// every entry action (edit, toggle, delete) used to bounce back to
// plain /world/%d regardless of which page you were on, collapsing a
// long list's <details> back to page 1 after a single click (Lord's
// bug report). The three POST actions below add ?page= to their own
// form action so it's there to read.
func redirectToBookPage(w http.ResponseWriter, r *http.Request, bookID int64) {
	target := fmt.Sprintf("/world/%d", bookID)
	if page := r.URL.Query().Get("page"); page != "" {
		target += "?page=" + page
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// bookLockedOut loads bookID's current IsVaulted flag and, if it's
// vaulted and this browser hasn't unlocked the vault, renders the
// refusal itself and reports true — same check Show/EntryEditForm
// already apply to the lorebook's own pages, shared here so every
// entry mutation (Create/Update/Toggle/Delete) gets it too: a vaulted
// lorebook's entries are exactly as hidden as the lorebook itself,
// and without this they weren't (Lord's find — the GET pages were
// gated, the POST actions underneath them weren't).
func (h WorldHandlers) bookLockedOut(w http.ResponseWriter, r *http.Request, bookID int64) (bool, error) {
	book, err := db.GetLorebook(h.DB, bookID)
	if err != nil {
		return false, err
	}
	if book.IsVaulted && !h.Gate.Unlocked(r) {
		renderVaultLocked(w, r, h.DB)
		return true, nil
	}
	return false, nil
}

func (h WorldHandlers) EntryCreate(w http.ResponseWriter, r *http.Request) {
	bookID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	if locked, err := h.bookLockedOut(w, r, bookID); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	} else if locked {
		return
	}
	entry := entryFromForm(r, db.LorebookEntry{LorebookID: bookID})
	if _, err := db.CreateLorebookEntry(h.DB, h.textKey(r), entry); vaultTextRefused(w, r, h.DB, err) {
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	redirectToBookPage(w, r, bookID)
}

func (h WorldHandlers) EntryUpdate(w http.ResponseWriter, r *http.Request) {
	bookID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	entryID, err := strconv.ParseInt(r.PathValue("entryID"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	if locked, err := h.bookLockedOut(w, r, bookID); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	} else if locked {
		return
	}
	if existing, err := db.GetLorebookEntry(h.DB, h.textKey(r), entryID); vaultTextRefused(w, r, h.DB, err) {
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	} else if existing.LorebookID != bookID {
		http.Error(w, "entry does not belong to this lorebook", http.StatusBadRequest)
		return
	}
	entry := entryFromForm(r, db.LorebookEntry{ID: entryID, LorebookID: bookID})
	if err := db.UpdateLorebookEntry(h.DB, h.textKey(r), entry); vaultTextRefused(w, r, h.DB, err) {
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	redirectToBookPage(w, r, bookID)
}

// EntryToggleEnabled flips an entry's Enabled flag in place — the
// ✅/❌ cell in LorebookPage's table is itself the toggle now (Lord's
// ask), rather than needing the full edit modal just to switch a key
// on or off.
func (h WorldHandlers) EntryToggleEnabled(w http.ResponseWriter, r *http.Request) {
	bookID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	entryID, err := strconv.ParseInt(r.PathValue("entryID"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	if locked, err := h.bookLockedOut(w, r, bookID); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	} else if locked {
		return
	}
	entry, err := db.GetLorebookEntry(h.DB, h.textKey(r), entryID)
	if vaultTextRefused(w, r, h.DB, err) {
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if entry.LorebookID != bookID {
		http.Error(w, "entry does not belong to this lorebook", http.StatusBadRequest)
		return
	}
	entry.Enabled = !entry.Enabled
	if err := db.UpdateLorebookEntry(h.DB, h.textKey(r), entry); vaultTextRefused(w, r, h.DB, err) {
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	redirectToBookPage(w, r, bookID)
}

func (h WorldHandlers) EntryDelete(w http.ResponseWriter, r *http.Request) {
	bookID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	entryID, err := strconv.ParseInt(r.PathValue("entryID"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	if locked, err := h.bookLockedOut(w, r, bookID); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	} else if locked {
		return
	}
	if existing, err := db.GetLorebookEntry(h.DB, h.textKey(r), entryID); vaultTextRefused(w, r, h.DB, err) {
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	} else if existing.LorebookID != bookID {
		http.Error(w, "entry does not belong to this lorebook", http.StatusBadRequest)
		return
	}
	if err := db.DeleteLorebookEntry(h.DB, entryID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	redirectToBookPage(w, r, bookID)
}

func (h WorldHandlers) loadBook(r *http.Request) (db.Lorebook, []db.LorebookEntry, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return db.Lorebook{}, nil, errors.New(i18n.T(r.Context(), "common.invalid_id"))
	}
	book, err := db.GetLorebook(h.DB, id)
	if err != nil {
		return db.Lorebook{}, nil, err
	}
	entries, err := db.ListLorebookEntries(h.DB, h.textKey(r), id)
	if err != nil {
		return db.Lorebook{}, nil, err
	}
	return book, entries, nil
}

func triggerStrategyLabel(ctx context.Context, strategy string) string {
	switch strategy {
	case "selective":
		return i18n.T(ctx, "world.trigger_selective_short")
	case "constant":
		return i18n.T(ctx, "world.trigger_constant_short")
	default:
		return strategy
	}
}

func entryFromForm(r *http.Request, base db.LorebookEntry) db.LorebookEntry {
	r.ParseForm()
	base.Keys = splitKeys(r.FormValue("keys"))
	base.Content = r.FormValue("content")
	base.TriggerStrategy = r.FormValue("trigger_strategy")
	if base.TriggerStrategy == "" {
		base.TriggerStrategy = "selective"
	}
	if v, err := strconv.Atoi(r.FormValue("insertion_order")); err == nil {
		base.InsertionOrder = v
	}
	base.Probability = 100
	if v, err := strconv.Atoi(r.FormValue("probability")); err == nil {
		base.Probability = v
	}
	base.Enabled = r.FormValue("enabled") != ""
	return base
}

// joinKeys/splitKeys convert between the []string the DB layer uses and
// the plain comma-separated text a non-programmer can type into one
// input field — see USER.md, Lord isn't a developer.
func joinKeys(keys []string) string {
	return strings.Join(keys, ", ")
}

// keyCountLabel is the entries table's "N keys" badge — Lord's ask,
// so a long key list (easily dozens on an imported card) is sized at
// a glance without having to read or expand it.
func keyCountLabel(ctx context.Context, n int) string {
	if n == 1 {
		return i18n.T(ctx, "world.key_singular")
	}
	return i18n.T(ctx, "world.key_plural", "count", strconv.Itoa(n))
}

// entryCountLabel is LorebookPage's own "N entries" subheading —
// Lord's follow-up ask: World's list already shows this per book
// (ListLorebooks' COUNT(*) join), but opening a book from the Grid
// view landed on a page with no count visible at all until you
// scrolled past the whole entries table. Uses len(entries), already
// loaded for the page — no extra query needed.
func entryCountLabel(ctx context.Context, n int) string {
	if n == 1 {
		return i18n.T(ctx, "world.entry_singular")
	}
	return i18n.T(ctx, "world.entry_plural", "count", strconv.Itoa(n))
}

// previewKeys returns at most n keys — the collapsed state's preview
// before lorebookKeysCell's "show all" toggle expands to the rest.
func previewKeys(keys []string, n int) []string {
	if len(keys) <= n {
		return keys
	}
	return keys[:n]
}

func splitKeys(s string) []string {
	var keys []string
	for _, part := range strings.Split(s, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			keys = append(keys, trimmed)
		}
	}
	return keys
}
