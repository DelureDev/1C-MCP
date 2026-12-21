package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"onec-mcp/internal/profile"
)

func TestWizardAndDoctor(t *testing.T) {
	root := t.TempDir()
	for _, key := range []string{"HOME", "APPDATA", "XDG_CONFIG_HOME"} {
		t.Setenv(key, root)
	}
	var out bytes.Buffer
	if err := run(t.Context(), nil, strings.NewReader("x\n2\n\n"), &out); err != nil {
		t.Fatal(err)
	}
	folder, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(folder, root) {
		t.Fatal(folder)
	}
	dir := filepath.Join(folder, "OneCMCP", "demo", "accountant")
	path := filepath.Join(dir, "profile.json")
	p, err := profile.Load(path)
	if err != nil || p.Persona != "accountant" || len(p.Bases) != 1 || !strings.Contains(out.String(), "[OK] demo_bp") {
		t.Fatal(out.String(), p, err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "agentport.json"))
	if err != nil || !json.Valid(data) || strings.Contains(string(data), "password") {
		t.Fatal(err, string(data))
	}
	p.Bases[0].User = "00000000-0000-4000-8000-000000000000"
	raw, _ := json.Marshal(p)
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err = run(t.Context(), []string{"doctor", "--config", path}, nil, &out); err == nil || !strings.Contains(out.String(), "CONTEXT_CHANGED") {
		t.Fatal(err, out.String())
	}
	if err = run(t.Context(), []string{"setup", "--demo", "accountant", "--dir", dir}, nil, &out); err == nil {
		t.Fatal("setup replaced a changed binding")
	}
}

func TestNoImplicitLiveMode(t *testing.T) {
	for _, args := range [][]string{{"serve"}, {"serve", "--config", "relative.json"}, {"serve", "--stdio", "--config", "relative.json"}, {"doctor"}, {"setup", "--url", "https://invalid.invalid"}, {"setup", "--demo", "root"}} {
		var out bytes.Buffer
		if err := run(t.Context(), args, nil, &out); err == nil || out.Len() != 0 {
			t.Fatal(args, out.String())
		}
	}
}
