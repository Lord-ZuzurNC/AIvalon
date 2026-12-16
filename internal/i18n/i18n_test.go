package i18n

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func TestShippedCatalogsMatch(t *testing.T) {
	load := func(lang string) map[string]string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "i18n", lang+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var catalog map[string]string
		if err := json.Unmarshal(data, &catalog); err != nil {
			t.Fatal(err)
		}
		return catalog
	}
	named := regexp.MustCompile(`\{\{[a-zA-Z0-9_]+\}\}`)
	positional := regexp.MustCompile(`%(\[[0-9]+\])?[-+#0]*[0-9]*(\.[0-9]+)?[a-zA-Z]`)
	placeholders := func(value string) map[string]int {
		counts := make(map[string]int)
		for _, name := range named.FindAllString(value, -1) {
			counts[name]++
		}
		return counts
	}

	en, fr := load("en"), load("fr")
	for key, english := range en {
		french, ok := fr[key]
		if !ok {
			t.Errorf("%s is missing from fr.json", key)
			continue
		}
		a, b := placeholders(english), placeholders(french)
		if !maps.Equal(a, b) {
			t.Errorf("%s placeholder mismatch: en %v, fr %v", key, a, b)
		}
		if positional.MatchString(english) || positional.MatchString(french) {
			t.Errorf("%s uses positional formatting", key)
		}
	}
	for key := range fr {
		if _, ok := en[key]; !ok {
			t.Errorf("%s is missing from en.json", key)
		}
	}
}
