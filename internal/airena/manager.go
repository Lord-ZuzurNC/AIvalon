package airena

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

var ErrBusy = errors.New("a benchmark is already running")

// The synchronous and background entry points share one model slot.
var slot sync.Mutex

type Request struct {
	Profile    db.BackendProfile
	Size       int
	Scenario   Scenario
	Template   string
	JudgeRunID int64
}

type Job struct {
	ID           int64
	Model, Title string
	Size         int
	Started      time.Time
	Judging      bool
	Progress
}

type queued struct {
	id int64
	d  *sql.DB
	Request
}

var active struct {
	sync.Mutex
	Job
	cancel       context.CancelFunc
	pending      []queued
	next, ticket int64
}

func (q Request) validate() error {
	if q.JudgeRunID != 0 {
		return nil
	}
	if q.Size <= 0 {
		return errors.New("context size must be positive")
	}
	return q.Scenario.Validate()
}

func Start(d *sql.DB, p db.BackendProfile, size int, s Scenario, template string) (int64, error) {
	q := Request{Profile: p, Size: size, Scenario: s, Template: template}
	if err := q.validate(); err != nil {
		return 0, err
	}
	active.Lock()
	defer active.Unlock()
	if !slot.TryLock() {
		return 0, ErrBusy
	}
	id, err := startLocked(queued{0, d, q})
	if err != nil {
		slot.Unlock()
	}
	return id, err
}

// Enqueue reserves the model slot until the FIFO drains. Pending requests and judges
// use negative tickets to distinguish them from persistent run IDs.
func Enqueue(d *sql.DB, jobs []Request) error {
	for _, q := range jobs {
		if err := q.validate(); err != nil {
			return err
		}
	}
	active.Lock()
	defer active.Unlock()
	if active.ID == 0 && len(jobs) > 0 {
		if !slot.TryLock() {
			return ErrBusy
		}
		active.next--
		if _, err := startLocked(queued{active.next, d, jobs[0]}); err != nil {
			slot.Unlock()
			return err
		}
		jobs = jobs[1:]
	}
	for _, q := range jobs {
		active.next--
		active.pending = append(active.pending, queued{active.next, d, q})
	}
	return nil
}

func Queue() (Job, []Job) {
	active.Lock()
	defer active.Unlock()
	var pending []Job
	for _, q := range active.pending {
		pending = append(pending, Job{ID: q.id, Judging: q.JudgeRunID != 0, Model: q.Profile.Model, Size: q.Size, Title: q.Scenario.Title})
	}
	return active.Job, pending
}

func startLocked(q queued) (int64, error) {
	d, p, size, s, template := q.d, q.Profile, q.Size, q.Scenario, q.Template
	if q.JudgeRunID != 0 {
		return startJudgeLocked(q)
	}
	id, err := db.CreateRun(d, db.Run{ScenarioID: s.ID, ScenarioTitle: s.Title, Language: s.Language, ProfileName: p.Name, Model: p.Model, ContextSize: size})
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	active.Job = Job{id, p.Model, s.Title, size, time.Now(), false, Progress{1, len(s.Turns)}}
	active.cancel, active.ticket = cancel, q.id
	go func() {
		defer cancel()
		result, err := play(ctx, p, size, s, template, func(progress Progress) {
			active.Lock()
			active.Progress = progress
			active.Unlock()
		}, func(r db.Reply) error {
			r.RunID = id
			return db.AddReply(d, r)
		})
		active.Lock()
		defer active.Unlock()
		status, message := "done", ""
		if ctx.Err() != nil {
			status = "cancelled"
		} else if err != nil {
			status, message = "failed", err.Error()
		}
		if err := db.FinishRun(d, id, status, message, result.Scores); err != nil {
			log.Printf("finishing benchmark %d: %v", id, err)
		}
		if status == "done" {
			go record(d, id)
		}
		advanceLocked()
	}()
	return id, nil
}

func Cancel(id int64) bool {
	active.Lock()
	defer active.Unlock()
	for i, q := range active.pending {
		if q.id == id {
			active.pending = slices.Delete(active.pending, i, i+1)
			return true
		}
	}
	if id == 0 || (active.ID != id && active.ticket != id) || active.cancel == nil {
		return false
	}
	active.cancel()
	return true
}

// Status reports live progress. Completed runs are available via db.GetRun.
func Status(id int64) (Progress, bool) {
	active.Lock()
	defer active.Unlock()
	if id == 0 || active.ID != id {
		return Progress{}, false
	}
	return active.Progress, true
}

func CancelAll() {
	active.Lock()
	defer active.Unlock()
	active.pending = nil
	if active.cancel != nil {
		active.cancel()
	}
}

func advanceLocked() {
	active.Job, active.cancel = Job{}, nil
	for len(active.pending) > 0 {
		next := active.pending[0]
		active.pending[0] = queued{}
		active.pending = active.pending[1:]
		if _, err := startLocked(next); err == nil {
			return
		} else {
			log.Printf("starting benchmark: %v", err)
		}
	}
	active.pending = nil
	slot.Unlock()
}

// Judges use queue tickets, never the ID of the saved run they grade.
func startJudgeLocked(q queued) (int64, error) {
	ctx, cancel := context.WithCancel(context.Background())
	active.Job = Job{ID: q.id, Model: q.Profile.Model, Title: q.Scenario.Title, Size: q.Size, Started: time.Now(), Judging: true, Progress: Progress{1, 1}}
	active.cancel, active.ticket = cancel, q.id
	go func() {
		defer cancel()
		r, err := db.GetRun(q.d, q.JudgeRunID)
		j := Judgement{Profile: q.Profile.Name, Model: q.Profile.Model}
		if err == nil && r.Status == "done" && !AlreadyJudged(r.Judge, q.Profile) {
			if q.Scenario.ID == "" {
				err = errors.New("scenario unavailable")
			} else {
				j.Grades, err = judge(ctx, q.Profile, q.Scenario, r.Replies)
			}
			if err != nil {
				j.Error = err.Error()
			}
			j.At = time.Now().UTC()
			if ctx.Err() == nil {
				err = db.SaveJudgement(q.d, r.ID, j)
				if err == nil {
					go record(q.d, r.ID)
				}
			}
		}
		if err != nil && ctx.Err() == nil {
			log.Printf("judging benchmark %d: %v", q.JudgeRunID, err)
		}
		active.Lock()
		defer active.Unlock()
		advanceLocked()
	}()
	return q.id, nil
}
