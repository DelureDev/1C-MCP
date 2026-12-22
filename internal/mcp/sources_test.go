package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"onec-mcp/internal/app"
	"onec-mcp/internal/auditlog"
	"onec-mcp/internal/domain"
	"onec-mcp/internal/profile"
	"onec-mcp/internal/setup"
	"onec-mcp/internal/source"
)

type liveCodeReader struct {
	info   domain.Info
	hidden atomic.Bool
	hits   atomic.Int32
}

func (r *liveCodeReader) Info(ctx context.Context, base, id string) (domain.Info, *domain.Fault) {
	if base != "one" {
		return domain.Info{}, domain.Unavailable
	}
	return r.info, nil
}
func (r *liveCodeReader) Read(ctx context.Context, base, id string, info domain.Info, route domain.Route, args map[string]any) (map[string]any, *domain.Fault) {
	r.hits.Add(1)
	if r.hidden.Load() || base != "one" || route != domain.Describe || args["object"] != "Документ.Пример" || len(args) != 3 {
		return nil, domain.Denied
	}
	return map[string]any{"item": map[string]any{"object": args["object"]}}, nil
}

func TestLiveSourcesOverMCP(t *testing.T) {
	dir := t.TempDir()
	dump := filepath.Join(dir, "local-only")
	if err := os.MkdirAll(filepath.Join(dump, "Documents", "Пример", "Ext"), 0700); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"Configuration.xml":    `<MetaDataObject><Configuration uuid="1"><Properties><Name>Проба</Name><Version>2</Version></Properties><ChildObjects><Document>Пример</Document></ChildObjects></Configuration></MetaDataObject>`,
		"ConfigDumpInfo.xml":   `<ConfigDumpInfo format="Hierarchical"><ConfigVersions><Metadata name="Configuration.Проба" id="1" configVersion="2"/><Metadata name="Document.Пример" id="2" configVersion="1"/><Metadata name="Document.Пример.ObjectModule" id="2.0" configVersion="1"/></ConfigVersions></ConfigDumpInfo>`,
		"Documents/Пример.xml": `<MetaDataObject><Document uuid="2"><Properties><Name>Пример</Name><Posting>Allow</Posting></Properties></Document></MetaDataObject>`,
		"Documents/Пример/Ext/ObjectModule.bsl": `Процедура ОбработкаЗаполнения()
    Переменная = "НЕ_ЛОГИРОВАТЬ";
КонецПроцедуры`,
	} {
		if err := os.WriteFile(filepath.Join(dump, k), []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
	}
	b := profile.LiveBase{Binding: domain.Binding{Base: domain.Base{ID: "one", Label: "Модель"}, Instance: "11000000-0000-4000-8000-000000000001", User: "31000000-0000-4000-8000-000000000001"}, Endpoint: "https://localhost/one"}
	b.Credential = profile.CredentialTarget(b)
	p := profile.Profile{Format: profile.LiveFormat, LiveBases: []profile.LiveBase{b}}
	r := &liveCodeReader{info: domain.Info{Database: domain.Database{API: "1.0", Config: "Проба", Version: "2", CFE: "0.11.0", Platform: "8.3", Revision: "1"},
		Instance: b.Instance, User: b.User, Operations: []string{domain.Describe.Operation}, Limits: domain.Limits{PageSize: 50}}}
	ctx := t.Context()
	cfg := filepath.Join(dir, "profile.json")
	if err := profile.SaveNew(cfg, p); err != nil {
		t.Fatal(err)
	}
	grant := filepath.Join(dir, "sources.json")
	if err := source.Prepare(ctx, r, source.Selection{Base: b.ID, Objects: []string{"Документ.Пример"}, Root: dump, Out: grant, IncludeText: true}, io.Discard); err != nil {
		t.Fatal(err)
	}
	svc := app.New(p, r)
	defer svc.Close()
	if slices.ContainsFunc(svc.Tools(), source.IsTool) {
		t.Fatal("live code by default")
	}
	svc.EnableSources([]string{grant})
	logs := filepath.Join(dir, "calls.jsonl")
	log, err := auditlog.Open(logs, "live")
	if err != nil {
		t.Fatal(err)
	}
	server, err := New(svc, log)
	if err != nil {
		t.Fatal(err)
	}
	c, s := sdk.NewInMemoryTransports()
	ss, err := server.Connect(ctx, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := sdk.NewClient(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	cs, err := client.Connect(ctx, c, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	list, err := cs.ListTools(ctx, nil)
	if err != nil || len(list.Tools) != 12+len(source.Tools()) {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "clients")
	exe := filepath.Join(dir, "server.exe")
	if err = setup.WriteConfiguredClients(io.Discard, exe, cfg, target, true, false, false, false, "", grant); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(target, setup.HostFile))
	var settings struct {
		Permissions map[string]string `json:"permissions"`
		Servers     map[string]struct {
			Args []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err != nil || json.Unmarshal(raw, &settings) != nil || len(settings.Permissions) != len(list.Tools) ||
		!slices.Equal(settings.Servers["onec"].Args, []string{"serve", "--stdio", "--config", cfg, "--sources", grant}) {
		t.Fatal("client config")
	}
	for _, tool := range list.Tools {
		if !tool.Annotations.ReadOnlyHint || settings.Permissions["onec."+tool.Name] != "ask" {
			t.Fatal(tool.Name)
		}
	}
	invoke := func(tool string, args map[string]any, want *domain.Fault) map[string]any {
		t.Helper()
		args["base_id"] = "one"
		got, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		v := got.StructuredContent.(map[string]any)
		if got.IsError != (want != nil) || want != nil && v["error"].(map[string]any)["code"] != want.Code {
			t.Fatal(tool, v)
		}
		if got.IsError {
			return nil
		}
		return v["data"].(map[string]any)
	}
	if invoke(app.Capabilities, map[string]any{}, nil)["source_status"] != "ready" || invoke(app.Permissions, map[string]any{}, nil)["can_read_source"] != true {
		t.Fatal("not granted")
	}
	hits := r.hits.Load()
	invoke(source.Search, map[string]any{"text": "value", "path": "../t.bsl", "cursor": "", "limit": 5}, domain.Invalid)
	invoke(source.GetModule, map[string]any{"module_id": "test", "start_line": 1, "line_count": 201}, domain.Invalid)
	if hits != r.hits.Load() {
		t.Fatal("unknown fields reached 1C")
	}
	symbols := invoke(source.Symbols, map[string]any{"text": "заполнения", "limit": 5, "cursor": ""}, nil)
	id := symbols["items"].([]any)[0].(map[string]any)["module_id"]
	request := map[string]any{"module_id": id, "procedure": "ОбработкаЗаполнения", "compact": true, "cursor": "", "limit": 5}
	body := invoke(source.GetProcedure, request, nil)
	if body["text"] != "1 Процедура ОбработкаЗаполнения()\n2     Переменная = \"НЕ_ЛОГИРОВАТЬ\";\n3 КонецПроцедуры\n" {
		t.Fatal("bad projection")
	}
	r.hidden.Store(true)
	if invoke(app.Capabilities, map[string]any{}, nil)["source_status"] != "denied" || invoke(app.Permissions, map[string]any{}, nil)["can_read_source"] != false {
		t.Fatal("cached authority")
	}
	invoke(source.GetProcedure, request, domain.SourceUnavailable)
	r.hidden.Store(false)
	if err = os.Remove(grant); err != nil {
		t.Fatal(err)
	}
	invoke(source.GetProcedure, request, domain.SourceUnavailable)
	if invoke(app.Capabilities, map[string]any{}, nil)["source_status"] != "stale" {
		t.Fatal("stale")
	}
	invoke(app.DescribeObject, map[string]any{"object": "Документ.Пример", "cursor": "", "limit": 1}, nil)
	if err = setup.WriteConfiguredClients(io.Discard, exe, cfg, target, true, false, false, false, "", grant); err == nil {
		t.Fatal("missing source silently accepted")
	}
	log.Close()
	audit, err := os.ReadFile(logs)
	if err != nil || !bytes.Contains(audit, []byte(source.GetProcedure)) {
		t.Fatal("no audit")
	}
	for _, data := range [][]byte{raw, audit} {
		for _, marker := range []string{"НЕ_ЛОГИРОВАТЬ", "ОбработкаЗаполнения", id.(string), b.User, b.Instance, b.Credential, b.Endpoint, "local-only"} {
			if bytes.Contains(data, []byte(marker)) {
				t.Fatal("private field or source escaped")
			}
		}
	}
}
