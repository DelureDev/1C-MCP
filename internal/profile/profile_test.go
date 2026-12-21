package profile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStrictLocalProfile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "profile.json")
	p, _ := New(Accountant)
	raw, _ := json.Marshal(p)
	if _, err := Load("profile.json"); err == nil {
		t.Fatal("accepted relative config")
	}
	modified := p
	modified.Bases = append(modified.Bases, p.Bases[0])
	dup, _ := json.Marshal(modified)
	both, _ := New(Analyst)
	both.Persona = Accountant
	extra, _ := json.Marshal(both)
	for _, bad := range []string{
		string(raw) + "{}", string(dup), string(extra), strings.Repeat("x", 16385),
		strings.Replace(string(raw), `"format":`, `"url":"https://example.invalid","format":`, 1),
		strings.Replace(string(raw), `"accountant"`, `"someone"`, 1),
		strings.Replace(string(raw), "demo_bp", "demo_ut", 1),
	} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil {
			t.Fatal("invalid config accepted")
		}
	}
}

func TestSaveNew(t *testing.T) {
	path := filepath.Join(t.TempDir(), "профиль 1.json")
	p, _ := New(Analyst)
	for range 2 {
		if err := SaveNew(path, p); err != nil {
			t.Fatal(err)
		}
	}
	other, _ := New(Accountant)
	if err := SaveNew(path, other); err == nil {
		t.Fatal("overwritten")
	}
	got, err := Load(path)
	if err != nil || len(got.Bases) != 2 || got.Persona != Analyst {
		t.Fatal(err, got)
	}
}
