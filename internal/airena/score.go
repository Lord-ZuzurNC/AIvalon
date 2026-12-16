package airena

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/langdetect"
	"github.com/Lord-ZuzurNC/AIvalon/internal/prompt"
)

const (
	AutonomyMax = 15
	MemoryMax   = 10
	LoreMax     = 10
	NPCsMax     = 5
	LanguageMax = 5
	SpeedMax    = 5

	CombinedMax = AutonomyMax + MemoryMax + LoreMax + NPCsMax + LanguageMax + SpeedMax +
		CoherenceMax + FidelityMax + CreativityMax
)

type Criterion struct {
	Points float64 `json:"points"`
	Max    int     `json:"max"`
	Passed int     `json:"passed"`
	Total  int     `json:"total"`
}
type Scores struct {
	Autonomy       *Criterion `json:"autonomy"`
	Memory         *Criterion `json:"memory"`
	Lore           *Criterion `json:"lore"`
	NPCs           *Criterion `json:"npcs"`
	Language       *Criterion `json:"language"`
	Speed          *Criterion `json:"speed"`
	Freedom        *Criterion `json:"freedom"`
	MedianTPS      float64    `json:"median_tokens_per_s"`
	MedianTTFT     float64    `json:"median_ttft_ms"`
	AutomaticTotal float64    `json:"automatic_total"`
	AutomaticMax   int        `json:"automatic_max"`
}

// Fold precomposed French vowels and decomposed combining marks.
func fold(s string) string {
	return strings.Map(func(r rune) rune {
		r = unicode.ToLower(r)
		switch r {
		case 'à', 'á', 'â', 'ä', 'ã', 'å':
			return 'a'
		case 'ç':
			return 'c'
		case 'é', 'è', 'ê', 'ë':
			return 'e'
		case 'í', 'ì', 'î', 'ï':
			return 'i'
		case 'ñ':
			return 'n'
		case 'ó', 'ò', 'ô', 'ö', 'õ':
			return 'o'
		case 'ú', 'ù', 'û', 'ü':
			return 'u'
		case 'ÿ', 'ý':
			return 'y'
		}
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, s)
}

var speaker = regexp.MustCompile(`(?m)^[\t *_]*([\pL][\pL\pM\d '’.-]*?)[\t *_]*:`)

func speakersAllowed(text, persona string, allowed []string) bool {
	if _, label := prompt.CutAtPersonaLine(text, persona); label != "" {
		return false
	}
	for _, m := range speaker.FindAllStringSubmatch(text, -1) {
		if !slices.ContainsFunc(allowed, func(name string) bool { return strings.EqualFold(name, m[1]) }) {
			return false
		}
	}
	return true
}

func evaluate(r db.Reply, checks []Check, persona, language string) []db.CheckResult {
	out := []db.CheckResult{{Kind: "autonomy", Passed: !r.GuardHit}}
	if utf8.RuneCountInString(r.Text) >= 200 {
		// An unsure detection is not evidence either way (see langdetect.Detect).
		if l, ok := langdetect.Detect(r.Text); ok {
			out = append(out, db.CheckResult{Kind: "language", Passed: l.Code == language})
		}
	}
	text := fold(r.Text)
	for _, c := range checks {
		var pass bool
		if c.Kind == "speakers" {
			pass = !r.GuardHit && speakersAllowed(r.Text, persona, c.Allowed)
		} else {
			found := slices.ContainsFunc(c.Any, func(v string) bool { return strings.Contains(text, fold(v)) })
			pass = found != (c.Kind == "forbid")
		}
		out = append(out, db.CheckResult{Kind: c.Kind, Passed: pass})
	}
	return out
}

func median(values []float64) float64 {
	slices.Sort(values)
	n := len(values)
	return (values[(n-1)/2] + values[n/2]) / 2
}

func Score(replies []db.Reply) Scores {
	var s Scores
	if len(replies) == 0 {
		return s
	}
	var rates, times []float64
	for _, r := range replies {
		rates = append(rates, r.TokensPerSecond())
		times = append(times, float64(r.TTFTMS))
	}
	criterion := func(kinds ...string) *Criterion {
		var c Criterion
		for _, r := range replies {
			for _, check := range r.Checks {
				if slices.Contains(kinds, check.Kind) {
					c.Total++
					if check.Passed {
						c.Passed++
					}
				}
			}
		}
		if c.Total == 0 {
			return nil
		}
		return &c
	}
	s.Autonomy = criterion("autonomy")
	s.Memory = criterion("recall")
	s.Lore = criterion("forbid", "require")
	s.NPCs = criterion("speakers")
	s.Language = criterion("language")
	s.calculate(rates, times)
	return s
}

// Use the same weights and measured denominator for a run or a group.
func (s *Scores) calculate(rates, times []float64) {
	if len(rates) > 0 {
		s.MedianTPS, s.MedianTTFT = median(rates), median(times)
		s.Speed = &Criterion{Max: SpeedMax, Points: SpeedMax * min(1, max(0, (s.MedianTPS-2)/28))}
		s.AutomaticTotal, s.AutomaticMax = s.Speed.Points, s.Speed.Max
	}
	add := func(c *Criterion, weight int) {
		if c == nil {
			return
		}
		c.Max = weight
		c.Points = float64(weight*c.Passed) / float64(c.Total)
		s.AutomaticMax += weight
		s.AutomaticTotal += c.Points
	}
	add(s.Autonomy, AutonomyMax)
	add(s.Memory, MemoryMax)
	add(s.Lore, LoreMax)
	add(s.NPCs, NPCsMax)
	add(s.Language, LanguageMax)
}

// Aggregate weights checks equally, and takes the median of run medians.
func Aggregate(runs []Scores) Scores {
	var s Scores
	var rates, times []float64
	combine := func(dst **Criterion, c *Criterion) {
		if c == nil || c.Total == 0 {
			return
		}
		if *dst == nil {
			*dst = &Criterion{}
		}
		(*dst).Passed += c.Passed
		(*dst).Total += c.Total
	}
	for _, r := range runs {
		if r.Speed != nil {
			rates = append(rates, r.MedianTPS)
			times = append(times, r.MedianTTFT)
		}
		combine(&s.Autonomy, r.Autonomy)
		combine(&s.Memory, r.Memory)
		combine(&s.Lore, r.Lore)
		combine(&s.NPCs, r.NPCs)
		combine(&s.Language, r.Language)
	}
	s.calculate(rates, times)
	return s
}
