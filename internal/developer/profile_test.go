package developer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Windows can return an 8.3 alias for the runner's temp directory. Set up
// fixtures with their real names, as required by the production path checks.
func fixtureDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	return dir
}

func testTemplate(t *testing.T) Options {
	t.Helper()
	dir := fixtureDir(t)
	src := filepath.Join(dir, "1Cv8.1CD")
	must(t, os.WriteFile(src, []byte("test backup"), 0600))
	return Options{Dir: filepath.Join(dir, "Изолированный профиль"), Source: src, Target: "lesson", Configuration: "Контур", Version: "1.2.3", User: "Администратор", Scopes: []string{example}, IncludeText: true, AllowEdits: true, TimeoutSeconds: 600}
}

func createTestProfile(t *testing.T, o Options) string {
	t.Helper()
	exe := filepath.Join(filepath.Dir(o.Dir), "1cv8.exe")
	must(t, os.WriteFile(exe, []byte("fake file, never executed"), 0600))
	install := Platform{Exe: exe, Version: "8.3.27.2074", SHA: digestOf("fake file, never executed")}
	if f := createProfile(t.Context(), o, install); f != nil {
		t.Fatal(f)
	}
	return filepath.Join(o.Dir, "developer.json")
}

func TestProfileFreezesSeedAndRejectsMoves(t *testing.T) {
	o := testTemplate(t)
	path := createTestProfile(t, o)
	p, err := loadProfile(path)
	if err != nil {
		t.Fatal(err)
	}
	if p.SeedSHA != digestOf("test backup") || p.Target != "lesson" || !p.AllowEdits {
		t.Fatal("seed identity lost")
	}
	raw, e := os.ReadFile(path)
	must(t, e)
	if strings.Contains(string(raw), "1Cv8.1CD") || strings.Contains(string(raw), "secret") {
		t.Fatal("retained input location")
	}
	must(t, os.WriteFile(o.Source, []byte("new data"), 0600))
	stored, e := os.ReadFile(filepath.Join(o.Dir, "seed", "1Cv8.1CD"))
	must(t, e)
	if string(stored) != "test backup" {
		t.Fatal("seed linked back to input")
	}
	if f := createProfile(t.Context(), o, p.Platform); f == nil {
		t.Fatal("replaced existing profile")
	}
	other := filepath.Join(filepath.Dir(o.Dir), "Перенос")
	must(t, os.Mkdir(other, 0700))
	moved := filepath.Join(other, "developer.json")
	must(t, os.WriteFile(moved, raw, 0600))
	if _, e := loadProfile(moved); e == nil {
		t.Fatal("accepted relocated profile")
	}
	var v map[string]any
	must(t, json.Unmarshal(raw, &v))
	v["shell"] = "run"
	bad, _ := json.Marshal(v)
	must(t, os.WriteFile(path, bad, 0600))
	if _, e := loadProfile(path); e == nil {
		t.Fatal("unknown configuration field")
	}
}

func TestProfileRestrictions(t *testing.T) {
	base := testTemplate(t)
	for _, alter := range []func(*Options){
		func(o *Options) { o.Target = "../a" },
		func(o *Options) { o.User = "/P" },
		func(o *Options) { o.User = "a\n/B" },
		func(o *Options) { o.Scopes = []string{"../a"} },
		func(o *Options) { o.Scopes = nil },
		func(o *Options) { o.Scopes = []string{example, strings.Replace(example, "Тест", "тест", 1)} },
		func(o *Options) { o.IncludeText = false },
		func(o *Options) { o.TimeoutSeconds = 0 },
		func(o *Options) { o.Version = "" },
		func(o *Options) { o.Configuration = "A.B" },
		func(o *Options) { o.Dir = filepath.Join(filepath.Dir(o.Dir), "bad;dir") },
		func(o *Options) { o.Source = filepath.Join(filepath.Dir(o.Dir), "1Cv8.1CD:stream") },
	} {
		o := base
		alter(&o)
		if validOptions(o) {
			t.Fatalf("invalid policy accepted: %+v", o)
		}
	}
	if !validOptions(base) {
		t.Fatal("valid policy refused")
	}
	if _, err := pickPlatform(nil); err == nil || err.Code != "PLATFORM_UNAVAILABLE" {
		t.Fatal(err)
	}
	if _, err := pickPlatform([]Platform{{Exe: "a"}, {Exe: "b"}}); err == nil || err.Code != "PLATFORM_AMBIGUOUS" {
		t.Fatal(err)
	}
	if v, err := pickPlatform([]Platform{{Exe: "a"}}); err != nil || v.Exe != "a" {
		t.Fatal(err)
	}
}

func TestProfileLockAndUnsafeFiles(t *testing.T) {
	dir := fixtureDir(t)
	l, err := tryLock(dir)
	must(t, err)
	if l2, e := tryLock(dir); e == nil {
		l2.Close()
		t.Fatal("second writer admitted")
	}
	must(t, l.Close())
	l2, e := tryLock(dir)
	must(t, e)
	must(t, l2.Close())
	p := filepath.Join(dir, "small")
	must(t, os.WriteFile(p, []byte("unchanged"), 0600))
	if _, e := readSmall(p, 2); e == nil {
		t.Fatal("oversized file accepted")
	}
	other := filepath.Join(dir, "hard")
	must(t, os.Link(p, other))
	if _, e := readSmall(other, 100); e == nil {
		t.Fatal("hard link accepted")
	}
	if _, e := readSmall(p, 100); e == nil {
		t.Fatal("second link counts too")
	}
	if _, e := readSmall(dir, 100); e == nil {
		t.Fatal("read directory as file")
	}
}

func TestCopyRefusesStaleTemplateAndCancelledTransfer(t *testing.T) {
	o := testTemplate(t)
	dest := filepath.Join(fixtureDir(t), "copy")
	if _, e := copyImage(t.Context(), o.Source, dest, digestOf("other")); e == nil {
		t.Fatal("accepted wrong digest")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := copyImage(ctx, o.Source, filepath.Join(fixtureDir(t), "cancelled"), ""); e == nil {
		t.Fatal("ignored cancellation")
	}
	data, e := os.ReadFile(o.Source)
	must(t, e)
	if string(data) != "test backup" {
		t.Fatal("modified original")
	}
}
