package web

import "net/http"

// AppVersion must match the installer tag in both install scripts each release.
const AppVersion = "v0.3-beta-10"

// RepoURL and License back AboutPage's disclosure — kept as named
// constants (not inlined in the templ) so they're easy to find if
// either ever changes.
const (
	RepoURL = "https://github.com/Lord-ZuzurNC/AIvalon"
	License = "GNU Affero General Public License v3.0 (AGPL-3.0)"
)

// About serves the "About" page linked from the sidebar footer — pure
// static content, no DB access needed.
func About(w http.ResponseWriter, r *http.Request) {
	render(w, r, AboutPage())
}
