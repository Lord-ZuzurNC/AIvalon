package web

import (
	"html"
	"strings"
)

// formatMessageContent strips action delimiters and styles quoted dialogue.
// All message text is escaped before it is written as HTML.
func formatMessageContent(content string) string {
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
	return out.String()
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
