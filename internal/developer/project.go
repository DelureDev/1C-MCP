package developer

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

const maxSourceFiles = 128
const maxProjectBytes = 1 << 20

type SourceFile struct {
	Path string `json:"path"`
	Text string `json:"text"`
}
type FileInfo struct {
	Path       string `json:"path"`
	SHA        string `json:"sha256"`
	Bytes      int    `json:"bytes"`
	Round      string `json:"reexport_sha256,omitempty"`
	Comparison string `json:"comparison,omitempty"`
}
type projectTree struct {
	Kind, Name, Root string
	Files            tree
}

var mismatch = &fault{Code: "ROUND_TRIP_MISMATCH", Message: "Обратная выгрузка не соответствует переданным файлам. Проверьте модули, обработчики, макеты и свойства метаданных."}

func packageType(k string) bool { return k == "epf" || k == "erf" || k == "cfe" }

func packagePath(n string) bool {
	if len(n) > 640 || path.Clean(n) != n || strings.ContainsAny(n, `:\`) || !fs.ValidPath(n) {
		return false
	}
	ext := path.Ext(n)
	if ext != ".xml" && ext != ".bsl" {
		return false
	}
	parts := strings.Split(strings.TrimSuffix(n, ext), "/")
	if len(parts) > 14 {
		return false
	}
	for _, part := range parts {
		if !safeName(part) {
			return false
		}
	}
	return !strings.EqualFold(n, "ConfigDumpInfo.xml")
}

func sourceTree(files []SourceFile) tree {
	t := make(tree, len(files))
	for _, f := range files {
		t[f.Path] = []byte(f.Text)
	}
	return t
}

func sourcePackage(kind string, source []SourceFile) (projectTree, *fault) {
	var p projectTree
	if !packageType(kind) || len(source) == 0 || len(source) > maxSourceFiles {
		return p, invalid
	}
	seen := map[string]bool{}
	ids := map[string]bool{}
	total := 0
	for _, f := range source {
		key := strings.ToLower(f.Path)
		total += len(f.Text)
		if !packagePath(f.Path) || seen[key] || f.Text == "" || strings.ContainsRune(f.Text, 0) || !utf8.ValidString(f.Text) || total > maxProjectBytes {
			return p, malformed
		}
		seen[key] = true
		if !strings.Contains(f.Path, "/") {
			if p.Root != "" || !strings.HasSuffix(f.Path, ".xml") {
				return p, malformed
			}
			p.Root = f.Path
		}
		if strings.HasSuffix(f.Path, ".xml") {
			b := []byte(f.Text)
			var header struct{ XMLName xml.Name }
			if xml.Unmarshal(b, &header) != nil {
				return p, malformed
			}
			if err := walkXML(b, header.XMLName, func(stack []xml.StartElement, _, _ int) *fault {
				node := stack[len(stack)-1]
				if node.Name.Space == mdNamespace {
					if id := strings.ToLower(attr(node, "uuid")); id != "" {
						if !uuid.MatchString(id) {
							return malformed
						}
						if ids[id] {
							return duplicateID
						}
						ids[id] = true
					}
				}
				return nil
			}); err != nil {
				return p, err
			}
		}
	}
	if p.Root == "" {
		return p, malformed
	}
	p.Kind = kind
	p.Files = sourceTree(source)
	var meta struct {
		XMLName xml.Name
		Format  string `xml:"version,attr"`
		Items   []struct {
			XMLName xml.Name
			UUID    string `xml:"uuid,attr"`
			Name    string `xml:"Properties>Name"`
			Purpose string `xml:"Properties>ConfigurationExtensionPurpose"`
		} `xml:",any"`
	}
	if xml.Unmarshal(p.Files[p.Root], &meta) != nil || meta.XMLName != (xml.Name{Space: mdNamespace, Local: "MetaDataObject"}) || meta.Format != "2.20" || len(meta.Items) != 1 {
		return p, malformed
	}
	obj := meta.Items[0]
	p.Name = obj.Name
	expected := map[string]string{"epf": "ExternalDataProcessor", "erf": "ExternalReport", "cfe": "Configuration"}[kind]
	if obj.XMLName != (xml.Name{Space: mdNamespace, Local: expected}) || !uuid.MatchString(obj.UUID) || !safeName(obj.Name) {
		return p, malformed
	}
	if kind == "cfe" {
		if p.Root != "Configuration.xml" || !slices.Contains([]string{"AddOn", "Customization", "Patch"}, obj.Purpose) {
			return p, malformed
		}
	} else {
		if p.Root != p.Name+".xml" {
			return p, malformed
		}
		for name := range p.Files {
			if name != p.Root && !strings.HasPrefix(name, p.Name+"/") {
				return p, malformed
			}
		}
	}
	return p, nil
}

func projectManifest(t, round tree) []FileInfo {
	files := make([]FileInfo, 0, len(t))
	for _, k := range slices.Sorted(maps.Keys(t)) {
		entry := FileInfo{Path: k, SHA: sum(t[k]), Bytes: len(t[k])}
		if b, ok := round[k]; ok {
			entry.Round = sum(b)
			switch {
			case entry.Round == entry.SHA:
				entry.Comparison = "identical"
			case comparePackage(projectTree{Files: tree{k: t[k]}}, tree{k: b}) == nil:
				entry.Comparison = "normalized"
			default:
				entry.Comparison = "changed"
			}
		} else if round != nil {
			entry.Comparison = "missing"
		}
		files = append(files, entry)
	}
	return files
}

// A package directory is always new. Reject aliases, non-regular entries,
// server-generated files supplied as inputs, and platform-specific names.
func writeProject(dir string, t tree) *fault {
	if !validDir(filepath.Dir(dir)) || os.Mkdir(dir, 0700) != nil || !validDir(dir) {
		return incomplete
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return denied
	}
	defer root.Close()
	for n, b := range t {
		rel := filepath.FromSlash(n)
		if !packagePath(n) || root.MkdirAll(filepath.Dir(rel), 0700) != nil || writeNew(filepath.Join(dir, rel), b) != nil {
			return denied
		}
	}
	return nil
}

func packageFiles(dir string, export bool) (tree, *fault) {
	if !validDir(dir) {
		return nil, denied
	}
	t := tree{}
	remain := int64(8 * maxProjectBytes)
	count := 0
	err := filepath.WalkDir(dir, func(n string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		count++
		if count > maxSourceFiles*16 {
			return quota
		}
		if d.IsDir() {
			if !validDir(n) {
				return denied
			}
			return nil
		}
		rel, err := filepath.Rel(dir, n)
		if err != nil || !d.Type().IsRegular() {
			return denied
		}
		key := filepath.ToSlash(rel)
		if export && key == "ConfigDumpInfo.xml" {
			return nil
		}
		if len(t) >= maxSourceFiles || !packagePath(key) {
			return malformed
		}
		data, err := readSmall(n, remain)
		if err != nil || len(data) == 0 {
			return malformed
		}
		t[key] = data
		remain -= int64(len(data))
		return nil
	})
	if err != nil || len(t) == 0 {
		return nil, malformed
	}
	return t, nil
}

func (e *Engine) project(j *record, in Input) *fault {
	p, f := sourcePackage(in.Kind, in.Files)
	if f != nil {
		return f
	}
	root := e.workDir(j.Request)
	if !validDir(filepath.Dir(root)) || os.Mkdir(root, 0700) != nil {
		return incomplete
	}
	return e.saveProject(j, p, root)
}
func (e *Engine) saveProject(j *record, p projectTree, root string) *fault {
	if f := writeProject(filepath.Join(root, "project"), p.Files); f != nil {
		return f
	}
	j.Project = "project_" + j.Request
	j.SourceSHA = treeDigest(p.Files)
	j.Manifest = projectManifest(p.Files, nil)
	j.Kind = p.Kind
	j.Name = p.Name
	j.Results = []string{"files", "project_file"}
	j.Effect = "sources_saved"
	return nil
}

func (e *Engine) loadProject(id, sha string, h head) (projectTree, *fault) {
	if !idWithPrefix(id, "project_") || !digestKey.MatchString(sha) {
		return projectTree{}, invalid
	}
	r, f := e.read(strings.TrimPrefix(id, "project_"))
	if f != nil || r.Operation != "dev_project" || r.State != "completed" || r.Workspace != h.Workspace || r.Revision != h.Revision || r.SourceSHA != sha || r.Project != id {
		return projectTree{}, stale
	}
	t, f := packageFiles(filepath.Join(e.workDir(r.Request), "project"), false)
	if f != nil || treeDigest(t) != sha {
		return projectTree{}, stale
	}
	files := make([]SourceFile, 0, len(t))
	for k, b := range t {
		files = append(files, SourceFile{k, string(b)})
	}
	return sourcePackage(r.Kind, files)
}

// Compare framed tokens. Namespace declarations matter even when the only
// reference to a prefix is a QName stored in a text node or attribute value.
// Preserve whitespace-only values and xml:space. Ignore newline indentation
// between elements, never the contents of a leaf.
func normalizedXML(b []byte) (string, error) {
	out := sha256.New()
	d := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(b, []byte("\ufeff"))))
	enc := json.NewEncoder(out)
	var preserve []bool
	var pending []byte
	afterEnd, seen := false, false
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		if len(pending) > 0 {
			_, start := tok.(xml.StartElement)
			if !start && !afterEnd {
				if err := enc.Encode(string(pending)); err != nil {
					return "", err
				}
			}
			pending = nil
		}
		switch v := tok.(type) {
		case xml.StartElement:
			if len(preserve) >= 96 || len(preserve) == 0 && seen || len(v.Attr) > 256 {
				return "", malformed
			}
			seen = true
			keep := len(preserve) > 0 && preserve[len(preserve)-1]
			for _, a := range v.Attr {
				if a.Name.Space == "http://www.w3.org/XML/1998/namespace" && a.Name.Local == "space" {
					keep = a.Value != "default"
				}
			}
			preserve = append(preserve, keep)
			slices.SortFunc(v.Attr, func(a, b xml.Attr) int {
				return strings.Compare(a.Name.Space+"\x00"+a.Name.Local, b.Name.Space+"\x00"+b.Name.Local)
			})
			tok = v
		case xml.EndElement:
			preserve = preserve[:len(preserve)-1]
		case xml.CharData:
			if len(preserve) == 0 {
				if len(bytes.TrimSpace(v)) != 0 {
					return "", malformed
				}
				continue
			}
			if !preserve[len(preserve)-1] && bytes.Contains(v, []byte("\n")) && len(bytes.Trim(v, " \t\r\n")) == 0 {
				pending = bytes.Clone(v)
				continue
			}
			tok = string(v)
		case xml.ProcInst:
			if seen || v.Target != "xml" {
				return "", malformed
			}
			continue
		case xml.Directive:
			return "", malformed
		case xml.Comment:
			tok = struct{ Comment string }{string(v)}
		}
		_, afterEnd = tok.(xml.EndElement)
		if err = enc.Encode(tok); err != nil {
			return "", err
		}
	}
	if !seen || len(preserve) != 0 {
		return "", malformed
	}
	return string(out.Sum(nil)), nil
}

func comparePackage(p projectTree, actual tree) *fault {
	if len(p.Files) != len(actual) {
		return mismatch
	}
	for n, b := range p.Files {
		other, ok := actual[n]
		if !ok {
			return mismatch
		}
		if bytes.Equal(b, other) {
			continue
		}
		if strings.HasSuffix(n, ".bsl") {
			text := func(x []byte) string {
				return strings.ReplaceAll(strings.TrimPrefix(string(x), "\ufeff"), "\r\n", "\n")
			}
			if text(b) != text(other) {
				return mismatch
			}
		} else {
			a, err := normalizedXML(b)
			got, err2 := normalizedXML(other)
			if err != nil || err2 != nil || a != got {
				return mismatch
			}
		}
	}
	return nil
}
