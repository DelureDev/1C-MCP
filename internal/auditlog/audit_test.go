package auditlog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEvidenceIsOptInAndExcludesSource(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "calls.jsonl")
	evidence := filepath.Join(dir, "demo-results.jsonl")
	log, err := Open(path, "demo")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	log.MCP("1", "demo", "list_bases", "ok", 1, 100)
	if err := log.DemoResult("list_bases", json.RawMessage(`{"unused":true}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(evidence); !os.IsNotExist(err) {
		t.Fatal("unexpected capture")
	}
	if err := log.CaptureDemo(evidence); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"search_code", "get_procedure", "get_module", "execute_query", "other"} {
		if err := log.DemoResult(name, json.RawMessage(`{"secret":true}`)); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.DemoResult("list_bases", json.RawMessage(`{"ok":true}`)); err != nil {
		t.Fatal(err)
	}
	payload, err := os.ReadFile(evidence)
	if err != nil || strings.TrimSpace(string(payload)) != `{"ok":true}` {
		t.Fatal(string(payload), err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "unused") {
		t.Fatal(string(raw), err)
	}
}
