package developer

import (
	"context"
	"encoding/xml"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Designer can report every parent command as missing when it checks an
// adopted form without the parent's BSL module. Retain the native 101. Only a
// complete, independently verified set of untouched commands has this status.
type InheritedCommand struct {
	Module  string `json:"module_id"`
	Name    string `json:"command"`
	Handler string `json:"handler"`
	Line    int    `json:"line"`
}

var (
	handlerVerification = &fault{Code: "HANDLER_VERIFICATION_FAILED", Message: "Не удалось подтвердить обработчики расширения и основной формы. Проверьте область профиля, команды, события и модули."}
	extensionFailure    = regexp.MustCompile(`^([\p{L}\p{Nd}_]+) ([\p{L}\p{Nd}_.]+\.Форма) Отсутствует обработчик:[ \t]+([\p{L}\p{Nd}_]+) "([\p{L}\p{Nd}_]+)"$`)
)

func declarativeForm(t tree, s scope) bool {
	for k := range t {
		if strings.EqualFold(k, s.BSL) {
			return false
		}
	}
	found := false
	bad := walkXML(t[s.XML], xml.Name{Space: formNamespace, Local: "Form"}, func(nodes []xml.StartElement, _, _ int) *fault {
		n := nodes[len(nodes)-1]
		switch n.Name.Local {
		case "Form":
			if len(nodes) != 1 || attr(n, "version") != "2.20" {
				return malformed
			}
		case "BaseForm":
			if found || len(nodes) != 2 || n.Name.Space != formNamespace || attr(n, "version") != "2.20" {
				return malformed
			}
			found = true
		case "Events", "Event", "Commands", "Command", "Action", "CommandName":
			return malformed
		}
		return nil
	})
	return bad == nil && found
}

func adoptedForm(id string, parent, extension []byte) bool {
	type formInfo struct {
		XMLName xml.Name `xml:"http://v8.1c.ru/8.3/MDClasses MetaDataObject"`
		Forms   []struct {
			UUID       string `xml:"uuid,attr"`
			Properties []struct {
				Name   []string `xml:"http://v8.1c.ru/8.3/MDClasses Name"`
				Type   []string `xml:"http://v8.1c.ru/8.3/MDClasses ObjectBelonging"`
				Parent []string `xml:"http://v8.1c.ru/8.3/MDClasses ExtendedConfigurationObject"`
			} `xml:"http://v8.1c.ru/8.3/MDClasses Properties"`
		} `xml:"http://v8.1c.ru/8.3/MDClasses Form"`
	}
	var a, b formInfo
	for _, v := range []struct {
		data []byte
		dst  *formInfo
	}{{parent, &a}, {extension, &b}} {
		if xml.Unmarshal(v.data, v.dst) != nil || len(v.dst.Forms) != 1 {
			return false
		}
		f := v.dst.Forms[0]
		if !uuid.MatchString(f.UUID) || len(f.Properties) != 1 || len(f.Properties[0].Name) != 1 || !strings.HasSuffix(id, "."+f.Properties[0].Name[0]) {
			return false
		}
	}
	p := b.Forms[0].Properties[0]
	return len(p.Type) == 1 && p.Type[0] == "Adopted" && len(p.Parent) == 1 && p.Parent[0] == a.Forms[0].UUID && b.Forms[0].UUID != p.Parent[0]
}

func parentCommands(id string, base, submitted tree) map[string]InheritedCommand {
	s, ok := parseScope(id)
	if !ok || s.XML == "" || !declarativeForm(submitted, s) || !adoptedForm(id, base[s.Meta], submitted[s.Meta]) {
		return nil
	}
	m, f := analyze(id, base)
	if f != nil {
		return nil
	}
	var form struct {
		Groups []struct {
			Items []struct {
				Name    string   `xml:"name,attr"`
				Actions []string `xml:"http://v8.1c.ru/8.3/xcf/logform Action"`
			} `xml:"http://v8.1c.ru/8.3/xcf/logform Command"`
		} `xml:"http://v8.1c.ru/8.3/xcf/logform Commands"`
	}
	if xml.Unmarshal(base[s.XML], &form) != nil || len(form.Groups) != 1 || len(form.Groups[0].Items) > 512 {
		return nil
	}
	out := map[string]InheritedCommand{}
	for _, cmd := range form.Groups[0].Items {
		if !ident.MatchString(cmd.Name) || len(cmd.Actions) != 1 || !ident.MatchString(cmd.Actions[0]) {
			return nil
		}
		sym, ok := m.symbol(cmd.Actions[0])
		if !ok || sym.Kind != "procedure" || sym.Name != cmd.Actions[0] || out[strings.ToLower(cmd.Name)].Name != "" {
			return nil
		}
		out[strings.ToLower(cmd.Name)] = InheritedCommand{Module: id, Name: cmd.Name, Handler: sym.Name, Line: sym.Start}
	}
	return out
}

func verifiedCommands(c config, base tree, p projectTree, text string) []InheritedCommand {
	if p.Kind != "cfe" || text == "" || strings.Count(text, "\n") >= 512 {
		return nil
	}
	pending := map[string]map[string]InheritedCommand{}
	var verified []InheritedCommand
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		fields := extensionFailure.FindStringSubmatch(line)
		if fields == nil || fields[1] != p.Name {
			return nil
		}
		id := resolveLocation(c.Scopes, fields[2])
		if id == "" || id+".Форма" != fields[2] {
			return nil
		}
		cmds, seen := pending[id]
		if !seen {
			cmds = parentCommands(id, base, p.Files)
			pending[id] = cmds
		}
		key := strings.ToLower(fields[3])
		cmd, ok := cmds[key]
		if !ok || cmd.Name != fields[3] || cmd.Handler != fields[4] {
			return nil
		}
		delete(cmds, key)
		verified = append(verified, cmd)
	}
	for _, cmds := range pending {
		if len(cmds) > 0 {
			return nil
		}
	}
	return verified
}

func (e *Engine) checkExtensionHandlers(ctx context.Context, d *driver, j *record) *fault {
	// Parent form text is local evidence, never appended to the workspace
	// grant. Export only explicitly registered forms actually adopted here.
	var selected []string
	for _, id := range d.c.owner.Parents {
		s, ok := parseScope(id)
		if !ok || s.XML == "" {
			return denied
		}
		if _, found := d.pkg.Files[s.Meta]; found {
			selected = append(selected, id)
		}
	}
	if len(selected) > 0 {
		evidence := *d
		evidence.c.Scopes = selected
		if f := e.native(ctx, &evidence, j, "export", "parent-evidence", nil); f != nil {
			return f
		}
		parent, f := readExport(evidence.c, filepath.Join(d.root, "parent-evidence"))
		if f != nil {
			return f
		}
		oldConfig, oldBase := d.c, d.baseTree
		defer func() { d.c, d.baseTree = oldConfig, oldBase }()
		d.c.Scopes = append(slices.Clone(d.c.Scopes), selected...)
		d.baseTree = maps.Clone(oldBase)
		for k, b := range parent {
			if previous, ok := oldBase[k]; ok && sum(previous) != sum(b) {
				return stale
			}
			d.baseTree[k] = b
		}
	}
	if f := e.native(ctx, d, j, "extension-handlers", "handlers", nil); f != nil {
		return f
	}
	if len(d.inherited) == 0 {
		return nil
	}
	idx := len(j.Steps) - 1
	if f := e.native(ctx, d, j, "configuration", "base-handlers", nil); f != nil {
		return f
	}
	if parent := j.Steps[len(j.Steps)-1]; parent.Exit != 0 || parent.Status != "passed" {
		j.Steps[idx].Status = "failed"
		return handlerVerification
	}
	j.Steps[idx].Status = "inherited_verified"
	j.Steps[idx].Inherited = len(d.inherited)
	j.Commands = d.inherited
	j.Results = append(j.Results, "inherited_commands")
	return nil
}
