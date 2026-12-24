package db

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var (
	textKey  = bytes.Repeat([]byte{0x42}, 32)
	otherKey = bytes.Repeat([]byte{0x24}, 32)
)

func openTextTestDB(t *testing.T) (*sql.DB, int64) {
	t.Helper()
	sqlDB, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	profileID, err := CreateBackendProfile(sqlDB, BackendProfile{Name: "p", Kind: "llm", BaseURL: "http://x"})
	if err != nil {
		t.Fatal(err)
	}
	return sqlDB, profileID
}

// rawText returns every stored text value that could hold chat content.
func rawText(t *testing.T, sqlDB *sql.DB) string {
	t.Helper()
	var all []string
	for _, q := range []string{
		`SELECT title || ' ' || summary FROM sessions`,
		`SELECT content FROM messages`,
		`SELECT content FROM message_alternatives`,
	} {
		ids, err := sqlDB.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		for ids.Next() {
			var s string
			if err := ids.Scan(&s); err != nil {
				t.Fatal(err)
			}
			all = append(all, s)
		}
		ids.Close()
	}
	return strings.Join(all, "\n")
}

func assertNoPlaintext(t *testing.T, sqlDB *sql.DB, secrets ...string) {
	t.Helper()
	raw := rawText(t, sqlDB)
	for _, s := range secrets {
		if strings.Contains(raw, s) {
			t.Errorf("%q is stored in plaintext", s)
		}
	}
}

func contents(t *testing.T, messages []ChatMessage) []string {
	t.Helper()
	var out []string
	for _, m := range messages {
		out = append(out, m.Content)
	}
	return out
}

// Every write path of a vaulted session seals; reads with the key give
// the plaintext back.
func TestVaultedSessionTextSealedOnEveryWrite(t *testing.T) {
	sqlDB, profileID := openTextTestDB(t)
	id, err := CreateSession(sqlDB, textKey, Session{Title: "secret-title", Summary: "secret-initial-summary", BackendProfileID: profileID, IsVaulted: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := CreateOpeningGreeting(sqlDB, textKey, ChatMessage{SessionID: id, Role: "character"}, []string{"secret-greeting-1", "secret-greeting-2"}); err != nil {
		t.Fatal(err)
	}
	userID, err := CreateMessage(sqlDB, textKey, ChatMessage{SessionID: id, Role: "user", Content: "secret-user"})
	if err != nil {
		t.Fatal(err)
	}
	if edited, err := EditMessageAndDeleteLater(sqlDB, textKey, id, userID, "secret-user-edited"); err != nil || !edited {
		t.Fatal(edited, err)
	}
	messages, err := ListMessages(sqlDB, textKey, id)
	if err != nil {
		t.Fatal(err)
	}
	prompt := messages[len(messages)-1]
	if err := SetPromptStopped(sqlDB, prompt, true); err != nil {
		t.Fatal(err)
	}
	if stopped, _ := GetMessage(sqlDB, textKey, prompt.ID); !stopped.Stopped {
		t.Fatal("SetPromptStopped did not match the sealed prompt")
	}
	replyID, err := CreateNarratorReply(sqlDB, textKey, ChatMessage{SessionID: id, Content: "secret-reply"}, prompt)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := GetMessage(sqlDB, textKey, replyID)
	if err != nil {
		t.Fatal(err)
	}
	reply, err = AppendReplyAlternative(sqlDB, textKey, reply, ChatMessage{Content: "secret-alternative"})
	if err != nil || reply.Content != "secret-alternative" {
		t.Fatal(reply, err)
	}
	reply, err = ExtendReply(sqlDB, textKey, reply, ChatMessage{Content: "secret-alternative-extended"})
	if err != nil {
		t.Fatal(err)
	}
	if err := SelectReplyAlternative(sqlDB, reply, 0); err != nil {
		t.Fatal(err)
	}
	if err := UpdateMessageContent(sqlDB, textKey, replyID, "secret-reply-saved"); err != nil {
		t.Fatal(err)
	}
	session, err := GetSession(sqlDB, textKey, id)
	if err != nil {
		t.Fatal(err)
	}
	if saved, err := SaveSummary(sqlDB, textKey, session, "secret-summary", replyID); err != nil || !saved {
		t.Fatal(saved, err)
	}

	assertNoPlaintext(t, sqlDB, "secret")
	session, err = GetSession(sqlDB, textKey, id)
	if err != nil || session.Title != "secret-title" || session.Summary != "secret-summary" {
		t.Fatalf("session: %+v, %v", session, err)
	}
	messages, err = ListMessages(sqlDB, textKey, id)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(contents(t, messages), "|"), "secret-greeting-1|secret-user-edited|secret-reply-saved"; got != want {
		t.Fatalf("contents %q, want %q", got, want)
	}
	// The extended alternative is still there, sealed, after the swap.
	if err := SelectReplyAlternative(sqlDB, messages[2], 1); err != nil {
		t.Fatal(err)
	}
	if m, err := GetMessage(sqlDB, textKey, replyID); err != nil || m.Content != "secret-alternative-extended" {
		t.Fatalf("alternative: %+v, %v", m, err)
	}
	previews, err := ListVaultedSessionPreviews(sqlDB, textKey)
	if err != nil || len(previews) != 1 || previews[0].Title != "secret-title" || previews[0].LastMessage != "secret-alternative-extended" {
		t.Fatalf("previews: %+v, %v", previews, err)
	}
}

// Without a key: reads of sealed text and every write to a vaulted
// session fail, and nothing is written.
func TestVaultedSessionTextRefusedWithoutKey(t *testing.T) {
	sqlDB, profileID := openTextTestDB(t)
	if _, err := CreateSession(sqlDB, nil, Session{Title: "x", BackendProfileID: profileID, IsVaulted: true}); !errors.Is(err, ErrVaultKeyRequired) {
		t.Fatalf("vaulted CreateSession without key: %v", err)
	}
	id, err := CreateSession(sqlDB, textKey, Session{Title: "secret-title", BackendProfileID: profileID, IsVaulted: true})
	if err != nil {
		t.Fatal(err)
	}
	msgID, err := CreateMessage(sqlDB, textKey, ChatMessage{SessionID: id, Role: "user", Content: "secret-user"})
	if err != nil {
		t.Fatal(err)
	}
	before := rawText(t, sqlDB)

	for name, err := range map[string]error{
		"CreateMessage": func() error {
			_, err := CreateMessage(sqlDB, nil, ChatMessage{SessionID: id, Role: "user", Content: "plain"})
			return err
		}(),
		"UpdateMessageContent": UpdateMessageContent(sqlDB, nil, msgID, "plain"),
		"UpdateSessionSummary": UpdateSessionSummary(sqlDB, nil, id, "plain"),
		"SaveSummary": func() error {
			s, _ := GetSession(sqlDB, nil, id)
			_, err := SaveSummary(sqlDB, nil, s, "plain", 0)
			return err
		}(),
		"EditMessageAndDeleteLater": func() error {
			_, err := EditMessageAndDeleteLater(sqlDB, nil, id, msgID, "plain")
			return err
		}(),
		"BranchSession": func() error {
			_, err := BranchSession(sqlDB, nil, id, 0, "copy")
			return err
		}(),
		"ListMessages": func() error {
			_, err := ListMessages(sqlDB, nil, id)
			return err
		}(),
		"GetMessage": func() error {
			_, err := GetMessage(sqlDB, nil, msgID)
			return err
		}(),
	} {
		if !errors.Is(err, ErrVaultKeyRequired) {
			t.Errorf("%s without key: %v, want ErrVaultKeyRequired", name, err)
		}
	}
	if after := rawText(t, sqlDB); after != before {
		t.Errorf("refused writes changed stored text:\n%s\n---\n%s", before, after)
	}
	var sessions int
	sqlDB.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&sessions)
	if sessions != 1 {
		t.Errorf("refused branch left %d sessions", sessions)
	}
	// Flags stay readable so vault checks still work; sealed fields stay hidden.
	s, err := GetSession(sqlDB, nil, id)
	if err != nil || !s.IsVaulted || s.Title != "" || s.Summary != "" {
		t.Fatalf("GetSession without key: %+v, %v", s, err)
	}
	previews, err := ListVaultedSessionPreviews(sqlDB, nil)
	if err != nil || len(previews) != 1 || previews[0].Title != "" || previews[0].LastMessage != "" {
		t.Fatalf("previews without key: %+v, %v", previews, err)
	}
}

func TestVaultedSessionTextWrongKeyNeverSeals(t *testing.T) {
	sqlDB, profileID := openTextTestDB(t)
	id, err := CreateSession(sqlDB, textKey, Session{Title: "t", BackendProfileID: profileID, IsVaulted: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CreateMessage(sqlDB, textKey, ChatMessage{SessionID: id, Role: "user", Content: "secret"}); err != nil {
		t.Fatal(err)
	}
	if _, err := ListMessages(sqlDB, otherKey, id); !errors.Is(err, ErrVaultKeyMismatch) {
		t.Fatalf("wrong key read: %v", err)
	}
	if _, err := GetSession(sqlDB, otherKey, id); !errors.Is(err, ErrVaultKeyMismatch) {
		t.Fatalf("wrong key session: %v", err)
	}
	// Plaintext waiting in a moved-in session must not get sealed under a wrong key.
	plain, err := CreateSession(sqlDB, nil, Session{Title: "plain-title", BackendProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CreateMessage(sqlDB, nil, ChatMessage{SessionID: plain, Role: "user", Content: "plain-message"}); err != nil {
		t.Fatal(err)
	}
	if err := SetSessionVaulted(sqlDB, plain, true); err != nil {
		t.Fatal(err)
	}
	if err := SealVaultedText(sqlDB, otherKey); !errors.Is(err, ErrVaultKeyMismatch) {
		t.Fatalf("SealVaultedText with wrong key: %v", err)
	}
	if err := SealSessionText(sqlDB, otherKey, plain); !errors.Is(err, ErrVaultKeyMismatch) {
		t.Fatalf("SealSessionText with wrong key: %v", err)
	}
	if !strings.Contains(rawText(t, sqlDB), "plain-message") {
		t.Fatal("a wrong key changed the waiting plaintext")
	}
}

// Data from before encryption stays readable, and the unlock migration
// seals all of it atomically and idempotently.
func TestSealVaultedTextMigratesExistingText(t *testing.T) {
	sqlDB, profileID := openTextTestDB(t)
	id, err := CreateSession(sqlDB, nil, Session{Title: "old-title", Summary: "old-summary", BackendProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	if err := CreateOpeningGreeting(sqlDB, nil, ChatMessage{SessionID: id, Role: "character"}, []string{"old-greeting-a", "old-greeting-b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateMessage(sqlDB, nil, ChatMessage{SessionID: id, Role: "user", Content: "old-user"}); err != nil {
		t.Fatal(err)
	}
	visible, err := CreateSession(sqlDB, nil, Session{Title: "visible-title", BackendProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CreateMessage(sqlDB, nil, ChatMessage{SessionID: visible, Role: "user", Content: "visible-message"}); err != nil {
		t.Fatal(err)
	}
	if err := SetSessionVaulted(sqlDB, id, true); err != nil { // MoveIn without a key
		t.Fatal(err)
	}
	if m, err := ListMessages(sqlDB, nil, id); err != nil || len(m) != 2 {
		t.Fatalf("pre-encryption data must stay readable: %v, %v", m, err)
	}
	for range 2 {
		if err := SealVaultedText(sqlDB, textKey); err != nil {
			t.Fatal(err)
		}
	}
	assertNoPlaintext(t, sqlDB, "old-")
	raw := rawText(t, sqlDB)
	if !strings.Contains(raw, "visible-title") || !strings.Contains(raw, "visible-message") {
		t.Error("migration touched a session outside the vault")
	}
	s, err := GetSession(sqlDB, textKey, id)
	if err != nil || s.Title != "old-title" || s.Summary != "old-summary" {
		t.Fatalf("session: %+v, %v", s, err)
	}
	messages, err := ListMessages(sqlDB, textKey, id)
	if err != nil || strings.Join(contents(t, messages), "|") != "old-greeting-a|old-user" {
		t.Fatalf("messages: %v, %v", contents(t, messages), err)
	}
}

// The database file itself keeps no copy of text the migration sealed.
func TestSealedTextLeavesNoPlaintextInFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	sqlDB, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	profileID, err := CreateBackendProfile(sqlDB, BackendProfile{Name: "p", Kind: "llm", BaseURL: "http://x"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := CreateSession(sqlDB, nil, Session{Title: "file-title-marker", BackendProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CreateMessage(sqlDB, nil, ChatMessage{SessionID: id, Role: "user", Content: strings.Repeat("file-message-marker ", 50)}); err != nil {
		t.Fatal(err)
	}
	if err := SetSessionVaulted(sqlDB, id, true); err != nil {
		t.Fatal(err)
	}
	if err := SealVaultedText(sqlDB, textKey); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"file-title-marker", "file-message-marker"} {
		if bytes.Contains(raw, []byte(marker)) {
			t.Errorf("%q still in the database file after sealing", marker)
		}
	}
}

func TestMoveSessionOutOfVaultIsAllOrNothing(t *testing.T) {
	sqlDB, profileID := openTextTestDB(t)
	id, err := CreateSession(sqlDB, textKey, Session{Title: "secret-title", Summary: "secret-summary", BackendProfileID: profileID, IsVaulted: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := CreateOpeningGreeting(sqlDB, textKey, ChatMessage{SessionID: id, Role: "character"}, []string{"secret-a", "secret-b"}); err != nil {
		t.Fatal(err)
	}
	before := rawText(t, sqlDB)
	for _, key := range [][]byte{nil, otherKey} {
		if err := MoveSessionOutOfVault(sqlDB, key, id); !errors.Is(err, ErrVaultKeyRequired) && !errors.Is(err, ErrVaultKeyMismatch) {
			t.Fatalf("move out with key %v: %v", key != nil, err)
		}
		if s, _ := GetSession(sqlDB, nil, id); !s.IsVaulted || rawText(t, sqlDB) != before {
			t.Fatal("a refused move out changed the session")
		}
	}
	if err := MoveSessionOutOfVault(sqlDB, textKey, id); err != nil {
		t.Fatal(err)
	}
	s, err := GetSession(sqlDB, nil, id)
	if err != nil || s.IsVaulted || s.Title != "secret-title" || s.Summary != "secret-summary" {
		t.Fatalf("moved out: %+v, %v", s, err)
	}
	messages, err := ListMessages(sqlDB, nil, id)
	if err != nil || len(messages) != 1 || messages[0].Content != "secret-a" {
		t.Fatalf("moved out messages: %+v, %v", messages, err)
	}
	if n := blobCount(t, sqlDB); n != 0 || !strings.Contains(rawText(t, sqlDB), "secret-b") {
		t.Fatalf("moved out storage still sealed: %d blobs", n)
	}
}

func blobCount(t *testing.T, sqlDB *sql.DB) int {
	t.Helper()
	var n int
	if err := sqlDB.QueryRow(`SELECT
		(SELECT COUNT(*) FROM sessions WHERE typeof(title) = 'blob' OR typeof(summary) = 'blob') +
		(SELECT COUNT(*) FROM messages WHERE typeof(content) = 'blob') +
		(SELECT COUNT(*) FROM message_alternatives WHERE typeof(content) = 'blob')`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Text that looks like the old in-band marker ("aivenc1:") is plain user
// text everywhere: in a normal session, in legacy rows, through the
// unlock migration and back out of the vault.
func TestMarkerLookalikeTextIsPlainText(t *testing.T) {
	const look = "aivenc1:bonjour"
	sqlDB, profileID := openTextTestDB(t)
	normal, err := CreateSession(sqlDB, nil, Session{Title: look, Summary: look, BackendProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	if err := CreateOpeningGreeting(sqlDB, nil, ChatMessage{SessionID: normal, Role: "character"}, []string{look, look + "-b"}); err != nil {
		t.Fatal(err)
	}
	// A legacy row written as TEXT by an older build, bypassing the Go API.
	if _, err := sqlDB.Exec(`INSERT INTO messages (session_id, role, content) VALUES (?, 'user', ?)`, normal, "aivenc1:AAAA"); err != nil {
		t.Fatal(err)
	}
	check := func(stage string, key []byte, id int64) {
		t.Helper()
		s, err := GetSession(sqlDB, key, id)
		if err != nil || s.Title != look || s.Summary != look {
			t.Fatalf("%s session: %+v, %v", stage, s, err)
		}
		m, err := ListMessages(sqlDB, key, id)
		if err != nil || strings.Join(contents(t, m), "|") != look+"|aivenc1:AAAA" {
			t.Fatalf("%s messages: %v, %v", stage, contents(t, m), err)
		}
	}
	for _, key := range [][]byte{nil, textKey, otherKey} { // a key never matters for plaintext
		check("normal", key, normal)
	}
	if previews, err := ListSessions(sqlDB, -1, 0); err != nil || previews[0].Title != look || previews[0].LastMessage != "aivenc1:AAAA" {
		t.Fatalf("normal previews: %+v, %v", previews, err)
	}
	if n := blobCount(t, sqlDB); n != 0 {
		t.Fatalf("%d plain values stored as ciphertext", n)
	}

	// Moved in without a key, then sealed on unlock: no false "wrong key".
	if err := SetSessionVaulted(sqlDB, normal, true); err != nil {
		t.Fatal(err)
	}
	check("vaulted plaintext", nil, normal)
	if err := SealVaultedText(sqlDB, textKey); err != nil {
		t.Fatalf("migration refused lookalike text: %v", err)
	}
	var plain int
	if err := sqlDB.QueryRow(`SELECT
		(SELECT COUNT(*) FROM sessions WHERE typeof(title) != 'blob' OR typeof(summary) != 'blob') +
		(SELECT COUNT(*) FROM messages WHERE typeof(content) != 'blob') +
		(SELECT COUNT(*) FROM message_alternatives WHERE typeof(content) != 'blob')`).Scan(&plain); err != nil || plain != 0 {
		t.Fatalf("migration left %d values unsealed: %v", plain, err)
	}
	assertNoPlaintext(t, sqlDB, "bonjour", "AAAA")
	check("sealed", textKey, normal)
	if _, err := ListMessages(sqlDB, otherKey, normal); !errors.Is(err, ErrVaultKeyMismatch) {
		t.Fatalf("wrong key after migration: %v", err)
	}
	if _, err := ListVaultedSessionPreviews(sqlDB, otherKey); !errors.Is(err, ErrVaultKeyMismatch) {
		t.Fatalf("wrong key previews: %v", err)
	}

	if err := MoveSessionOutOfVault(sqlDB, textKey, normal); err != nil {
		t.Fatal(err)
	}
	check("moved out", nil, normal)
	if n := blobCount(t, sqlDB); n != 0 {
		t.Fatalf("moved out storage still has %d sealed values", n)
	}
	var alt string
	if err := sqlDB.QueryRow(`SELECT content FROM message_alternatives WHERE idx = 1`).Scan(&alt); err != nil || alt != look+"-b" {
		t.Fatalf("moved out alternative: %q, %v", alt, err)
	}
}

// Ciphertext is bound to its row: moved to another row it does not open.
func TestSealedTextBoundToItsRow(t *testing.T) {
	sqlDB, profileID := openTextTestDB(t)
	id, err := CreateSession(sqlDB, textKey, Session{Title: "t", BackendProfileID: profileID, IsVaulted: true})
	if err != nil {
		t.Fatal(err)
	}
	a, _ := CreateMessage(sqlDB, textKey, ChatMessage{SessionID: id, Role: "user", Content: "first"})
	b, _ := CreateMessage(sqlDB, textKey, ChatMessage{SessionID: id, Role: "user", Content: "second"})
	if _, err := sqlDB.Exec(`UPDATE messages SET content = (SELECT content FROM messages WHERE id = ?) WHERE id = ?`, a, b); err != nil {
		t.Fatal(err)
	}
	if _, err := GetMessage(sqlDB, textKey, b); !errors.Is(err, ErrVaultKeyMismatch) {
		t.Fatalf("copied ciphertext opened in another row: %v", err)
	}
	if _, err := sqlDB.Exec(`UPDATE sessions SET summary = title WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := GetSession(sqlDB, textKey, id); !errors.Is(err, ErrVaultKeyMismatch) {
		t.Fatalf("title ciphertext opened as summary: %v", err)
	}
}

func TestBranchVaultedSessionReseals(t *testing.T) {
	sqlDB, profileID := openTextTestDB(t)
	id, err := CreateSession(sqlDB, textKey, Session{Title: "secret-title", Summary: "secret-summary", BackendProfileID: profileID, IsVaulted: true})
	if err != nil {
		t.Fatal(err)
	}
	first, _ := CreateMessage(sqlDB, textKey, ChatMessage{SessionID: id, Role: "user", Content: "secret-1"})
	if _, err := CreateMessage(sqlDB, textKey, ChatMessage{SessionID: id, Role: "narrator", Content: "secret-2"}); err != nil {
		t.Fatal(err)
	}
	branch, err := BranchSession(sqlDB, textKey, id, first, "branch")
	if err != nil {
		t.Fatal(err)
	}
	copyID, err := DuplicateSession(sqlDB, textKey, id, "copy")
	if err != nil {
		t.Fatal(err)
	}
	assertNoPlaintext(t, sqlDB, "secret")
	if m, err := ListMessages(sqlDB, textKey, branch); err != nil || strings.Join(contents(t, m), "|") != "secret-1" {
		t.Fatalf("branch: %v, %v", contents(t, m), err)
	}
	if m, err := ListMessages(sqlDB, textKey, copyID); err != nil || strings.Join(contents(t, m), "|") != "secret-1|secret-2" {
		t.Fatalf("copy: %v, %v", contents(t, m), err)
	}
	if s, err := GetSession(sqlDB, textKey, copyID); err != nil || !s.IsVaulted || s.Title != "secret-title (copy)" || s.Summary != "secret-summary" {
		t.Fatalf("copy session: %+v, %v", s, err)
	}
}
