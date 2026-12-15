package prompt

import (
	"context"
	"log"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/llmclient"
)

type Reply struct {
	Raw, Content, FinishReason string
	GuardHit                   bool
	Tokens                     int
}

// StreamReply keeps chat and benchmarks on the same guard, retry and cleanup path.
// emit receives the full visible draft on every update, including retry resets.
func StreamReply(parent context.Context, profile db.BackendProfile, chatMessages []llmclient.Message, personaName, source string, emit func(string), onRepetition func()) (Reply, error) {
	var raw, content, finishReason string
	var hit bool
	var totalTokens int
	var err error
	const maxAttempts = 3
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		var full strings.Builder
		var tokens int
		var personaLabel, abortedPattern string
		ctx, cancel := context.WithCancel(parent)
		finishReason, tokens, err = llmclient.StreamChatWithUsage(ctx, profile, chatMessages, func(token string) {
			if personaLabel != "" {
				return // a buffered token can still arrive after cancellation
			}
			full.WriteString(token)
			if abortedPattern != "" {
				emit(full.String())
				return
			}
			kept, label := CutAtPersonaLine(full.String(), personaName)
			if label != "" {
				hit = true
				personaLabel = label
				raw = kept
				log.Printf("%s: cut reply at persona speaker label %q", source, label)
				cancel()
				emit(raw)
				return
			}
			emit(full.String())
			if pattern, repeats := RepeatedTailRun(LastRunes(full.String(), 600), RunawayPeriodMin, RunawayPeriodMax, RunawayMinRepeats); repeats > 0 {
				abortedPattern = pattern
				log.Printf("%s: aborting generation — tail repeated %q %dx in a row (context likely overflowed/corrupted)", source, pattern, repeats)
				cancel()
			}
		})
		cancel()
		if tokens == 0 {
			tokens = utf8.RuneCountInString(full.String()) / 4
		}
		totalTokens += tokens
		switch {
		case personaLabel != "":
			finishReason = "stop"
		case abortedPattern != "":
			finishReason = "repetition"
			raw = StripTrailingRepeats(full.String(), abortedPattern)
			onRepetition()
		case err != nil && parent.Err() == nil:
			return Reply{}, err
		default:
			raw = full.String()
		}

		content = strings.TrimSpace(StripLeadingLabel(raw, []string{"World", "Narrator"}))
		if personaLabel == "" || attempt == maxAttempts || parent.Err() != nil ||
			strings.ContainsFunc(content, func(r rune) bool { return !unicode.IsSpace(r) && !unicode.IsPunct(r) }) {
			break
		}
		emit("")
	}

	return Reply{raw, content, finishReason, hit, totalTokens}, nil
}
