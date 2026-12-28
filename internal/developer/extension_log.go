package developer

import (
	"encoding/xml"
	"strings"
)

// 8.3.27 can report creation of tables when a CFE first introduces a
// persistent object. These lines are incidental evidence, never authority
// to modify an object. Still require UpdateDBCfg exit + DumpResult, exact
// installed export and base parity after the native operation.
func (d *driver) extensionApplyLog(text string) bool {
	created := map[string]bool{}
	history := map[string]bool{}
	lastChanged := ""
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if changedObject.MatchString(line) {
			lastChanged, _ = strings.CutPrefix(line, "Объект изменен: ")
			continue
		}
		if name, ok := strings.CutPrefix(line, "Регистрация изменена: "); ok {
			if len(created) == 0 || name != lastChanged || !strings.HasPrefix(name, "РегистрСведений.") {
				return false
			}
			lastChanged = ""
			continue
		}
		lastChanged = ""
		if name, ok := strings.CutPrefix(line, "Новый объект: "); ok {
			if created[name] || !d.newStoredObject(name) {
				return false
			}
			created[name] = true
			continue
		}
		if t, ok := strings.CutPrefix(line, "Создана таблица: "); ok && len(created) > 0 && !history[t] {
			switch t {
			case "DataHistoryVersionsExt", "DataHistoryLatestVerExt", "DataHistoryMetadataExt", "DataHistorySettingsExt":
				history[t] = true
				continue
			}
		}
		return false
	}
	return len(history) == 0 || len(history) == 4
}

func (d *driver) newStoredObject(full string) bool {
	kind, name, ok := strings.Cut(full, ".")
	folder := map[string]string{"Справочник": "Catalogs", "Документ": "Documents"}[kind]
	if !ok || folder == "" || !safeName(name) || d.pkg.Kind != "cfe" || !d.authorized || !d.c.AllowExtensions {
		return false
	}
	file := folder + "/" + name + ".xml"
	src := d.pkg.Files[file]
	if d.existing[file] != nil || !extensionAddition(file, src) {
		return false
	}
	var m struct {
		Item struct {
			Belonging string `xml:"Properties>ObjectBelonging"`
			Extended  string `xml:"Properties>ExtendedConfigurationObject"`
		} `xml:",any"`
	}
	if xml.Unmarshal(src, &m) != nil || m.Item.Extended != "" {
		return false
	}
	return m.Item.Belonging == "" || m.Item.Belonging == "Own"
}
