package developer

import (
	"encoding/xml"
	"path/filepath"
	"strings"
)

var (
	unavailable     = &fault{Code: "SOURCE_UNAVAILABLE", Message: "Не все разрешённые тексты или формы доступны. Проверьте имена модулей, доступность исходников и формат выгрузки."}
	versionMismatch = &fault{Code: "VERSION_MISMATCH", Message: "Имя, версия конфигурации или формат XML не совпали с профилем."}
)

// Select only the files behind the explicit grant. Even a partial dump may
// include binary files, help text and other modules of the selected object.
func readExport(c config, root string) (tree, *fault) {
	t := tree{}
	selected := map[string]bool{"Configuration.xml": true}
	for _, name := range c.Scopes {
		s, ok := parseScope(name)
		if !ok {
			return nil, denied
		}
		selected[s.Meta] = true
		selected[s.BSL] = true
		if s.XML != "" {
			selected[s.XML] = true
		}
	}
	size := 0
	for rel := range selected {
		raw, e := readSmall(filepath.Join(root, filepath.FromSlash(rel)), 32<<20)
		if e != nil {
			return nil, unavailable
		}
		size += len(raw)
		if size > 128<<20 {
			return nil, malformed
		}
		t[rel] = raw
	}
	if e := uniqueMetadata(t); e != nil {
		return nil, e
	}
	var cfg struct {
		XMLVersion string `xml:"version,attr"`
		Name       string `xml:"Configuration>Properties>Name"`
		Version    string `xml:"Configuration>Properties>Version"`
	}
	if xml.Unmarshal(t["Configuration.xml"], &cfg) != nil || cfg.XMLVersion != "2.20" || cfg.Name != c.Configuration || cfg.Version != c.Version {
		return nil, versionMismatch
	}
	for _, name := range c.Scopes {
		s, _ := parseScope(name)
		var meta struct {
			Object struct {
				XMLName xml.Name
				Name    string `xml:"Properties>Name"`
			} `xml:",any"`
		}
		parts := strings.Split(s.Export, ".")
		if xml.Unmarshal(t[s.Meta], &meta) != nil || meta.Object.XMLName.Local != parts[len(parts)-2] || meta.Object.Name != parts[len(parts)-1] {
			return nil, malformed
		}
		if _, e := analyze(name, t); e != nil {
			return nil, e
		}
	}
	return t, nil
}
