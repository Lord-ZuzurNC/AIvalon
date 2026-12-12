package web

import (
	"context"
	"html"
	"regexp"
	"strings"
	"unicode"

	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
)

// voiceLabel matches a short "Name: " at the start of a line when an action
// or a quote follows, the convention the system prompt asks the model to use
// in group and game-master replies. Sentence punctuation keeps narration out.
var voiceLabel = regexp.MustCompile(`(^|<br>)([^<>:.!?]{1,40}?): (<span class="action">|<strong class="dialogue">)`)

// formatMessageContent strips action delimiters and styles quoted dialogue.
// All message text is escaped before it is written as HTML.
func formatMessageContent(ctx context.Context, content string) string {
	var out strings.Builder
	for _, seg := range splitActionSegments(content) {
		if seg.isAction {
			out.WriteString(`<span class="action">`)
			out.WriteString(escapeForHTML(seg.text))
			out.WriteString(`</span>`)
		} else {
			out.WriteString(formatDialogue(seg.text))
		}
	}
	return voiceLabel.ReplaceAllStringFunc(out.String(), func(m string) string {
		g := voiceLabel.FindStringSubmatch(m)
		if !looksLikeName(g[2]) {
			return m
		}
		return g[1] + `<strong class="message-voice">` + i18n.T(ctx, "chat.speaker_label", "name", g[2]) + `</strong> ` + g[3]
	})
}

// looksLikeName keeps "She said it twice:" out while letting "Veyra" and
// "Old Tam the innkeeper" through: at least half the words are capitalised.
func looksLikeName(label string) bool {
	words := strings.Fields(label)
	caps := 0
	for _, w := range words {
		if r := []rune(w)[0]; unicode.IsUpper(r) {
			caps++
		}
	}
	return len(words) > 0 && len(words) <= 5 && caps*2 >= len(words)
}

type contentSegment struct {
	text     string
	isAction bool
}

// splitActionSegments splits on *asterisks*, same graceful-degradation
// rule as before: an unbalanced trailing asterisk just runs to the end of
// the string as one action segment rather than erroring.
func splitActionSegments(content string) []contentSegment {
	var segs []contentSegment
	var seg strings.Builder
	inAction := false
	flush := func() {
		if seg.Len() > 0 {
			segs = append(segs, contentSegment{text: seg.String(), isAction: inAction})
			seg.Reset()
		}
	}
	for _, r := range content {
		if r == '*' {
			flush()
			inAction = !inAction
			continue
		}
		seg.WriteRune(r)
	}
	flush()
	return segs
}

// formatDialogue keeps the delimiters and styles an open quote through
// the end of the segment while its closing mark is missing.
func formatDialogue(text string) string {
	var out strings.Builder
	var closing rune
	start := 0
	for i, r := range text {
		if closing != 0 {
			if r == closing {
				end := i + len(string(r))
				out.WriteString(escapeForHTML(text[start:end]))
				out.WriteString(`</strong>`)
				start, closing = end, 0
			}
			continue
		}
		switch r {
		case '"':
			closing = '"'
		case '“':
			closing = '”'
		case '«':
			closing = '»'
		default:
			continue
		}
		out.WriteString(escapeForHTML(text[start:i]))
		out.WriteString(`<strong class="dialogue">`)
		start = i
	}
	out.WriteString(escapeForHTML(text[start:]))
	if closing != 0 {
		out.WriteString(`</strong>`)
	}
	return out.String()
}

func escapeForHTML(s string) string {
	return strings.ReplaceAll(html.EscapeString(s), "\n", "<br>")
}
