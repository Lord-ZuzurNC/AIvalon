package web

import "net/http"

// AppVersion must match the installer tag in both install scripts each release.
const AppVersion = "v0.5.2-beta.1"

// RepoURL is the source link on the About page.
const RepoURL = "https://github.com/Lord-ZuzurNC/AIvalon"

// About serves the "About" page linked from the sidebar footer — pure
// static content, no DB access needed.
func About(w http.ResponseWriter, r *http.Request) {
	render(w, r, AboutPage())
}
