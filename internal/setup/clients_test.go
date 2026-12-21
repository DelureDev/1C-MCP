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
		live, queries bool
		count         int
	}{{false, false, 21}, {true, false, 12}, {true, true, 18}} {
		dir := t.TempDir()
		for i := 0; i < 2; i++ {
			if err := WriteClients(io.Discard, exe, cfg, dir, tc.live, tc.queries); err != nil {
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
			if server.Command != exe || len(server.Args) < 4 || server.Args[3] != cfg || strings.Contains(string(data), "--allow-queries") != tc.queries {
				t.Fatal(string(data))
			}
			if name == "agentport.json" {
				if len(v.Permissions) != tc.count {
					t.Fatal(v.Permissions)
				}
				for _, value := range v.Permissions {
					if value != "ask" {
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
		if WriteClients(io.Discard, exe, cfg, dir, tc.live, tc.queries) == nil {
			t.Fatal("overwrote user config")
		}
		if after, err := os.ReadFile(edited); err != nil || string(after) != "# my edits" {
			t.Fatal("custom policy changed")
		}
	}
	if WriteClients(io.Discard, exe, cfg, root, false, true) == nil {
		t.Fatal("demo accepted live opt-in")
	}
}
