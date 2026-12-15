package db

import (
	"database/sql"
	"encoding/json"
	"time"
)

type Run struct {
	ID                                                      int64
	ScenarioID, ScenarioTitle, Language, ProfileName, Model string
	ContextSize                                             int
	StartedAt                                               time.Time
	FinishedAt                                              *time.Time
	Status, Error                                           string
	Scores, Judge                                           string
	Replies                                                 []Reply
}

type CheckResult struct {
	Kind   string `json:"kind"`
	Passed bool   `json:"passed"`
}

type Reply struct {
	ID, RunID       int64
	Turn            int
	Text            string
	TTFTMS, TotalMS int64
	Tokens          int
	FinishReason    string
	GuardHit        bool
	Checks          []CheckResult
}

// TokensPerSecond uses wall time including prompt processing.
func (r Reply) TokensPerSecond() float64 {
	return float64(r.Tokens) * 1000 / float64(max(1, r.TotalMS))
}

func CreateRun(d *sql.DB, r Run) (int64, error) {
	res, err := d.Exec(`INSERT INTO airena_runs (scenario_id,scenario_title,language,profile_name,model,context_size) VALUES (?,?,?,?,?,?)`, r.ScenarioID, r.ScenarioTitle, r.Language, r.ProfileName, r.Model, r.ContextSize)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func AddReply(d *sql.DB, r Reply) error {
	checks, err := json.Marshal(r.Checks)
	if err != nil {
		return err
	}
	_, err = d.Exec(`INSERT INTO airena_replies (run_id,turn,text,ttft_ms,total_ms,tokens,finish_reason,guard_hit,checks) VALUES (?,?,?,?,?,?,?,?,?)`, r.RunID, r.Turn, r.Text, r.TTFTMS, r.TotalMS, r.Tokens, r.FinishReason, r.GuardHit, string(checks))
	return err
}

func FinishRun(d *sql.DB, id int64, status, message string, scores any) error {
	data, err := json.Marshal(scores)
	if err != nil {
		return err
	}
	_, err = d.Exec(`UPDATE airena_runs SET finished_at=CURRENT_TIMESTAMP,status=?,error=?,scores=? WHERE id=? AND status='running'`, status, message, string(data), id)
	return err
}

const runQuery = `SELECT id,scenario_id,scenario_title,language,profile_name,model,context_size,started_at,finished_at,status,error,scores,judge FROM airena_runs`

func scanRun(row interface{ Scan(...any) error }) (Run, error) {
	var r Run
	err := row.Scan(&r.ID, &r.ScenarioID, &r.ScenarioTitle, &r.Language, &r.ProfileName, &r.Model, &r.ContextSize, &r.StartedAt, &r.FinishedAt, &r.Status, &r.Error, &r.Scores, &r.Judge)
	return r, err
}

func ListRuns(d *sql.DB) ([]Run, error) {
	rows, err := d.Query(runQuery + " ORDER BY id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var runs []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, r)
	}
	return runs, rows.Err()
}

func GetRun(d *sql.DB, id int64) (Run, error) {
	r, err := scanRun(d.QueryRow(runQuery+" WHERE id=?", id))
	if err != nil {
		return r, err
	}
	rows, err := d.Query(`SELECT id,turn,text,ttft_ms,total_ms,tokens,finish_reason,guard_hit,checks FROM airena_replies WHERE run_id=? ORDER BY turn`, id)
	if err != nil {
		return r, err
	}
	defer rows.Close()
	for rows.Next() {
		a := Reply{RunID: id}
		var checks string
		if err := rows.Scan(&a.ID, &a.Turn, &a.Text, &a.TTFTMS, &a.TotalMS, &a.Tokens, &a.FinishReason, &a.GuardHit, &checks); err != nil {
			return r, err
		}
		if err := json.Unmarshal([]byte(checks), &a.Checks); err != nil {
			return r, err
		}
		r.Replies = append(r.Replies, a)
	}
	return r, rows.Err()
}

func DeleteRun(d *sql.DB, id int64) error {
	_, err := d.Exec("DELETE FROM airena_runs WHERE id=? AND status!='running'", id)
	return err
}

func SaveJudgement(d *sql.DB, id int64, judgement any) error {
	data, err := json.Marshal(judgement)
	if err != nil {
		return err
	}
	_, err = d.Exec(`UPDATE airena_runs SET judge=? WHERE id=? AND status='done'`, string(data), id)
	return err
}
