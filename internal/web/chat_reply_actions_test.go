package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

type replyTestReader func([]byte) (int, error)

func (read replyTestReader) Read(p []byte) (int, error) { return read(p) }

func TestStopReplySendsSavedMessageOverSSE(t *testing.T) {
	for _, token := range []string{"", "A partial reply."} {
		t.Run("token="+token, func(t *testing.T) {
			var h ChatHandlers
			var id int64
			const streamToken = "test-stream-token"
			var retry bool
			h, id = newReplyTestChat(t, func(r *http.Request) (*http.Response, error) {
				if retry {
					return nil, errors.New("backend failed on retry")
				}
				var tokens string
				if token != "" {
					tokens = fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", token)
				}
				stop := replyTestReader(func([]byte) (int, error) {
					w := postForm(h.StopReply, id, url.Values{"token": {streamToken}})
					if w.Code != http.StatusNoContent || r.Context().Err() == nil {
						t.Fatalf("Stop returned %d, backend context error %v", w.Code, r.Context().Err())
					}
					return 0, r.Context().Err()
				})
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(io.MultiReader(strings.NewReader(tokens), stop))}, nil
			})
			params := map[string]string{"id": fmt.Sprint(id)}
			body := get(h.Stream, "/chat/stream?token="+streamToken, params, nil).Body.String()
			if !strings.HasSuffix(body, "event: done\ndata: \n\n") || strings.Contains(body, "event: reply-error") {
				t.Fatalf("unexpected Stop events: %s", body)
			}
			if token == "" {
				if !strings.Contains(body, "Reply stopped before it began.") || strings.Contains(body, "Check the AI model") {
					t.Fatalf("expected calm Stop notice: %s", body)
				}
				reloaded := get(NewChatHandlers(h.DB, h.Gate).Show, "/chat", params, nil).Body.String()
				if !strings.Contains(reloaded, "Reply stopped before it began.") || strings.Contains(reloaded, "Check the AI model") {
					t.Fatal("expected calm Stop notice after reload")
				}
				if strings.Contains(body, "data-saved-reply") {
					t.Fatalf("empty Stop sent a saved reply: %s", body)
				}
				retry = true
				get(h.Stream, "/chat/stream", params, nil)
				reloaded = get(h.Show, "/chat", params, nil).Body.String()
				if !strings.Contains(reloaded, "Check the AI model") || strings.Contains(reloaded, "Reply stopped before it began.") {
					t.Fatal("a failed retry should show the model failure notice")
				}
				return
			}
			for _, want := range []string{"data-saved-reply", "A partial reply.", "message-speaker", "options-trigger", "Stopped", "Another reply", "Reply 1 of 1", "reply-regenerate"} {
				if !strings.Contains(body, want) {
					t.Errorf("missing %q from saved reply: %s", want, body)
				}
			}
			page := get(h.Show, "/chat", params, nil).Body.String()
			if !strings.Contains(page, `class="reply-stopped">Stopped`) {
				t.Error("Stopped label did not survive reload")
			}
		})
	}
}

func TestRegeneratedReplyCanBeSelectedEditedAndDeleted(t *testing.T) {
	h, id := newReplyTestChat(t, func(r *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), "Original reply.") {
			t.Error("regeneration included the original reply in the prompt")
		}
		const tokens = "data: {\"choices\":[{\"delta\":{\"content\":\"New reply.\\nUser: Dropped.\"}}]}\n\n"
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tokens))}, nil
	})
	messageID, err := db.CreateMessage(h.DB, nil, db.ChatMessage{SessionID: id, Role: "narrator", Content: "Original reply."})
	if err != nil {
		t.Fatal(err)
	}
	params := map[string]string{"id": fmt.Sprint(id)}
	stream := get(h.Stream, fmt.Sprintf("/chat/stream?regenerate=%d", messageID), params, nil).Body.String()
	if !strings.Contains(stream, "2/2") || !strings.Contains(stream, "New reply.") {
		t.Fatalf("missing regenerated reply or alternative controls: %s", stream)
	}
	assertActive := func(content string) {
		t.Helper()
		m, err := db.GetMessage(h.DB, nil, messageID)
		if err != nil || m.Content != content {
			t.Fatalf("active reply = %q, err = %v, want %q", m.Content, err, content)
		}
	}
	post := func(handler http.HandlerFunc, form url.Values) {
		t.Helper()
		if w := chatMessagePost(handler, id, messageID, form); w.Code != http.StatusSeeOther {
			t.Fatalf("action returned %d: %s", w.Code, w.Body)
		}
	}
	selectIndex := func(index string) { post(h.SelectAlternative, url.Values{"index": {index}}) }
	assertActive("New reply.")
	selection := chatMessagePost(h.SelectAlternative, id, messageID, url.Values{"index": {"0"}})
	location := fmt.Sprintf("/chat/%d?focus=alt-prev#alt-prev", id)
	if selection.Code != http.StatusSeeOther || selection.Header().Get("Location") != location {
		t.Fatalf("selection did not restore previous-arrow focus: %d %q", selection.Code, selection.Header().Get("Location"))
	}
	page := get(h.Show, location, params, nil).Body.String()
	if !strings.Contains(page, `id="alt-prev" type="button" aria-disabled="true" tabindex="-1"`) ||
		!strings.Contains(page, `data-reply-position="Reply 1 of 2"`) {
		t.Fatal("missing focusable disabled arrow or localized version announcement")
	}
	assertActive("Original reply.")
	post(h.EditMessage, url.Values{"mode": {"save"}, "content": {"Edited reply."}})
	selectIndex("1")
	assertActive("New reply.")
	selectIndex("0")
	assertActive("Edited reply.")
	post(h.DeleteMessage, url.Values{"confirm": {"1"}})
	if count, err := db.CountReplyAlternatives(h.DB, messageID); count != 1 || err != nil {
		t.Fatalf("deleted slot still has inactive alternatives: count = %d, error = %v", count, err)
	}
}

func TestChatActionNoticeRedirectAndWhitelist(t *testing.T) {
	h, id := newReplyTestChat(t, nil)
	r := httptest.NewRequest(http.MethodPost, "/chat", nil)
	r.SetPathValue("id", fmt.Sprint(id))
	w := httptest.NewRecorder()
	h.SelectAlternative(w, r)
	location := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || location != fmt.Sprintf("/chat/%d?notice=chat.action_invalid_message", id) {
		t.Fatalf("invalid normal form post returned %d, location %q", w.Code, location)
	}
	params := map[string]string{"id": fmt.Sprint(id)}
	shown := get(h.Show, location, params, nil).Body.String()
	if !strings.Contains(shown, `class="reply-notice" role="status"><p>This message is unavailable.`) {
		t.Error("missing action notice")
	}
	unknown := get(h.Show, "/chat?notice=common.action_edit", params, nil).Body.String()
	if strings.Contains(unknown, `class="reply-notice" role="status"><p>Edit`) {
		t.Error("an unrelated translation key was accepted as an action notice")
	}
}
