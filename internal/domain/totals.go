package domain

import (
	"onec-mcp/contracts"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var cfeVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-[a-zA-Z0-9]+(?:[.-][a-zA-Z0-9]+)*)?$`)

func TotalsSupported(v string) bool {
	m := cfeVersion.FindStringSubmatch(v)
	if m == nil {
		return false
	}
	major, e1 := strconv.ParseUint(m[1], 10, 32)
	minor, e2 := strconv.ParseUint(m[2], 10, 32)
	_, e3 := strconv.ParseUint(m[3], 10, 32)
	return e1 == nil && e2 == nil && e3 == nil && (major > 0 || minor >= 8)
}

// ValidTotals applies semantic and negotiated limits after the closed wire schema.
func ValidTotals(b map[string]any, l Limits) bool {
	if !contracts.Valid("TotalsRequest", b) {
		return false
	}
	parse := func(v any) (time.Time, bool) {
		s, ok := v.(string)
		if !ok || len(s) != 19 || s[:4] == "0000" {
			return time.Time{}, false
		}
		t, e := time.Parse("2006-01-02T15:04:05", s)
		return t, e == nil
	}
	end, ok := parse(b["end"])
	// The zero timestamp is an omitted boundary in 1C virtual tables.
	if !ok || end.IsZero() {
		return false
	}
	count := 1
	if b["mode"] == "turnover" {
		start, ok := parse(b["start"])
		if !ok || start.IsZero() || !end.After(start) {
			return false
		}
		count++
	}
	dims := b["dimensions"].([]any)
	res := b["resources"].([]any)
	filters := b["filters"].([]any)
	n := b["max_rows"].(float64)
	if n > float64(l.Rows) || len(dims)+len(res) > l.Columns || count+len(filters) > l.Parameters {
		return false
	}
	seen := map[string]bool{}
	for _, group := range [][]any{dims, res} {
		for _, v := range group {
			key := strings.ToUpper(v.(string))
			if seen[key] {
				return false
			}
			seen[key] = true
		}
	}
	seen = map[string]bool{}
	for _, v := range filters {
		p := v.(map[string]any)
		key := strings.ToUpper(p["name"].(string))
		if seen[key] {
			return false
		}
		seen[key] = true
		value := p["value"].(map[string]any)
		if value["type"] == "date" {
			if _, ok := parse(value["value"]); !ok {
				return false
			}
		}
	}
	return true
}

func ValidTotalsResult(b, data map[string]any) bool {
	dims := b["dimensions"].([]any)
	names := append(append([]any{}, dims...), b["resources"].([]any)...)
	cols := data["columns"].([]any)
	if len(cols) != len(names) {
		return false
	}
	for j, c := range cols {
		column := c.(map[string]any)
		if column["name"] != names[j] {
			return false
		}
		t := column["type_info"].(map[string]any)
		types := t["types"].([]any)
		// 1C may mark aggregate columns incomplete even for numeric resources.
		// Require exactly one numeric type and check every value below.
		if len(types) == 0 || j >= len(dims) && (len(types) != 1 || types[0] != "number" || len(t["reference_targets"].([]any)) != 0) {
			return false
		}
	}
	for _, r := range data["rows"].([]any) {
		row := r.([]any)
		if len(row) != len(names) {
			return false
		}
		for j, raw := range row {
			cell := raw.(map[string]any)
			t := cols[j].(map[string]any)["type_info"].(map[string]any)
			if !slices.Contains(t["types"].([]any), cell["type"]) {
				return false
			}
			if (cell["type"] == "reference" || cell["type"] == "empty_reference") &&
				!slices.Contains(t["reference_targets"].([]any), cell["object"]) {
				return false
			}
		}
	}
	return true
}
