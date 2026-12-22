package source

import (
	"bytes"
	"encoding/xml"
	"io"
	"slices"
	"strings"
)

// Source may select one concrete object, an entire object family, or a
// configuration-defined type. Keep only the intersection with the grant.
// A nil cache entry denotes a cycle in a chain being resolved.
type typeGroups struct {
	files            *fileset
	ids              map[string]string
	allowed, objects []string
	cache            map[string]map[string]string
}

func (g *typeGroups) match(types, sets []string, depth int) (map[string]string, error) {
	if depth > 16 {
		return nil, tooBig
	}
	out := map[string]string{}
	for _, values := range [][]string{types, sets} {
		for _, v := range values {
			target := strings.TrimSpace(v)
			if _, name, ok := strings.Cut(target, ":"); ok {
				target = name
			}
			if name, ok := strings.CutPrefix(target, "DefinedType."); ok {
				if !identifier.MatchString(name) || !slices.Contains(g.allowed, name) {
					return nil, badDump
				}
				members, seen := g.cache[name]
				if seen && members == nil {
					return nil, badDump
				}
				if !seen {
					g.cache[name] = nil
					raw, e := g.files.read("DefinedTypes/"+name+".xml", maxXML, false)
					if e != nil {
						return nil, e
					}
					node, e := decodeNode(raw, "DefinedType", name)
					if e != nil {
						return nil, e
					}
					g.ids[target] = node.ID
					members, e = g.match(node.Props.Members, node.Props.Nested, depth+1)
					if e != nil {
						return nil, e
					}
					g.cache[name] = members
				}
				for obj := range members {
					if _, exists := out[obj]; !exists {
						out[obj] = target
					}
				}
				continue
			}
			for _, obj := range g.objects {
				prefix, key, _ := strings.Cut(obj, ".")
				base := families[prefix].instance
				if base == "" {
					continue
				}
				if target == base+"."+key {
					out[obj] = ""
				} else if _, exists := out[obj]; target == base && !exists {
					out[obj] = base
				}
			}
		}
	}
	return out, nil
}

// An option's Content is a static dependency. The XML does not say whether
// the option is enabled in the current database, session or organization.
func (c *catalog) functionalOptions(f *fileset, root metaNode, ids map[string]string) error {
	selected := map[string]string{}
	for _, obj := range c.spec.Objects {
		kind, name, _ := strings.Cut(obj, ".")
		selected[families[kind].kind+"."+name] = obj
	}
	for _, name := range root.children("FunctionalOption") {
		if !identifier.MatchString(name) {
			return badDump
		}
		raw, e := f.read("FunctionalOptions/"+name+".xml", maxXML, false)
		if e != nil {
			return e
		}
		node, e := decodeNode(raw, "FunctionalOption", name)
		if e != nil {
			return e
		}
		ids["FunctionalOption."+name] = node.ID
		dec := xml.NewDecoder(bytes.NewReader(raw))
		var stack []string
		for {
			n, _ := dec.InputPos()
			tok, err := dec.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				return badDump
			}
			switch v := tok.(type) {
			case xml.StartElement:
				if v.Name.Local != "Object" || len(stack) != 4 || stack[2] != "Properties" || stack[3] != "Content" {
					if len(stack) > 128 {
						return tooBig
					}
					stack = append(stack, v.Name.Local)
					continue
				}
				var item string
				if dec.DecodeElement(&item, &v) != nil {
					return badDump
				}
				parts := strings.SplitN(strings.TrimSpace(item), ".", 7)
				if len(parts) != 2 && len(parts) != 4 && len(parts) != 6 {
					continue
				}
				obj := selected[parts[0]+"."+parts[1]]
				if obj == "" {
					continue
				}
				var member string
				if len(parts) > 2 {
					if (parts[2] != "TabularSection" && parts[2] != "Attribute") || !identifier.MatchString(parts[3]) {
						continue
					}
					member = parts[3]
					if len(parts) == 6 {
						if parts[2] != "TabularSection" || parts[4] != "Attribute" || !identifier.MatchString(parts[5]) {
							continue
						}
						member += "." + parts[5]
					}
				}
				c.references = append(c.references, reference{Object: obj, Module: "ФункциональнаяОпция." + name, Line: n,
					Kind: "functional_option", Target: name, Member: member})
			case xml.EndElement:
				if len(stack) == 0 {
					return badDump
				}
				stack = stack[:len(stack)-1]
			case xml.Directive:
				return badDump
			}
		}
	}
	return nil
}
