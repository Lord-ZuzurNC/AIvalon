package db

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestAppSettings(t *testing.T) {
	sqlDB, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer sqlDB.Close()

	// The migration seeds row id=1 on a fresh DB — a fresh install should
	// already have a usable default without the user doing anything.
	got, err := GetAppSettings(sqlDB)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.SystemPromptTemplate == "" {
		t.Fatal("expected a non-empty seeded default template")
	}
	if got.SystemPromptTemplate != DefaultSystemPromptTemplate {
		t.Fatal("seeded migration template and DefaultSystemPromptTemplate constant have drifted apart")
	}

	wantWhitelist := []string{"character-tavern.com", "aicharactercards.com", "charavault.net", "www.characterhub.org", "taverncard.com", "github.com", "chub.ai", "botbooru.com", "jannyai.com", "datacat.run", "pygmalion.chat", "server.pygmalion.chat", "assets.pygmalion.chat", "avatars.charhub.io", "api.chub.ai", "gateway.chub.ai", "raw.githubusercontent.com", "release-assets.githubusercontent.com", "media.githubusercontent.com", "gist.githubusercontent.com", "ct-cards.storage.character-tavern.com", "api.aicharactercards.com", "www.taverncard.com", "realm.risuai.net"}
	if strings.Join(got.PNGImportWhitelist, ",") != strings.Join(wantWhitelist, ",") {
		t.Fatalf("seeded whitelist = %q", got.PNGImportWhitelist)
	}
	if got.ContextBudgetChars != 24000 {
		t.Fatalf("seeded context budget = %d", got.ContextBudgetChars)
	}

	got.SystemPromptTemplate = "Custom template {{persona_name}}"
	if err := UpdateAppSettings(sqlDB, got); err != nil {
		t.Fatalf("Update: %v", err)
	}
	got, err = GetAppSettings(sqlDB)
	if err != nil {
		t.Fatalf("Get after update: %v", err)
	}
	if got.SystemPromptTemplate != "Custom template {{persona_name}}" {
		t.Fatalf("got %q", got.SystemPromptTemplate)
	}
}

func TestSplitHostList(t *testing.T) {
	got := SplitHostList("Example.com\r\n\n  b.org, c.net\nexample.com ")
	if strings.Join(got, "|") != "example.com|b.org|c.net" {
		t.Fatalf("got %q", got)
	}
}

func TestSystemPromptWithPersonaRule(t *testing.T) {
	for _, template := range []string{legacySystemPromptTemplate, DefaultSystemPromptTemplate, "Custom narrator instructions."} {
		got := SystemPromptWithPersonaRule(template)
		if !strings.HasSuffix(got, PersonaTurnInstruction) || strings.Count(got, PersonaTurnInstruction) != 1 {
			t.Errorf("expected exactly one final persona-turn instruction in %q", got)
		}
		if template == legacySystemPromptTemplate && got != DefaultSystemPromptTemplate {
			t.Errorf("legacy default did not upgrade: %q", got)
		}
	}
}
