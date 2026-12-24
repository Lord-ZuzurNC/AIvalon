package web

import (
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/a-h/templ"

	"github.com/Lord-ZuzurNC/AIvalon/internal/catalogue"
	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
)

// SettingsHandlers groups the Settings-page HTTP handlers; they all need the
// *sql.DB, so a small receiver is less repetition than threading it through
// every function signature.
type SettingsHandlers struct {
	DB           *sql.DB
	Catalogue    catalogue.Catalogue
	ModelsDir    string
	Reference    ReferenceResults
	ImageInstall *ImageInstallSettings
}

func (h SettingsHandlers) ModelCard(w http.ResponseWriter, r *http.Request) {
	model, quant := h.Catalogue.Match(r.URL.Query().Get("model"))
	render(w, r, modelCard(model, quant, false, nil))
}

func (h SettingsHandlers) List(w http.ResponseWriter, r *http.Request) {
	h.render(w, r, nil, nil, nil, "", false)
}

func (h SettingsHandlers) EditForm(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	profile, err := db.GetBackendProfile(h.DB, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	h.render(w, r, &profile, nil, nil, "", false)
}

func (h SettingsHandlers) Create(w http.ResponseWriter, r *http.Request) {
	if !savableBaseURL(r.FormValue("base_url")) {
		http.Error(w, i18n.T(r.Context(), "settings.base_url_invalid"), http.StatusBadRequest)
		return
	}
	p := profileFromForm(r, db.BackendProfile{Kind: "llm"})
	if _, err := db.CreateBackendProfile(h.DB, p); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

func (h SettingsHandlers) Update(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	// Load the existing row first so an empty "api_key" field in the
	// submitted form means "keep the current key", not "clear it" —
	// the form never shows the real key back (see backendProfileForm),
	// so a blank field is the normal, expected state on every edit
	// that isn't specifically changing the key.
	existing, err := db.GetBackendProfile(h.DB, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if !savableBaseURL(r.FormValue("base_url")) {
		http.Error(w, i18n.T(r.Context(), "settings.base_url_invalid"), http.StatusBadRequest)
		return
	}
	if storedKeyBlocked(existing, r) {
		http.Error(w, i18n.T(r.Context(), "settings.api_key_origin_changed"), http.StatusBadRequest)
		return
	}
	p := profileFromForm(r, existing)
	if err := db.UpdateBackendProfile(h.DB, p); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

// storedKeyBlocked: api_key was left blank, so the stored key would
// follow the profile to a new scheme/host/port. Never send it there.
func storedKeyBlocked(existing db.BackendProfile, r *http.Request) bool {
	return existing.APIKey != "" && r.FormValue("api_key") == "" &&
		!sameBackendOrigin(existing.BaseURL, r.FormValue("base_url"))
}

// savableBaseURL rejects non-http(s) schemes and embedded credentials.
// Blank stays allowed: ComfyUI image profiles have no base URL.
func savableBaseURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return true
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
}

// Hosts a profile may be tested on before it is saved.
const (
	loopbackIPv4 = "127.0.0.1"
	loopbackIPv6 = "::1"
	loopbackName = "localhost"
)

var loopbackTestPath = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)*/?$`)

// loopbackTestBase rebuilds an explicit loopback base URL from constant
// scheme and host, a numeric port and a plain path; ok is false otherwise.
func loopbackTestBase(u *url.URL) (string, bool) {
	var host, scheme string
	switch strings.ToLower(u.Hostname()) {
	case loopbackIPv4:
		host = loopbackIPv4
	case loopbackIPv6:
		host = loopbackIPv6
	case loopbackName:
		host = loopbackName
	default:
		return "", false
	}
	switch u.Scheme {
	case "http":
		scheme = "http"
	case "https":
		scheme = "https"
	default:
		return "", false
	}
	_, port, err := hostPort(u.String())
	if err != nil {
		return "", false
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return "", false
	}
	p := u.Path
	dotSegment := slices.ContainsFunc(strings.Split(p, "/"), func(s string) bool { return s == "." || s == ".." })
	if u.RawPath != "" || !loopbackTestPath.MatchString(p) || dotSegment {
		return "", false
	}
	return scheme + "://" + net.JoinHostPort(host, strconv.FormatUint(n, 10)) + "/" + strings.TrimPrefix(p, "/"), true
}

func (h SettingsHandlers) Delete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	if err := db.DeleteBackendProfile(h.DB, id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

// ProfilePing is the recurring healthcheck — a bare TCP dial to the
// profile's own host:port, re-polled every 5s by htmx
// (hx-trigger="load, every 5s" in settings.templ's list row) rather
// than a hand-rolled JS interval, since htmx is already the app's
// one SSE/polling dependency. Returns just the ●/● dot fragment, not
// a full page.
func (h SettingsHandlers) ProfilePing(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	profile, err := db.GetBackendProfile(h.DB, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	render(w, r, PingDot(pingBackend(profile.BaseURL) == nil))
}

// ProfileTest is the on-demand "Test" button inside the add/edit
// form. Unsaved URLs are only probed on explicit loopback servers;
// any other destination must be the URL already saved under the
// submitted id, and the probe then uses the stored value. A blank
// api_key falls back to the stored key, same "blank means keep it"
// rule Update already applies.
// All refusals answer 200, not 400: htmx does not swap 4xx bodies.
func (h SettingsHandlers) ProfileTest(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	model := r.FormValue("model")
	raw := strings.TrimSpace(r.FormValue("base_url"))
	u, err := backendProbeURL(raw, "")
	if err != nil {
		render(w, r, TestResult(err, nil, model))
		return
	}
	var existing *db.BackendProfile
	if id, err := strconv.ParseInt(r.FormValue("id"), 10, 64); err == nil {
		if p, err := db.GetBackendProfile(h.DB, id); err == nil {
			existing = &p
		}
	}
	profile := db.BackendProfile{Kind: r.FormValue("kind"), APIKey: r.FormValue("api_key")}
	if base, ok := loopbackTestBase(u); ok {
		profile.BaseURL = base
	} else if existing != nil && strings.TrimSpace(existing.BaseURL) == raw {
		profile.BaseURL = existing.BaseURL
	} else {
		render(w, r, TestResult(errors.New(i18n.T(r.Context(), "settings.test_save_first")), nil, model))
		return
	}
	if profile.APIKey == "" && existing != nil {
		if storedKeyBlocked(*existing, r) {
			render(w, r, TestResult(errors.New(i18n.T(r.Context(), "settings.api_key_origin_changed")), nil, model))
			return
		}
		profile.APIKey = existing.APIKey
	}
	models, err := testBackendConnection(profile)
	render(w, r, TestResult(err, models, model))
}

func (h SettingsHandlers) PersonaEditForm(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	persona, err := db.GetPersona(h.DB, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	h.render(w, r, nil, &persona, nil, "", false)
}

func (h SettingsHandlers) PersonaCreate(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)
	r.ParseMultipartForm(maxUploadSize)
	p := db.Persona{Name: r.FormValue("name"), Description: r.FormValue("description")}
	id, err := db.CreatePersona(h.DB, p)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := h.savePersonaImage(w, r, id); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

func (h SettingsHandlers) PersonaUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)
	r.ParseMultipartForm(maxUploadSize)
	p := db.Persona{ID: id, Name: r.FormValue("name"), Description: r.FormValue("description")}
	if err := db.UpdatePersona(h.DB, p); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := h.savePersonaImage(w, r, id); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

// savePersonaImage is a no-op (no error, no write) when the form's
// "image" field was left empty — see saveUploadedImage. One image per
// persona, like Lorebook's own single-cover pattern, not a gallery
// (Character's is the only multi-image case, since swapping between
// several portraits of the same AI-played character is the one place
// that's actually come up).
func (h SettingsHandlers) savePersonaImage(w http.ResponseWriter, r *http.Request, id int64) error {
	imagePath, err := saveUploadedImage(w, r, "image", "personas", id)
	if err != nil {
		return err
	}
	if imagePath == "" {
		return nil
	}
	return db.UpdatePersonaImagePath(h.DB, id, imagePath)
}

func (h SettingsHandlers) PersonaDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	persona, err := db.GetPersona(h.DB, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	sessions, err := db.ListSessionsUsingPersona(h.DB, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if len(sessions) > 0 && r.FormValue("confirm") != "1" {
		render(w, r, DeleteConfirmPage("settings", persona.Name, fmt.Sprintf("/settings/personas/%d/delete", id), "/settings", sessions))
		return
	}
	orphanedImages, err := db.DeletePersona(h.DB, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	removeUploadedFile(persona.ImagePath)
	for _, p := range orphanedImages {
		removeUploadedFile(p)
	}
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

func (h SettingsHandlers) SystemPromptUpdate(w http.ResponseWriter, r *http.Request) {
	h.updateAppSettings(w, r, "prompt", func(s *db.AppSettings) {
		s.SystemPromptTemplate = r.FormValue("system_prompt_template")
	})
}

func (h SettingsHandlers) SystemPromptReset(w http.ResponseWriter, r *http.Request) {
	if r.PostFormValue("confirm") != "1" {
		render(w, r, resetPromptConfirmPage())
		return
	}
	h.updateAppSettings(w, r, "prompt", func(s *db.AppSettings) {
		s.SystemPromptTemplate = db.DefaultSystemPromptTemplate
	})
}

func (h SettingsHandlers) ImportWhitelistUpdate(w http.ResponseWriter, r *http.Request) {
	h.updateAppSettings(w, r, "imports", func(s *db.AppSettings) {
		s.PNGImportWhitelist = db.SplitHostList(r.FormValue("png_import_whitelist"))
	})
}

func (h SettingsHandlers) ContextBudgetUpdate(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("context_budget_chars")))
	if err != nil || n < 0 {
		h.render(w, r, nil, nil, nil, "", true)
		return
	}
	h.updateAppSettings(w, r, "prompt", func(s *db.AppSettings) {
		s.ContextBudgetChars = n
	})
}

// UpdateAppSettings writes every column, so load the stored row before
// changing the field owned by this form.
func (h SettingsHandlers) updateAppSettings(w http.ResponseWriter, r *http.Request, tab string, change func(*db.AppSettings)) {
	s, err := db.GetAppSettings(h.DB)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	change(&s)
	if err := db.UpdateAppSettings(h.DB, s); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, settingsSavedURL(tab), http.StatusSeeOther)
}

func settingsTab(tab string) string {
	switch tab {
	case "persona", "prompt", "imports", "image", "image-presets":
		return tab
	default:
		return "profiles"
	}
}

func settingsSavedURL(tab string) string {
	return "/settings?tab=" + settingsTab(tab) + "&saved=1"
}

type settingsPageState struct {
	tab                  string
	saved, invalidBudget bool
	image                imageInstallView
}

// imageProfiles filters to backend profiles an image preset (or the
// in-chat generation dialog) can actually target — mirrors the
// llm-only filter ChatHandlers.List applies for the opposite case.
func imageProfiles(all []db.BackendProfile) []db.BackendProfile {
	out := make([]db.BackendProfile, 0, len(all))
	for _, p := range all {
		if p.Kind == "image" {
			out = append(out, p)
		}
	}
	return out
}

// render loads every list (all small) and renders the one Settings page
// with whichever form (if any) is being edited — same page, independent
// edit states. imagePresetErr is shown above the image preset form
// (non-empty only when re-rendering a rejected submit).
func (h SettingsHandlers) render(w http.ResponseWriter, r *http.Request, editingProfile *db.BackendProfile, editingPersona *db.Persona, editingImagePreset *db.ImagePreset, imagePresetErr string, invalidBudget bool) {
	profiles, err := db.ListBackendProfiles(h.DB)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	personas, err := db.ListPersonas(h.DB)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	imagePresets, err := db.ListImagePresets(h.DB)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	appSettings, err := db.GetAppSettings(h.DB)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	query := r.URL.Query()
	state := settingsPageState{tab: settingsTab(query.Get("tab")), saved: query.Get("saved") == "1"}
	state.image = h.imageInstallView("", query.Get("install") == "1")
	if invalidBudget {
		state = settingsPageState{tab: "prompt", invalidBudget: true}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
	}
	render(w, r, SettingsPage(profiles, editingProfile, personas, editingPersona, imagePresets, editingImagePreset, imagePresetErr, appSettings, state))
}

// profileFromForm reads the plain POST form fields shared by Create and
// Update. ID comes from the caller rather than the form (never attacker-
// or typo-controlled this way). Kind now comes from the form (the
// selector in backendProfileForm) — an empty/unrecognized value keeps
// whatever base.Kind already was (Create's "llm" default, or Update's
// existing persisted value) rather than silently resetting it.
func profileFromForm(r *http.Request, base db.BackendProfile) db.BackendProfile {
	r.ParseForm()
	base.Name = r.FormValue("name")
	if kind := r.FormValue("kind"); kind == "llm" || kind == "image" {
		base.Kind = kind
	}
	if base.Kind == "image" {
		if provider := r.FormValue("provider"); provider == "a1111" || provider == "comfyui" {
			base.Provider = provider
		}
	} else {
		base.Provider = ""
	}
	// An empty field means "leave the existing key alone" (Create's
	// base has no key yet, so this is a no-op there) — see Update's
	// comment for why the form is never pre-filled with the real key.
	// Update refuses a blank key on a new origin first (storedKeyBlocked).
	if apiKey := r.FormValue("api_key"); apiKey != "" {
		base.APIKey = apiKey
	}
	base.BaseURL = r.FormValue("base_url")
	base.Model = r.FormValue("model")
	base.ModelParams = map[string]float64{}
	for key, upper := range map[string]float64{"temperature": 2, "top_p": 1, "min_p": 1, "repeat_penalty": 2} {
		if v, err := strconv.ParseFloat(r.FormValue(key), 64); err == nil && v >= 0 && v <= upper {
			base.ModelParams[key] = v
		}
	}
	for key, lower := range map[string]int{"top_k": 0, "max_tokens": 1, "context_size": 512} {
		if v, err := strconv.Atoi(r.FormValue(key)); err == nil && v >= lower {
			base.ModelParams[key] = float64(v)
		}
	}
	return base
}

// render is the one place that turns a templ.Component into an HTTP
// response, so every page handler does it the same way.
func render(w http.ResponseWriter, r *http.Request, c templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := c.Render(r.Context(), w); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// LanguageCookie is the nav language switcher's cookie — see
// resolveRequestLanguage in cmd/aivalon/main.go, which reads it back
// on every request (checked before AppSettings.Language, see its own
// doc comment for why there are two sources).
const LanguageCookie = "aivalon-lang"

// LanguageUpdate is the nav language switcher's POST target
// (templates.templ's languageSwitcher) — sets the cookie (what
// resolveRequestLanguage checks first) AND AppSettings.Language
// (server-side source of truth, e.g. for the system prompt's
// language instruction, which has nothing to do with any one
// browser) before redirecting back to wherever the switcher was
// clicked from.
func (h SettingsHandlers) LanguageUpdate(w http.ResponseWriter, r *http.Request) {
	code := strings.ToLower(strings.TrimSpace(r.FormValue("lang")))
	if !i18n.Default().Has(code) {
		http.Error(w, "unknown language", http.StatusBadRequest)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     LanguageCookie,
		Value:    code,
		Path:     "/",
		MaxAge:   31536000,
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
	saved := false
	if settings, err := db.GetAppSettings(h.DB); err == nil {
		settings.Language = code
		saved = db.UpdateAppSettings(h.DB, settings) == nil
	}
	redirect := localRedirectPath(r.FormValue("redirect"))
	if target, err := url.Parse(redirect); saved && err == nil && target.Path == "/settings" {
		redirect = settingsSavedURL(target.Query().Get("tab"))
	}
	http.Redirect(w, r, redirect, http.StatusSeeOther)
}

// localRedirectPath is the open-redirect guard: raw comes back as a
// same-origin path plus query, rebuilt from its parsed parts, or "/".
// Browsers read "\" as "/" and drop tabs/newlines, so "/\evil.com" or
// "/\t/evil.com" would become scheme-relative "//evil.com"; reject
// those along with anything carrying a scheme, host or userinfo.
func localRedirectPath(raw string) string {
	if strings.ContainsRune(raw, '\\') || strings.ContainsFunc(raw, unicode.IsControl) {
		return "/"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || u.Opaque != "" ||
		!strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") || strings.ContainsRune(u.Path, '\\') {
		return "/"
	}
	return (&url.URL{Path: u.Path, RawPath: u.RawPath, RawQuery: u.RawQuery}).String()
}

func (h SettingsHandlers) ModelCatalogue(w http.ResponseWriter, r *http.Request) {
	profiles, err := db.ListBackendProfiles(h.DB)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// A non-nil empty slice means installed with no recognized suffix.
	installed := map[string][]string{}
	record := func(name string) {
		m, q := h.Catalogue.Match(name)
		if m == nil {
			return
		}
		if installed[m.ID] == nil {
			installed[m.ID] = []string{}
		}
		if q != "" && !slices.Contains(installed[m.ID], q) {
			installed[m.ID] = append(installed[m.ID], q)
		}
	}
	for _, p := range profiles {
		record(p.Model)
	}
	// The installer directory is optional for profile-only setups.
	files, _ := os.ReadDir(h.ModelsDir)
	for _, f := range files {
		if !f.IsDir() && strings.HasSuffix(strings.ToLower(f.Name()), ".gguf") {
			record(f.Name())
		}
	}

	query := r.URL.Query()
	limit, parseErr := strconv.ParseFloat(query.Get("vram"), 64)
	var tags []string
	var visible []*catalogue.Model
	for i := range h.Catalogue.Models {
		m := &h.Catalogue.Models[i]
		tags = append(tags, m.Tags...)
		if query.Has("installed") && installed[m.ID] == nil {
			continue
		}
		if len(query["tag"]) > 0 && !slices.ContainsFunc(m.Tags, func(tag string) bool { return slices.Contains(query["tag"], tag) }) {
			continue
		}
		if parseErr == nil && !slices.ContainsFunc(m.Quantizations, func(q catalogue.Quantization) bool { return q.VRAM <= limit }) {
			continue
		}
		slices.Sort(installed[m.ID])
		visible = append(visible, m)
	}
	slices.Sort(tags)
	render(w, r, modelCatalogue(visible, len(h.Catalogue.Models), installed, slices.Compact(tags), query))
}
