package source

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"slices"
	"strings"
)

// Inspection never creates a grant. The full-dump pass keeps one BSL file at
// a time. A document-specific pass lists candidate dependencies for review,
// including modules that could not be opened as text.
type inventory struct {
	Configuration string       `json:"configuration"`
	Version       string       `json:"configuration_version"`
	Object        string       `json:"object,omitempty"`
	Documents     int          `json:"documents"`
	CommonModules int          `json:"common_modules"`
	Subscriptions int          `json:"subscriptions"`
	TextFiles     int          `json:"bsl_files"`
	Bytes         int64        `json:"bsl_bytes"`
	Lines         int          `json:"lines"`
	Procedures    int          `json:"procedures"`
	Partial       int          `json:"partial_modules"`
	ObjectText    int          `json:"document_object_text"`
	ObjectBinary  int          `json:"document_object_binary_only"`
	CommonText    int          `json:"common_text"`
	CommonBinary  int          `json:"common_binary_only"`
	Dependencies  []dependency `json:"common_candidates,omitempty"`
}

type dependency struct {
	Name          string `json:"name"`
	Calls         int    `json:"call_sites"`
	Subscriptions int    `json:"subscriptions"`
	State         string `json:"availability"`
}

func Inspect(ctx context.Context, dir, object string, out io.Writer) error {
	r, e := openDump(dir)
	if e != nil {
		return e
	}
	defer r.Close()
	f := fileset{root: r, files: map[string]string{}}
	raw, e := f.read("Configuration.xml", maxXML, false)
	if e != nil {
		return e
	}
	root, e := decodeNode(raw, "Configuration", "")
	if e != nil || root.Props.Version == "" {
		return badDump
	}
	version, e := f.read("ConfigDumpInfo.xml", maxDumpInfo, false)
	if e != nil {
		return e
	}
	ids := map[string]string{"Configuration." + root.Props.Name: root.ID}
	docs, common := root.children("Document"), root.children("CommonModule")
	if len(docs)+len(common) > 100000 {
		return tooBig
	}
	inv := inventory{Configuration: root.Props.Name, Version: root.Props.Version, Object: object,
		Documents: len(docs), CommonModules: len(common), Subscriptions: len(root.children("EventSubscription"))}
	deps := map[string]*dependency{}
	for _, name := range common {
		if !identifier.MatchString(name) {
			return badDump
		}
		deps[strings.ToLower(name)] = &dependency{Name: name}
	}
	if object != "" {
		group, _, _ := strings.Cut(object, ".")
		if group == "ОбщийМодуль" || families[group].kind == "" {
			return badDump
		}
		c := catalog{spec: grant{Objects: []string{object}}, posting: map[string]string{}}
		if e = c.owner(&f, root, object, ids); e != nil {
			return e
		}
		if e = c.subscriptions(&f, root, ids); e != nil {
			return e
		}
		inv.Bytes = int64(c.textBytes)
		for _, m := range c.modules {
			if m.State == "available" {
				inv.add(m)
			}
			for _, d := range m.defs {
				for _, site := range d.calls {
					if dep := deps[strings.ToLower(site.receiver)]; dep != nil {
						dep.Calls++
					}
				}
			}
		}
		for _, h := range c.events {
			if h.Kind == "subscription" {
				if dep := deps[strings.ToLower(strings.TrimPrefix(h.Module, "ОбщийМодуль."))]; dep != nil {
					dep.Subscriptions++
				}
			}
		}
	}
	if e = dumpIDs(version, ids); e != nil {
		return e
	}
	state := func(path string) (string, error) {
		text, e := regular(r, path+".bsl")
		if e != nil {
			return "", e
		}
		bin, e := regular(r, path+".bin")
		if e != nil || text != nil && bin != nil {
			return "", badDump
		}
		if text != nil {
			return "available", nil
		}
		if bin != nil {
			return "binary_only", nil
		}
		return "absent", nil
	}
	for _, name := range docs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !identifier.MatchString(name) {
			return badDump
		}
		if object != "" && object != "Документ."+name {
			continue
		}
		s, e := state("Documents/" + name + "/Ext/ObjectModule")
		if e != nil {
			return e
		}
		switch s {
		case "available":
			inv.ObjectText++
		case "binary_only":
			inv.ObjectBinary++
		}
	}
	for _, dep := range deps {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if object != "" && dep.Calls+dep.Subscriptions == 0 {
			continue
		}
		dep.State, e = state("CommonModules/" + dep.Name + "/Ext/Module")
		if e != nil {
			return e
		}
		if object != "" {
			inv.Dependencies = append(inv.Dependencies, *dep)
		}
		switch dep.State {
		case "available":
			inv.CommonText++
		case "binary_only":
			inv.CommonBinary++
		}
	}
	slices.SortFunc(inv.Dependencies, func(a, b dependency) int {
		if a.Calls != b.Calls {
			return b.Calls - a.Calls
		}
		return strings.Compare(a.Name, b.Name)
	})
	if object == "" {
		visited := 0
		e = fs.WalkDir(r.FS(), ".", func(path string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil || d.Type()&fs.ModeSymlink != 0 {
				return badDump
			}
			visited++
			if visited > 1000000 || strings.Count(path, "/") > 64 {
				return tooBig
			}
			if d.IsDir() || !strings.HasSuffix(strings.ToLower(path), ".bsl") {
				return nil
			}
			b, e := readLocal(r, path, maxBSL)
			if e != nil || b == nil {
				return badDump
			}
			inv.Bytes += int64(len(b))
			if inv.Bytes > 4<<30 || inv.TextFiles >= 100000 {
				return tooBig
			}
			m := module{}
			if e = m.parse(string(b), false); e != nil {
				return e
			}
			inv.add(&m)
			return nil
		})
		if e != nil {
			return e
		}
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(inv)
}
func (i *inventory) add(m *module) {
	i.TextFiles++
	i.Lines += m.LineCount
	i.Procedures += len(m.defs)
	if m.partial {
		i.Partial++
	}
}
