package developer

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestTidyOnlyExactDisposableDuplicates(t *testing.T) {
	e := personalFixture(t, nil)
	s := task(t, e, "dev_snapshot", Input{})
	b := backupFor(t, e, s)
	e.wg.Wait()
	requireOne(t, e, e.c.SeedSHA)
	if b.CleanupPending || b.Reclaimed <= 0 || b.Effect != "backup_verified" {
		t.Fatal(b)
	}
	if _, f := e.verifiedBackup(t.Context(), b.Backup, s.Workspace, s.Revision); f != nil {
		t.Fatal(f)
	}
	path := filepath.Join(e.workDir(b.Request), "trial")
	must(t, os.MkdirAll(path, 0700))
	duplicate := filepath.Join(path, "Configuration.xml")
	src := filepath.Join(e.workDir(s.Request), "src", "Configuration.xml")
	raw, err := os.ReadFile(src)
	must(t, err)
	must(t, writeNew(duplicate, raw))
	user := filepath.Join(path, "user.bsl")
	must(t, writeNew(user, []byte("owner edits")))
	leftover := filepath.Join(e.c.Root, "heads", ".state-1098")
	must(t, writeNew(leftover, []byte("torn record")))
	if h, f := e.personalHead(); f != nil || h.Revision != s.Revision {
		t.Fatal(h, f)
	}
	n, f := Tidy(t.Context(), e.path)
	if f != nil || n != int64(len(raw)+len("torn record")) {
		t.Fatal(n, f)
	}
	if n, f = Tidy(t.Context(), e.path); f != nil || n != 0 {
		t.Fatal(n, f)
	}
	if b, err := os.ReadFile(user); err != nil || string(b) != "owner edits" {
		t.Fatal("owner file deleted")
	}
	if _, err := os.Lstat(duplicate); !os.IsNotExist(err) {
		t.Fatal("duplicate left")
	}
	if _, f := e.verifiedBackup(t.Context(), b.Backup, s.Workspace, s.Revision); f != nil {
		t.Fatal(f)
	}
	requireOne(t, e, e.c.SeedSHA)
	if err := os.Link(src, duplicate); err == nil {
		if _, f = Tidy(t.Context(), e.path); f == nil {
			t.Fatal("unexpected linked file touched")
		}
		if _, err := os.Lstat(duplicate); err != nil {
			t.Fatal(err)
		}
	}
}
func TestTidyRetainsFullImageAndNewFiles(t *testing.T) {
	d := fixtureDir(t)
	a, b := filepath.Join(d, "a"), filepath.Join(d, "b")
	for _, dir := range []string{a, b} {
		must(t, os.Mkdir(dir, 0700))
		must(t, writeNew(filepath.Join(dir, "module.bsl"), []byte("same")))
		must(t, writeNew(filepath.Join(dir, imageName), []byte("untouchable")))
	}
	if n, err := redundantFiles(t.Context(), a, b); err == nil || n != 0 {
		t.Fatal(n, err)
	}
	if _, err := os.Stat(filepath.Join(a, imageName)); err != nil {
		t.Fatal(err)
	}
}
func TestPersonalStageHasRecoveryRoute(t *testing.T) {
	o := testTemplate(t)
	o.Personal = true
	e := reopen(t, createTestProfile(t, o), personalDesigner)
	if slices.Contains(e.Tools(), "dev_stage") || !slices.Contains(e.Tools(), "dev_plan") {
		t.Fatal(e.Tools())
	}
}
func TestBlockWriteNeverOverwrites(t *testing.T) {
	dir := fixtureDir(t)
	path := filepath.Join(dir, digestOf("original")+".deflate")
	must(t, writeBlock(path, []byte("original")))
	if writeBlock(path, []byte("different")) == nil {
		t.Fatal("unexpected replacement")
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "original" {
		t.Fatal("overwritten block")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatal("temporary block left over")
	}
}
