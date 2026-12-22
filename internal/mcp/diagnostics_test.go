package mcp

import (
	"onec-mcp/internal/app"
	"onec-mcp/internal/auditlog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRejectedResultDeliveredAndAudited(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	log, err := auditlog.Open(path, "test")
	if err != nil {
		t.Fatal(err)
	}
	result := app.Result{OK: true, CallID: "call", Data: map[string]any{"state": "rejected", "rolled_back": true}}
	reply, err := encode(result, app.ApplyChange, log, time.Now())
	if err != nil || reply.IsError {
		t.Fatalf("reply %v error %v", reply, err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"status":"WRITE_REJECTED"`) {
		t.Fatal(string(raw))
	}
	if reply.StructuredContent.(app.Result).Data.(map[string]any)["state"] != "rejected" {
		t.Fatal(reply)
	}
}
