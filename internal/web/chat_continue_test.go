package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/llmclient"
)

func TestReplyLooksCut(t *testing.T) {
	for _, tc := range []struct {
		content, finishReason string
		stopped, want         bool
	}{
		{"", "", false, false},
		{"The door opened", "", false, true},
		{"The door opened", "stop", false, false},
		{"The door opened.  ", "", false, false},
		{"*La porte s’ouvre*", "", false, false},
		{"« Entrez »", "", false, false},
		{"Unless…", "", false, false},
		{"Did it open?", "stop", true, true},
		{"The door opened.", "length", false, true},
	} {
		reply := db.ChatMessage{Content: tc.content, Stopped: tc.stopped, FinishReason: tc.finishReason}
		if got := replyLooksCut(reply); got != tc.want {
			t.Errorf("replyLooksCut(%+v) = %t, want %t", reply, got, tc.want)
		}
	}
}

func TestJoinContinuation(t *testing.T) {
	for _, tc := range []struct{ previous, next, want string }{
		{"The door was", " door was open.", "The door was open."},
		{"Il aperçoit la lumière", "lumière du phare.", "Il aperçoit la lumière du phare."},
		{"The thun", "der faded.", "The thunder faded."},
		{"The door", " opened.", "The door opened."},
	} {
		if got := joinContinuation(tc.previous, tc.next); got != tc.want {
			t.Errorf("joinContinuation(%q, %q) = %q, want %q", tc.previous, tc.next, got, tc.want)
		}
	}
}

func TestContinueReplyRoutes(t *testing.T) {
	for _, tc := range []struct {
		name, original, finish, delta, want, instruction string
		append                                           bool
	}{
		{"token limit", "The door opened.", "length", " opened. A light appeared.", "The door opened. A light appeared.", "exactly where it was cut", true},
		{"cut text", "The thunder", "", " faded.", "The thunder faded.", "exactly where it was cut", true},
		{"persona cutoff", "The thunder", "", " faded.\nUser: Dropped.\nVeyra: Dropped too.", "The thunder faded.", "exactly where it was cut", true},
		{"next beat", "The door opened.", "stop", "A light appeared.", "A light appeared.", "Advance the scene", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			h, id := newReplyTestChat(t, func(r *http.Request) (*http.Response, error) {
				calls++
				delta := tc.original
				finish := tc.finish
				if calls > 1 {
					var request struct{ Messages []llmclient.Message }
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						return nil, err
					}
					last := request.Messages[len(request.Messages)-1]
					if !strings.Contains(last.Content, tc.instruction) || request.Messages[len(request.Messages)-2].Content != tc.original {
						t.Errorf("unexpected continuation prompt: %+v", request.Messages)
					}
					delta, finish = tc.delta, "stop"
				}
				body := fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: {\"choices\":[{\"finish_reason\":%q}]}\n\n", delta, finish)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			mux := http.NewServeMux()
			mux.HandleFunc("GET /chat/{id}", h.Show)
			mux.HandleFunc("GET /chat/{id}/stream", h.Stream)
			mux.HandleFunc("POST /chat/{id}/messages/{messageID}/regenerate", h.RegenerateMessage)
			request := func(method, path string, form url.Values) *httptest.ResponseRecorder {
				r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, r)
				return w
			}
			path := fmt.Sprintf("/chat/%d", id)
			request(http.MethodGet, path+"/stream", nil)
			messages, err := db.ListMessages(h.DB, nil, id)
			if err != nil || len(messages) != 2 {
				t.Fatalf("initial generation: %+v, %v", messages, err)
			}
			first := messages[1]
			if first.FinishReason != tc.finish {
				t.Fatalf("unexpected finish reason: %+v", first)
			}
			if tc.finish == "length" {
				inactive, err := db.AppendReplyAlternative(h.DB, nil, first, db.ChatMessage{Content: "An alternate reply.", FinishReason: "stop"})
				if err != nil {
					t.Fatal(err)
				}
				if err := db.SelectReplyAlternative(h.DB, inactive, first.AlternativeIndex); err != nil {
					t.Fatal(err)
				}
			}
			action := fmt.Sprintf("%s/messages/%d/regenerate", path, first.ID)
			w := request(http.MethodPost, action, url.Values{"mode": {"continue"}})
			wantLocation := fmt.Sprintf("%s?continue=%d", path, first.ID)
			if w.Code != http.StatusSeeOther || w.Header().Get("Location") != wantLocation {
				t.Fatalf("continue POST: %d %q", w.Code, w.Header().Get("Location"))
			}
			page := request(http.MethodGet, wantLocation, nil).Body.String()
			if !strings.Contains(page, "sse-connect=") || !strings.Contains(page, fmt.Sprintf("continue=%d", first.ID)) {
				t.Fatal("continue page did not start an SSE stream")
			}
			w = request(http.MethodGet, fmt.Sprintf("%s/stream?continue=%d", path, first.ID), nil)
			if !strings.Contains(w.Body.String(), "data-saved-reply") || !strings.Contains(w.Body.String(), tc.want) {
				t.Fatalf("continuation SSE: %s", w.Body.String())
			}
			messages, err = db.ListMessages(h.DB, nil, id)
			if err != nil {
				t.Fatal(err)
			}
			last := messages[len(messages)-1]
			if last.Content != tc.want || last.Role != "narrator" || last.FinishReason != "stop" {
				t.Fatalf("unexpected saved reply: %+v", last)
			}
			if tc.append {
				count, err := db.CountReplyAlternatives(h.DB, first.ID)
				wantCount := 1
				if tc.finish == "length" {
					wantCount = 2
				}
				if err != nil || len(messages) != 2 || last.ID != first.ID || last.AlternativeIndex != first.AlternativeIndex || count != wantCount {
					t.Fatalf("continuation changed the alternative slot: %+v; count=%d, err=%v", messages, count, err)
				}
			} else {
				if len(messages) != 3 || messages[1] != first || last.ID == first.ID {
					t.Fatalf("new beat should add one narrator message: %+v", messages)
				}
				w := request(http.MethodGet, fmt.Sprintf("%s/stream?continue=%d", path, first.ID), nil)
				if w.Code != http.StatusNoContent || calls != 2 {
					t.Fatalf("stale continuation started another generation: %d, %d calls", w.Code, calls)
				}
			}
		})
	}
}
