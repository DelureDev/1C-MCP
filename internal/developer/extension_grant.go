package developer

import "strings"

// ExtensionUpdateGrant is provisioned locally by the owner. SourceSHA pins
// the complete native XML export, not just a name that another CFE can reuse.
type ExtensionUpdateGrant struct {
	Name      string `json:"name"`
	UUID      string `json:"uuid"`
	SourceSHA string `json:"source_sha256"`
}

var extensionIdentity = &fault{Code: "EXTENSION_IDENTITY_MISMATCH", Message: "Существующее расширение не совпадает с разрешённым исходным состоянием или изменены идентификаторы метаданных. Применение запрещено."}

func validExtensionUpdates(enabled, extensions, restore bool, grants []ExtensionUpdateGrant) bool {
	if enabled != (len(grants) > 0) || enabled && (!extensions || !restore) || len(grants) > 16 {
		return false
	}
	seen := map[string]bool{}
	for _, g := range grants {
		key := strings.ToLower(g.Name)
		if !safeName(g.Name) || !uuid.MatchString(g.UUID) || !digestKey.MatchString(g.SourceSHA) || seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}
