package web

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

func TestLorebookModalAndSingleCollapse(t *testing.T) {
	f := newFixture(t)
	h := WorldHandlers{DB: f.db}
	if _, err := db.CreateLorebookEntry(f.db, nil, db.LorebookEntry{
		LorebookID: f.lorebook, Keys: []string{"one", "two", "three"}, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/world/%d", f.lorebook)
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.SetPathValue("id", fmt.Sprint(f.lorebook))
	r.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	h.Show(w, r)
	body := w.Body.String()
	if w.Code != http.StatusOK || strings.Contains(body, "<!DOCTYPE") || !strings.Contains(body, "<article") {
		t.Fatalf("expected a lorebook modal fragment (status %d)", w.Code)
	}
	if strings.Count(body, `class="keys-toggle`) != 1 || !strings.Contains(body, "data-collapse-label") {
		t.Fatal("expected one key toggle with a collapse label")
	}
	if _, err := db.CreateLorebookEntry(f.db, nil, db.LorebookEntry{LorebookID: f.lorebook}); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	h.Show(w, r)
	body = w.Body.String()
	for _, want := range []string{
		`<h2 class="dialog-title" id="lorebook-detail-title">`,
		`<h3>Entries</h3>`,
		`role="region" aria-label="Entries" tabindex="0"><table>`,
		`aria-label="Enabled" aria-pressed="true"`,
		`aria-label="Enabled" aria-pressed="false"`,
		`class="visually-hidden">Options</span>`,
		`<span aria-hidden="true">▾</span> <span>3 keys</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("lorebook fragment missing %q", want)
		}
	}
}

func TestImportValidationFragments(t *testing.T) {
	f := newFixture(t)
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, name string
		file       []byte
		handler    http.HandlerFunc
	}{
		{"/characters/import", "image.png", pngData.Bytes(), CharacterHandlers{DB: f.db}.ImportCharacterJSON},
		{"/world/import", "book.json", []byte("{broken"), WorldHandlers{DB: f.db}.ImportLorebookJSON},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body bytes.Buffer
			form := multipart.NewWriter(&body)
			file, err := form.CreateFormFile("file", tc.name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := file.Write(tc.file); err != nil {
				t.Fatal(err)
			}
			if err := form.Close(); err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(http.MethodPost, tc.path, &body)
			r.Header.Set("Content-Type", form.FormDataContentType())
			r.Header.Set("HX-Request", "true")
			w := httptest.NewRecorder()
			tc.handler(w, r)
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `role="alert"`) || strings.Contains(w.Body.String(), "<!DOCTYPE") {
				t.Fatalf("expected an import validation fragment, got %d %q", w.Code, w.Body.String())
			}
		})
	}
}

func TestVaultSharedListings(t *testing.T) {
	f := newFixture(t)
	gate := NewVaultGate()
	h := VaultHandlers{DB: f.db, Gate: gate}
	if err := db.SetVaultPIN(f.db, "hash", "salt", 4); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSessionVaulted(f.db, f.session, true); err != nil {
		t.Fatal(err)
	}
	if err := db.SetLorebookVaulted(f.db, f.lorebook, true); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateLorebookImagePath(f.db, f.lorebook, "uploads/vault/lorebooks/cover.png"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateMessage(f.db, testVaultKey, db.ChatMessage{SessionID: f.session, Role: "user", Content: "Vault chat excerpt"}); err != nil {
		t.Fatal(err)
	}
	cookie := unlockedCookieWithKey(t, gate, testVaultKey)
	body := get(h.Show, "/vault?tab=worlds", nil, cookie).Body.String()
	for _, marker := range []string{
		`class="list-with-actions chat-list"`,
		fmt.Sprintf(`href="/vault/chat/%d"`, f.session),
		`class="chat-list-excerpt">Vault chat excerpt`,
		`class="vignette-card"`,
		`src="/vault/image/lorebooks/cover.png"`,
		fmt.Sprintf(`hx-get="/world/%d"`, f.lorebook),
		`hx-target="#lorebook-detail-modal"`,
		fmt.Sprintf(`data-open-dialog="unhide-modal" data-dialog-action="/vault/worlds/%d/out"`, f.lorebook),
	} {
		if !strings.Contains(body, marker) {
			t.Errorf("vault listing missing %s", marker)
		}
	}
}

func TestVaultNavPINModal(t *testing.T) {
	f := newFixture(t)
	h := VaultHandlers{DB: f.db, Gate: NewVaultGate()}
	getModal := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("HX-Request", "true")
		w := httptest.NewRecorder()
		h.Show(w, r)
		return w
	}
	postPIN := func(handler http.HandlerFunc, path, form string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form))
		r.RemoteAddr = "127.0.0.1:50000"
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("HX-Request", "true")
		w := httptest.NewRecorder()
		handler(w, r)
		return w
	}
	if body := getModal("/vault").Body.String(); !strings.Contains(body, `action="/vault/setup"`) || strings.Contains(body, "<!DOCTYPE") {
		t.Fatal("expected a setup modal fragment")
	}
	if w := postPIN(h.Setup, "/vault/setup", testSetupForm("ab", "ef")); !strings.Contains(w.Body.String(), `role="alert"`) {
		t.Fatal("expected a setup retry fragment")
	}
	if w := postPIN(h.Setup, "/vault/setup", testSetupForm("ab", "ab")); w.Header().Get("HX-Redirect") != "/vault?tab=chats" {
		t.Fatal("expected setup to redirect to the vault")
	}
	if body := getModal("/vault").Body.String(); !strings.Contains(body, `action="/vault/unlock"`) || strings.Contains(body, "<!DOCTYPE") {
		t.Fatal("expected an unlock modal fragment")
	}
	if w := postPIN(h.Unlock, "/vault/unlock", "pin_hash=other"); !strings.Contains(w.Body.String(), `role="alert"`) {
		t.Fatal("expected an unlock retry fragment")
	}
	if w := postPIN(h.Unlock, "/vault/unlock", "enc_key_hash="+strings.Repeat("ab", 32)); w.Header().Get("HX-Redirect") != "/vault?tab=chats" {
		t.Fatal("expected unlock to redirect to the vault")
	}
}

func TestLorebookModalEntryActions(t *testing.T) {
	f := newFixture(t)
	h := WorldHandlers{DB: f.db}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /world/{id}", h.Show)
	mux.HandleFunc("POST /world/{id}/entries", h.EntryCreate)
	mux.HandleFunc("GET /world/{id}/entries/{entryID}/edit", h.EntryEditForm)
	mux.HandleFunc("POST /world/{id}/entries/{entryID}", h.EntryUpdate)
	mux.HandleFunc("POST /world/{id}/entries/{entryID}/toggle", h.EntryToggleEnabled)
	mux.HandleFunc("POST /world/{id}/entries/{entryID}/delete", h.EntryDelete)

	request := func(method, path, form string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(form))
		r.Header.Set("HX-Request", "true")
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	post := func(path, form string) string {
		t.Helper()
		w := request(http.MethodPost, path, form)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("POST %s = %d, want 303", path, w.Code)
		}
		w = request(http.MethodGet, w.Header().Get("Location"), "")
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "<!DOCTYPE") {
			t.Fatalf("POST %s did not lead to a modal fragment", path)
		}
		return w.Body.String()
	}

	base := fmt.Sprintf("/world/%d/entries", f.lorebook)
	if body := post(base+"?page=1", "keys=modal-added&content=Original&enabled=on"); !strings.Contains(body, "modal-added") {
		t.Fatal("added entry missing from the modal")
	}
	entries, err := db.ListLorebookEntries(f.db, nil, f.lorebook)
	if err != nil {
		t.Fatal(err)
	}
	var entryID int64
	for _, entry := range entries {
		if entry.Content == "Original" {
			entryID = entry.ID
		}
	}
	if entryID == 0 {
		t.Fatal("added entry missing from database")
	}
	path := fmt.Sprintf("%s/%d", base, entryID)
	if w := request(http.MethodGet, path+"/edit", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), ">Original</textarea>") || strings.Contains(w.Body.String(), "<!DOCTYPE") {
		t.Fatal("expected an edit fragment containing the entry")
	}
	if body := post(path+"?page=1", "keys=modal-edited&content=Edited&enabled=on"); !strings.Contains(body, "modal-edited") {
		t.Fatal("edited entry missing from the modal")
	}
	if body := post(path+"/toggle?page=1", ""); !strings.Contains(body, `aria-label="Enabled" aria-pressed="false"`) {
		t.Fatal("disabled entry missing from the modal")
	}
	if body := post(path+"/delete?page=1", ""); strings.Contains(body, "modal-edited") {
		t.Fatal("deleted entry still in the modal")
	}
}
