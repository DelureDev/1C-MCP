package developer

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"onec-mcp/internal/domain"
	"onec-mcp/internal/wire"
)

// Supplemental capabilities belong to the owner CLI. Never rewrite the
// immutable profile identity (which binds every revision and receipt).
type ownerGrants struct {
	Parents []string               `json:"parent_forms,omitempty"`
	Profile string                 `json:"profile"`
	Updates []ExtensionUpdateGrant `json:"extensions,omitempty"`
	Suites  []Suite                `json:"suites,omitempty"`
}

func (c config) grantsPath() string { return filepath.Join(c.Root, "owner-grants.json") }

func (c *config) acceptGrants(g ownerGrants) bool {
	if g.Profile != c.fingerprint || !c.Personal {
		return false
	}
	if len(g.Parents) > 16 || len(g.Parents) > 0 && (!c.IncludeText || !c.AllowExtensions) {
		return false
	}
	granted := slices.Clone(c.Scopes)
	for _, id := range g.Parents {
		s, ok := parseScope(id)
		if !ok || s.XML == "" || slices.ContainsFunc(granted, func(key string) bool { return strings.EqualFold(key, id) }) {
			return false
		}
		granted = append(granted, id)
	}
	grants := append(slices.Clone(c.ExtensionUpdates), g.Updates...)
	suites := append(slices.Clone(c.Suites), g.Suites...)
	if !validExtensionUpdates(len(grants) > 0, c.AllowExtensions, c.AllowRestore, grants) ||
		!validSuites(Options{Suites: suites, AllowBuild: c.AllowBuild}, true) {
		return false
	}
	c.owner = g
	c.ExtensionUpdates = grants
	c.AllowExtensionUpdates = len(grants) > 0
	c.Suites = suites
	return true
}
func (c *config) loadGrants() *fault {
	if !c.Personal {
		return nil
	}
	path := c.grantsPath()
	g := ownerGrants{Profile: c.fingerprint}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		if err != nil {
			return denied
		}
		raw, err := readSmall(path, 128<<10)
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if err != nil || !wire.Valid(raw) || d.Decode(&g) != nil {
			return denied
		}
	}
	if !c.acceptGrants(g) {
		return denied
	}
	return nil
}

// An in-flight job holds the same process-wide writer lock. No launch or
// approval can race the CLI while the supplemental grants are being changed.
func changeGrants(path string, change func(*ownerGrants) *fault) *fault {
	c, f := loadProfile(path)
	if f != nil {
		return f
	}
	if !c.Personal {
		return denied
	}
	lock, err := (&Engine{c: c}).acquireWriter("")
	if err != nil {
		return busy
	}
	defer lock.Close()
	if _, err := os.Lstat(filepath.Join(c.Root, "pending.json")); !os.IsNotExist(err) {
		return busy
	}
	latest, f := loadProfile(path)
	if f != nil || latest.fingerprint != c.fingerprint {
		return denied
	}
	g := latest.owner
	// Revalidate the union of stable and supplemental permissions.
	latest.ExtensionUpdates = latest.ExtensionUpdates[:len(latest.ExtensionUpdates)-len(g.Updates)]
	latest.Suites = latest.Suites[:len(latest.Suites)-len(g.Suites)]
	if f := change(&g); f != nil {
		return f
	}
	if !latest.acceptGrants(g) {
		return denied
	}
	data, err := json.Marshal(g)
	if err != nil || len(data) > 128<<10 || writeRecord(latest.grantsPath(), g) != nil {
		return incomplete
	}
	return nil
}

// PinExtension binds an exact native export. It grants no general access to
// other extensions, arbitrary Designer operations or immediate application.
func PinExtension(path string, g ExtensionUpdateGrant, revoke bool) *fault {
	if !safeName(g.Name) || revoke && (g.UUID != "" || g.SourceSHA != "") {
		return invalid
	}
	return changeGrants(path, func(a *ownerGrants) *fault {
		i := slices.IndexFunc(a.Updates, func(x ExtensionUpdateGrant) bool { return strings.EqualFold(x.Name, g.Name) })
		if revoke {
			if i < 0 {
				return denied
			}
			a.Updates = slices.Delete(a.Updates, i, i+1)
		} else if i >= 0 {
			a.Updates[i] = g
		} else {
			a.Updates = append(a.Updates, g)
		}
		return nil
	})
}

func PinSuite(ctx context.Context, path string, s Suite, revoke bool) *fault {
	if !targetKey.MatchString(s.ID) {
		return invalid
	}
	if !revoke {
		if !validSuites(Options{Suites: []Suite{s}, AllowBuild: true}, true) {
			return invalid
		}
		file, f := pinned(ctx, s.Exe, s.SHA)
		if f != nil {
			return suiteChanged
		}
		defer file.Close()
	} else if s.Kind != "" || s.Context != "" || s.Exe != "" || s.SHA != "" {
		return invalid
	}
	return changeGrants(path, func(a *ownerGrants) *fault {
		i := slices.IndexFunc(a.Suites, func(x Suite) bool { return x.ID == s.ID })
		if revoke {
			if i < 0 {
				return denied
			}
			a.Suites = slices.Delete(a.Suites, i, i+1)
		} else if i >= 0 {
			return conflict
		} else {
			a.Suites = append(a.Suites, s)
		}
		return nil
	})
}

// ExtensionIdentity is owner-only. It discloses only the name, UUID and
// framed source digest, and never authorizes or installs the extension.
func ExtensionIdentity(ctx context.Context, path, name string) (ExtensionUpdateGrant, *fault) {
	var none ExtensionUpdateGrant
	if !safeName(name) {
		return none, invalid
	}
	e, f := Open(path)
	if f != nil {
		return none, f
	}
	defer e.Close()
	if !e.c.Personal || !e.c.AllowExtensions || !e.c.AllowRestore {
		return none, denied
	}
	h, f := e.personalHead()
	if f != nil {
		return none, f
	}
	if h.Request == "" || h.Staged || !h.Aligned {
		return none, stale
	}
	j, f := e.submit("dev_extension_identity", Input{Target: e.c.Target, Workspace: h.Workspace, Revision: h.Revision, Request: domain.CallID(), Extension: name})
	if f != nil {
		return none, f
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return none, interrupted
		case <-ticker.C:
			r, f := e.read(j.Request)
			if f != nil {
				return none, f
			}
			if r.State == "running" {
				continue
			}
			if r.Error != nil {
				return none, r.Error
			}
			if r.State != "completed" || r.Verdict != "passed" || r.Name != name || !uuid.MatchString(r.ExtensionUUID) || !digestKey.MatchString(r.SourceSHA) {
				return none, incomplete
			}
			return ExtensionUpdateGrant{r.Name, r.ExtensionUUID, r.SourceSHA}, nil
		}
	}
}

func (e *Engine) inspectExtension(ctx context.Context, j *record, in Input, h head) *fault {
	g, granted := e.c.extensionUpdate(in.Extension)
	expose := j.Operation == "dev_extension_snapshot"
	if !safeName(in.Extension) || !e.c.AllowExtensions || !e.c.AllowRestore || h.Staged || !h.Aligned ||
		expose && (!granted || !e.c.IncludeText) || !expose && !e.c.Personal {
		return denied
	}
	d, f := e.clone(ctx, j, h)
	if f != nil {
		return f
	}
	defer e.discardWork(d.root)
	d.pkg = projectTree{Kind: "cfe", Name: in.Extension, Root: "Configuration.xml"}
	if f = e.native(ctx, d, j, "extension-export", "existing", nil); f != nil {
		return f
	}
	before, f := packageFiles(filepath.Join(d.root, "existing"), true)
	if f != nil {
		return f
	}
	files := make([]SourceFile, 0, len(before))
	for name, b := range before {
		files = append(files, SourceFile{name, string(b)})
	}
	p, f := sourcePackage("cfe", files)
	if f != nil {
		return f
	}
	actual := ExtensionUpdateGrant{p.Name, extensionUUID(p), treeDigest(before)}
	if p.Name != in.Extension || !uuid.MatchString(actual.UUID) || expose && actual != g {
		return extensionIdentity
	}
	j.Name, j.Kind, j.ExtensionUUID, j.SourceSHA = actual.Name, p.Kind, actual.UUID, actual.SourceSHA
	if !expose {
		return nil
	}
	if !e.current() {
		return denied
	}
	if f = e.saveProject(j, p, d.root); f != nil {
		return f
	}
	// This export is read-only. Changed files must form a new dev_project.
	j.Project = ""
	j.Effect = "extension_snapshot"
	return nil
}

// PinParent permits local verification of inherited form commands only.
// It grants no source inspection, editing or debugging of the parent.
func PinParent(path, id string, revoke bool) *fault {
	s, ok := parseScope(id)
	if !ok || s.XML == "" {
		return invalid
	}
	return changeGrants(path, func(g *ownerGrants) *fault {
		i := slices.Index(g.Parents, id)
		if revoke {
			if i < 0 {
				return denied
			}
			g.Parents = slices.Delete(g.Parents, i, i+1)
		} else if i < 0 {
			g.Parents = append(g.Parents, id)
		}
		return nil
	})
}
