package developer

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"onec-mcp/internal/domain"
	"onec-mcp/internal/wire"
)

// Options are accepted only from a local user during provisioning. The input
// path is deliberately absent from the persistent profile and the MCP schemas.
type Options struct {
	Personal              bool
	AllowDebug            bool
	Source                string
	Dir                   string
	Target                string
	Configuration         string
	Version               string
	User                  string
	Scopes                []string
	IncludeText           bool
	AllowEdits            bool
	AllowBuild            bool
	AllowDatabaseUpdate   bool
	AllowExtensions       bool
	AllowExtensionUpdates bool
	ExtensionUpdates      []ExtensionUpdateGrant
	AllowRestore          bool
	Suites                []Suite
	TimeoutSeconds        int
}

type Platform struct {
	Exe     string `json:"path"`
	Version string `json:"version"`
	SHA     string `json:"sha256"`
}

type config struct {
	Personal              bool                   `json:"personal,omitempty"`
	AllowDebug            bool                   `json:"allow_debug,omitempty"`
	Format                string                 `json:"format"`
	ID                    string                 `json:"profile_id"`
	Root                  string                 `json:"root"`
	Owner                 string                 `json:"owner"`
	Platform              Platform               `json:"platform"`
	Target                string                 `json:"target_id"`
	Configuration         string                 `json:"configuration"`
	Version               string                 `json:"configuration_version"`
	User                  string                 `json:"user"`
	Scopes                []string               `json:"scopes"`
	IncludeText           bool                   `json:"include_text"`
	AllowEdits            bool                   `json:"allow_edits"`
	AllowBuild            bool                   `json:"allow_build,omitempty"`
	AllowDatabaseUpdate   bool                   `json:"allow_database_update,omitempty"`
	AllowExtensions       bool                   `json:"allow_extensions,omitempty"`
	AllowExtensionUpdates bool                   `json:"allow_extension_updates,omitempty"`
	ExtensionUpdates      []ExtensionUpdateGrant `json:"extension_updates,omitempty"`
	AllowRestore          bool                   `json:"allow_restore,omitempty"`
	Suites                []Suite                `json:"suites,omitempty"`
	TimeoutSeconds        int                    `json:"timeout_seconds"`
	SeedSHA               string                 `json:"seed_sha256"`
	fingerprint           string
	owner                 ownerGrants
}

const format = "onec-developer/v1"
const imageName = "1Cv8.1CD"

var (
	targetKey         = regexp.MustCompile(`^[a-z][a-z0-9_]{0,47}$`)
	username          = regexp.MustCompile(`^[\pL\p{Nd}_][\pL\p{Nd}_ .@-]{0,99}$`)
	configVersion     = regexp.MustCompile(`^[\pL\p{Nd}][\pL\p{Nd}._+ -]{0,79}$`)
	buildVersion      = regexp.MustCompile(`^8\.3\.27\.[0-9]+$`)
	digestKey         = regexp.MustCompile(`^[a-f0-9]{64}$`)
	profileInvalid    = &fault{Code: "INVALID_DEVELOPER_PROFILE", Message: "Нужен новый отдельный каталог, локальная резервная копия файловой ИБ и явный список разрешённых модулей."}
	platformMissing   = &fault{Code: "PLATFORM_UNAVAILABLE", Message: "Не найден проверенный Конфигуратор x64 8.3.27. Укажите установленный 1cv8.exe."}
	platformAmbiguous = &fault{Code: "PLATFORM_AMBIGUOUS", Message: "Доступно несколько установок. Выберите конкретный 1cv8.exe в настройках."}
)

func validOptions(o Options) bool {
	if o.AllowDebug && (!o.Personal || !o.IncludeText) || !validExtensionUpdates(o.AllowExtensionUpdates, o.AllowExtensions, o.AllowRestore, o.ExtensionUpdates) || o.AllowDatabaseUpdate && !o.AllowEdits || o.AllowExtensions && !o.AllowBuild || !validSuites(o, false) || !local(o.Dir) || !local(o.Source) || !strings.EqualFold(filepath.Base(o.Source), imageName) || !targetKey.MatchString(o.Target) ||
		!safeName(o.Configuration) || !configVersion.MatchString(o.Version) || o.User != "" && (!username.MatchString(o.User) || strings.TrimSpace(o.User) != o.User) ||
		len(o.Scopes) == 0 || len(o.Scopes) > 32 || o.AllowEdits && !o.IncludeText || o.AllowBuild && !o.AllowEdits || o.TimeoutSeconds < 5 || o.TimeoutSeconds > 3600 {
		return false
	}
	seen := map[string]bool{}
	for _, id := range o.Scopes {
		s, ok := parseScope(id)
		key := strings.ToLower(s.BSL)
		if !ok || seen[key] || len([]rune(s.BSL)) > 180 {
			return false
		}
		seen[key] = true
	}
	return true
}

func pickPlatform(items []Platform) (Platform, *fault) {
	switch len(items) {
	case 0:
		return Platform{}, platformMissing
	case 1:
		return items[0], nil
	default:
		return Platform{}, platformAmbiguous
	}
}

func createProfile(ctx context.Context, o Options, install Platform) *fault {
	if !validOptions(o) || !validDir(filepath.Dir(o.Dir)) || !buildVersion.MatchString(install.Version) || !local(install.Exe) || !digestKey.MatchString(install.SHA) {
		return profileInvalid
	}
	o.Suites = slices.Clone(o.Suites)
	for i, s := range o.Suites {
		digest, err := fileDigest(ctx, s.Exe)
		if err != nil || s.SHA != "" && s.SHA != digest || strings.EqualFold(install.Exe, s.Exe) {
			return profileInvalid
		}
		o.Suites[i].SHA = digest
	}
	owner, e := principal()
	if e != nil || owner == "" || privateDirectory(o.Dir, owner) != nil {
		return profileInvalid
	}
	// A profile may contain full database copies, BSL, previews and native
	// logs. Protect the entire directory even inside a new Git checkout.
	if writeNew(filepath.Join(o.Dir, ".gitignore"), []byte("*\n")) != nil {
		return profileInvalid
	}
	for _, sub := range append(profileDirs(o.Personal), "clients") {
		if os.Mkdir(filepath.Join(o.Dir, sub), 0700) != nil {
			return profileInvalid
		}
	}
	hash, e := copyImage(ctx, o.Source, filepath.Join(o.Dir, profileDirs(o.Personal)[0], imageName), "")
	if e != nil {
		return &fault{Code: "SEED_UNAVAILABLE", Message: "Не удалось прочитать закрытую файловую копию или создать собственный экземпляр. Проверьте путь, занятость и свободное место."}
	}
	c := config{Personal: o.Personal, AllowDebug: o.AllowDebug, Format: format, ID: domain.CallID(), Root: o.Dir, Owner: owner, Target: o.Target,
		Platform: install, SeedSHA: hash, User: o.User, Configuration: o.Configuration, Version: o.Version, Scopes: o.Scopes,
		IncludeText: o.IncludeText, AllowEdits: o.AllowEdits, AllowBuild: o.AllowBuild, AllowDatabaseUpdate: o.AllowDatabaseUpdate, AllowExtensions: o.AllowExtensions, AllowExtensionUpdates: o.AllowExtensionUpdates, ExtensionUpdates: o.ExtensionUpdates, AllowRestore: o.AllowRestore, Suites: o.Suites, TimeoutSeconds: o.TimeoutSeconds}
	if e := writeRecord(filepath.Join(o.Dir, "developer.json"), c); e != nil {
		return profileInvalid
	}
	return nil
}

func loadProfile(path string) (config, *fault) {
	var c config
	if !local(path) || filepath.Base(path) != "developer.json" {
		return c, profileInvalid
	}
	data, e := readSmall(path, 64<<10)
	if e != nil || !wire.Valid(data) {
		return c, profileInvalid
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&c) != nil || c.Format != format || !uuid.MatchString(c.ID) || c.Root != filepath.Dir(path) ||
		!local(c.Platform.Exe) || !strings.EqualFold(filepath.Base(c.Platform.Exe), "1cv8.exe") ||
		!buildVersion.MatchString(c.Platform.Version) || !digestKey.MatchString(c.Platform.SHA) || !digestKey.MatchString(c.SeedSHA) {
		return config{}, profileInvalid
	}
	owner, e := principal()
	o := Options{Personal: c.Personal, AllowDebug: c.AllowDebug, Dir: c.Root, Source: filepath.Join(c.Root, profileDirs(c.Personal)[0], imageName), Target: c.Target, Configuration: c.Configuration, Version: c.Version, User: c.User,
		Scopes: c.Scopes, IncludeText: c.IncludeText, AllowEdits: c.AllowEdits, AllowBuild: c.AllowBuild, AllowDatabaseUpdate: c.AllowDatabaseUpdate, AllowExtensions: c.AllowExtensions, AllowExtensionUpdates: c.AllowExtensionUpdates, ExtensionUpdates: c.ExtensionUpdates, AllowRestore: c.AllowRestore, Suites: c.Suites, TimeoutSeconds: c.TimeoutSeconds}
	if e != nil || owner == "" || owner != c.Owner || !validOptions(o) || !validSuites(o, true) {
		return config{}, denied
	}
	for _, sub := range profileDirs(c.Personal) {
		if !validDir(filepath.Join(c.Root, sub)) {
			return config{}, denied
		}
	}
	c.fingerprint = sum(data)
	if f := c.loadGrants(); f != nil {
		return config{}, f
	}
	return c, nil
}

// Personal profiles own a single live test image. No seed file or path back
// to the original database is retained.
func profileDirs(personal bool) []string {
	if personal {
		return []string{"base", "jobs", "work", "heads", "blocks", "points"}
	}
	return []string{"seed", "jobs", "work", "heads"}
}
