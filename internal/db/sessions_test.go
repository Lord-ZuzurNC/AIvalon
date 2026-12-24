package db

import (
	"path/filepath"
	"testing"
)

func TestSessionAndMessageCRUD(t *testing.T) {
	sqlDB, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer sqlDB.Close()

	profileID, err := CreateBackendProfile(sqlDB, BackendProfile{Name: "p", Kind: "llm", BaseURL: "http://x"})
	if err != nil {
		t.Fatalf("CreateBackendProfile: %v", err)
	}

	sessionID, err := CreateSession(sqlDB, nil, Session{Title: "test chat", BackendProfileID: profileID})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	state := GameState{Notes: []StateEntry{{Name: "key", Value: "value"}}}
	if err := SetGameState(sqlDB, sessionID, state); err != nil {
		t.Fatal(err)
	}
	loaded, err := GetSession(sqlDB, nil, sessionID)
	if err != nil || len(loaded.GameState.Notes) != 1 || loaded.GameState.Notes[0] != state.Notes[0] || loaded.GameStateSuggest {
		t.Fatal(loaded, err)
	}
	if _, err := CreateMessage(sqlDB, nil, ChatMessage{SessionID: sessionID, Role: "user", Content: "hi"}); err != nil {
		t.Fatalf("CreateMessage (user): %v", err)
	}
	if _, err := CreateMessage(sqlDB, nil, ChatMessage{SessionID: sessionID, Role: "character", Content: "hello there"}); err != nil {
		t.Fatalf("CreateMessage (character): %v", err)
	}

	messages, err := ListMessages(sqlDB, nil, sessionID)
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(messages) != 2 || messages[0].Role != "user" || messages[1].Content != "hello there" {
		t.Fatalf("ListMessages returned %+v", messages)
	}

	sessions, err := ListSessions(sqlDB, -1, 0)
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(sessions) != 1 || sessions[0].Title != "test chat" {
		t.Fatalf("ListSessions returned %+v", sessions)
	}
}

func TestDeleteSessionCascadesMessages(t *testing.T) {
	sqlDB, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer sqlDB.Close()

	profileID, _ := CreateBackendProfile(sqlDB, BackendProfile{Name: "p", Kind: "llm", BaseURL: "http://x"})
	sessionID, _ := CreateSession(sqlDB, nil, Session{Title: "doomed", BackendProfileID: profileID})
	if _, err := CreateMessage(sqlDB, nil, ChatMessage{SessionID: sessionID, Role: "user", Content: "hi"}); err != nil {
		t.Fatalf("CreateMessage: %v", err)
	}

	if err := DeleteSession(sqlDB, sessionID); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}

	sessions, err := ListSessions(sqlDB, -1, 0)
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(sessions) != 0 {
		t.Fatalf("expected no sessions after delete, got %+v", sessions)
	}

	// The real point of this test: ON DELETE CASCADE (schema) + the
	// foreign_keys pragma (Open) must actually be wired up together, or
	// this row survives as an orphan with a dangling session_id.
	messages, err := ListMessages(sqlDB, nil, sessionID)
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(messages) != 0 {
		t.Fatalf("expected messages to cascade-delete with their session, got %+v", messages)
	}
}

func TestMessageEditDeleteCascade(t *testing.T) {
	sqlDB, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer sqlDB.Close()

	profileID, _ := CreateBackendProfile(sqlDB, BackendProfile{Name: "p", Kind: "llm", BaseURL: "http://x"})
	sessionID, _ := CreateSession(sqlDB, nil, Session{Title: "chat", BackendProfileID: profileID})

	userID, err := CreateMessage(sqlDB, nil, ChatMessage{SessionID: sessionID, Role: "user", Content: "hi"})
	if err != nil {
		t.Fatalf("CreateMessage (user): %v", err)
	}
	narratorID, err := CreateMessage(sqlDB, nil, ChatMessage{SessionID: sessionID, Role: "narrator", Content: "hello there"})
	if err != nil {
		t.Fatalf("CreateMessage (narrator): %v", err)
	}

	// GetMessage round-trips a single row.
	got, err := GetMessage(sqlDB, nil, userID)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if got.Content != "hi" || got.Role != "user" {
		t.Fatalf("GetMessage returned %+v", got)
	}

	// UpdateMessageContent changes only the targeted row.
	if err := UpdateMessageContent(sqlDB, nil, userID, "edited"); err != nil {
		t.Fatalf("UpdateMessageContent: %v", err)
	}
	got, _ = GetMessage(sqlDB, nil, userID)
	if got.Content != "edited" {
		t.Fatalf("expected edited content, got %+v", got)
	}

	// DeleteMessagesFrom(narratorID) — Edit's "drop what followed" half
	// — removes the narrator reply but leaves the edited user message.
	if err := DeleteMessagesFrom(sqlDB, sessionID, narratorID); err != nil {
		t.Fatalf("DeleteMessagesFrom: %v", err)
	}
	messages, err := ListMessages(sqlDB, nil, sessionID)
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(messages) != 1 || messages[0].ID != userID {
		t.Fatalf("expected only the user message to survive, got %+v", messages)
	}

	// DeleteMessagesFrom is also what the handler layer now uses for a
	// plain "delete this message" action (ChatHandlers.DeleteMessage —
	// Lord's call: deleting a message cascades to everything after it,
	// not just that one row) — confirm deleting from an earlier point
	// removes both it and a later message.
	secondID, _ := CreateMessage(sqlDB, nil, ChatMessage{SessionID: sessionID, Role: "narrator", Content: "more"})
	thirdID, _ := CreateMessage(sqlDB, nil, ChatMessage{SessionID: sessionID, Role: "user", Content: "even more"})
	if err := DeleteMessagesFrom(sqlDB, sessionID, secondID); err != nil {
		t.Fatalf("DeleteMessagesFrom: %v", err)
	}
	messages, _ = ListMessages(sqlDB, nil, sessionID)
	if len(messages) != 1 || messages[0].ID != userID {
		t.Fatalf("expected the cascade to remove both secondID and thirdID, got %+v", messages)
	}
	if _, err := GetMessage(sqlDB, nil, thirdID); err == nil {
		t.Fatalf("expected thirdID to be gone too (cascade), but GetMessage succeeded")
	}
}

func TestBranchSessionCopiesUpToMessage(t *testing.T) {
	sqlDB, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer sqlDB.Close()

	profileID, _ := CreateBackendProfile(sqlDB, BackendProfile{Name: "p", Kind: "llm", BaseURL: "http://x"})
	originalID, _ := CreateSession(sqlDB, nil, Session{Title: "original", BackendProfileID: profileID})

	_, _ = CreateMessage(sqlDB, nil, ChatMessage{SessionID: originalID, Role: "user", Content: "msg1"})
	midID, _ := CreateMessage(sqlDB, nil, ChatMessage{SessionID: originalID, Role: "narrator", Content: "msg2"})
	_, _ = CreateMessage(sqlDB, nil, ChatMessage{SessionID: originalID, Role: "user", Content: "msg3 (should not be copied)"})

	if err := UpdateSessionSummary(sqlDB, nil, originalID, "A storm"); err != nil {
		t.Fatal(err)
	}
	branchID, err := BranchSession(sqlDB, nil, originalID, midID, "branch")
	if err != nil {
		t.Fatalf("BranchSession: %v", err)
	}
	if branchID == originalID {
		t.Fatalf("BranchSession returned the original session id")
	}

	branch, err := GetSession(sqlDB, nil, branchID)
	if err != nil {
		t.Fatalf("GetSession(branch): %v", err)
	}
	if branch.Summary != "A storm" || branch.Title != "original (branch)" || branch.BackendProfileID != profileID {
		t.Fatalf("branch session carries wrong metadata: %+v", branch)
	}

	branchMessages, err := ListMessages(sqlDB, nil, branchID)
	if err != nil {
		t.Fatalf("ListMessages(branch): %v", err)
	}
	if len(branchMessages) != 2 || branchMessages[0].Content != "msg1" || branchMessages[1].Content != "msg2" {
		t.Fatalf("expected exactly msg1+msg2 copied, got %+v", branchMessages)
	}

	// The original session must be untouched.
	originalMessages, err := ListMessages(sqlDB, nil, originalID)
	if err != nil {
		t.Fatalf("ListMessages(original): %v", err)
	}
	if len(originalMessages) != 3 {
		t.Fatalf("branching mutated the original session: %+v", originalMessages)
	}
}

func TestDuplicateSessionCopiesEverything(t *testing.T) {
	sqlDB, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer sqlDB.Close()

	profileID, _ := CreateBackendProfile(sqlDB, BackendProfile{Name: "p", Kind: "llm", BaseURL: "http://x"})
	originalID, _ := CreateSession(sqlDB, nil, Session{Title: "original", BackendProfileID: profileID})
	_, _ = CreateMessage(sqlDB, nil, ChatMessage{SessionID: originalID, Role: "user", Content: "msg1"})
	_, _ = CreateMessage(sqlDB, nil, ChatMessage{SessionID: originalID, Role: "narrator", Content: "msg2"})

	copyID, err := DuplicateSession(sqlDB, nil, originalID, "copie")
	if err != nil {
		t.Fatalf("DuplicateSession: %v", err)
	}
	if copyID == originalID {
		t.Fatalf("DuplicateSession returned the original session id")
	}

	copySession, err := GetSession(sqlDB, nil, copyID)
	if err != nil {
		t.Fatalf("GetSession(copy): %v", err)
	}
	if copySession.Title != "original (copie)" {
		t.Fatalf("expected '(copie)' suffix, got %q", copySession.Title)
	}

	copyMessages, err := ListMessages(sqlDB, nil, copyID)
	if err != nil {
		t.Fatalf("ListMessages(copy): %v", err)
	}
	if len(copyMessages) != 2 || copyMessages[0].Content != "msg1" || copyMessages[1].Content != "msg2" {
		t.Fatalf("expected both messages copied, got %+v", copyMessages)
	}

	// The original session must be untouched.
	originalMessages, err := ListMessages(sqlDB, nil, originalID)
	if err != nil {
		t.Fatalf("ListMessages(original): %v", err)
	}
	if len(originalMessages) != 2 {
		t.Fatalf("duplicating mutated the original session: %+v", originalMessages)
	}
}

func TestBranchSummaryCutoff(t *testing.T) {
	database, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	pid, err := CreateBackendProfile(database, BackendProfile{Name: "p", Kind: "llm", BaseURL: "http://x"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := CreateSession(database, nil, Session{Title: "original", BackendProfileID: pid})
	if err != nil {
		t.Fatal(err)
	}
	if err := SetSummaryAuto(database, id, false); err != nil {
		t.Fatal(err)
	}
	s, err := GetSession(database, nil, id)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, text := range []string{"one", "two", "three"} {
		mid, err := CreateMessage(database, nil, ChatMessage{SessionID: id, Role: "user", Content: text})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, mid)
	}
	if ok, err := SaveSummary(database, nil, s, "events", ids[1]); err != nil || !ok {
		t.Fatal(err)
	}
	if err := SetGameState(database, id, GameState{Inventory: []StateEntry{{Name: "ring"}}}); err != nil {
		t.Fatal(err)
	}
	for _, mid := range ids {
		branch, err := BranchSession(database, nil, id, mid, "branch")
		if err != nil {
			t.Fatal(err)
		}
		got, err := GetSession(database, nil, branch)
		if err != nil || got.SummaryAuto || len(got.GameState.Inventory) != 1 || got.GameState.Inventory[0].Name != "ring" {
			t.Fatal(got, err)
		}
		if mid <= ids[1] {
			if got.Summary != "" || got.SummaryUntilID != 0 {
				t.Fatal(got)
			}
		} else {
			messages, err := ListMessages(database, nil, branch)
			if err != nil || len(messages) != 3 || got.Summary != "events" || got.SummaryUntilID != messages[1].ID {
				t.Fatal(got, err)
			}
		}
	}
}
