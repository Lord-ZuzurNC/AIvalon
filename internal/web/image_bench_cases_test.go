package web

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestBenchCasesSeries(t *testing.T) {
	adultAge := regexp.MustCompile(`\b(thirties|forties|fifties|sixties)\b`)
	minorHint := regexp.MustCompile(`(?i)\b(teen\w*|young|youth\w*|girl\w*|boy\w*|child\w*|kid\w*|loli\w*|school\w*|petite|underage)\b`)
	want := map[string][]string{
		"sfw":  {"anime", "photo", "oil", "cyberpunk", "scifi", "fantasy", "watercolor", "noir"},
		"nsfw": {"anime", "charcoal", "oil", "cyberpunk", "scifi", "fantasy", "watercolor", "noir"},
	}
	for series, styles := range want {
		cases := benchCases(series)
		var got []string
		for _, c := range cases {
			got = append(got, c.Style)
			text := c.Context + " " + c.Suffix
			if c.Context == "" || c.Suffix == "" || len(c.Context) > 300 {
				t.Errorf("%s/%s: empty field or context too long", series, c.Style)
			}
			for _, r := range text {
				if r > 127 {
					t.Errorf("%s/%s: non-ASCII %q, want English prompt", series, c.Style, r)
					break
				}
			}
			if !adultAge.MatchString(c.Context) {
				t.Errorf("%s/%s: context lacks an explicit age of 30+", series, c.Style)
			}
			if m := minorHint.FindString(text); m != "" {
				t.Errorf("%s/%s: forbidden word %q", series, c.Style, m)
			}
			if series == "nsfw" {
				if !strings.Contains(c.Suffix, "non-photorealistic") || strings.Contains(strings.ReplaceAll(text, "non-photorealistic", ""), "photo") {
					t.Errorf("nsfw/%s: suffix must be strictly non-photorealistic", c.Style)
				}
			} else if strings.Contains(strings.ToLower(text), "nud") {
				t.Errorf("sfw/%s: contains nudity", c.Style)
			}
		}
		if !slices.Equal(got, styles) {
			t.Errorf("%s styles = %v, want %v", series, got, styles)
		}
	}
	if benchCases("other") != nil {
		t.Error("unknown series should return nil")
	}
	c := benchCases("sfw")
	c[0].Context = "changed"
	if benchCases("sfw")[0].Context == "changed" {
		t.Error("benchCases must return a copy")
	}
}
