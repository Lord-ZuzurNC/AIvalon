package web

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestResolveImportSource(t *testing.T) {
	const uuid = "12345678-1234-1234-abcd-123456789abc"
	tests := []struct {
		source, kind, bare, page, bad, want string
	}{
		{"url", "character", "", "https://example.com/card.json", "ftp://example.com/card.json", "https://example.com/card.json"},
		{"risurealm", "character", uuid, "https://realm.risuai.net/character/" + uuid, "not-a-uuid", "https://realm.risuai.net/api/v1/download/png-v3/" + uuid + "?non_commercial=true"},
		{"chub", "character", "creator/card", "https://www.characterhub.org/characters/creator/card", "creator/..", "https://avatars.charhub.io/avatars/creator/card/chara_card_v2.png"},
		{"chub", "lorebook", "123", "", "12e3", "https://api.chub.ai/api/v4/projects/123/repository/files/raw%252Fsillytavern_raw.json/raw?ref=main"},
		{"chub", "lorebook", "creator/book", "https://chub.ai/lorebooks/creator/book", "https://chub.ai/characters/creator/book", "https://api.chub.ai/api/lorebooks/creator/book?full=true"},
		{"botbooru", "character", "123", "https://botbooru.com/posts/123-card", "123-card", "https://botbooru.com/download/png/123"},
		{"botbooru", "lorebook", "123", "https://botbooru.com/lorebooks/123", "https://botbooru.com/posts/123", "https://botbooru.com/api/lorebooks/123/download.json"},
		{"pygmalion", "character", uuid, "https://pygmalion.chat/character/" + uuid, "https://evil.example/character/" + uuid, "https://server.pygmalion.chat/api/export/character/" + uuid + "/v2"},
		{"character-tavern", "character", "author/card", "https://character-tavern.com/character/author/card", "author/card?bad=1", "https://ct-cards.storage.character-tavern.com/author/card.png?action=download"},
		{"taverncard", "character", uuid, "https://www.taverncard.com/character/" + uuid + "/card-name", uuid + "/next", "https://www.taverncard.com/api/cards/" + uuid + "/download"},
		{"aicharactercards", "character", "card_123", "https://aicharactercards.com/cards/card_123", "https://aicharactercards.com/cards/%2e%2e", "https://api.aicharactercards.com/api/cards/card_123/download?format=png"},
		{"aicharactercards", "lorebook", "123", "https://aicharactercards.com/lorebooks/123", "https://aicharactercards.com/lorebooks/12%2f3", "https://api.aicharactercards.com/api/lorebooks/123/download"},
		{"github", "lorebook", "https://raw.githubusercontent.com/owner/repo/main/test%20book.json", "https://github.com/owner/repo/blob/main/test%20book.json", "https://github.com/owner/repo/tree/main", "https://raw.githubusercontent.com/owner/repo/main/test%20book.json"},
	}
	for _, tc := range tests {
		t.Run(tc.source+"/"+tc.kind+"/"+tc.bare, func(t *testing.T) {
			for _, value := range []string{tc.bare, tc.page} {
				if value == "" {
					continue
				}
				if got, err := resolveImportSource(tc.source, value, tc.kind); err != nil || got != tc.want {
					t.Errorf("resolve %q = %q, %v, want %q", value, got, err, tc.want)
				}
			}
			if got, err := resolveImportSource(tc.source, tc.bad, tc.kind); err == nil {
				t.Errorf("accepted bad input %q as %q", tc.bad, got)
			}
		})
	}
	for _, source := range []string{"unknown", "risurealm", "jannyai", "datacat"} {
		if _, err := resolveImportSource(source, uuid, "lorebook"); err == nil {
			t.Errorf("accepted unsupported lorebook source %q", source)
		}
	}
}

func postImportURL(handler http.HandlerFunc, source, value string, htmx bool) *httptest.ResponseRecorder {
	form := url.Values{"source": {source}, "url": {value}}
	req := httptest.NewRequest(http.MethodPost, "/import", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w
}

type importTestTransport func(*http.Request) (*http.Response, error)

func (transport importTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func TestImportURLSources(t *testing.T) {
	f := newFixture(t)
	characters := CharacterHandlers{DB: f.db, Cache: NewImportCache()}
	world := WorldHandlers{DB: f.db, Cache: characters.Cache}
	tests := []struct {
		source, value, query string
		handler              http.HandlerFunc
		responses            map[string]string
	}{
		{
			source: "pygmalion", value: "12345678-1234-1234-abcd-123456789abc", handler: characters.ImportCharacterJSON,
			query: `SELECT count(*) FROM character_cards WHERE name = 'Merlin'`,
			responses: map[string]string{
				"https://server.pygmalion.chat/api/export/character/12345678-1234-1234-abcd-123456789abc/v2": `{"character":{"spec":"chara_card_v2","data":{"name":"Merlin"}}}`,
			},
		},
		{
			source: "chub", value: "https://chub.ai/lorebooks/creator/world", handler: world.ImportLorebookJSON,
			query: `SELECT count(*) FROM lorebook_entries JOIN lorebooks ON lorebooks.id = lorebook_entries.lorebook_id WHERE lorebooks.name = 'world' AND lorebook_entries.content = 'Chub entry'`,
			responses: map[string]string{
				"https://api.chub.ai/api/lorebooks/creator/world?full=true":                                          `{"node":{"id":"123"}}`,
				"https://api.chub.ai/api/v4/projects/123/repository/files/raw%252Fsillytavern_raw.json/raw?ref=main": `{"entries":{"0":{"key":["tower"],"content":"Chub entry"}}}`,
			},
		},
		{
			source: "botbooru", value: "https://botbooru.com/lorebooks/42", handler: world.ImportLorebookJSON,
			query: `SELECT count(*) FROM lorebooks WHERE name = 'Botbooru World'`,
			responses: map[string]string{
				"https://botbooru.com/api/lorebooks/42/download.json": `{"name":"Botbooru World","entries":[{"keys":["tower"],"content":"A tall tower.","enabled":true}]}`,
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.source, func(t *testing.T) {
			original := importHTTPClient
			client := *original
			client.Transport = importTestTransport(func(req *http.Request) (*http.Response, error) {
				body, ok := tc.responses[req.URL.String()]
				if !ok || req.Method != http.MethodGet {
					t.Fatalf("unexpected request %s %s", req.Method, req.URL)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})
			importHTTPClient = &client
			t.Cleanup(func() { importHTTPClient = original })
			w := postImportURL(tc.handler, tc.source, tc.value, false)
			if w.Code != http.StatusSeeOther || f.count(t, tc.query) != 1 {
				t.Fatalf("expected import to succeed, got HTTP %d: %s", w.Code, w.Body)
			}
		})
	}
	w := postImportURL(characters.ImportCharacterJSON, "unknown", "123", true)
	if w.Code != http.StatusBadRequest || w.Header().Get("X-Import-Error") != "true" {
		t.Errorf("expected modal error for unknown source, got HTTP %d: %s", w.Code, w.Body)
	}
}

func TestCheckImportBodyRejectsNonJSON(t *testing.T) {
	for _, raw := range []string{"<html>Card page</html>", `{"data":`, "plain text"} {
		if err := checkImportBody([]byte(raw)); err == nil {
			t.Errorf("accepted invalid import body %q", raw)
		}
	}
}

func TestEmbedCharaChunkRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	card := []byte(`{"character":{"spec":"chara_card_v2","data":{"name":"Huwa"}}}`)
	out := embedCharaChunk(buf.Bytes(), card)
	if _, err := png.Decode(bytes.NewReader(out)); err != nil {
		t.Fatalf("embedded PNG no longer decodes: %v", err)
	}
	js, err := extractJSONFromUpload(out)
	if err != nil {
		t.Fatal(err)
	}
	if got, _, ok := parseCharacterJSON(js); !ok || got.Name != "Huwa" {
		t.Fatalf("round trip = %+v ok=%v", got, ok)
	}
	stripped := stripPNGTextChunks(out)
	if !bytes.Equal(stripped, buf.Bytes()) {
		t.Fatalf("strip left %d bytes, want the original %d", len(stripped), buf.Len())
	}
}
