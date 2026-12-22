package setup

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClientSnippets(t *testing.T) {
	root := t.TempDir()
	exe := filepath.Join(root, "Касса и склад", "1c-mcp.exe")
	cfg := filepath.Join(root, "пример", "profile.json")
	for _, tc := range []struct {
		live, queries, writes bool
		count                 int
	}{{false, false, false, 22}, {true, false, false, 12}, {true, true, false, 20}, {true, false, true, 16}, {true, true, true, 24}} {
		dir := t.TempDir()
		for i := 0; i < 2; i++ {
			if err := WriteClients(io.Discard, exe, cfg, dir, tc.live, tc.queries, tc.writes); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range []string{"agentport.json", "cursor.json", "claude-desktop.json"} {
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			var v struct {
				MCPServers map[string]struct {
					Command string
					Args    []string
				}
				Permissions map[string]string
			}
			if err = json.Unmarshal(data, &v); err != nil {
				t.Fatal(err)
			}
			server := v.MCPServers["onec"]
			if server.Command != exe || len(server.Args) < 4 || server.Args[3] != cfg || strings.Contains(string(data), "--allow-queries") != tc.queries || strings.Contains(string(data), "--allow-writes") != tc.writes {
				t.Fatal(string(data))
			}
			if name == "agentport.json" {
				if len(v.Permissions) != tc.count {
					t.Fatal(v.Permissions)
				}
				for name, value := range v.Permissions {
					want := "ask"
					switch name {
					case "onec.apply_change", "onec.get_change_status", "onec.get_write_policy", "onec.preview_change":
						if tc.writes {
							want = "allow"
						}
					}
					if value != want {
						t.Fatal("unapproved default")
					}
				}
			} else if len(v.Permissions) != 0 {
				t.Fatal("unexpected permissions")
			}
		}
		edited := filepath.Join(dir, "codex.toml")
		if err := os.WriteFile(edited, []byte("# my edits"), 0600); err != nil {
			t.Fatal(err)
		}
		if WriteClients(io.Discard, exe, cfg, dir, tc.live, tc.queries, tc.writes) == nil {
			t.Fatal("overwrote user config")
		}
		if after, err := os.ReadFile(edited); err != nil || string(after) != "# my edits" {
			t.Fatal("custom policy changed")
		}
	}
	if WriteClients(io.Discard, exe, cfg, root, false, true, false) == nil || WriteClients(io.Discard, exe, cfg, root, false, false, true) == nil {
		t.Fatal("demo accepted live opt-in")
	}
}

func TestAnalysisClientSnippets(t *testing.T) {
	root := t.TempDir()
	exe, cfg := filepath.Join(root, "server.exe"), filepath.Join(root, "profile.json")
	for _, test := range []struct {
		live, reads bool
		dir         string
		count       int
	}{
		{false, true, "", 0}, {true, false, root, 0}, {true, true, "relative", 0},
		{true, true, filepath.Join(root, "missing"), 0}, {true, true, "", 27}, {true, true, root, 28},
	} {
		dest := t.TempDir()
		err := WriteConfiguredClients(io.Discard, exe, cfg, dest, test.live, false, false, test.reads, test.dir)
		if test.count == 0 {
			if err == nil {
				t.Fatal("unsafe config", test)
			}
			files, e := os.ReadDir(dest)
			if e != nil || len(files) != 0 {
				t.Fatal("partial files")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		raw, e := os.ReadFile(filepath.Join(dest, HostFile))
		var v struct{ Permissions map[string]string }
		if e != nil || json.Unmarshal(raw, &v) != nil || len(v.Permissions) != test.count ||
			v.Permissions["onec.run_report"] != "ask" || v.Permissions["onec.execute_query"] != "ask" ||
			(v.Permissions["onec.export_read"] == "ask") != (test.dir != "") ||
			!strings.Contains(string(raw), "--allow-analysis") || strings.Contains(string(raw), "--allow-writes") ||
			strings.Contains(string(raw), "--export-dir") != (test.dir != "") {
			t.Fatal(string(raw), e)
		}
	}
}
