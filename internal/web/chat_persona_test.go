package web

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

func TestCutAtPersonaLine(t *testing.T) {
	for _, tc := range []struct {
		name, input, persona, kept, label string
	}{
		{"first line", "Z: hi", "Z", "", "Z"},
		{"later line", "The door opens. \r\nZ: hi\nVeyra: Welcome.", "Z", "The door opens.", "Z"},
		{"bold", " \t**Z:** hi", "Z", "", "Z"},
		{"bold name", "**Z**: hi", "Z", "", "Z"},
		{"you", "*yOu: hi", "Z", "", "yOu"},
		{"placeholder", "{{User}}: hi", "Z", "", "{{User}}"},
		{"addressed", "Lily turns to Z: hello\nZ, come here.\nZ?\n\"Z!\"", "Z", "Lily turns to Z: hello\nZ, come here.\nZ?\n\"Z!\"", ""},
		{"possessive", "Z's reply: hello", "Z", "Z's reply: hello", ""},
		{"prefix", "Zara: hi", "Z", "Zara: hi", ""},
		{"first name", "lily: hi", "Lily Stone", "", "lily"},
		{"full name", "LILY STONE: hi", "Lily Stone", "", "LILY STONE"},
		{"short first name", "Z: hi", "Z Stone", "Z: hi", ""},
		{"no persona name", "Z: hi", "", "Z: hi", ""},
		{"no name with user label", "User: hi", "", "", "User"},
		{"no name with you label", "You: hi", "", "", "You"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if kept, label := cutAtPersonaLine(tc.input, tc.persona); kept != tc.kept || label != tc.label {
				t.Errorf("got (%q, %q), want (%q, %q)", kept, label, tc.kept, tc.label)
			}
		})
	}
}

func TestChatStreamCutsPersonaDialogue(t *testing.T) {
	for _, tc := range []struct {
		name    string
		replies [][]string
		want    string
	}{
		{"save prefix", [][]string{{"The door opens.\nZ", ": \"hi\"\nVeyra: Dropped."}}, "The door opens."},
		{"retry empty", [][]string{{"Z: Dropped."}, {"Veyra: Welcome."}}, "Veyra: Welcome."},
		{"retry punctuation", [][]string{{"…\nZ: Dropped."}, {"User: Dropped."}, {"Veyra: Welcome."}}, "Veyra: Welcome."},
		{"retry limit", [][]string{{"Z: Dropped."}, {"Z: Dropped."}, {"Z: Dropped."}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			var firstRequest string
			h, id := newReplyTestChat(t, func(r *http.Request) (*http.Response, error) {
				if calls >= len(tc.replies) {
					t.Fatalf("unexpected generation attempt %d", calls+1)
				}
				payload, err := io.ReadAll(r.Body)
				if err != nil {
					t.Fatal(err)
				}
				if calls == 0 {
					firstRequest = string(payload)
				} else if string(payload) != firstRequest {
					t.Fatal("automatic retry changed the backend request")
				}
				var body strings.Builder
				tokens := tc.replies[calls]
				for _, token := range tokens {
					fmt.Fprintf(&body, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", token)
				}
				calls++
				end := replyTestReader(func([]byte) (int, error) {
					if !strings.Contains(tokens[len(tokens)-1], "Dropped.") {
						return 0, io.EOF
					}
					if err := r.Context().Err(); err != nil {
						return 0, err
					}
					t.Fatal("backend request was still active after the persona label")
					return 0, io.EOF
				})
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(io.MultiReader(strings.NewReader(body.String()), end))}, nil
			})
			personaID, err := db.CreatePersona(h.DB, db.Persona{Name: "Z"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.DB.Exec("UPDATE sessions SET persona_id = ? WHERE id = ?", personaID, id); err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(http.MethodGet, "/chat/1/stream", nil)
			r.SetPathValue("id", strconv.FormatInt(id, 10))
			w := httptest.NewRecorder()
			h.Stream(w, r)
			if calls != len(tc.replies) || strings.Contains(w.Body.String(), "Dropped.") {
				t.Fatalf("got %d calls and SSE %s", calls, w.Body.String())
			}
			messages, err := db.ListMessages(h.DB, nil, id)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if len(messages) != 1 || !strings.Contains(w.Body.String(), "event: reply-error\n") {
					t.Fatalf("expected failure UI and no saved reply, got %+v and SSE %s", messages, w.Body.String())
				}
			} else if len(messages) != 2 || messages[1].Content != tc.want {
				t.Fatalf("expected saved reply %q, got %+v", tc.want, messages)
			}
		})
	}
}
