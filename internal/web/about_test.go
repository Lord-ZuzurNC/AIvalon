package web

import (
	"os"
	"regexp"
	"testing"
)

// Release tags are "v" + SemVer 2.0.0 (regex from semver.org), e.g. v0.5.2-beta.1.
func TestAppVersionIsSemVer(t *testing.T) {
	semver := regexp.MustCompile(`^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)` +
		`(?:-((?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*)(?:\.(?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*))*))?` +
		`(?:\+([0-9a-zA-Z-]+(?:\.[0-9a-zA-Z-]+)*))?$`)
	if !semver.MatchString(AppVersion) {
		t.Errorf("AppVersion %q is not v+SemVer", AppVersion)
	}
	for _, bad := range []string{"v0.5.1b", "v0.4-beta-6", "0.5.2", "v0.5.02", "v0.5.2-beta.01"} {
		if semver.MatchString(bad) {
			t.Errorf("%q accepted as SemVer", bad)
		}
	}
}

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
