package db

import "database/sql"

type ImageBenchRun struct {
	ID                           int64
	Series, LLMName, ModelName   string
	LLMProfileID, ModelProfileID int64
	Error                        string
	Rated, Count                 int
}

type ImageBenchItem struct {
	ID, RunID, Seed                    int64
	CaseIndex, Vote                    int
	Style, Context, Prompt, Model, LLM string
	Settings                           string // image settings as JSON, "" when unknown
	Skipped                            bool   // no image; never rated or served
	SkipReason                         string // scrubbed error text, no URLs or keys
	Created                            string
	Image                              []byte // only set by GetImageBenchImage
}

func CreateImageBenchRun(d *sql.DB, r ImageBenchRun) (int64, error) {
	res, err := d.Exec(`INSERT INTO image_bench_runs (series, llm_profile_id, model_profile_id, llm_name, model_name) VALUES (?,?,?,?,?)`,
		r.Series, r.LLMProfileID, r.ModelProfileID, r.LLMName, r.ModelName)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

const imageBenchRunSelect = `SELECT r.id, r.series, r.llm_profile_id, r.model_profile_id, r.llm_name, r.model_name, r.error,
	COALESCE(SUM(i.vote != 0), 0), COUNT(i.id)
	FROM image_bench_runs r LEFT JOIN image_bench_items i ON i.run_id = r.id`

func scanImageBenchRun(row interface{ Scan(...any) error }) (ImageBenchRun, error) {
	var r ImageBenchRun
	err := row.Scan(&r.ID, &r.Series, &r.LLMProfileID, &r.ModelProfileID, &r.LLMName, &r.ModelName, &r.Error, &r.Rated, &r.Count)
	return r, err
}

func GetImageBenchRun(d *sql.DB, id int64) (ImageBenchRun, error) {
	r, err := scanImageBenchRun(d.QueryRow(imageBenchRunSelect+` WHERE r.id = ? GROUP BY r.id`, id))
	if r.ID == 0 && err == nil {
		err = sql.ErrNoRows
	}
	return r, err
}

// ListImageBenchRuns returns runs newest first.
func ListImageBenchRuns(d *sql.DB) ([]ImageBenchRun, error) {
	rows, err := d.Query(imageBenchRunSelect + ` GROUP BY r.id ORDER BY r.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ImageBenchRun
	for rows.Next() {
		r, err := scanImageBenchRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func SetImageBenchRunError(d *sql.DB, id int64, msg string) error {
	_, err := d.Exec(`UPDATE image_bench_runs SET error = ? WHERE id = ?`, msg, id)
	return err
}

// AddImageBenchItem fails on a duplicate (run, case) so a case is stored once.
func AddImageBenchItem(d *sql.DB, it ImageBenchItem) error {
	if it.Image == nil {
		it.Image = []byte{} // image is NOT NULL; a skipped case stores none
	}
	_, err := d.Exec(`INSERT INTO image_bench_items (run_id, case_index, style, context, prompt, model, llm, seed, image, settings, skipped, skip_reason)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		it.RunID, it.CaseIndex, it.Style, it.Context, it.Prompt, it.Model, it.LLM, it.Seed, it.Image, it.Settings, it.Skipped, it.SkipReason)
	return err
}

// ListImageBenchItems returns items in generation order, without image bytes.
func ListImageBenchItems(d *sql.DB, runID int64) ([]ImageBenchItem, error) {
	rows, err := d.Query(`SELECT id, run_id, case_index, style, context, prompt, model, llm, seed, vote, settings, skipped, skip_reason, created_at
		FROM image_bench_items WHERE run_id = ? ORDER BY case_index`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ImageBenchItem
	for rows.Next() {
		var it ImageBenchItem
		if err := rows.Scan(&it.ID, &it.RunID, &it.CaseIndex, &it.Style, &it.Context, &it.Prompt, &it.Model, &it.LLM, &it.Seed, &it.Vote, &it.Settings, &it.Skipped, &it.SkipReason, &it.Created); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func GetImageBenchImage(d *sql.DB, itemID int64) ([]byte, error) {
	var img []byte
	err := d.QueryRow(`SELECT image FROM image_bench_items WHERE id = ? AND skipped = 0`, itemID).Scan(&img)
	return img, err
}

// VoteImageBenchItem records a vote once; false means the item was not an unrated item of this run.
func VoteImageBenchItem(d *sql.DB, runID, itemID int64, vote int) (bool, error) {
	res, err := d.Exec(`UPDATE image_bench_items SET vote = ? WHERE id = ? AND run_id = ? AND vote = 0 AND skipped = 0`, vote, itemID, runID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// DeleteImageBenchRun removes the run; its items go with it (foreign keys cascade).
func DeleteImageBenchRun(d *sql.DB, id int64) error {
	_, err := d.Exec(`DELETE FROM image_bench_runs WHERE id = ?`, id)
	return err
}
