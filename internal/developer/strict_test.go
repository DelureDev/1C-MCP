package developer

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeOutputMatchesTheRequestedOperation(t *testing.T) {
	for _, tc := range []struct {
		kind, text string
		files      []string
	}{
		{"modules", "Ошибок не обнаружено", nil},
		{"configuration", "Синтаксических ошибок не обнаружено!", nil},
		{"export", "Ошибка авторизации", nil},
		{"load", "Неразрешённые ссылки", []string{formFile, bslFile}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			d := testDriver(t, "unit", func(ctx context.Context, exe string, args []string, root string) (int, error) {
				return 0, response(args, "0", tc.text)
			})
			if tc.kind == "load" {
				d.delta = testSource("Старое")
				if err := dumpFiles(filepath.Join(d.root, "delta"), testSource("Старое")); err != nil {
					t.Fatal(err)
				}
			}
			if st, _, f := d.command(t.Context(), tc.kind, "x", tc.files); f != incomplete || st.Status == "passed" {
				t.Fatalf("unexpected success: %+v %v", st, f)
			}
		})
	}
}
func TestNativeRefusesMissingOrAliasedDelta(t *testing.T) {
	d := testDriver(t, "unit", func(context.Context, string, []string, string) (int, error) {
		t.Fatal("unverified delta sent to Designer")
		return 1, nil
	})
	files := []string{formFile, bslFile}
	d.delta = testSource("Старое")
	if _, _, f := d.command(t.Context(), "load", "notthere", files); f == nil {
		t.Fatal("missing files")
	}
	dir := filepath.Join(d.root, "delta")
	if err := dumpFiles(dir, testSource("Старое")); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, filepath.FromSlash(formFile))
	must(t, os.WriteFile(p, []byte("substituted"), 0600))
	if _, _, f := d.command(t.Context(), "load", "changed", files); f != stale {
		t.Fatal("unexpected substitution")
	}
	must(t, os.WriteFile(p, d.delta[formFile], 0600))
	must(t, os.Link(p, filepath.Join(d.root, "alias")))
	if _, _, f := d.command(t.Context(), "load", "alias", files); f == nil {
		t.Fatal("hard link")
	}
}
