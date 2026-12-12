package db

import (
	"database/sql"
	"errors"
)

var ErrReplyChanged = errors.New("the reply changed")

const latestReply = `session_id = ? AND id = ? AND role IN ('narrator', 'character')
	AND id = (SELECT id FROM messages WHERE session_id = ? ORDER BY created_at DESC, id DESC LIMIT 1)`

func CountReplyAlternatives(db *sql.DB, messageID int64) (int, error) {
	var count int
	err := db.QueryRow(`SELECT 1 + COUNT(*) FROM message_alternatives WHERE message_id = ?`, messageID).Scan(&count)
	return count, err
}

// AppendReplyAlternative saves a generated reply in the existing message slot.
func AppendReplyAlternative(db *sql.DB, current, reply ChatMessage) (ChatMessage, error) {
	return changeReplyAlternative(db, current, &reply, 0)
}

// SelectReplyAlternative moves the requested version into messages.content.
func SelectReplyAlternative(db *sql.DB, current ChatMessage, index int) error {
	_, err := changeReplyAlternative(db, current, nil, index)
	return err
}

func changeReplyAlternative(db *sql.DB, current ChatMessage, generated *ChatMessage, index int) (ChatMessage, error) {
	tx, err := db.Begin()
	if err != nil {
		return ChatMessage{}, err
	}
	defer tx.Rollback()

	// Acquire the write lock and validate the snapshot before changing either table.
	var stopped bool
	err = tx.QueryRow(`UPDATE messages SET alternative_idx = alternative_idx WHERE `+latestReply+
		` AND alternative_idx = ? AND content = ? RETURNING stopped`,
		current.SessionID, current.ID, current.SessionID, current.AlternativeIndex, current.Content).Scan(&stopped)
	if errors.Is(err, sql.ErrNoRows) {
		return ChatMessage{}, ErrReplyChanged
	}
	if err != nil {
		return ChatMessage{}, err
	}

	next := current
	if generated != nil {
		// Inactive alternatives plus the current one give the next zero-based index.
		err = tx.QueryRow(`SELECT 1 + COUNT(*) FROM message_alternatives WHERE message_id = ?`, current.ID).Scan(&index)
		next.Content, next.Stopped = generated.Content, generated.Stopped
	} else {
		err = tx.QueryRow(`DELETE FROM message_alternatives WHERE message_id = ? AND idx = ?
			RETURNING content, stopped`, current.ID, index).Scan(&next.Content, &next.Stopped)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ChatMessage{}, ErrReplyChanged
	}
	if err != nil {
		return ChatMessage{}, err
	}
	if _, err := tx.Exec(`INSERT INTO message_alternatives (message_id, idx, content, stopped) VALUES (?, ?, ?, ?)`,
		current.ID, current.AlternativeIndex, current.Content, stopped); err != nil {
		return ChatMessage{}, err
	}
	next.AlternativeIndex = index
	if _, err := tx.Exec(`UPDATE messages SET content = ?, stopped = ?, alternative_idx = ? WHERE id = ?`,
		next.Content, next.Stopped, next.AlternativeIndex, next.ID); err != nil {
		return ChatMessage{}, err
	}
	return next, tx.Commit()
}
