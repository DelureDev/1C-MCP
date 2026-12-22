package source

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"onec-mcp/internal/domain"
	"onec-mcp/internal/page"
	"onec-mcp/internal/profile"
	"onec-mcp/internal/wire"
)

const format = "onec-sources/v1"

type grant struct {
	Format        string             `json:"format"`
	Base          string             `json:"base_id"`
	Instance      string             `json:"expected_instance"`
	User          string             `json:"expected_user"`
	Revision      string             `json:"expected_schema"`
	Configuration string             `json:"configuration"`
	Version       string             `json:"configuration_version"`
	CFE           string             `json:"cfe_version"`
	Platform      string             `json:"platform_version"`
	Extensions    []domain.Extension `json:"extensions"`
	Complete      bool               `json:"extensions_complete"`
	Root          string             `json:"dump"`
	Objects       []string           `json:"objects"`
	Common        []string           `json:"common_modules"`
	Full          bool               `json:"include_text"`
	Digest        string             `json:"version"`
}

type catalog struct {
	path, grantHash string
	spec            grant
	files           map[string]string
	size, textBytes int
	modules         []*module
	byID            map[string]*module
	byName          map[moduleKey]*module
	links           []link
	references      []reference
	common          map[string]bool
	events          []handler
	posting         map[string]string
	pages           page.Store
}

// Opening a session and listing tools read only the grant headers. Do not
// touch even a single source file for a stale or unauthorized live user.
type entry struct {
	spec       grant
	path, hash string
	once       sync.Once
	data       *catalog
}

type Set struct {
	entries map[string]*entry
	failed  bool
	mu      sync.Mutex
	bytes   int
}

type Reader interface {
	Info(context.Context, string, string) (domain.Info, *domain.Fault)
	Read(context.Context, string, string, domain.Info, domain.Route, map[string]any) (map[string]any, *domain.Fault)
}

var mismatch = errors.New("для этой базы отсутствует привязка или объект недоступен. Проверьте профиль и права чтения")

func validGrant(s grant) bool {
	if s.Format != format || !localPath(s.Root) || s.Base == "" || s.Instance == "" || s.User == "" || s.Revision == "" ||
		!identifier.MatchString(s.Configuration) || s.Version == "" || s.Platform == "" || s.CFE == "" || len(s.Objects) == 0 ||
		len(s.Objects) > 32 || len(s.Common) > 256 {
		return false
	}
	seen := map[string]bool{}
	for _, obj := range s.Objects {
		k, name, ok := strings.Cut(obj, ".")
		if !ok || families[k].kind == "" || k == "ОбщийМодуль" || !identifier.MatchString(name) || seen[strings.ToLower(obj)] {
			return false
		}
		seen[strings.ToLower(obj)] = true
	}
	for _, name := range s.Common {
		if !identifier.MatchString(name) || seen[strings.ToLower(name)] {
			return false
		}
		seen[strings.ToLower(name)] = true
	}
	return true
}

func (c *catalog) checksum() string {
	// Deterministic over the selected inputs and the access mode. No source
	// fragments or credentials are stored in the authorization manifest.
	spec := c.spec
	spec.Digest = ""
	b, _ := json.Marshal(struct {
		Grant grant
		Files map[string]string
	}{spec, c.files})
	return fileDigest(b)
}
func same(s grant, i domain.Info) bool {
	return i.API == "1.0" && s.Configuration == i.Config && s.Version == i.Version && s.Revision == i.Revision &&
		s.CFE == i.CFE && s.Platform == i.Platform && s.Complete == i.Complete && slices.Equal(s.Extensions, i.Extensions)
}

func allowed(ctx context.Context, r Reader, s grant, i domain.Info) bool {
	if r == nil || s.Instance != i.Instance || s.User != i.User || !slices.Contains(i.Operations, domain.Describe.Operation) {
		return false
	}
	// A grant is indivisible. Common modules have no independent 1C data
	// permission. They require explicit names AND visibility of every owner.
	for _, name := range s.Objects {
		if ctx.Err() != nil {
			return false
		}
		d, f := r.Read(ctx, s.Base, domain.CallID(), i, domain.Describe, map[string]any{"object": name, "limit": 1, "cursor": ""})
		if f != nil {
			return false
		}
		item, ok := d["item"].(map[string]any)
		if !ok || item["object"] != name {
			return false
		}
	}
	return true
}

type Selection struct {
	Base, Root, Out string
	Objects, Common []string
	IncludeText     bool
}

func Prepare(ctx context.Context, r Reader, sel Selection, out io.Writer) error {
	if !localPath(sel.Out) || !localPath(sel.Root) || !strings.EqualFold(filepath.Ext(sel.Out), ".json") ||
		sel.Base == "" || r == nil {
		return badGrant
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	i, f := r.Info(ctx, sel.Base, domain.CallID())
	if f != nil {
		return f
	}
	s := grant{Format: format, Base: sel.Base, Instance: i.Instance, User: i.User, Revision: i.Revision,
		Configuration: i.Config, Version: i.Version, CFE: i.CFE, Platform: i.Platform, Extensions: i.Extensions, Complete: i.Complete,
		Root: sel.Root, Objects: slices.Clone(sel.Objects), Common: slices.Clone(sel.Common), Full: sel.IncludeText}
	if !validGrant(s) || i.API != "1.0" {
		return badGrant
	}
	slices.Sort(s.Objects)
	slices.Sort(s.Common)
	if !allowed(ctx, r, s, i) {
		return mismatch
	}
	c, e := assemble(s)
	if e != nil {
		return e
	}
	s.Digest = c.checksum()
	b, e := json.MarshalIndent(s, "", "  ")
	if e != nil || len(b)+1 > maxManifest {
		return badGrant
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if e = profile.SaveFile(sel.Out, append(b, '\n')); e != nil {
		return badGrant
	}
	fmt.Fprintf(out, "Профиль %s · %s %s · режим %s\n", s.Base, s.Configuration, s.Version, c.mode())
	fmt.Fprintf(out, "Модулей с текстом %d, только бинарных %d, обработчиков %d, связей %d. Версия %s\n",
		len(c.byID), len(c.modules)-len(c.byID), len(c.events), len(c.links), s.Digest)
	return nil
}

// Open never turns an invalid source into a reason to block live metadata or
// queries. A replaced, missing or broken grant cannot enable source tools.
func Open(paths []string) *Set {
	if len(paths) == 0 {
		return nil
	}
	set := &Set{entries: map[string]*entry{}}
	if len(paths) > 32 {
		set.failed = true
		return set
	}
	for _, path := range paths {
		b, e := loadGrant(path)
		var s grant
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if e != nil || !wire.Valid(b) || dec.Decode(&s) != nil || !validGrant(s) || len(s.Digest) != 64 || set.entries[s.Base] != nil {
			set.failed = true
			return set
		}
		set.entries[s.Base] = &entry{spec: s, path: path, hash: fileDigest(b)}
	}
	return set
}

func (s *Set) load(entry *entry) *catalog {
	entry.once.Do(func() {
		if !exactGrant(entry.path, entry.hash) {
			return
		}
		// Serialize first loads across bases to bound peak allocations.
		s.mu.Lock()
		defer s.mu.Unlock()
		c, err := assemble(entry.spec)
		if err != nil || entry.spec.Digest != c.checksum() || s.bytes+c.size > maxSet {
			return
		}
		c.path, c.grantHash = entry.path, entry.hash
		s.bytes += c.size
		entry.data = c
	})
	return entry.data
}

// ValidateBindings is the offline check for client configuration generation.
// The actual serving process always repeats authorization through access.
func (s *Set) ValidateBindings(bindings []domain.Binding) error {
	if s == nil {
		return nil
	}
	if s.failed {
		return badGrant
	}
	for _, c := range s.entries {
		if !slices.ContainsFunc(bindings, func(b domain.Binding) bool {
			return b.ID == c.spec.Base && b.User == c.spec.User && b.Instance == c.spec.Instance
		}) || s.load(c) == nil {
			return badGrant
		}
	}
	return nil
}
func (s *Set) access(ctx context.Context, r Reader, base string, i domain.Info) (*catalog, string) {
	if s == nil {
		return nil, "absent"
	}
	if s.failed {
		return nil, "failed"
	}
	c := s.entries[base]
	if c == nil {
		return nil, "absent"
	}
	if c.spec.Instance != i.Instance || c.spec.User != i.User {
		return nil, "denied"
	}
	if !same(c.spec, i) {
		return nil, "stale"
	}
	if !allowed(ctx, r, c.spec, i) {
		return nil, "denied"
	}
	data := s.load(c)
	if data == nil || !data.unchanged(ctx) {
		return nil, "stale"
	}
	return data, "ready"
}
func (c *catalog) mode() string {
	if c.spec.Full {
		return "full_text"
	}
	return "structure"
}

func (s *Set) Status(ctx context.Context, r Reader, base string, i domain.Info) (string, map[string]any) {
	c, status := s.access(ctx, r, base, i)
	if c == nil {
		return status, nil
	}
	partial := 0
	symbols := 0
	for _, m := range c.modules {
		symbols += len(m.defs)
		if m.partial {
			partial++
		}
	}
	return status, map[string]any{"scope": "granted_primary_dump", "version": c.spec.Digest, "view": c.mode(),
		"modules": len(c.byID), "binary_only": len(c.modules) - len(c.byID), "partial_modules": partial,
		"procedures": symbols, "calls": len(c.links), "handlers": len(c.events), "references": len(c.references),
		"extensions_indexed": false, "extensions_complete": i.Complete, "resolution": "static_candidates"}
}

func (s *Set) Read(ctx context.Context, r Reader, base string, i domain.Info, tool string, req Lookup) (map[string]any, *domain.Fault) {
	c, status := s.access(ctx, r, base, i)
	if status != "ready" {
		return nil, domain.SourceUnavailable
	}
	result, fault := c.read(ctx, i, tool, req)
	if fault == nil && !exactGrant(c.path, c.grantHash) {
		return nil, domain.SourceUnavailable
	}
	return result, fault
}
