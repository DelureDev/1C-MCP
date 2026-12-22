package analysis

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"onec-mcp/internal/domain"
)

type fakeReader struct {
	info                    domain.Info
	authorize               func() *domain.Fault
	execute                 func(context.Context) (map[string]any, *domain.Fault)
	posts, checks, controls atomic.Int32
}

func (r *fakeReader) Info(context.Context, string, string) (domain.Info, *domain.Fault) {
	return r.info, nil
}
func (r *fakeReader) Read(ctx context.Context, _ string, _ string, _ domain.Info, route domain.Route, _ map[string]any) (map[string]any, *domain.Fault) {
	switch route {
	case domain.Validate, domain.ReportOptions:
		r.checks.Add(1)
		if r.authorize != nil {
			if f := r.authorize(); f != nil {
				return nil, f
			}
		}
		return map[string]any{"valid": true}, nil
	case domain.Snapshot, domain.RunReport:
		r.posts.Add(1)
		return r.execute(ctx)
	case domain.CancelRead:
		r.controls.Add(1)
		return map[string]any{"state": "cancel_requested"}, nil
	}
	panic("unexpected route")
}

func fixture(t *testing.T) (*Store, *fakeReader) {
	t.Helper()
	r := &fakeReader{info: domain.Info{Database: domain.Database{Revision: "revision"}, Instance: "instance", User: "user", Scope: "accessible_to_current_user",
		Operations:     []string{"query.validate", "query.execute", "query.snapshot", "reports.schema", "reports.execute"},
		SnapshotEngine: "inline", Limits: domain.Limits{PageSize: 50, SnapshotBytes: 4 << 20, SnapshotRows: 10000, SnapshotTimeout: 45,
			Rows: 100, Bytes: 131072, Columns: 16, Parameters: 16, QueryChars: 8192}}}
	r.execute = func(context.Context) (map[string]any, *domain.Fault) { return completed("x", "y", "z"), nil }
	s := New(r)
	t.Cleanup(s.Close)
	return s, r
}
func completed(values ...string) map[string]any {
	rows := make([]any, len(values))
	for i, v := range values {
		rows[i] = []any{map[string]any{"type": "string", "value": v}}
	}
	return map[string]any{"state": "completed", "result": map[string]any{"columns": []any{map[string]any{"name": "Товар"}}, "rows": rows, "truncated": false, "cut_reason": "none"}}
}
func args(wait int) map[string]any {
	return map[string]any{"query": "ВЫБРАТЬ РАЗРЕШЕННЫЕ Т.Код КАК Код ИЗ Справочник.Товары КАК Т", "parameters": []any{}, "max_rows": 687, "wait_ms": float64(wait)}
}
func begin(t *testing.T, s *Store, r *fakeReader, wait int) string {
	t.Helper()
	d, f := s.Start(t.Context(), Start, "ut", r.info, args(wait))
	if f != nil || wait != 0 && d["state"] != "completed" {
		t.Fatal(d, f)
	}
	return d["job_id"].(string)
}
func controls(id string) map[string]any {
	return map[string]any{"job_id": id, "limit": float64(2), "cursor": "", "wait_ms": float64(5000)}
}
func control(t *testing.T, s *Store, tool string, a map[string]any) map[string]any {
	t.Helper()
	d, f := s.Control(t.Context(), tool, "ut", a)
	if f != nil {
		t.Fatalf("%s: %v", tool, f)
	}
	return d
}

func TestImmutableBoundPagesAndCleanup(t *testing.T) {
	s, r := fixture(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	id := begin(t, s, r, 5000)
	a := controls(id)
	first := control(t, s, Page, a)
	if first["row_count"] != 2 || first["offset"] != 0 || first["next_cursor"] == "" || first["total_rows"] != 3 || first["truncated"] != false {
		t.Fatal(first)
	}
	if got := control(t, s, Page, a); !reflect.DeepEqual(got, first) || r.posts.Load() != 1 || r.checks.Load() != 4 {
		t.Fatal("repeated page reran selection or skipped authorization")
	}
	if _, f := s.Control(t.Context(), Page, "other", a); f != missing {
		t.Fatal(f)
	}
	a["cursor"] = first["next_cursor"].(string) + "?"
	if _, f := s.Control(t.Context(), Page, "ut", a); f != badCursor {
		t.Fatal(f)
	}
	a["cursor"] = first["next_cursor"]
	last := control(t, s, Page, a)
	if last["offset"] != 2 || last["row_count"] != 1 || last["next_cursor"] != "" {
		t.Fatal(last)
	}
	b := controls(begin(t, s, r, 5000))
	b["cursor"] = first["next_cursor"]
	if _, f := s.Control(t.Context(), Page, "ut", b); f != badCursor {
		t.Fatal("cursor transferable", f)
	}
	control(t, s, Close, a)
	if _, f := s.Control(t.Context(), Page, "ut", a); f != missing {
		t.Fatal(f)
	}
	now = now.Add(ttl)
	if _, f := s.Control(t.Context(), Status, "ut", b); f != missing || len(s.jobs) != 0 || s.bytes != 0 {
		t.Fatal("expiry", f)
	}
}

func TestAccessChangesDestroyResult(t *testing.T) {
	for _, change := range []string{"role", "instance", "user", "scope", "revision", "source", "report", "rows", "bytes"} {
		t.Run(change, func(t *testing.T) {
			s, r := fixture(t)
			var id string
			if change == "report" {
				d, f := s.Start(t.Context(), Report, "ut", r.info, map[string]any{"object": "Отчет.Тест", "variant": "Тест", "fields": []any{"Поле"}, "group_by": []any{}, "filters": []any{}, "parameters": []any{}, "max_rows": 10, "wait_ms": float64(5000)})
				if f != nil || d["state"] != "completed" || d["report_mode"] != "variant" {
					t.Fatal(d, f)
				}
				id = d["job_id"].(string)
			} else {
				id = begin(t, s, r, 5000)
			}
			switch change {
			case "role":
				r.info.Operations = r.info.Operations[:2]
			case "instance":
				r.info.Instance += "-copy"
			case "user":
				r.info.User = "someone"
			case "rows":
				r.info.Limits.SnapshotRows--
			case "bytes":
				r.info.Limits.SnapshotBytes--
			case "scope":
				r.info.Scope = ""
			case "revision":
				r.info.Revision = "new"
			case "source":
				r.authorize = func() *domain.Fault { return domain.InvalidQuery }
			case "report":
				r.authorize = func() *domain.Fault { return domain.Missing }
			}
			if d, f := s.Control(t.Context(), Page, "ut", controls(id)); d != nil || f != domain.Changed || s.bytes != 0 || len(s.jobs) > 0 {
				t.Fatal(d, f)
			}
		})
	}
}

func TestRunningControlAndCancellation(t *testing.T) {
	for _, test := range []struct {
		name, engine, reply, state, execution string
		requests                              int32
	}{
		{"before dispatch", "inline", "", "cancelled", "not_started", 0},
		{"after dispatch", "inline", "completed", "discarded", "completed", 0},
		{"confirmed", "background", "cancelled", "cancelled", "cancelled", 1},
		{"race", "background", "completed", "discarded", "completed", 1},
		{"no confirmation", "background", "unknown", "unknown", "unknown", 1},
		{"timeout", "background", "timeout", "timeout", "ended", 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, r := fixture(t)
			r.info.SnapshotEngine = test.engine
			entered, release := make(chan struct{}), make(chan struct{})
			if test.reply == "" {
				r.authorize = func() *domain.Fault { close(entered); <-release; return nil }
			}
			r.execute = func(ctx context.Context) (map[string]any, *domain.Fault) {
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
					return nil, domain.ExecutionUnknown
				}
				if test.reply == "completed" {
					return completed("must never be released"), nil
				}
				if test.reply == "unknown" {
					return nil, domain.ExecutionUnknown
				}
				return map[string]any{"state": test.reply}, nil
			}
			a := controls(begin(t, s, r, 0))
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("not started")
			}
			if _, f := s.Start(t.Context(), Start, "ut", r.info, args(0)); f != domain.Busy {
				t.Fatal(f)
			}
			if _, f := s.Control(t.Context(), Close, "ut", a); f != domain.Busy {
				t.Fatal(f)
			}
			if _, f := s.Control(t.Context(), Page, "ut", a); f != notReady {
				t.Fatal(f)
			}
			if d := control(t, s, Cancel, a); d["state"] != "cancel_requested" {
				t.Fatal(d)
			}
			if d := control(t, s, Cancel, a); d["state"] != "cancel_requested" || r.controls.Load() != test.requests {
				t.Fatal(d)
			}
			close(release)
			d := control(t, s, Status, a)
			if d["state"] != test.state || d["execution"] != test.execution || d["total_rows"] != nil {
				t.Fatal(d)
			}
			if _, f := s.Control(t.Context(), Page, "ut", a); f != notReady {
				t.Fatal(f)
			}
			if test.reply == "" && r.posts.Load() != 0 {
				t.Fatal("dispatched after cancellation")
			}
		})
	}
}

func TestBudgetNeverSkipsWholeRows(t *testing.T) {
	s, r := fixture(t)
	r.execute = func(context.Context) (map[string]any, *domain.Fault) {
		v := make([]string, 55)
		for i := range v {
			v[i] = fmt.Sprintf("%02d", i) + strings.Repeat("\\\"", 1500)
		}
		return completed(v...), nil
	}
	a := controls(begin(t, s, r, 5000))
	a["limit"] = float64(50)
	n := 0
	for {
		d := control(t, s, Page, a)
		if d["offset"] != n || d["row_count"].(int) >= 50 || d["row_count"].(int) < 1 {
			t.Fatal("page", n)
		}
		b, _ := json.Marshal(d)
		if len(b) > pageBytes+4096 {
			t.Fatal("over budget")
		}
		for _, row := range d["rows"].([]json.RawMessage) {
			if !bytes.Contains(row, []byte(fmt.Sprintf(`"value":"%02d`, n))) {
				t.Fatalf("row %d", n)
			}
			n++
		}
		if d["next_cursor"] == "" {
			break
		}
		a["cursor"] = d["next_cursor"]
	}
	if n != 55 || r.posts.Load() != 1 {
		t.Fatal(n)
	}
}

func TestExportsAndTruncation(t *testing.T) {
	root := t.TempDir()
	s, r := fixture(t)
	if s.EnableExport("relative") == nil {
		t.Fatal("relative directory")
	}
	if e := s.EnableExport(root); e != nil {
		t.Fatal(e)
	}
	r.execute = func(context.Context) (map[string]any, *domain.Fault) {
		return completed("=1+1", " \uFEFF@foo", "+x", "-x", "\tcmd", "a,\"б\"\nв"), nil
	}
	a := controls(begin(t, s, r, 5000))
	a["format"] = "../../file"
	if _, f := s.Control(t.Context(), Export, "ut", a); f != domain.Invalid {
		t.Fatal(f)
	}
	for _, ext := range []string{"json", "csv"} {
		a["format"] = ext
		rec := control(t, s, Export, a)
		if again := control(t, s, Export, a); !reflect.DeepEqual(again, rec) {
			t.Fatal("duplicate export")
		}
		filename := rec["file"].(string)
		if filepath.Base(filename) != filename || filepath.Ext(filename) != "."+ext {
			t.Fatal(filename)
		}
		b, e := os.ReadFile(filepath.Join(root, filename))
		sum := sha256.Sum256(b)
		if e != nil || rec["bytes"] != len(b) || rec["row_count"] != 6 || hex.EncodeToString(sum[:]) != rec["sha256"] {
			t.Fatal(e)
		}
		if ext == "json" {
			if !json.Valid(b) || !bytes.Contains(b, []byte(`"value":"=1+1"`)) || bytes.Contains(b, []byte("query_text")) {
				t.Fatal("bad json")
			}
		} else {
			for _, token := range []string{"\uFEFF\"Товар\"", "\"'=1+1\"", "\"' \uFEFF@foo\"", "\"'+x\"", "\"'-x\"", "\"'\tcmd\"", "\"a,\"\"б\"\"\nв\""} {
				if !strings.Contains(string(b), token) {
					t.Fatalf("CSV missing %q in %q", token, b)
				}
			}
		}
		if saveNew(s.dir, filename, []byte("replace")) == nil {
			t.Fatal("overwrite")
		}
	}
	r.execute = func(context.Context) (map[string]any, *domain.Fault) {
		d := completed("partial")
		z := d["result"].(map[string]any)
		z["truncated"] = true
		z["cut_reason"] = "bytes"
		return d, nil
	}
	a = controls(begin(t, s, r, 5000))
	a["format"] = "csv"
	if d := control(t, s, Page, a); d["truncated"] != true || d["cut_reason"] != "bytes" {
		t.Fatal(d)
	}
	if _, f := s.Control(t.Context(), Export, "ut", a); f != incomplete {
		t.Fatal(f)
	}
	files, e := os.ReadDir(root)
	if e != nil || len(files) != 2 {
		t.Fatal(e, len(files))
	}
}

func TestCapacityAndParallelReaders(t *testing.T) {
	s, r := fixture(t)
	id := begin(t, s, r, 5000)
	a := controls(id)
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if d, f := s.Control(t.Context(), Page, "ut", a); f != nil || d["row_count"] != 2 {
				t.Error(f)
			}
		})
	}
	wg.Wait()
	for n := 1; n < maxJobs; n++ {
		begin(t, s, r, 5000)
	}
	if _, f := s.Start(t.Context(), Start, "ut", r.info, args(5000)); f != cacheFull {
		t.Fatal(f)
	}
	control(t, s, Close, a)
	begin(t, s, r, 5000)
	if r.posts.Load() != maxJobs+1 {
		t.Fatal(r.posts.Load())
	}
}

func TestFirstCheckFailurePreservesJobWithoutDisclosingData(t *testing.T) {
	s, r := fixture(t)
	r.authorize = func() *domain.Fault {
		if r.checks.Load() == 1 {
			return nil
		}
		return domain.Transport
	}
	d, f := s.Start(t.Context(), Start, "ut", r.info, args(5000))
	if f != nil || d["state"] != "verification_pending" || d["execution"] != "completed" ||
		d["code"] != domain.Transport.Code || d["job_id"] == "" || d["total_rows"] != nil || d["scope"] != nil || d["rows"] != nil {
		t.Fatal(d, f)
	}
	a := controls(d["job_id"].(string))
	if page, f := s.Control(t.Context(), Page, "ut", a); page != nil || f != domain.Transport {
		t.Fatal(page, f)
	}
	if d = control(t, s, Status, a); d["state"] != "verification_pending" || d["job_id"] != a["job_id"] {
		t.Fatal(d)
	}
	r.authorize = nil
	if d = control(t, s, Status, a); d["state"] != "completed" || d["total_rows"] != 3 {
		t.Fatal(d)
	}
	if d = control(t, s, Page, a); d["row_count"] != 2 || r.posts.Load() != 1 {
		t.Fatal(d, r.posts.Load())
	}
}
