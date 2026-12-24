package db

import (
	"database/sql"
	"errors"
)

var ErrReplyChanged = errors.New("the reply changed")

// CreateOpeningGreeting stores the opening and its full set of alternatives
// atomically. The active greeting is mirrored in messages for chat history.
// A vaulted session's greetings are sealed under the message id, which
// alternatives share with messages.content so they can swap without
// re-encryption.
func CreateOpeningGreeting(db *sql.DB, key []byte, message ChatMessage, greetings []string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	k, err := sessionSealKey(tx, message.SessionID, key)
	if err != nil {
		return err
	}
	message.Content = greetings[0]
	id, err := insertMessage(tx, k, message)
	if err != nil {
		return err
	}
	for index, greeting := range greetings {
		content, err := sealIf(k, fieldMessage, id, greeting)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO message_alternatives (message_id, idx, content) VALUES (?, ?, ?)`, id, index, content); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const sameReply = latestReply + " AND alternative_idx = ? AND content = ?"

const latestReply = `session_id = ? AND id = ? AND role IN ('narrator', 'character')
	AND id = (SELECT id FROM messages WHERE session_id = ? ORDER BY created_at DESC, id DESC LIMIT 1)`

func CountReplyAlternatives(db *sql.DB, messageID int64) (int, error) {
	var count int
	err := db.QueryRow(`SELECT 1 + COUNT(*) FROM message_alternatives
  WHERE message_id = ? AND idx != (SELECT alternative_idx FROM messages WHERE id = ?)`, messageID, messageID).Scan(&count)
	return count, err
}

// AppendReplyAlternative saves a generated reply in the existing message slot.
func AppendReplyAlternative(db *sql.DB, key []byte, current, reply ChatMessage) (ChatMessage, error) {
	return changeReplyAlternative(db, key, current, &reply, 0)
}

// SelectReplyAlternative moves the requested version into messages.content.
// Stored values move as they are (sealed or not), so no key is needed.
func SelectReplyAlternative(db *sql.DB, current ChatMessage, index int) error {
	_, err := changeReplyAlternative(db, nil, current, nil, index)
	return err
}

func changeReplyAlternative(db *sql.DB, key []byte, current ChatMessage, generated *ChatMessage, index int) (ChatMessage, error) {
	tx, err := db.Begin()
	if err != nil {
		return ChatMessage{}, err
	}
	defer tx.Rollback()

	// Acquire the write lock and validate the snapshot before changing either table.
	var stopped bool
	var finishReason string
	err = tx.QueryRow(`UPDATE messages SET alternative_idx = alternative_idx WHERE `+sameReply+` RETURNING stopped, finish_reason`,
		current.SessionID, current.ID, current.SessionID, current.AlternativeIndex, current.storedContent()).Scan(&stopped, &finishReason)
	if errors.Is(err, sql.ErrNoRows) {
		return ChatMessage{}, ErrReplyChanged
	}
	if err != nil {
		return ChatMessage{}, err
	}

	// Greeting sets retain a row for the active version. Generated replies
	// store only inactive versions and swap the active row on selection.
	var hasActiveRow bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM message_alternatives WHERE message_id = ? AND idx = ?)`,
		current.ID, current.AlternativeIndex).Scan(&hasActiveRow); err != nil {
		return ChatMessage{}, err
	}

	next := current
	next.hasStored = true
	switch {
	case hasActiveRow:
		if generated != nil || index == current.AlternativeIndex {
			return ChatMessage{}, ErrReplyChanged
		}
		err = tx.QueryRow(`SELECT content, stopped, finish_reason FROM message_alternatives WHERE message_id = ? AND idx = ?`,
			current.ID, index).Scan(&next.stored, &next.Stopped, &next.FinishReason)
	case generated != nil:
		// Inactive alternatives plus the current one give the next zero-based index.
		err = tx.QueryRow(`SELECT 1 + COUNT(*) FROM message_alternatives WHERE message_id = ?`, current.ID).Scan(&index)
		var k []byte
		if err == nil {
			k, err = sessionSealKey(tx, current.SessionID, key)
		}
		if err == nil {
			next.stored, err = sealIf(k, fieldMessage, current.ID, generated.Content)
		}
		next.Content, next.Stopped, next.FinishReason = generated.Content, generated.Stopped, generated.FinishReason
	default:
		err = tx.QueryRow(`DELETE FROM message_alternatives WHERE message_id = ? AND idx = ?
			RETURNING content, stopped, finish_reason`, current.ID, index).Scan(&next.stored, &next.Stopped, &next.FinishReason)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ChatMessage{}, ErrReplyChanged
	}
	if err != nil {
		return ChatMessage{}, err
	}
	if _, err := tx.Exec(`INSERT INTO message_alternatives (message_id, idx, content, stopped, finish_reason) VALUES (?, ?, ?, ?, ?)
  ON CONFLICT (message_id, idx) DO UPDATE SET content = excluded.content, stopped = excluded.stopped, finish_reason = excluded.finish_reason`,
		current.ID, current.AlternativeIndex, current.storedContent(), stopped, finishReason); err != nil {
		return ChatMessage{}, err
	}
	next.AlternativeIndex = index
	if _, err := tx.Exec(`UPDATE messages SET content = ?, stopped = ?, finish_reason = ?, alternative_idx = ? WHERE id = ?`,
		next.stored, next.Stopped, next.FinishReason, next.AlternativeIndex, next.ID); err != nil {
		return ChatMessage{}, err
	}
	if generated == nil {
		next.Content = "" // the selected text is not opened here; callers reload it
	}
	return next, tx.Commit()
}

// ExtendReply updates the active alternative if it is still the latest reply
// and still contains the text that the continuation was generated from.
func ExtendReply(db *sql.DB, key []byte, current, reply ChatMessage) (ChatMessage, error) {
	err := inTx(db, func(tx *sql.Tx) error {
		k, err := sessionSealKey(tx, current.SessionID, key)
		if err != nil {
			return err
		}
		stored, err := sealIf(k, fieldMessage, current.ID, reply.Content)
		if err != nil {
			return err
		}
		result, err := tx.Exec(`UPDATE messages SET content = ?, stopped = ?, finish_reason = ? WHERE `+sameReply,
			stored, reply.Stopped, reply.FinishReason, current.SessionID, current.ID, current.SessionID, current.AlternativeIndex, current.storedContent())
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil {
			return err
		} else if count == 0 {
			return ErrReplyChanged
		}
		current.stored, current.hasStored = stored, true
		return nil
	})
	if err != nil {
		return ChatMessage{}, err
	}
	current.Content, current.Stopped, current.FinishReason = reply.Content, reply.Stopped, reply.FinishReason
	return current, nil
}
