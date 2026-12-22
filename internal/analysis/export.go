package analysis

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"onec-mcp/internal/domain"
)

// The administrator supplies a trusted directory before serving a client.
// Keep it open for the process lifetime. No MCP argument is a pathname.
func openDir(path string) (*os.Root, error) {
	if !filepath.IsAbs(path) || strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, "//") {
		return nil, errors.New("укажите абсолютный путь к локальному каталогу экспорта")
	}
	r, err := os.OpenRoot(path)
	if err != nil {
		return nil, errors.New("не удалось открыть существующий каталог экспорта")
	}
	return r, nil
}

func CheckDir(path string) error {
	r, e := openDir(path)
	if e != nil {
		return e
	}
	return r.Close()
}

func (s *Store) EnableExport(path string) error {
	if s.dir != nil {
		return errors.New("каталог экспорта уже задан")
	}
	d, e := openDir(path)
	if e == nil {
		s.dir = d
	}
	return e
}

func (s *Store) ExportEnabled() bool { return s != nil && s.dir != nil }

func (s *Store) export(ctx context.Context, j *job, a map[string]any) (map[string]any, *domain.Fault) {
	format, _ := a["format"].(string)
	if format != "csv" && format != "json" {
		return nil, domain.Invalid
	}
	s.mu.Lock()
	if s.lookup(j.base, j.id) != j {
		s.mu.Unlock()
		return nil, missing
	}
	if s.dir == nil {
		s.mu.Unlock()
		return nil, domain.Denied
	}
	if j.result.truncated {
		s.mu.Unlock()
		return nil, incomplete
	}
	if j.exporting {
		s.mu.Unlock()
		return nil, domain.Busy
	}
	if receipt := j.exports[format]; receipt != nil {
		s.mu.Unlock()
		return maps.Clone(receipt), nil
	}
	z := j.result
	j.exporting = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		j.exporting = false
		s.lookup(j.base, j.id) // an expiry timer may have fired during the export
		s.mu.Unlock()
	}()

	var b bytes.Buffer
	var err error
	if format == "csv" {
		err = writeCSV(&b, z)
	} else {
		err = json.NewEncoder(&b).Encode(map[string]any{
			"kind": j.kind, "scope": j.info.Scope, "columns": z.columns, "rows": z.rows,
			"row_count": len(z.rows), "truncated": false, "cut_reason": "none",
		})
	}
	if err != nil || ctx.Err() != nil {
		return nil, exportFailed
	}
	name := "onec-" + domain.CallID() + "." + format
	if err = saveNew(s.dir, name, b.Bytes()); err != nil {
		return nil, exportFailed
	}
	sum := sha256.Sum256(b.Bytes())
	receipt := map[string]any{"job_id": j.id, "file": name, "format": format, "bytes": b.Len(), "row_count": len(z.rows), "sha256": hex.EncodeToString(sum[:])}
	s.mu.Lock()
	j.exports[format] = receipt
	s.mu.Unlock()
	return maps.Clone(receipt), nil
}

func saveNew(r *os.Root, name string, raw []byte) error {
	f, err := r.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		_ = r.Remove(name)
	}
	return err
}

func csvText(v string) string {
	// Quote the entire field even if the viewer assumes a different delimiter.
	// Treat text starting with formula markers as literal spreadsheet input.
	start := strings.TrimLeftFunc(v, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
	if strings.TrimLeft(start, "=+-@＝＋－＠") != start || strings.HasPrefix(v, "\t") || strings.HasPrefix(v, "\r") || strings.HasPrefix(v, "\n") {
		return "'" + v
	}
	return v
}

func writeCSV(w io.Writer, z *snapshot) error {
	if _, err := io.WriteString(w, "\uFEFF"); err != nil {
		return err
	}
	writeRow := func(fields []string) error {
		for i, s := range fields {
			if i > 0 {
				if _, e := io.WriteString(w, ","); e != nil {
					return e
				}
			}
			if _, e := fmt.Fprintf(w, "\"%s\"", strings.ReplaceAll(s, "\"", "\"\"")); e != nil {
				return e
			}
		}
		_, e := io.WriteString(w, "\r\n")
		return e
	}
	var columns []struct{ Name string }
	if e := json.Unmarshal(z.columns, &columns); e != nil {
		return e
	}
	fields := make([]string, len(columns))
	for i, c := range columns {
		fields[i] = csvText(c.Name)
	}
	if e := writeRow(fields); e != nil {
		return e
	}
	for _, row := range z.rows {
		var cells []struct {
			Type, Object, ID string
			Value            any
		}
		if e := json.Unmarshal(row, &cells); e != nil {
			return e
		}
		if len(cells) != len(fields) {
			return errors.New("column count")
		}
		for i, c := range cells {
			switch c.Type {
			case "null", "undefined":
				fields[i] = ""
			case "empty_reference":
				fields[i] = csvText(c.Object + "#")
			case "reference":
				fields[i] = csvText(c.Object + "#" + c.ID)
			case "number", "boolean", "date":
				fields[i] = fmt.Sprint(c.Value)
			case "string":
				fields[i] = csvText(c.Value.(string))
			default:
				return errors.New("unknown cell")
			}
		}
		if e := writeRow(fields); e != nil {
			return e
		}
	}
	return nil
}
