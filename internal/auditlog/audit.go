// Package auditlog records correlation data. The optional synthetic test
// evidence file is separate from the operational log.
package auditlog

import (
	"encoding/json"
	"os"
	"time"
)

type Log struct {
	file     *os.File
	evidence *os.File
	persona  string
	queries  bool
}

type event struct {
	At       time.Time `json:"at"`
	Stage    string    `json:"stage"`
	Call     string    `json:"call_id"`
	Profile  string    `json:"demo_profile"`
	Base     string    `json:"base_id,omitempty"`
	Tool     string    `json:"operation"`
	Status   string    `json:"status"`
	Duration int64     `json:"duration_ms"`
	Bytes    int       `json:"bytes"`
}

func Open(path, persona string) (*Log, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return nil, err
	}
	return &Log{file: f, persona: persona}, nil
}

// CaptureDemo is only enabled by the opt-in integration harness, in a fresh
// profile directory. Never append to an existing file or save source code.
func (l *Log) CaptureDemo(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		l.evidence = f
	}
	return err
}

// CaptureQueries is a separate opt-in for the isolated synthetic test.
func (l *Log) CaptureQueries(path string) error {
	if err := l.CaptureDemo(path); err != nil {
		return err
	}
	l.queries = true
	return nil
}

func (l *Log) DemoResult(tool string, body json.RawMessage) error {
	if l == nil || l.evidence == nil {
		return nil
	}
	switch tool {
	case "validate_query", "execute_query":
		if l.queries {
			return json.NewEncoder(l.evidence).Encode(body)
		}
	case "list_bases", "get_capabilities", "get_database_info", "get_permissions",
		"list_metadata", "search_metadata", "describe_object", "get_relations",
		"get_register_recorders", "list_reports", "describe_report", "get_report_schema":
		return json.NewEncoder(l.evidence).Encode(body)
	}
	return nil
}

func (l *Log) Close() error {
	if l.evidence != nil {
		l.evidence.Close()
	}
	return l.file.Close()
}
func (l *Log) HTTP(base, call, operation string) {
	l.record(event{Stage: "http", Call: call, Base: base, Tool: operation, Status: "received"})
}

func (l *Log) MCP(call, base, tool, status string, d time.Duration, size int) {
	l.record(event{Stage: "mcp", Call: call, Base: base, Tool: tool, Status: status, Duration: d.Milliseconds(), Bytes: size})
}

func (l *Log) record(e event) {
	if l == nil {
		return
	}
	e.At = time.Now().UTC()
	e.Profile = l.persona
	if err := json.NewEncoder(l.file).Encode(e); err != nil {
		os.Stderr.WriteString("Не удалось записать событие аудита.\n")
	}
}
