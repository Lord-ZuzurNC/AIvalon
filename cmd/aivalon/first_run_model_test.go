package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

func TestOpenDBFirstRunModel(t *testing.T) {
	const seeded = "Qwen2.5-3B-Instruct-Q4_K_M"
	for _, tc := range []struct {
		name       string
		existingDB bool
		gguf       string // "" = absent
		noModels   bool
		want       string
	}{
		{"fresh with gguf", false, "data", false, firstRunModel},
		{"fresh without gguf", false, "", false, seeded},
		{"fresh with empty gguf", false, "\x00", false, seeded},
		{"fresh without models dir", false, "data", true, seeded},
		{"existing db with gguf", true, "data", false, seeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "aivalon.db")
			models := filepath.Join(dir, "models")
			if err := os.Mkdir(models, 0o700); err != nil {
				t.Fatal(err)
			}
			if tc.existingDB {
				old, err := db.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				old.Close()
			}
			if tc.gguf != "" {
				data := []byte(tc.gguf)
				if tc.gguf == "\x00" {
					data = nil
				}
				if err := os.WriteFile(filepath.Join(models, firstRunModel+".gguf"), data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.noModels {
				models = ""
			}
			sqlDB, err := openDB(path, models)
			if err != nil {
				t.Fatal(err)
			}
			defer sqlDB.Close()
			var got string
			if err := sqlDB.QueryRow(`SELECT model FROM backend_profiles WHERE name = ?`, db.BundledLlamaProfileName).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("model = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestOpenDBFirstRunKeepsEditedProfile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "aivalon.db")
	if err := os.WriteFile(filepath.Join(dir, firstRunModel+".gguf"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Reopening the same file later must never rewrite a user's choice.
	sqlDB, err := openDB(path, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`UPDATE backend_profiles SET model = 'Qwen2.5-3B-Instruct-Q4_K_M' WHERE name = ?`, db.BundledLlamaProfileName); err != nil {
		t.Fatal(err)
	}
	sqlDB.Close()
	sqlDB, err = openDB(path, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	var got string
	if err := sqlDB.QueryRow(`SELECT model FROM backend_profiles WHERE name = ?`, db.BundledLlamaProfileName).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "Qwen2.5-3B-Instruct-Q4_K_M" {
		t.Errorf("existing database rewritten to %q", got)
	}
}
