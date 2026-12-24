package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

func TestCharacterGreetingImport(t *testing.T) {
	for _, version := range []int{2, 3} {
		t.Run(strconv.Itoa(version), func(t *testing.T) {
			card, _, ok := parseCharacterJSON([]byte(fmt.Sprintf(`{"spec":"chara_card_v%d","data":{"name":"Merlin","alternate_greetings":["Bonjour","Bienvenue"],"group_only_greetings":["Group"]}}`, version)))
			if !ok || !slices.Equal(card.AlternateGreetings, []string{"Bonjour", "Bienvenue"}) {
				t.Fatalf("import: %+v, %v", card, ok)
			}
			if !strings.Contains(cardLanguageText(card), "Bonjour\nBienvenue") {
				t.Fatal("missing greetings in language detection text")
			}
		})
	}
}

func TestCharacterGreetingTranslation(t *testing.T) {
	client := http.DefaultClient
	t.Cleanup(func() { http.DefaultClient = client })
	http.DefaultClient = &http.Client{Transport: replyTestTransport(func(r *http.Request) (*http.Response, error) {
		var request struct {
			Messages []struct{ Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) != 2 {
			t.Fatalf("translation request: %+v, %v", request, err)
		}
		translations := map[string]string{"Hello!": "Bonjour !", "Welcome, {{user}}!": "Bienvenue, {{user}} !", "Good morning!": "Bonne journée !"}
		translated, ok := translations[request.Messages[1].Content]
		if !ok {
			t.Fatalf("unexpected translation input: %q", request.Messages[1].Content)
		}
		stream := fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: [DONE]\n\n", translated)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(stream))}, nil
	})}
	profile := db.BackendProfile{Kind: "llm", BaseURL: "http://backend.test"}
	original := db.CharacterCard{FirstMessage: "Hello!", AlternateGreetings: []string{"Welcome, {{user}}!", "Good morning!"}}
	translated, ok := translateCardFields(t.Context(), profile, original, "French")
	if !ok || translated.FirstMessage != "Bonjour !" || !slices.Equal(translated.AlternateGreetings, []string{"Bienvenue, {{user}} !", "Bonne journée !"}) {
		t.Fatalf("translation: %+v, %v", translated, ok)
	}
	if !slices.Equal(original.AlternateGreetings, []string{"Welcome, {{user}}!", "Good morning!"}) {
		t.Fatalf("translation changed the source: %q", original.AlternateGreetings)
	}
}

func TestCharacterGreetingFormAndChat(t *testing.T) {
	for _, vaulted := range []bool{false, true} {
		t.Run(fmt.Sprintf("vaulted=%t", vaulted), func(t *testing.T) {
			h, fixtureID := newReplyTestChat(t, nil)
			h.Gate = NewVaultGate()
			cookie := unlockedCookieWithKey(t, h.Gate, testVaultKey)
			fixture, err := db.GetSession(h.DB, nil, fixtureID)
			if err != nil {
				t.Fatal(err)
			}
			cards := CharacterHandlers{DB: h.DB, Gate: h.Gate}
			form := url.Values{"name": {"Merlin"}, "first_message": {"Hello {{user}}!"}, "alternate_greetings": {" ", " Welcome! ", "See {{char}}."}}
			if vaulted {
				form.Set("vault", "1")
				form.Del("first_message")
				form.Add("alternate_greetings", "Farewell!")
			}
			var bodyBuffer bytes.Buffer
			writer := multipart.NewWriter(&bodyBuffer)
			for field, values := range form {
				for _, value := range values {
					if err := writer.WriteField(field, value); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			create := httptest.NewRequest(http.MethodPost, "/characters", &bodyBuffer)
			create.Header.Set("Content-Type", writer.FormDataContentType())
			create.AddCookie(cookie)
			w := httptest.NewRecorder()
			cards.Create(w, create)
			if w.Code != http.StatusSeeOther {
				t.Fatalf("card create: %d %s", w.Code, w.Body)
			}
			var listed []db.CharacterCard
			if vaulted {
				listed, err = db.ListVaultedCharacterCards(h.DB, testVaultKey)
			} else {
				listed, err = db.ListCharacterCards(h.DB, -1, 0)
			}
			if err != nil || len(listed) != 1 {
				t.Fatalf("cards: %+v, %v", listed, err)
			}
			want := []string{"Welcome!", "See {{char}}."}
			if vaulted {
				want = append(want, "Farewell!")
			}
			card := listed[0]
			if !slices.Equal(card.AlternateGreetings, want) {
				t.Fatalf("saved greetings: %q, want %q", card.AlternateGreetings, want)
			}
			var dialog strings.Builder
			if err := characterDialog(&card, nil, vaulted).Render(t.Context(), &dialog); err != nil {
				t.Fatal(err)
			}
			for _, expected := range []string{"Additional greetings", "Greeting 2", "<noscript>", "Greetings (3)", "Welcome!"} {
				if !strings.Contains(dialog.String(), expected) {
					t.Errorf("character dialog is missing %q", expected)
				}
			}
			sessionForm := url.Values{"backend_profile_id": {fmt.Sprint(fixture.BackendProfileID)}, "character_ids": {fmt.Sprint(card.ID)}, "vault": {form.Get("vault")}}
			sessionCreate := httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(sessionForm.Encode()))
			sessionCreate.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			sessionCreate.AddCookie(cookie)
			w = httptest.NewRecorder()
			h.Create(w, sessionCreate)
			if w.Code != http.StatusSeeOther {
				t.Fatalf("session create: %d %s", w.Code, w.Body)
			}
			path := w.Header().Get("Location")
			_, idText, _ := strings.Cut(path, "/chat/")
			id, err := strconv.ParseInt(idText, 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			messages, err := db.ListMessages(h.DB, testVaultKey, id)
			initial, final := "Hello "+db.DefaultPersona.Name+"!", "See Merlin."
			if vaulted {
				initial, final = "Welcome!", "Farewell!"
			}
			if err != nil || len(messages) != 1 || messages[0].Role != "character" || messages[0].Content != initial || messages[0].AlternativeIndex != 0 {
				t.Fatalf("opening: %+v, %v", messages, err)
			}
			mid := messages[0].ID
			if count, err := db.CountReplyAlternatives(h.DB, mid); err != nil || count != 3 {
				t.Fatalf("greeting count: %d, %v", count, err)
			}
			var rows int
			if err := h.DB.QueryRow("SELECT COUNT(*) FROM message_alternatives WHERE message_id = ?", mid).Scan(&rows); err != nil || rows != 3 {
				t.Fatalf("greeting rows: %d, %v", rows, err)
			}
			wantSealed := 0
			if vaulted {
				wantSealed = 4 // the active greeting and its three alternatives
			}
			if err := h.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM messages WHERE id = ?1 AND typeof(content) = 'blob') +
				(SELECT COUNT(*) FROM message_alternatives WHERE message_id = ?1 AND typeof(content) = 'blob')`, mid).Scan(&rows); err != nil || rows != wantSealed {
				t.Fatalf("sealed greeting rows: %d, want %d, %v", rows, wantSealed, err)
			}
			show := h.Show
			if vaulted {
				show = h.ShowVault
			}
			params := map[string]string{"id": idText}
			body := get(show, path, params, cookie).Body.String()
			if !strings.Contains(body, `aria-label="Greeting 1/3"`) || !strings.Contains(body, `id="alt-next"`) || strings.Contains(body, `data-regenerate-reply method=`) || strings.Contains(body, `class="reply-continue"`) || strings.Contains(body, `id="reply-retention-hint"`) {
				t.Fatal("incorrect greeting controls")
			}
			mux := http.NewServeMux()
			mux.HandleFunc("POST /chat/{id}/messages/{messageID}/alternative", h.SelectAlternative)
			req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/chat/%d/messages/%d/alternative", id, mid), strings.NewReader("index=2"))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.AddCookie(cookie)
			w = httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != http.StatusSeeOther || w.Header().Get("Location") != path+"?focus=alt-next#alt-next" {
				t.Fatalf("selection: %d %s", w.Code, w.Header().Get("Location"))
			}
			message, err := db.GetMessage(h.DB, testVaultKey, mid)
			if err != nil || message.Content != final || message.AlternativeIndex != 2 {
				t.Fatalf("selected: %+v, %v", message, err)
			}
			body = get(show, path, params, cookie).Body.String()
			if !strings.Contains(body, `aria-label="Greeting 3/3"`) || !strings.Contains(body, `id="alt-next" type="button" aria-disabled="true"`) {
				t.Fatal("incorrect controls on the final greeting")
			}
			prompt, _, _ := buildNarratorMessages("", db.DefaultPersona, listed, "", "", db.GameState{}, []db.ChatMessage{message}, 0, "en")
			if len(prompt) != 2 || prompt[1].Content != card.Name+": "+final {
				t.Fatalf("prompt after selection: %+v", prompt)
			}
			if err := h.DB.QueryRow("SELECT COUNT(*) FROM message_alternatives WHERE message_id = ?", mid).Scan(&rows); err != nil || rows != 3 {
				t.Fatalf("greeting rows after selection: %d, %v", rows, err)
			}
		})
	}
}
