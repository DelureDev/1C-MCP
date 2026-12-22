package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAdvancedLimits(t *testing.T) {
	limits := Limits{Rows: 1000, QueryChars: 65536, Parameters: 128}
	b := map[string]any{"query": strings.Repeat("a", 65536), "parameters": make([]any, 128), "max_rows": float64(1000)}
	if !WithinLimits(b, limits) {
		t.Fatal("ceiling rejected")
	}
	for _, n := range []float64{0, -1, 1.5, 1001} {
		b["max_rows"] = n
		if WithinLimits(b, limits) {
			t.Fatal(n)
		}
	}
	b["max_rows"] = float64(1000)
	limits.Rows = 100
	if WithinLimits(b, limits) {
		t.Fatal("instance rows ignored")
	}
	zero := 0
	limits.Joins = &zero
	limits.SubqueryDepth = &zero
	raw, _ := json.Marshal(limits)
	var got map[string]any
	json.Unmarshal(raw, &got)
	if got["max_joins"] != float64(0) || got["max_subquery_depth"] != float64(0) {
		t.Fatal(string(raw))
	}
	if _, ok := got["max_sources"]; ok {
		t.Fatal("absent field emitted")
	}
}
