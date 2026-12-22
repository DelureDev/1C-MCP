package developer

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"unicode/utf16"
)

const equalReport = "\r\n\t***- Объект изменен\r\n\t-->- Объект присутствует только в основной конфигурации\r\n\t<--- Объект присутствует только в конфигурации базы данных\r\n\t^- Порядок объекта изменен\r\n\r\n"

func nativeReport(s string) []byte {
	enc := utf16.Encode([]rune("\ufeff" + s))
	data := make([]byte, len(enc)*2)
	for i, b := range enc {
		binary.LittleEndian.PutUint16(data[2*i:], b)
	}
	return data
}

func TestRuntimeSnapshotRequiresFreshAlignedDatabase(t *testing.T) {
	for _, tc := range []struct{ name, report, code string }{
		{"same", equalReport, ""},
		{"different", equalReport + "\t- ***Конфигурация.Тест\r\n\t\t- Модуль объекта - Изменено\r\n", "DATABASE_CONFIG_MISMATCH"},
		{"absent", "", "INCOMPLETE_EVIDENCE"},
		{"unrecognized", "Предупреждение\r\n", "INCOMPLETE_EVIDENCE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			e := packageEngine(t, func(ctx context.Context, exe string, args []string, root string) (int, error) {
				if slices.Contains(args, "/UpdateDBCfg") {
					t.Error("unrequested database write")
					return -1, denied
				}
				if !slices.Contains(args, "/CompareCfg") {
					return fileDesigner(ctx, exe, args, root)
				}
				calls++
				dest := argAfter(args, "-ReportFile")
				if filepath.Dir(dest) != root || argAfter(args, "-FirstConfigurationType") != "MainConfiguration" || argAfter(args, "-SecondConfigurationType") != "DBConfiguration" || argAfter(args, "-ReportFormat") != "txt" || argAfter(args, "-ReportType") != "Brief" || argAfter(args, "/F") != filepath.Join(root, "base") {
					return -1, denied
				}
				for _, flag := range []string{"-IncludeChangedObjects", "-IncludeAddedObjects", "-IncludeDeletedObjects"} {
					if !slices.Contains(args, flag) {
						return -1, denied
					}
				}
				if tc.report != "" {
					if err := writeNew(dest, nativeReport(tc.report)); err != nil {
						return -1, err
					}
				}
				return 0, response(args, "0", "")
			}, func(o *Options) { testSuite(t, o, "orders", "configuration") })
			if tc.code != "" {
				expectRequestFault(t, e, "dev_snapshot", Input{}, tc.code)
				heads, err := os.ReadDir(filepath.Join(e.c.Root, "heads"))
				must(t, err)
				if len(heads) != 0 {
					t.Fatal("unverified head published")
				}
			} else {
				s := task(t, e, "dev_snapshot", Input{})
				if len(s.Steps) != 2 || s.Steps[0].Kind != "compare-db" || s.Steps[0].Status != "passed" {
					t.Fatal(s.Steps)
				}
			}
			if calls != 1 {
				t.Fatal(calls)
			}
		})
	}
}
