package web

import (
	"os"
	"regexp"
	"testing"
)

func TestAppVersionMatchesInstallerTags(t *testing.T) {
	for _, installer := range []struct {
		file string
		tag  string
	}{
		{"linux_install.sh", `(?m)^AIVALON_TAG="([^"]+)"[ \t\r]*$`},
		{"windows_install.ps1", `(?m)^\$AivalonTag[ \t]*=[ \t]*'([^']+)'[ \t\r]*$`},
	} {
		t.Run(installer.file, func(t *testing.T) {
			body, err := os.ReadFile("../../scripts/" + installer.file)
			if err != nil {
				t.Fatal(err)
			}
			match := regexp.MustCompile(installer.tag).FindSubmatch(body)
			if match == nil {
				t.Fatal("installer tag assignment not found")
			}
			if got := string(match[1]); got != AppVersion {
				t.Errorf("installer tag = %q, want AppVersion %q", got, AppVersion)
			}
		})
	}
}
