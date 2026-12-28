package developer

import (
	"encoding/xml"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Expose identities needed when authoring an extension, not unrestricted
// XML or references to unrelated objects in the underlying configuration.
type MetadataItem struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	UUID   string `json:"uuid"`
	Parent string `json:"parent_uuid,omitempty"`
}

// Unmarshal only named metadata children. Form references that contain just
// a name have no UUID here. A grant on that form resolves its own metadata.
type namedChildren struct {
	Items []metadataElement `xml:",any"`
}
type metadataElement struct {
	XMLName  xml.Name
	UUID     string        `xml:"uuid,attr"`
	Name     string        `xml:"Properties>Name"`
	Children namedChildren `xml:"ChildObjects"`
}

func (e *Engine) metadata(in Input, t tree, p Page) (Page, *fault) {
	if !e.c.AllowBuild || !e.c.IncludeText {
		return Page{}, denied
	}
	scope, ok := parseScope(in.Module)
	if !ok {
		return Page{}, denied
	}
	var meta namedChildren
	if xml.Unmarshal(t[scope.Meta], &meta) != nil || len(meta.Items) != 1 || !uuid.MatchString(meta.Items[0].UUID) {
		return Page{}, malformed
	}
	filter := strings.ToLower(in.Filter)
	var rows []MetadataItem
	var add func(metadataElement, string)
	add = func(n metadataElement, parent string) {
		if n.XMLName.Space != mdNamespace || !uuid.MatchString(n.UUID) || !safeName(n.Name) {
			return
		}
		if strings.Contains(strings.ToLower(n.XMLName.Local+"."+n.Name), filter) {
			rows = append(rows, MetadataItem{Kind: n.XMLName.Local, Name: n.Name, UUID: n.UUID, Parent: parent})
		}
		for _, child := range n.Children.Items {
			add(child, n.UUID)
		}
	}
	add(meta.Items[0], "")
	p.Metadata = portion(&p, in, rows)
	return bounded(p)
}

func showFiles(c config, j record) bool {
	if !c.AllowBuild || !c.IncludeText {
		return false
	}
	if j.Operation == "dev_extension_snapshot" {
		g, ok := c.extensionUpdate(j.Name)
		return ok && g.SourceSHA == j.SourceSHA && g.UUID == j.ExtensionUUID && j.State == "completed"
	}
	return j.Operation == "dev_project" && j.State == "completed" || j.Operation == "dev_build" && (j.State == "completed" || j.State == "failed" && j.Error != nil && j.Error.Code == mismatch.Code)
}

// Only paths supplied in the original project may be read. The caller picks
// an index, never a path. Missing or extra files do not silently become inputs.
func (e *Engine) projectFile(in Input, j record, p Page) (Page, *fault) {
	if !showFiles(e.c, j) || in.FileIndex == nil || *in.FileIndex < 0 || *in.FileIndex >= len(j.Manifest) || in.Limit != 0 {
		return Page{}, invalid
	}
	info := j.Manifest[*in.FileIndex]
	if !packagePath(info.Path) {
		return Page{}, denied
	}
	dir, digest := filepath.Join(e.workDir(j.Request), "project"), info.SHA
	if j.Operation == "dev_build" {
		dir = e.workDir(j.Request)
		if j.Kind == "cfe" {
			dir = filepath.Join(dir, "verify")
		}
		dir, digest = filepath.Join(dir, "round"), info.Round
	}
	if !digestKey.MatchString(digest) {
		return Page{}, denied
	}
	raw, err := readSmall(filepath.Join(dir, filepath.FromSlash(info.Path)), 8*maxProjectBytes)
	if err != nil || sum(raw) != digest || !utf8.Valid(raw) {
		return Page{}, stale
	}
	// Unicode-safe blocks also bound JSON escaping of control characters.
	const block = 8 << 10
	runes := []rune(string(raw))
	p.Total = (len(runes) + block - 1) / block
	if in.Offset < 0 || in.Offset >= p.Total {
		return Page{}, invalid
	}
	lo := in.Offset * block
	p.Text = string(runes[lo:min(lo+block, len(runes))])
	p.Files = []FileInfo{info}
	if in.Offset+1 < p.Total {
		p.Next = in.Offset + 1
	}
	return bounded(p)
}
