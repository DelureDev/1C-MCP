// Package analysis owns process-local read jobs. Only immutable, bounded JSON
// rows survive the 1C response. No query, session identifier or cell is logged.
package analysis

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"sync"
	"time"

	"onec-mcp/internal/domain"
)

const (
	Options = "get_report_options"
	Start   = "start_query"
	Report  = "run_report"
	Status  = "get_read_status"
	Page    = "get_read_page"
	Cancel  = "cancel_read"
	Close   = "close_read"
	Export  = "export_read"

	ttl       = 10 * time.Minute
	maxJobs   = 8
	maxCached = 32 << 20
)

func Tools(export bool) []string {
	t := []string{Options, Start, Report, Status, Page, Cancel, Close}
	if export {
		t = append(t, Export)
	}
	return t
}

func IsTool(name string) bool { return slices.Contains(Tools(true), name) }
func Enabled(name string, i domain.Info) bool {
	return IsTool(name) && domain.SupportsAnalysis(i, name == Options || name == Report)
}

var (
	missing      = &domain.Fault{Code: "READ_NOT_FOUND", Message: "Нет такого чтения в этой базе и процессе. Возможно, истёк срок хранения."}
	notReady     = &domain.Fault{Code: "READ_NOT_READY", Message: "Нет готового результата. Проверьте get_read_status."}
	badCursor    = &domain.Fault{Code: "INVALID_CURSOR", Message: "Курсор не относится к этому чтению. Для первой страницы передайте пустую строку."}
	incomplete   = &domain.Fault{Code: "INCOMPLETE_RESULT", Message: "Экспорт неполной выборки запрещён. Уточните отбор или проверьте пределы базы."}
	exportFailed = &domain.Fault{Code: "EXPORT_FAILED", Message: "Не удалось сохранить результат в настроенном каталоге."}
	cacheFull    = &domain.Fault{Code: "READ_CAPACITY", Message: "Исчерпан лимит сохранённых чтений. Освободите ненужные результаты через close_read."}
)

type Reader interface {
	Info(context.Context, string, string) (domain.Info, *domain.Fault)
	Read(context.Context, string, string, domain.Info, domain.Route, map[string]any) (map[string]any, *domain.Fault)
}

type job struct {
	// Immutable after registration.
	base, id, kind, mode string
	info                 domain.Info
	verify               domain.Route
	proof                map[string]any
	done                 chan struct{}

	// Protected by Store.mu.
	state, execution, code string
	finished               time.Time
	timer                  *time.Timer
	result                 *snapshot
	exports                map[string]map[string]any
	exporting              bool
}

type Store struct {
	mu     sync.Mutex
	reader Reader
	jobs   map[string]*job
	ctx    context.Context
	stop   context.CancelFunc
	now    func() time.Time
	bytes  int
	dir    *os.Root
}

func New(r Reader) *Store {
	ctx, stop := context.WithCancel(context.Background())
	return &Store{reader: r, jobs: map[string]*job{}, ctx: ctx, stop: stop, now: time.Now}
}

// Close is called at stdio shutdown. Dropping an HTTP request is not proof
// that the platform stopped. A disconnected process retains no result.
func (s *Store) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stop()
	for _, j := range s.jobs {
		s.remove(j)
	}
	if s.dir != nil {
		s.dir.Close()
	}
}

func (s *Store) remove(j *job) {
	if j.timer != nil {
		j.timer.Stop()
	}
	if j.result != nil {
		s.bytes -= j.result.bytes
		j.result = nil
	}
	delete(s.jobs, j.id)
}

func (s *Store) lookup(base, id string) *job {
	j := s.jobs[id]
	if j == nil || j.base != base {
		return nil
	}
	if !j.finished.IsZero() && !s.now().Before(j.finished.Add(ttl)) && !j.exporting {
		s.remove(j)
		return nil
	}
	return j
}

func wait(ctx context.Context, j *job, a map[string]any, defaultMS int) {
	ms := defaultMS
	if f, ok := a["wait_ms"].(float64); ok {
		ms = min(5000, max(0, int(f)))
	}
	if ms == 0 {
		return
	}
	timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-j.done:
	case <-timer.C:
	case <-ctx.Done():
	}
}

// Start takes ownership of a normalized request. Work is independent of the
// short tool call, with its own deadline and instance-level concurrency gate.
func (s *Store) Start(ctx context.Context, tool, base string, i domain.Info, args map[string]any) (map[string]any, *domain.Fault) {
	if tool != Start && tool != Report {
		return nil, domain.Invalid
	}
	if !Enabled(tool, i) {
		return nil, domain.Denied
	}
	j := &job{id: domain.CallID(), base: base, info: i, done: make(chan struct{}), kind: "query",
		state: "running", execution: "not_started", exports: map[string]map[string]any{}}
	route := domain.Snapshot
	if tool == Report {
		j.kind = "report"
		route = domain.RunReport
	}
	body := maps.Clone(args)
	delete(body, "base_id")
	delete(body, "wait_ms")
	body["work"], body["job_id"] = j.kind, j.id
	raw, err := json.Marshal(body)
	body = nil
	if err != nil || len(raw) > domain.QueryBytes || json.Unmarshal(raw, &body) != nil || !domain.ValidAnalysis(route, body, i.Limits) {
		return nil, domain.Invalid
	}
	if tool == Report {
		j.mode = "variant"
		if len(body["group_by"].([]any)) > 0 {
			j.mode = "grouped"
		}
		j.verify = domain.ReportOptions
		j.proof = map[string]any{"object": body["object"], "work": "options", "limit": 1, "cursor": ""}
	} else {
		j.verify = domain.Validate
		j.proof = map[string]any{"query": body["query"], "parameters": body["parameters"], "max_rows": min(i.Limits.Rows, int(body["max_rows"].(float64)))}
	}
	s.mu.Lock()
	for _, other := range s.jobs {
		if s.lookup(other.base, other.id) != nil && other.info.Instance == i.Instance && other.finished.IsZero() {
			s.mu.Unlock()
			return nil, domain.Busy
		}
	}
	if len(s.jobs) >= maxJobs || s.bytes >= maxCached || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, cacheFull
	}
	s.jobs[j.id] = j
	s.mu.Unlock()
	go s.run(j, route, body)
	wait(ctx, j, args, 1500)
	return s.status(ctx, j)
}

// A fresh info request verifies the provisioned instance and user. Revision
// includes roles, granted reports and limits. Also repeat source/field checks
// before releasing stored values. The selection itself is never repeated.
func (s *Store) authorize(ctx context.Context, j *job, fresh bool) *domain.Fault {
	i := j.info
	if fresh {
		info, f := s.reader.Info(ctx, j.base, domain.CallID())
		if f != nil {
			return f
		}
		if info.Context() != i.Context() || !domain.SupportsAnalysis(info, j.kind == "report") ||
			info.SnapshotEngine != i.SnapshotEngine || info.Scope != i.Scope ||
			info.Limits.SnapshotRows != i.Limits.SnapshotRows || info.Limits.SnapshotBytes != i.Limits.SnapshotBytes {
			return domain.Changed
		}
		i = info
	}
	d, f := s.reader.Read(ctx, j.base, domain.CallID(), i, j.verify, j.proof)
	if f != nil {
		return f
	}
	if j.verify == domain.Validate && d["valid"] != true {
		return domain.InvalidQuery
	}
	return nil
}

func (s *Store) run(j *job, route domain.Route, body map[string]any) {
	ctx, cancel := context.WithTimeout(s.ctx, time.Duration(j.info.Limits.SnapshotTimeout+80)*time.Second)
	defer cancel()
	f := s.authorize(ctx, j, false)
	s.mu.Lock()
	if s.jobs[j.id] != j || j.state == "cancel_requested" || f != nil {
		if j.state == "cancel_requested" || s.jobs[j.id] != j {
			s.finish(j, "cancelled", "not_started", "", nil)
		} else {
			s.finish(j, "failed", "not_started", f.Code, nil)
		}
		s.mu.Unlock()
		return
	}
	j.execution = "sent"
	s.mu.Unlock()

	d, f := s.reader.Read(ctx, j.base, domain.CallID(), j.info, route, body)
	var result *snapshot
	state, execution, code := "failed", "ended", ""
	switch {
	case f == domain.ExecutionUnknown || d["state"] == "unknown":
		state, execution, code = "unknown", "unknown", domain.ExecutionUnknown.Code
	case f != nil:
		code = f.Code
		if f == domain.Busy || f == domain.Invalid || f == domain.Auth || f == domain.Denied || f == domain.Changed || f == domain.Missing {
			execution = "not_started"
		}
	case d["state"] == "completed":
		execution = "completed"
		result = pack(d["result"].(map[string]any))
		if result != nil {
			state = "completed"
		} else {
			code = domain.TooLarge.Code
		}
	case d["state"] == "cancelled":
		state, execution = "cancelled", "cancelled"
	case d["state"] == "timeout":
		state, code = "timeout", "TIMEOUT"
	default:
		code, _ = d["code"].(string)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// In particular an inline 1C call can complete after the user cancelled.
	// Never label that outcome as a confirmed cancellation by the platform.
	if j.state == "cancel_requested" && execution == "completed" {
		state, code, result = "discarded", "", nil
	} else if result != nil && result.bytes+s.bytes > maxCached {
		state, code, result = "failed", cacheFull.Code, nil
	}
	s.finish(j, state, execution, code, result)
}

func (s *Store) finish(j *job, state, execution, code string, result *snapshot) {
	defer close(j.done)
	if s.jobs[j.id] != j {
		return
	}
	j.state, j.execution, j.code, j.finished, j.result = state, execution, code, s.now(), result
	if result != nil {
		s.bytes += result.bytes
	}
	j.timer = time.AfterFunc(ttl, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.jobs[j.id] == j && !j.exporting {
			s.remove(j)
		}
	})
}

func (s *Store) details(j *job) map[string]any {
	d := map[string]any{"job_id": j.id, "kind": j.kind, "state": j.state, "execution": j.execution, "snapshot_engine": j.info.SnapshotEngine}
	if j.kind == "report" {
		d["report_mode"] = j.mode
		d["report_engine"] = "1c_dcs"
	}
	if j.code != "" {
		d["code"] = j.code
		if hint := hints[j.code]; hint != "" {
			d["hint"] = hint
		}
	}
	if z := j.result; z != nil {
		d["scope"], d["total_rows"], d["truncated"], d["cut_reason"] = j.info.Scope, len(z.rows), z.truncated, z.cut
		d["expires_at"] = j.finished.Add(ttl).UTC().Format(time.RFC3339)
	}
	return d
}

var hints = map[string]string{
	"REPORT_SETTINGS":   "Сверьте вариант, тип параметра и поля через get_report_options. В группировке укажите все ключи и только итоговые ресурсы.",
	"REPORT_LAYOUT":     "Проверьте права на зависимые объекты, период, доступность полей и группировку. Схема может требовать логики формы.",
	"REPORT_EXECUTION":  "Схема не выполнилась в правах сеанса. Проверьте отборы, доступ к данным, зависимость от внешних функций и обработчиков отчёта.",
	"REPORT_FIELDS":     "Проверьте состав колонок варианта. Для плоского результата задайте явную группировку и ресурсы.",
	"INVALID_QUERY":     "Исправьте запрос через validate_query.",
	"QUERY_EXECUTION":   "Проверьте типы, значения параметров, доступ к данным и вычисления.",
	"EXECUTION_UNKNOWN": "Не повторяйте запуск. Проверьте выполнение в 1С до перезапуска MCP.",
	"READ_CAPACITY":     cacheFull.Message,
}

func (s *Store) status(ctx context.Context, j *job) (map[string]any, *domain.Fault) {
	s.mu.Lock()
	if s.lookup(j.base, j.id) != j {
		s.mu.Unlock()
		return nil, missing
	}
	if j.result == nil {
		d := s.details(j)
		s.mu.Unlock()
		return d, nil
	}
	s.mu.Unlock()
	if f := s.recheck(ctx, j); f != nil {
		if f == domain.Changed {
			return nil, f
		}
		// In particular, a transient failure during the first status check
		// must not strand a completed job without returning its handle. No
		// rows, sizes or result metadata until access is verified again.
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.lookup(j.base, j.id) != j {
			return nil, missing
		}
		return map[string]any{"job_id": j.id, "kind": j.kind, "state": "verification_pending",
			"execution": "completed", "snapshot_engine": j.info.SnapshotEngine, "code": f.Code,
			"hint": "Не запускайте чтение заново. Повторите get_read_status с тем же job_id после проверки связи и доступа."}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lookup(j.base, j.id) != j {
		return nil, missing
	}
	return s.details(j), nil
}

func (s *Store) recheck(ctx context.Context, j *job) *domain.Fault {
	f := s.authorize(ctx, j, true)
	if f == domain.Changed || f == domain.InvalidQuery || f == domain.Denied || f == domain.Missing || f == domain.Auth {
		s.mu.Lock()
		if s.jobs[j.id] == j && !j.exporting {
			s.remove(j)
		}
		s.mu.Unlock()
		return domain.Changed
	}
	return f
}

// Running status and local cancellation deliberately do not wait on /info:
// some file publications serialize HTTP requests. Neither releases any rows.
func (s *Store) Control(ctx context.Context, tool, base string, a map[string]any) (map[string]any, *domain.Fault) {
	id, _ := a["job_id"].(string)
	s.mu.Lock()
	j := s.lookup(base, id)
	if j == nil {
		s.mu.Unlock()
		return nil, missing
	}
	switch tool {
	case Status:
		s.mu.Unlock()
		wait(ctx, j, a, 0)
		return s.status(ctx, j)
	case Close:
		if j.finished.IsZero() || j.exporting {
			s.mu.Unlock()
			return nil, domain.Busy
		}
		s.remove(j)
		s.mu.Unlock()
		return map[string]any{"job_id": id, "state": "closed"}, nil
	case Cancel:
		if !j.finished.IsZero() {
			s.mu.Unlock()
			return s.status(ctx, j)
		}
		request := j.state != "cancel_requested" && j.execution == "sent" && j.info.SnapshotEngine == "background"
		j.state = "cancel_requested"
		d := s.details(j)
		s.mu.Unlock()
		if request {
			// A send or even an accepted request does not settle execution.
			out, f := s.reader.Read(ctx, base, domain.CallID(), j.info, domain.CancelRead, map[string]any{"work": "cancel", "job_id": id})
			d["platform_request"] = "unknown"
			if f == nil {
				d["platform_request"] = out["state"]
			}
		}
		return d, nil
	case Export, Page:
		if j.result == nil {
			s.mu.Unlock()
			return nil, notReady
		}
		s.mu.Unlock()
		if f := s.recheck(ctx, j); f != nil {
			return nil, f
		}
		if tool == Export {
			return s.export(ctx, j, a)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.lookup(base, id) != j {
			return nil, missing
		}
		return j.result.page(s.details(j), j.info.Limits.PageSize, a)
	default:
		s.mu.Unlock()
		return nil, domain.Invalid
	}
}
