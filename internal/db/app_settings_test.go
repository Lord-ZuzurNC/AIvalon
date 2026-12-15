package db

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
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

func TestSystemPromptWithExistingPersonaRule(t *testing.T) {
	oldPlaceholders := strings.NewReplacer("{{user}}", "{{persona_name}}", "{{user_description}}", "{{persona_description}}")
	for _, rule := range []string{PersonaTurnInstruction, oldPlaceholders.Replace(PersonaTurnInstruction)} {
		template := "Custom narrator instructions.\n\n" + rule + "\n\n" + "Custom ending."
		if got := SystemPromptWithPersonaRule(template); got != template {
			t.Errorf("appended a rule that was already present: %q", got)
		}
	}
	if got := SystemPromptWithPersonaRule(oldPlaceholders.Replace(legacySystemPromptTemplate)); got != DefaultSystemPromptTemplate {
		t.Errorf("old default did not upgrade: %q", got)
	}
}

func TestSystemPromptPlaceholderMigration(t *testing.T) {
	sqlDB, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()

	const oldTemplate = "Cast: {{characters}}. Player: {{persona_name}} ({{persona_description}})."
	const newTemplate = "Cast: {{characters}}. Player: {{user}} ({{user_description}})."
	if err := goose.DownTo(sqlDB, "migrations", 23); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec("UPDATE app_settings SET system_prompt_template = ?", oldTemplate); err != nil {
		t.Fatal(err)
	}
	checkTemplate := func(want string) {
		t.Helper()
		var got string
		if err := sqlDB.QueryRow("SELECT system_prompt_template FROM app_settings WHERE id = 1").Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("stored template = %q, want %q", got, want)
		}
	}
	if err := goose.UpTo(sqlDB, "migrations", 24); err != nil {
		t.Fatal(err)
	}
	checkTemplate(newTemplate)
	if err := goose.DownTo(sqlDB, "migrations", 23); err != nil {
		t.Fatal(err)
	}
	checkTemplate(oldTemplate)
}

func TestSummaryMigration(t *testing.T) {
	sqlDB, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	if settings, err := GetAppSettings(sqlDB); err != nil || !strings.Contains(settings.SystemPromptTemplate, "{{game_state}}") {
		t.Fatal(settings, err)
	}
	for _, prompt := range []string{"custom", "custom {{summary}} here", "custom {{GAME_STATE}} here"} {
		if err := goose.DownTo(sqlDB, "migrations", 27); err != nil {
			t.Fatal(err)
		}
		if _, err := sqlDB.Exec("UPDATE app_settings SET system_prompt_template = ?", prompt); err != nil {
			t.Fatal(err)
		}
		if err := goose.Up(sqlDB, "migrations"); err != nil {
			t.Fatal(err)
		}
		settings, err := GetAppSettings(sqlDB)
		if !strings.Contains(prompt, "{{summary}}") {
			prompt += "\n\n{{summary}}"
		}
		if !strings.Contains(strings.ToLower(prompt), "{{game_state}}") {
			prompt += "\n\n{{game_state}}"
		}
		if err != nil || settings.SystemPromptTemplate != prompt {
			t.Fatalf("got %q, %v", settings.SystemPromptTemplate, err)
		}
	}
}
