package onedebug

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

const prefix = "http://v8.1c.ru/8.3/debugger/"
const reqNS = prefix + "debugRDBGRequestResponse"
const baseNS = prefix + "debugBaseData"
const bpNS = prefix + "debugBreakpoints"
const calcNS = prefix + "debugCalculations"
const rteNS = prefix + "debugRTEFilter"
const maxResponse = 2 << 20

// node is private: no caller can inject native XML or an arbitrary command.
type node struct {
	XMLName  xml.Name
	Text     string `xml:",chardata"`
	Children []node `xml:",any"`
}

func el(ns, name, text string, children ...node) node {
	return node{XMLName: xml.Name{Space: ns, Local: name}, Text: text, Children: children}
}
func (n node) child(name string) node {
	for _, c := range n.Children {
		if c.XMLName.Local == name {
			return c
		}
	}
	return node{}
}
func (n node) all(name string) []node {
	var out []node
	for _, c := range n.Children {
		if c.XMLName.Local == name {
			out = append(out, c)
		}
	}
	return out
}
func (n node) value(name string) string { return n.child(name).Text }
func num(s string) int                  { i, _ := strconv.Atoi(s); return i }
func decoded(s string) string {
	b, e := base64.StdEncoding.DecodeString(s)
	if e != nil {
		return ""
	}
	if len(b) > 4096 {
		b = b[:4096]
	}
	return string(b)
}
func targetNode(name, id string) node { return el(reqNS, name, "", el(baseNS, "id", id)) }
func moduleNode(name string, m Module, ns string) node {
	c := []node{el(baseNS, "type", m.Type), el(baseNS, "URL", m.URL), el(baseNS, "extensionName", m.ExtensionName), el(baseNS, "objectID", m.ObjectID), el(baseNS, "propertyID", m.PropertyID), el(baseNS, "extId", strconv.Itoa(m.ExtID))}
	if m.Version != "" {
		c = append(c, el(baseNS, "version", m.Version))
	}
	return el(ns, name, "", c...)
}
func parseModule(n node) Module {
	kind := n.value("type")
	// Default members are elided by dbgs (including ConfigModule and
	// extId=0). Identity still has to match both approved UUIDs.
	if kind == "" && n.value("URL") == "" && n.value("extensionName") == "" && n.value("extId") == "" && n.value("objectID") != "" && n.value("propertyID") != "" {
		kind = "ConfigModule"
	}
	return Module{Type: kind, URL: n.value("URL"), ExtensionName: n.value("extensionName"), ObjectID: n.value("objectID"), PropertyID: n.value("propertyID"), ExtID: num(n.value("extId")), Version: n.value("version")}
}
func parseTarget(n node) Target {
	return Target{Selection: Selection{TargetID: n.value("id"), SessionID: n.value("seanceId"), InfoBaseInstanceID: n.value("infoBaseInstanceID")}, InfoBaseAlias: n.value("infoBaseAlias"), SessionNumber: num(n.value("seanceNo")), Type: n.value("targetType")}
}

func (c *Client) call(ctx context.Context, cmd string, children ...node) (node, error) {
	if cmd != "pingDebugUIParams" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
	}
	fields := []node{el(reqNS, "infoBaseAlias", c.cfg.InfoBaseAlias), el(reqNS, "idOfDebuggerUI", c.ui)}
	fields = append(fields, children...)
	b, err := xml.Marshal(el("", "request", "", fields...))
	if err != nil {
		return node{}, err
	}
	u := c.endpoint + "/e1crdbg/rdbg?cmd=" + cmd
	if cmd == "pingDebugUIParams" {
		u += "&dbgui=" + c.ui
		b = nil
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return node{}, err
	}
	r.Header.Set("Content-Type", "application/xml; charset=utf-8")
	r.Header.Set("User-Agent", "1CV8")
	r.Header.Set("Accept", "application/xml")
	resp, err := c.http.Do(r)
	if err != nil {
		return node{}, errors.New("debug server request failed")
	}
	defer resp.Body.Close()
	// dbgs 8.3.27 returns 204 after a five-second empty long poll.
	if cmd == "pingDebugUIParams" && resp.StatusCode == http.StatusNoContent {
		return node{}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return node{}, fmt.Errorf("debug server HTTP status %d", resp.StatusCode)
	}
	b, err = io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return node{}, errors.New("debug server response read failed")
	}
	if len(b) > maxResponse {
		return node{}, errors.New("debug server response exceeds limit")
	}
	if len(bytes.TrimSpace(b)) == 0 {
		// Native 8.3.27 gives HTTP 200 without an XML body for commands
		// returning no value. Discovery and identities require XML.
		switch cmd {
		case "attachDetachDbgTargets", "setBreakpoints", "setAutoAttachSettings", "setBreakOnRTE", "step", "evalLocalVariables":
			if len(b) == 0 {
				return node{}, nil
			}
		}
		return node{}, errors.New("missing debugger response")
	}
	d := xml.NewDecoder(bytes.NewReader(b))
	var result node
	if err = d.Decode(&result); err != nil {
		return node{}, errors.New("invalid debugger XML")
	}
	if result.XMLName.Local != "response" || result.XMLName.Space != baseNS {
		return node{}, errors.New("unexpected debugger response root")
	}
	for {
		t, e := d.Token()
		if e == io.EOF {
			break
		}
		if e != nil {
			return node{}, errors.New("invalid trailing debugger XML")
		}
		if data, ok := t.(xml.CharData); !ok || len(bytes.TrimSpace(data)) != 0 {
			return node{}, errors.New("unexpected trailing debugger XML")
		}
	}
	return result, nil
}
