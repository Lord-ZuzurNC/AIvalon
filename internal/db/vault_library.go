package db

// vault_library.go: the vault_text.go rules applied to character cards
// (every text column below, raw_json included) and lorebook entries
// (keys and content). Names, ids, flags, counts, order and image links
// stay plaintext: lists, pickers and the vault checks need them.

import (
	"encoding/json"
	"fmt"
)

// cardTextColumns are a card's sealed columns. The first
// cardReadColumns are read back; raw_json is only written and
// converted.
var cardTextColumns = [...]string{"description", "personality", "scenario", "first_message", "alternate_greetings", "example_messages", "author_note", "raw_json"}

const cardReadColumns = 7

const cardTextUpdate = `UPDATE character_cards SET description = ?, personality = ?, scenario = ?, first_message = ?, alternate_greetings = ?, example_messages = ?, author_note = ?, raw_json = ? WHERE id = ?`

// cardTextSelect selects the read columns, in cardTextColumns order.
const cardTextSelect = `cc.description, cc.personality, cc.scenario, cc.first_message, cc.alternate_greetings, cc.example_messages, cc.author_note`

const (
	fieldEntryKeys    = "lorebook_entries.keys"
	fieldEntryContent = "lorebook_entries.content"
)

func cardField(column string) string { return "character_cards." + column }

type cardTexts [len(cardTextColumns)]storedText

// dest returns Scan targets for the cardReadColumns.
func (t *cardTexts) dest() []any {
	d := make([]any, cardReadColumns)
	for i := range d {
		d[i] = &t[i]
	}
	return d
}

// open fills c's text fields from t. On error the fields are left as far
// as they got; callers either fail or, for a locked vault list, show
// them blank.
func (c *CharacterCard) open(key []byte, t *cardTexts) error {
	var greetings string
	fields := [cardReadColumns]*string{&c.Description, &c.Personality, &c.Scenario, &c.FirstMessage, &greetings, &c.ExampleMessages, &c.AuthorNote}
	for i, p := range fields {
		s, err := openText(key, cardField(cardTextColumns[i]), c.ID, t[i])
		if err != nil {
			return fmt.Errorf("opening character card %d: %w", c.ID, err)
		}
		*p = s
	}
	if err := json.Unmarshal([]byte(greetings), &c.AlternateGreetings); err != nil {
		return fmt.Errorf("decoding alternate greetings of character card %d: %w", c.ID, err)
	}
	return nil
}

// cardPlainTexts returns c's column values in cardTextColumns order.
func cardPlainTexts(c CharacterCard) ([len(cardTextColumns)]string, error) {
	c.AlternateGreetings = cleanCardGreetings(c.AlternateGreetings)
	greetingsJSON, err := json.Marshal(c.AlternateGreetings)
	if err != nil {
		return [len(cardTextColumns)]string{}, fmt.Errorf("encoding alternate greetings: %w", err)
	}
	rawJSON, err := json.Marshal(c)
	if err != nil {
		return [len(cardTextColumns)]string{}, fmt.Errorf("encoding card for raw_json: %w", err)
	}
	return [...]string{c.Description, c.Personality, c.Scenario, c.FirstMessage, string(greetingsJSON), c.ExampleMessages, c.AuthorNote, string(rawJSON)}, nil
}

// writeCardTexts stores plain into card id's text columns, sealed under k
// when k is set.
func writeCardTexts(tx querier, k []byte, id int64, plain [len(cardTextColumns)]string) error {
	args := make([]any, 0, len(cardTextColumns)+1)
	for i, column := range cardTextColumns {
		s, err := sealIf(k, cardField(column), id, plain[i])
		if err != nil {
			return err
		}
		args = append(args, s)
	}
	_, err := tx.Exec(cardTextUpdate, append(args, id)...)
	return err
}

func convertCardText(tx querier, id int64, key []byte, toSealed bool) error {
	var t cardTexts
	dest := make([]any, len(t))
	for i := range t {
		dest[i] = &t[i]
	}
	if err := tx.QueryRow(`SELECT description, personality, scenario, first_message, alternate_greetings, example_messages, author_note, raw_json FROM character_cards WHERE id = ?`, id).Scan(dest...); err != nil {
		return err
	}
	changed := false
	args := make([]any, 0, len(t)+1)
	for i, column := range cardTextColumns {
		s, c, err := convertStored(key, cardField(column), id, t[i], toSealed)
		if err != nil {
			return fmt.Errorf("character card %d %s: %w", id, column, err)
		}
		changed = changed || c
		args = append(args, s)
	}
	if !changed {
		return nil
	}
	_, err := tx.Exec(cardTextUpdate, append(args, id)...)
	return err
}

// openEntry fills e.Keys and e.Content from their stored values.
func (e *LorebookEntry) open(key []byte, keys, content storedText) error {
	keysJSON, err := openText(key, fieldEntryKeys, e.ID, keys)
	if err == nil {
		e.Content, err = openText(key, fieldEntryContent, e.ID, content)
	}
	if err != nil {
		return fmt.Errorf("opening lorebook entry %d: %w", e.ID, err)
	}
	if err := json.Unmarshal([]byte(keysJSON), &e.Keys); err != nil {
		return fmt.Errorf("decoding keys for lorebook entry %d: %w", e.ID, err)
	}
	return nil
}

// writeEntryTexts stores e's keys and content, sealed under k when set.
func writeEntryTexts(tx querier, k []byte, e LorebookEntry) error {
	keysJSON, err := json.Marshal(e.Keys)
	if err != nil {
		return fmt.Errorf("encoding keys: %w", err)
	}
	keys, err := sealIf(k, fieldEntryKeys, e.ID, string(keysJSON))
	if err != nil {
		return err
	}
	content, err := sealIf(k, fieldEntryContent, e.ID, e.Content)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE lorebook_entries SET keys = ?, content = ? WHERE id = ?`, keys, content, e.ID)
	return err
}

// entrySealKey locks and checks the vault state of entry id's lorebook.
func entrySealKey(tx querier, entryID int64, key []byte) ([]byte, error) {
	var lorebookID int64
	if err := tx.QueryRow(`SELECT lorebook_id FROM lorebook_entries WHERE id = ?`, entryID).Scan(&lorebookID); err != nil {
		return nil, fmt.Errorf("finding lorebook of entry %d: %w", entryID, err)
	}
	return rowSealKey(tx, "lorebooks", lorebookID, key)
}

func convertLorebookText(tx querier, lorebookID int64, key []byte, toSealed bool) error {
	type entry struct {
		id            int64
		keys, content storedText
	}
	rows, err := tx.Query(`SELECT id, keys, content FROM lorebook_entries WHERE lorebook_id = ?`, lorebookID)
	if err != nil {
		return err
	}
	var entries []entry
	for rows.Next() {
		var e entry
		if err := rows.Scan(&e.id, &e.keys, &e.content); err != nil {
			rows.Close()
			return err
		}
		entries = append(entries, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, e := range entries {
		keys, keysChanged, err := convertStored(key, fieldEntryKeys, e.id, e.keys, toSealed)
		if err != nil {
			return fmt.Errorf("lorebook entry %d keys: %w", e.id, err)
		}
		content, contentChanged, err := convertStored(key, fieldEntryContent, e.id, e.content, toSealed)
		if err != nil {
			return fmt.Errorf("lorebook entry %d content: %w", e.id, err)
		}
		if keysChanged || contentChanged {
			if _, err := tx.Exec(`UPDATE lorebook_entries SET keys = ?, content = ? WHERE id = ?`, keys, content, e.id); err != nil {
				return err
			}
		}
	}
	return nil
}
