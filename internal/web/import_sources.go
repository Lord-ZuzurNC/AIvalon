package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

const (
	importCharacter = "character"
	importLorebook  = "lorebook"
	chubLorebookAPI = "https://api.chub.ai/api/lorebooks/"
)

const (
	importSlug = `[A-Za-z0-9_.-]+`
	importUUID = `[a-fA-F0-9]{8}(?:-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12}`
	importID   = `[0-9]+`
)

type importSource struct {
	name, kind, download string
	hosts                []string
	bare, page           *regexp.Regexp // The first capture in each pattern is the reference.
}

func siteImportSource(name, kind, download string, hosts []string, bare, page string) importSource {
	return importSource{name, kind, download, hosts, regexp.MustCompile("^(" + bare + ")$"), regexp.MustCompile(page)}
}

var importSources = []importSource{
	{name: "url"},
	siteImportSource("risurealm", importCharacter, "https://realm.risuai.net/api/v1/download/png-v3/%s?non_commercial=true",
		[]string{"realm.risuai.net"}, importUUID, `^/character/(`+importUUID+`)/?$`),
	siteImportSource("chub", importCharacter, "https://avatars.charhub.io/avatars/%s/chara_card_v2.png",
		[]string{"chub.ai", "www.chub.ai", "characterhub.org", "www.characterhub.org"}, importSlug+"/"+importSlug, `^/characters/(`+importSlug+`/`+importSlug+`)/?$`),
	siteImportSource("chub", importLorebook, chubLorebookAPI+"%s?full=true",
		[]string{"chub.ai", "www.chub.ai", "characterhub.org", "www.characterhub.org"}, importID+"|"+importSlug+"/"+importSlug, `^/lorebooks/(`+importSlug+`/`+importSlug+`|`+importID+`)/?$`),
	siteImportSource("botbooru", importCharacter, "https://botbooru.com/download/png/%s",
		[]string{"botbooru.com", "www.botbooru.com"}, importID, `^/(?:post|posts|character|characters)/(`+importID+`)(?:-`+importSlug+`)?/?$`),
	siteImportSource("botbooru", importLorebook, "https://botbooru.com/api/lorebooks/%s/download.json",
		[]string{"botbooru.com", "www.botbooru.com"}, importID, `^/lorebooks?/(`+importID+`)(?:-`+importSlug+`)?/?$`),
	siteImportSource("pygmalion", importCharacter, "https://server.pygmalion.chat/api/export/character/%s/v2",
		[]string{"pygmalion.chat", "www.pygmalion.chat"}, importUUID, `^/character/(`+importUUID+`)/?$`),
	siteImportSource("character-tavern", importCharacter, "https://ct-cards.storage.character-tavern.com/%s.png?action=download",
		[]string{"character-tavern.com", "www.character-tavern.com"}, importSlug+"/"+importSlug, `^/character/(`+importSlug+`/`+importSlug+`)/?$`),
	siteImportSource("taverncard", importCharacter, "https://www.taverncard.com/api/cards/%s/download",
		[]string{"taverncard.com", "www.taverncard.com"}, importUUID, `/(`+importUUID+`)(?:/|$)`),
	siteImportSource("aicharactercards", importCharacter, "https://api.aicharactercards.com/api/cards/%s/download?format=png",
		[]string{"aicharactercards.com", "www.aicharactercards.com"}, importSlug, `^/(?:card|cards|character|characters)/(`+importSlug+`)/?$`),
	siteImportSource("aicharactercards", importLorebook, "https://api.aicharactercards.com/api/lorebooks/%s/download",
		[]string{"aicharactercards.com", "www.aicharactercards.com"}, importSlug, `^/lorebooks?/(`+importSlug+`)/?$`),
	{name: "github"},
}

var numericImportID = regexp.MustCompile("^" + importID + "$")

// resolveImportSource validates the submitted reference and builds the fetch URL.
// Chub lorebook slugs first resolve to a project lookup URL, which fetchImportSource
// exchanges for the file URL using the configured whitelist.
func resolveImportSource(source, value, kind string) (fileURL string, err error) {
	if source == "" {
		source = "url" // Older forms only sent the URL field.
	}
	value = strings.TrimSpace(value)
	for _, site := range importSources {
		if site.name != source || (site.kind != "" && site.kind != kind) {
			continue
		}
		switch source {
		case "url":
			if _, err := parseImportHTTPURL(value); err != nil {
				return "", err
			}
			return value, nil
		case "github":
			return resolveGitHubImport(value)
		default:
			return site.resolve(value)
		}
	}
	return "", importSourceError{key: "import.source_unknown", message: "Choose an import source available for this type of file."}
}

func (site importSource) resolve(value string) (string, error) {
	match := site.bare.FindStringSubmatch(value)
	if u, err := parseImportHTTPURL(value); err == nil && u.User == nil && slices.Contains(site.hosts, strings.ToLower(u.Hostname())) {
		match = site.page.FindStringSubmatch(u.EscapedPath())
	}
	if match == nil || !validImportPath(strings.Split(match[1], "/")) {
		return "", invalidImportReference
	}
	ref := match[1]
	if site.name == "chub" && site.kind == importLorebook && numericImportID.MatchString(ref) {
		return chubLorebookFileURL(ref), nil
	}
	return fmt.Sprintf(site.download, ref), nil
}

func validImportPath(parts []string) bool {
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "/\\") {
			return false
		}
	}
	return true
}

func resolveGitHubImport(value string) (string, error) {
	u, err := parseImportHTTPURL(value)
	if err != nil || u.User != nil {
		return "", invalidImportReference
	}
	switch strings.ToLower(u.Hostname()) {
	case "raw.githubusercontent.com":
		return value, nil
	case "github.com", "www.github.com":
		parts := strings.Split(strings.TrimPrefix(u.EscapedPath(), "/"), "/")
		if len(parts) < 5 || parts[2] != "blob" {
			return "", invalidImportReference
		}
		for i, part := range parts {
			parts[i], err = url.PathUnescape(part)
			if err != nil {
				return "", invalidImportReference
			}
		}
		if !validImportPath(parts) {
			return "", invalidImportReference
		}
		raw := url.URL{Scheme: "https", Host: "raw.githubusercontent.com", Path: "/" + strings.Join(slices.Delete(parts, 2, 3), "/")}
		return raw.String(), nil
	}
	return "", invalidImportReference
}

func chubLorebookFileURL(id string) string {
	return "https://api.chub.ai/api/v4/projects/" + id + "/repository/files/raw%252Fsillytavern_raw.json/raw?ref=main"
}

func parseChubLorebookProject(raw []byte) (string, error) {
	var project struct {
		Node struct {
			ID json.Number `json:"id"`
		} `json:"node"`
		ID json.Number `json:"id"`
	}
	if json.Unmarshal(raw, &project) == nil {
		for _, id := range []json.Number{project.Node.ID, project.ID} {
			if numericImportID.MatchString(id.String()) {
				return id.String(), nil
			}
		}
	}
	return "", importSourceError{key: "import.chub_missing_project", message: "Chub did not return a valid lorebook project ID."}
}

func fetchImportSource(source, value, kind string, whitelist []string) ([]byte, string, error) {
	fileURL, err := resolveImportSource(source, value, kind)
	if err != nil {
		return nil, "", err
	}
	if source == "chub" && kind == importLorebook && strings.HasPrefix(fileURL, chubLorebookAPI) {
		raw, slug, err := fetchImportURL(fileURL, whitelist)
		if err != nil {
			return nil, "", err
		}
		id, err := parseChubLorebookProject(raw)
		if err != nil {
			return nil, "", err
		}
		raw, _, err = fetchImportURL(chubLorebookFileURL(id), whitelist)
		return raw, slug + ".json", err
	}
	raw, name, err := fetchImportURL(fileURL, whitelist)
	if err == nil && source == "pygmalion" {
		raw = withPygmalionAvatar(raw, whitelist)
	}
	return raw, name, err
}

// withPygmalionAvatar: Pygmalion's export is JSON only; its picture is
// a separate URL in data.avatar. Fetch it (whitelist still applies) and
// embed the card into it as a "chara" chunk, so the normal PNG import
// path keeps both. Any failure keeps the plain JSON: no picture, but
// the character still imports.
func withPygmalionAvatar(raw []byte, whitelist []string) []byte {
	var export struct {
		Character struct {
			Data struct {
				Avatar string `json:"avatar"`
			} `json:"data"`
		} `json:"character"`
	}
	if json.Unmarshal(raw, &export) != nil || export.Character.Data.Avatar == "" {
		return raw
	}
	img, _, err := fetchImportURL(export.Character.Data.Avatar, whitelist)
	if err != nil || !bytes.HasPrefix(img, pngSignature) {
		return raw // shortcut: non-PNG avatars (webp/jpeg) are dropped; convert them if Pygmalion starts serving those
	}
	return embedCharaChunk(img, raw)
}

type importSourceError struct {
	key, message string
	params       []string
}

func (e importSourceError) Error() string { return e.message }

var invalidImportReference = importSourceError{key: "import.source_invalid", message: "Enter a valid ID or page URL for the selected source."}

func (site importSource) hintKey() string {
	if site.name == "url" {
		return "common.import_url"
	}
	key := "import.source_" + site.name
	if site.kind == importLorebook {
		key += "_lorebook"
	}
	return key
}
