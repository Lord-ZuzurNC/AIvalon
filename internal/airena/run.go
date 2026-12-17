package airena

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/gpulock"
	"github.com/Lord-ZuzurNC/AIvalon/internal/prompt"
)

type Progress struct{ Turn, Total int }
type Result struct {
	Replies []db.Reply
	Scores  Scores
}

// Run loads a scenario by ID from ScenarioDir and plays it synchronously.
// Progress uses one-based turns. Start uses the same engine with persistence.
func Run(ctx context.Context, profile db.BackendProfile, contextSize int, scenario, systemPromptTemplate string, onProgress func(Progress)) (Result, error) {
	if !slot.TryLock() {
		return Result{}, ErrBusy
	}
	defer slot.Unlock()
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if contextSize <= 0 {
		return Result{}, errors.New("context size must be positive")
	}
	scenarios, err := LoadScenarios(ScenarioDir)
	for _, s := range scenarios {
		if s.ID == scenario {
			return play(ctx, profile, contextSize, s, systemPromptTemplate, onProgress, nil)
		}
	}
	return Result{}, errors.Join(fmt.Errorf("unknown scenario %q", scenario), err)
}

func play(ctx context.Context, profile db.BackendProfile, contextSize int, s Scenario, template string, onProgress func(Progress), save func(db.Reply) error) (result Result, err error) {
	if db.IsBundledLlama(profile) {
		release, err := gpulock.Shared(ctx)
		if err != nil {
			return Result{}, err
		}
		defer release()
	}
	if template == "" {
		template = db.DefaultSystemPromptTemplate
	}
	params := map[string]float64{}
	maps.Copy(params, profile.ModelParams)
	params["context_size"] = float64(contextSize)
	profile.ModelParams = params
	budget := prompt.ModelContextBudget(params, 0)
	persona := db.Persona{Name: s.Persona.Name, Description: s.Persona.Description}
	var cards []db.CharacterCard
	var opening []string
	for _, c := range s.Characters {
		cards = append(cards, db.CharacterCard{Name: c.Name, Description: c.Description, Personality: c.Personality, Scenario: c.Scenario, FirstMessage: c.FirstMessage})
		opening = append(opening, prompt.SubstituteCardMacros(c.FirstMessage, persona.Name, c.Name))
	}
	history := []db.ChatMessage{{Role: "narrator", Content: strings.Join(opening, "\n\n")}}
	var entries []db.LorebookEntry
	if s.World != nil {
		for _, e := range s.World.Entries {
			strategy := "selective"
			if e.Constant {
				strategy = "constant"
			}
			entries = append(entries, db.LorebookEntry{Enabled: true, Probability: 100, TriggerStrategy: strategy, Keys: e.Keys, Content: e.Content})
		}
	}
	defer func() { result.Scores = Score(result.Replies) }()
	for i, t := range s.Turns {
		if err = ctx.Err(); err != nil {
			return result, err
		}
		if onProgress != nil {
			onProgress(Progress{i + 1, len(s.Turns)})
		}
		history = append(history, db.ChatMessage{Role: "user", Content: t.User})
		const scanDepth = 4 // default for newly created lorebooks
		lore := prompt.ResolveLorebookContent(entries, history, scanDepth, budget, prompt.DefaultProbabilityRoll)
		messages, _, _ := prompt.BuildNarratorMessages(template, persona, cards, lore, "", db.GameState{}, history, budget, s.Language)
		messages = prompt.AlternateRoles(messages)
		start := time.Now()
		var first time.Time
		reply, err := prompt.StreamReply(ctx, profile, messages, persona.Name, "airena "+s.ID, func(string) {
			if first.IsZero() {
				first = time.Now()
			}
		}, func() {})
		elapsed := time.Since(start)
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if err != nil {
			return result, fmt.Errorf("turn %d: %w", i+1, err)
		}
		if reply.Content == "" && !reply.GuardHit && reply.FinishReason != "repetition" {
			return result, fmt.Errorf("turn %d: backend returned an empty reply", i+1)
		}
		r := db.Reply{Turn: i + 1, Text: reply.Content, TTFTMS: first.Sub(start).Milliseconds(), TotalMS: elapsed.Milliseconds(), Tokens: reply.Tokens, GuardHit: reply.GuardHit, FinishReason: reply.FinishReason}
		r.Checks = evaluate(r, t.Checks, persona.Name, s.Language)
		if save != nil {
			if err := save(r); err != nil {
				return result, err
			}
		}
		result.Replies = append(result.Replies, r)
		history = append(history, db.ChatMessage{Role: "narrator", Content: r.Text})
	}
	return result, nil
}
