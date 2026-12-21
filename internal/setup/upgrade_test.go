package setup

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"onec-mcp/internal/profile"
)

func TestPreserveOlderConfig(t *testing.T) {
	for _, tools := range [][]string{
		{"list_bases", "get_capabilities", "get_database_info", "get_permissions"},
		{"list_bases", "get_capabilities", "get_database_info", "get_permissions", "list_metadata", "search_metadata", "describe_object", "get_relations", "get_register_recorders", "list_reports", "describe_report", "get_report_schema", "search_code", "get_module", "get_procedure"},
	} {
		preserveFragment(t, tools)
	}
}
func preserveFragment(t *testing.T, tools []string) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "1c-mcp.exe")
	fragment := fragmentFor(exe, filepath.Join(dir, ProfileFile), tools)
	host := filepath.Join(dir, HostFile)
	if err := profile.SaveNew(host, fragment); err != nil {
		t.Fatal(err)
	}
	original, _ := os.ReadFile(host)
	if err := Create(t.Context(), io.Discard, profile.Analyst, dir, exe); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(host)
	if string(after) != string(original) {
		t.Fatal("older host settings were overwritten")
	}
	if err := os.WriteFile(host, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Create(t.Context(), io.Discard, profile.Analyst, dir, exe); err == nil {
		t.Fatal("expected a profile conflict")
	}
	after, _ = os.ReadFile(host)
	if string(after) != "{}" {
		t.Fatal("custom policy was overwritten")
	}
}
