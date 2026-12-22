package developer

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func argAfter(args []string, name string) string {
	for i, v := range args {
		if v == name && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}
func testDriver(t *testing.T, dir string, run executor) *driver {
	o := testTemplate(t)
	p := createTestProfile(t, o)
	c, e := loadProfile(p)
	if e != nil {
		t.Fatal(e)
	}
	w := filepath.Join(o.Dir, "work", dir)
	must(t, os.MkdirAll(filepath.Join(w, "base"), 0700))
	must(t, os.WriteFile(filepath.Join(w, "base", imageName), []byte("fixture"), 0600))
	return &driver{c: c, root: w, run: run}
}
func response(args []string, code, log string) error {
	if err := os.WriteFile(argAfter(args, "/Out"), []byte("\ufeff"+log), 0600); err != nil {
		return err
	}
	return os.WriteFile(argAfter(args, "/DumpResult"), []byte("\ufeff"+code), 0600)
}
func TestNativeOutcomeUsesAllSignals(t *testing.T) {
	for _, tc := range []struct {
		name, kind        string
		exit              int
		result, log, code string
	}{
		{"disagree", "modules", 0, "101", "Ошибок не обнаружено", "INCOMPLETE_EVIDENCE"},
		{"absent", "modules", 0, "", "Синтаксических ошибок не обнаружено!", "INCOMPLETE_EVIDENCE"},
		{"empty", "configuration", 0, "0", "", "INCOMPLETE_EVIDENCE"},
		{"no details", "configuration", 101, "101", "", "INCOMPLETE_EVIDENCE"},
		{"unexpected language", "modules", 0, "0", "nonsense", "INCOMPLETE_EVIDENCE"},
		{"no such account", "modules", 1, "1", "Ошибка аутентификации пользователя. Someone", "AUTH_FAILED"},
		{"busy", "configuration", 1, "1", "Ошибка исключительной блокировки информационной базы. SecretName", "BASE_BUSY"},
		{"unexpected exit", "configuration", 2, "2", "Unknown", "PLATFORM_FAILURE"},
		{"false success", "configuration", 0, "0", "Документ.Тест.Форма.Основная.Форма Отсутствует обработчик:  Форма \"Старое\"\nОшибок не обнаружено", "INCOMPLETE_EVIDENCE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDriver(t, "unit", func(ctx context.Context, exe string, args []string, cwd string) (int, error) {
				return tc.exit, response(args, tc.result, tc.log)
			})
			_, _, e := d.command(t.Context(), tc.kind, "01", nil)
			if e == nil || e.Code != tc.code {
				t.Fatalf("expected %s, got %v", tc.code, e)
			}
		})
	}
}

func TestDiagnosticScopeAndArguments(t *testing.T) {
	d := testDriver(t, "unit", func(ctx context.Context, exe string, args []string, cwd string) (int, error) {
		if len(args) == 0 || args[0] != "DESIGNER" || !slices.Contains(args, "/CheckConfig") || !slices.Contains(args, "-HandlersExistence") || slices.Contains(args, "/P") || slices.Contains(args, "/UpdateDBCfg") || argAfter(args, "/N") != "Администратор" || argAfter(args, "/F") != filepath.Join(cwd, "base") {
			return 1, errors.New("wrong configuration command")
		}
		return 101, response(args, "101", `Документ.Тест.Форма.Основная.Форма Отсутствует обработчик:  Форма "Старое"
Документ.Секрет.Форма.Другая.Форма Отсутствует обработчик:  Форма "Секрет"
{Документ.Тест.Форма.Основная.Форма(23,7)}: Ошибка в выражении
  Секрет = "PRIVATE"; (Проверка: Тонкий клиент)`)
	})
	s, issues, e := d.command(t.Context(), "configuration", "01", nil)
	if e != nil || s.Status != "failed" || s.Exit != 101 || s.Outside != 1 || len(issues) != 2 || issues[0].Code != "HANDLER_MISSING" || issues[0].Module != example || issues[0].Handler != "Старое" || issues[1].Line != 23 || issues[1].Column != 7 || issues[1].Context != "Тонкий клиент" {
		t.Fatalf("sanitized diagnostics: %+v %+v %v", s, issues, e)
	}
	raw, _ := json.Marshal(issues)
	if strings.Contains(string(raw), "Секрет") || strings.Contains(string(raw), "PRIVATE") {
		t.Fatal("out-of-scope data returned")
	}
	if _, _, f := d.command(t.Context(), "configuration", "01", nil); f == nil || f.Code != "INCOMPLETE_EVIDENCE" {
		t.Fatal("previous log reused")
	}
}

func TestNativeTimeoutAndClosedOperations(t *testing.T) {
	d := testDriver(t, "unit", func(ctx context.Context, exe string, args []string, cwd string) (int, error) {
		<-ctx.Done()
		return -1, ctx.Err()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, _, f := d.command(ctx, "modules", "01", nil); f == nil || f.Code != "DEV_TIMEOUT" {
		t.Fatalf("timeout lost: %v", f)
	}
	for _, args := range []struct {
		kind  string
		files []string
	}{
		{"execute", nil}, {"load", []string{"../outside"}}, {"load", []string{"/UpdateDBCfg"}}, {"load", []string{rootFile + ".xml"}}, {"load", nil},
	} {
		if _, _, f := d.command(t.Context(), args.kind, "02", args.files); f == nil || f.Code != "DEV_DENIED" {
			t.Fatalf("unexpected operation: %v", f)
		}
	}
}

func TestInputListAndOutputIdentity(t *testing.T) {
	d := testDriver(t, "unit", func(ctx context.Context, exe string, args []string, cwd string) (int, error) {
		list, e := os.ReadFile(argAfter(args, "-listFile"))
		if e != nil || string(list) != "\ufeffConfiguration.Контур\r\nDocument.Тест.Form.Основная\r\n" || argAfter(args, "-Format") != "Hierarchical" {
			return -1, errors.New("bad selection")
		}
		return 0, response(args, "0", "")
	})
	_, _, e := d.command(t.Context(), "export", "snap", nil)
	if e != nil {
		t.Fatal(e)
	}
	// A zero return code without the authorized XML/BSL is not a snapshot.
	if _, e := readExport(d.c, filepath.Join(d.root, "snap")); e == nil {
		t.Fatal("missing tree accepted")
	}
}
