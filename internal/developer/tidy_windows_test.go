package developer

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsCleanupPinsCandidateAgainstEditor(t *testing.T) {
	dir := fixtureDir(t)
	name := filepath.Join(dir, "module.bsl")
	must(t, os.WriteFile(name, []byte("original"), 0600))
	candidate, err := claimDisposable(name)
	must(t, err)
	defer candidate.Close()
	if os.WriteFile(name, []byte("editor"), 0600) == nil {
		t.Fatal("overwrote the compared file")
	}
	if os.Rename(name, name+".new") == nil {
		t.Fatal("replaced the compared file")
	}
	if os.Remove(name) == nil {
		t.Fatal("deleted the compared file by another handle")
	}
	must(t, candidate.Close())
	must(t, os.WriteFile(name, []byte("editor"), 0600))
	actual, err := os.ReadFile(name)
	if err != nil || string(actual) != "editor" {
		t.Fatal("editor's change lost")
	}
}
