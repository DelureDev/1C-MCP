package developer

import (
	"bytes"
	"context"
	"encoding/xml"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

func (c config) extensionUpdate(name string) (ExtensionUpdateGrant, bool) {
	if c.AllowExtensionUpdates && c.AllowExtensions && c.AllowRestore {
		for _, g := range c.ExtensionUpdates {
			if g.Name == name {
				return g, true
			}
		}
	}
	return ExtensionUpdateGrant{}, false
}

func extensionUUID(p projectTree) string {
	var m struct {
		Configuration struct {
			UUID string `xml:"uuid,attr"`
		} `xml:"Configuration"`
	}
	if xml.Unmarshal(p.Files["Configuration.xml"], &m) != nil {
		return ""
	}
	return m.Configuration.UUID
}

// Each metadata UUID remains attached to the same named object in the same
// file. New objects may be added, but removal/replacement is not an edit.
func metadataIdentities(b []byte) (map[string]string, *fault) {
	out := map[string]string{}
	type node struct {
		XMLName   xml.Name
		UUID      string `xml:"uuid,attr"`
		Name      string `xml:"Properties>Name"`
		Belonging string `xml:"Properties>ObjectBelonging"`
		Extended  string `xml:"Properties>ExtendedConfigurationObject"`
		Internal  struct {
			Types []struct {
				Name     string `xml:"name,attr"`
				Category string `xml:"category,attr"`
				TypeID   string `xml:"TypeId"`
				ValueID  string `xml:"ValueId"`
			} `xml:"GeneratedType"`
			Objects []struct {
				ClassID  string `xml:"ClassId"`
				ObjectID string `xml:"ObjectId"`
			} `xml:"ContainedObject"`
		} `xml:"InternalInfo"`
		Children struct {
			Items []node `xml:",any"`
		} `xml:"ChildObjects"`
	}
	var visit func(node, string) *fault
	visit = func(n node, parent string) *fault {
		if n.UUID == "" {
			return nil
		}
		if n.XMLName.Space != mdNamespace || !uuid.MatchString(n.UUID) || !safeName(n.Name) {
			return malformed
		}
		id := strings.ToLower(n.UUID)
		if out[id] != "" {
			return duplicateID
		}
		out[id] = parent + "/" + n.XMLName.Local + "." + n.Name + "|" + n.Belonging + "|" + n.Extended + "|" + hashJSON(n.Internal)
		for _, child := range n.Children.Items {
			if f := visit(child, out[id]); f != nil {
				return f
			}
		}
		return nil
	}
	var m struct {
		Items []node `xml:",any"`
	}
	if xml.Unmarshal(b, &m) != nil {
		return nil, malformed
	}
	for _, n := range m.Items {
		if f := visit(n, ""); f != nil {
			return nil, f
		}
	}
	return out, nil
}

func extensionDelta(before tree, p projectTree, g ExtensionUpdateGrant) ([]Change, *fault) {
	if p.Kind != "cfe" || p.Name != g.Name || extensionUUID(p) != g.UUID || extensionUUID(projectTree{Files: before}) != g.UUID || treeDigest(before) != g.SourceSHA {
		return nil, extensionIdentity
	}
	for name, b := range before {
		after, ok := p.Files[name]
		if !ok {
			return nil, extensionIdentity
		}
		if !strings.HasSuffix(name, ".xml") {
			continue
		}
		oldIDs, f := metadataIdentities(b)
		if f != nil {
			return nil, f
		}
		newIDs, f := metadataIdentities(after)
		if f != nil {
			return nil, f
		}
		for id, identity := range oldIDs {
			if newIDs[id] != identity {
				return nil, extensionIdentity
			}
		}
	}
	var changes []Change
	for _, name := range slices.Sorted(maps.Keys(p.Files)) {
		if bytes.Equal(before[name], p.Files[name]) {
			continue
		}
		if _, ok := before[name]; !ok && !extensionAddition(name, p.Files[name]) {
			return nil, denied
		}
		kind := "extension_edit"
		if before[name] == nil {
			kind = "extension_add"
		}
		a, b := []rune(string(before[name])), []rune(string(p.Files[name]))
		const block = 2048
		for i := 0; i*block < max(len(a), len(b)); i++ {
			lo := i * block
			changes = append(changes, Change{Kind: kind, Module: name, Member: strconv.Itoa(i + 1), Before: string(a[min(lo, len(a)):min(lo+block, len(a))]), After: string(b[min(lo, len(b)):min(lo+block, len(b))])})
		}
	}
	return changes, nil
}

func extensionAdditionPath(name string) bool {
	parts := strings.Split(name, "/")
	if len(parts) < 2 {
		return false
	}
	// No roles, privileges, services, scheduled jobs or arbitrary metadata.
	if !slices.Contains([]string{"Catalogs", "CommonModules", "Documents", "Reports", "DataProcessors", "Languages", "EventSubscriptions"}, parts[0]) {
		return false
	}
	if len(parts) == 2 {
		return path.Ext(name) == ".xml"
	}
	if parts[2] == "Ext" {
		return strings.HasSuffix(name, ".bsl")
	}
	if parts[2] == "Forms" {
		return strings.HasSuffix(name, ".xml") || strings.HasSuffix(name, "/Ext/Form/Module.bsl")
	}
	return parts[2] == "Templates" && strings.HasSuffix(name, ".xml")
}

func extensionAddition(name string, b []byte) bool {
	if !extensionAdditionPath(name) {
		return false
	}
	if !strings.HasSuffix(name, ".xml") {
		return true
	}
	parts := strings.Split(name, "/")
	// Content XML is checked by the native syntax/handler/preflight gates and
	// exact round trip; metadata descriptors must bind their path and identity.
	if slices.Contains(parts, "Ext") {
		return true
	}
	kinds := map[string]string{"Catalogs": "Catalog", "CommonModules": "CommonModule", "Documents": "Document", "Reports": "Report", "DataProcessors": "DataProcessor", "Languages": "Language", "EventSubscriptions": "EventSubscription", "Forms": "Form", "Templates": "Template"}
	var m struct {
		XMLName xml.Name
		Version string            `xml:"version,attr"`
		Items   []metadataElement `xml:",any"`
	}
	if xml.Unmarshal(b, &m) != nil || m.XMLName != (xml.Name{Space: mdNamespace, Local: "MetaDataObject"}) || m.Version != "2.20" || len(m.Items) != 1 {
		return false
	}
	n := m.Items[0]
	kind := kinds[parts[len(parts)-2]]
	return kind != "" && n.XMLName == (xml.Name{Space: mdNamespace, Local: kind}) && n.Name == strings.TrimSuffix(parts[len(parts)-1], ".xml") && uuid.MatchString(n.UUID)
}

// Verify the owner-pinned old extension independently in every pristine copy,
// before any import or binary load. Unregistered names keep absence-only mode.
func (e *Engine) extensionTarget(ctx context.Context, d *driver, j *record) *fault {
	g, update := d.c.extensionUpdate(d.pkg.Name)
	if !update {
		return e.native(ctx, d, j, "extension-absent", "free", nil)
	}
	if extensionUUID(d.pkg) != g.UUID {
		return extensionIdentity
	}
	if f := e.native(ctx, d, j, "extension-export", "existing", nil); f != nil {
		return f
	}
	before, f := packageFiles(filepath.Join(d.root, "existing"), true)
	if f != nil {
		return f
	}
	changes, f := extensionDelta(before, d.pkg, g)
	if f != nil {
		return f
	}
	if len(j.Changes) > 0 && hashJSON(j.Changes) != hashJSON(changes) {
		return stale
	}
	if j.ExtensionBaseline != "" && j.ExtensionBaseline != g.SourceSHA {
		return extensionIdentity
	}
	d.existing = before
	j.ExtensionBaseline = g.SourceSHA
	j.Changes = changes
	if j.Operation == "dev_build" && !slices.Contains(j.Results, "diff") {
		j.Results = append(j.Results, "diff")
	}
	return nil
}
