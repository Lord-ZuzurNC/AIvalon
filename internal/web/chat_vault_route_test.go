package web

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

func TestVaultChatRouteAndBackground(t *testing.T) {
	h, id := newReplyTestChat(t, nil)
	t.Chdir(t.TempDir())
	h.Gate = NewVaultGate()
	key := bytes.Repeat([]byte{0x42}, vaultEncKeySize)
	cookie := unlockedCookieWithKey(t, h.Gate, key)
	card, err := db.CreateCharacterCard(h.DB, db.CharacterCard{Name: "Vault character", IsVaulted: true})
	if err != nil {
		t.Fatal(err)
	}
	png, err := base64.StdEncoding.DecodeString(tinyPNGBase64)
	if err != nil {
		t.Fatal(err)
	}
	path, err := saveVaultImageBytes(key, png, "characters", card)
	if err != nil {
		t.Fatal(err)
	}
	imageID, err := db.CreateCharacterCardImage(h.DB, card, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetPrimaryCharacterCardImage(h.DB, card, imageID); err != nil {
		t.Fatal(err)
	}
	if err := db.AttachCharacterToSession(h.DB, id, card, 0); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	vault := VaultHandlers{DB: h.DB, Gate: h.Gate}
	mux.HandleFunc("GET /vault/chat/{id}", h.ShowVault)
	mux.HandleFunc("GET /vault/image/{path...}", vault.Image)
	mux.HandleFunc("GET /chat/{id}", h.Show)
	mux.HandleFunc("POST /chat/{id}/background", h.SetBackground)
	mux.HandleFunc("POST /chat/{id}/messages", h.PostMessage)

	chatPath := fmt.Sprintf("/chat/%d", id)
	vaultPath := "/vault" + chatPath
	request := func(method, dest string, form url.Values, unlocked, live bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, dest, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if unlocked {
			r.AddCookie(cookie)
		}
		if live {
			r.Header.Set("Accept", "application/json")
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	if w := request(http.MethodGet, chatPath, nil, false, false); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `href="/chat" class="back-link"`) {
		t.Fatalf("normal chat did not render a Back link: %d", w.Code)
	}
	if w := request(http.MethodGet, vaultPath, nil, true, false); w.Code != http.StatusNotFound {
		t.Fatalf("normal chat under vault path returned %d", w.Code)
	}
	if err := db.SetSessionVaulted(h.DB, id, true); err != nil {
		t.Fatal(err)
	}
	if w := request(http.MethodGet, vaultPath, nil, false, false); w.Code != http.StatusForbidden {
		t.Fatalf("locked vault chat returned %d", w.Code)
	}
	form := url.Values{"background_image_path": {path}}
	if w := request(http.MethodPost, chatPath+"/background", form, false, true); w.Code != http.StatusForbidden {
		t.Fatalf("locked background POST returned %d", w.Code)
	}
	if w := request(http.MethodPost, chatPath+"/background", form, true, true); w.Code != http.StatusNoContent {
		t.Fatalf("live background update returned %d: %s", w.Code, w.Body.String())
	}
	if w := request(http.MethodPost, chatPath+"/background", form, true, false); w.Header().Get("Location") != vaultPath {
		t.Fatalf("background POST redirected to %q", w.Header().Get("Location"))
	}
	w := request(http.MethodGet, vaultPath, nil, true, false)
	body := html.UnescapeString(w.Body.String())
	src := imageSrc(path)
	if w.Code != http.StatusOK || !strings.Contains(body, `href="/vault?tab=chats" class="back-link"`) ||
		!strings.Contains(body, fmt.Sprintf(`background-image:url(%s)`, src)) ||
		!strings.Contains(body, fmt.Sprintf(`data-image-src="%s"`, src)) {
		t.Fatalf("vault chat returned %d or is missing its back link or encrypted background", w.Code)
	}
	if w := request(http.MethodGet, src, nil, true, false); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), png) {
		t.Fatalf("background URL did not serve the original image: %d", w.Code)
	}
	if w := request(http.MethodPost, chatPath+"/messages", url.Values{"content": {"Continue."}}, true, false); w.Header().Get("Location") != vaultPath+"?reply=1" {
		t.Fatalf("composer redirected to %q", w.Header().Get("Location"))
	}
	if w := request(http.MethodPost, chatPath+"/background", nil, true, true); w.Code != http.StatusNoContent {
		t.Fatalf("clearing background returned %d", w.Code)
	}
	session, err := db.GetSession(h.DB, id)
	if err != nil || session.BackgroundImagePath != "" {
		t.Fatalf("background was not cleared: %+v, %v", session, err)
	}
}
