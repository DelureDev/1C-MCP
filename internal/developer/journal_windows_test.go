package developer

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAtomicStateSurvivesBriefSharingConflict(t *testing.T) {
	dir := fixtureDir(t)
	path := filepath.Join(dir, "record.json")
	must(t, writeRecord(path, "before"))
	// Model an antivirus/indexer with temporary access during a state update.
	handle, err := inputFile(path, true)
	must(t, err)
	done := make(chan error, 1)
	go func() { time.Sleep(28 * time.Millisecond); done <- handle.Close() }()
	err = writeRecord(path, "after")
	must(t, <-done)
	must(t, err)
	b, err := os.ReadFile(path)
	must(t, err)
	if string(b) != `"after"` {
		t.Fatal("state was not published")
	}
}
func TestHeldImageMakesDesignerUnavailable(t *testing.T) {
	d := testDriver(t, "unit", nil)
	handle, err := os.OpenFile(image(d.root), os.O_RDWR, 0600)
	must(t, err)
	defer handle.Close()
	if _, f := d.arguments("configuration", "native", nil); f != baseBusy {
		t.Fatalf("open base should be busy: %v", f)
	}
}

func TestWindowsProfileRejectsAliasesAndHeldImages(t *testing.T) {
	designer := os.Getenv("ONECMCP_TEST_DESIGNER")
	if designer == "" {
		t.Skip("requires a trusted 1cv8.exe")
	}
	for _, kind := range []string{"alias", "held"} {
		t.Run(kind, func(t *testing.T) {
			o := testTemplate(t)
			if kind == "alias" {
				dir := fixtureDir(t)
				other := filepath.Join(dir, imageName)
				must(t, os.Link(o.Source, other))
				o.Source = other
			} else {
				h, err := os.OpenFile(o.Source, os.O_RDWR, 0600)
				must(t, err)
				defer h.Close()
			}
			if f := Init(t.Context(), o, designer); f == nil || f.Code != "SEED_UNAVAILABLE" {
				t.Fatalf("expected rejection, got %v", f)
			}
			if _, err := os.Stat(filepath.Join(o.Dir, "developer.json")); !os.IsNotExist(err) {
				t.Fatal("unexpected active profile")
			}
			if raw, err := os.ReadFile(o.Source); err != nil || string(raw) != "test backup" {
				t.Fatal("input changed")
			}
		})
	}
}
