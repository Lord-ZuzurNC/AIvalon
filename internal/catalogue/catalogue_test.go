package catalogue

import (
	"os"
	"testing"
)

const file = "../../web/static/models/catalogue.json"

func TestLoad(t *testing.T) {
	c, err := Load(file)
	if err != nil || len(c.Models) != 4 {
		t.Fatalf("catalogue: %v, %v", c, err)
	}
	path := t.TempDir() + "/catalogue.json"
	for _, data := range []string{"", "{", `{"version":1,"models":[{}]}`} {
		if data != "" {
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := Load(path); err == nil {
			t.Errorf("accepted %q", data)
		}
	}
}

func TestMatch(t *testing.T) {
	c, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, id, quant string }{
		{"Rocinante-X-12B-v1b-Q4_K_M.gguf", "rocinante-x-12b-v1", "Q4_K_M"},
		{"Rocinante-X-12B-v1b-Q5_K_M", "rocinante-x-12b-v1", "Q5_K_M"},
		{"Llama-3.1-8B-Stheno-v3.4-Q6_K.gguf", "stheno-3.4-8b", "Q6_K"},
		{"Qwen2.5-3B-Instruct-Q4_K_M.gguf", "qwen2.5-3b-instruct", "Q4_K_M"},
		{"qwen2.5-3b-instruct-q5_k_m.gguf", "qwen2.5-3b-instruct", "Q5_K_M"},
		{"models/Cydonia-24B-v4.1-IQ3_XXS.GGUF", "cydonia-24b-v4.1", "IQ3_XXS"},
		{"Rocinante X 12B v1", "rocinante-x-12b-v1", ""},
		{"unknown.gguf", "", ""},
	} {
		m, q := c.Match(tc.name)
		id := ""
		if m != nil {
			id = m.ID
		}
		if id != tc.id || q != tc.quant {
			t.Errorf("%s: got %q %q", tc.name, id, q)
		}
	}
}
