package developer

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNoInvisibleBSLChanges(t *testing.T) {
	for _, tc := range []struct{ name, old, next string }{
		{"mixed EOL", strings.Replace(entry, "\r\n", "\n", 1), entry},
		{"insert blank", entry, strings.Replace(entry, "    Ответ", "\n    Ответ", 1)},
		{"remove blank", strings.Replace(entry, "    Ответ", "\r\n    Ответ", 1), entry},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := testSource("Старое")
			x[bslFile] = []byte(pre + tc.old + post)
			edit := Edit{Kind: "replace_procedure", Module: example, Procedure: "Старое", SHA: digestOf(tc.old), NewText: tc.next}
			_, diff, f := prepare([]string{example}, x, []Edit{edit})
			if tc.name == "mixed EOL" {
				if f == nil {
					t.Fatal("silently rewrote unrelated line endings")
				}
			} else if f != nil || len(diff) != 1 || diff[0].Before == diff[0].After {
				t.Fatalf("invisible diff %+v: %v", diff, f)
			}
		})
	}
}
func TestPrivateProfileExcludesAllLocalArtifacts(t *testing.T) {
	o := testTemplate(t)
	createTestProfile(t, o)
	raw, err := os.ReadFile(filepath.Join(o.Dir, ".gitignore"))
	must(t, err)
	if !bytes.Equal(bytes.TrimSpace(raw), []byte("*")) {
		t.Fatal("profile is not excluded")
	}
}
func TestBoundedPreviewNeverReturnsPartialToken(t *testing.T) {
	p := Page{PlanHash: strings.Repeat("a", 64), Diff: []Change{{Before: strings.Repeat(">", 32<<10), After: "x"}}}
	if got, f := bounded(p); f != quota || got.PlanHash != "" || got.Diff != nil {
		t.Fatal("oversized preview returned a token")
	}
	m, e := analyze(example, testSource("Старое"))
	if e != nil {
		t.Fatal(e)
	}
	s, _ := parseScope(example)
	if _, _, f := m.edit(s, Edit{Kind: "replace_procedure", Module: example, Procedure: "Старое", SHA: digestOf(entry), NewText: strings.Repeat("я", 17<<10)}); f != invalid {
		t.Fatal("length was not bounded in bytes")
	}
}
func TestCheckProfileRejectsEditedSeedExecutableAndWrongNames(t *testing.T) {
	e := testEngine(t, fileDesigner, false)
	must(t, os.WriteFile(e.c.Platform.Exe, []byte("modified"), 0600))
	in := Input{Request: e.c.ID}
	s := rejected(t, e, "dev_snapshot", in, "PLATFORM_UNAVAILABLE")
	if s.Effect != "scratch_only" || s.Steps[0].Exit != -1 {
		t.Fatal("substituted binary executed")
	}
	other := testEngine(t, fileDesigner, false)
	must(t, os.WriteFile(filepath.Join(other.c.Root, "seed", imageName), []byte("modified"), 0600))
	r := rejected(t, other, "dev_snapshot", Input{Request: other.c.ID}, "STALE_PLAN")
	if len(r.Steps) > 0 {
		t.Fatal("unexpected process")
	}
}
