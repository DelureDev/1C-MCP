package domain

import (
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"onec-mcp/contracts"
)

// These are closed alternatives on existing IIS endpoints. Never infer support
// from the path or an extension version alone.
var (
	ReportOptions = Route{Report.Path, "reports.execute", "ReportOptionsRequest", "ReportOptionsResponse"}
	Snapshot      = Route{Execute.Path, "query.snapshot", "SnapshotRequest", "SnapshotResponse"}
	RunReport     = Route{Execute.Path, "reports.execute", "RunReportRequest", "SnapshotResponse"}
	CancelRead    = Route{Execute.Path, "query.snapshot", "CancelReadRequest", "CancelReadResponse"}
)

func AnalysisRoute(r Route) bool {
	return r == Snapshot || r == RunReport || r == ReportOptions || r == CancelRead
}

func SupportsAnalysis(i Info, reports bool) bool {
	l := i.Limits
	return (i.SnapshotEngine == "inline" || i.SnapshotEngine == "background") &&
		l.SnapshotRows >= 1 && l.SnapshotRows <= 50000 &&
		l.SnapshotBytes >= 131072 && l.SnapshotBytes <= 16<<20 &&
		l.SnapshotTimeout >= 1 && l.SnapshotTimeout <= 180 &&
		slices.Contains(i.Operations, Validate.Operation) && slices.Contains(i.Operations, Execute.Operation) &&
		slices.Contains(i.Operations, Snapshot.Operation) &&
		(!reports || (slices.Contains(i.Operations, Report.Operation) && slices.Contains(i.Operations, RunReport.Operation)))
}

func ValidAnalysis(r Route, b map[string]any, l Limits) bool {
	if !AnalysisRoute(r) || !contracts.Valid(r.Request, b) {
		return false
	}
	if r == ReportOptions {
		return b["limit"].(float64) <= float64(l.PageSize)
	}
	if b["job_id"] == "00000000-0000-0000-0000-000000000000" {
		return false
	}
	if r == CancelRead {
		return true
	}
	params := b["parameters"].([]any)
	if len(params) > l.Parameters || b["max_rows"].(float64) > float64(l.SnapshotRows) {
		return false
	}
	if r == Snapshot {
		return utf8.RuneCountInString(b["query"].(string)) <= l.QueryChars
	}
	filters := b["filters"].([]any)
	fields := b["fields"].([]any)
	groups := b["group_by"].([]any)
	if len(params)+len(filters) > min(32, l.Parameters) || len(fields) > l.Columns || strings.TrimSpace(b["variant"].(string)) == "" {
		return false
	}
	names := map[string]bool{}
	for _, x := range fields {
		key := ReportColumn(x.(string))
		if names[key] {
			return false
		}
		names[key] = true
	}
	for _, g := range groups {
		if !slices.Contains(fields, g) {
			return false
		}
	}
	seen := map[string]bool{}
	for _, a := range params {
		key := strings.ToUpper(a.(map[string]any)["name"].(string))
		if seen[key] {
			return false
		}
		seen[key] = true
	}
	for _, list := range [][]any{params, filters} {
		for _, x := range list {
			v := x.(map[string]any)["value"].(map[string]any)
			switch v["type"] {
			case "period":
				start, end := v["start"].(string), v["end"].(string)
				if !validMoment(start) || !validMoment(end) || start > end {
					return false
				}
			case "date":
				if !validMoment(v["value"].(string)) {
					return false
				}
			}
		}
	}
	return true
}

func ReportColumn(path string) string { return strings.ToUpper(strings.ReplaceAll(path, ".", "")) }

func validMoment(s string) bool {
	t, err := time.Parse("2006-01-02T15:04:05", s)
	return err == nil && t.Year() > 0
}
