package prompt

import (
	"strings"
	"unicode"
)

// CutAtPersonaLine returns the reply prefix and the matched speaker label.
// An empty label means the entire reply can be kept.
func CutAtPersonaLine(text, personaName string) (kept, label string) {
	personaName = strings.TrimSpace(personaName)
	var firstName string
	if words := strings.Fields(personaName); len(words) > 1 {
		letters := 0
		for _, r := range words[0] {
			if unicode.IsLetter(r) {
				letters++
			}
		}
		if letters >= 3 {
			firstName = words[0]
		}
	}

	for start := 0; start < len(text); {
		line := text[start:]
		end := strings.IndexAny(line, "\r\n")
		if end >= 0 {
			line = line[:end]
		}
		prefix, _, hasColon := strings.Cut(line, ":")
		if hasColon {
			prefix = strings.TrimSpace(prefix)
			unwrapped := strings.TrimLeft(prefix, "*_")
			if unwrapped != prefix {
				prefix = strings.TrimSpace(strings.TrimRight(unwrapped, "*_"))
			}
			if prefix != "" && (strings.EqualFold(prefix, personaName) || strings.EqualFold(prefix, firstName) ||
				strings.EqualFold(prefix, "You") || strings.EqualFold(prefix, "User") || strings.EqualFold(prefix, "{{user}}")) {
				return strings.TrimRightFunc(text[:start], unicode.IsSpace), prefix
			}
		}
		if end < 0 {
			break
		}
		start += end + 1
	}
	return text, ""
}
