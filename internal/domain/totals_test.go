package domain

import (
	"encoding/json"
	"testing"
)

func totalsBody() map[string]any {
	var b map[string]any
	_ = json.Unmarshal([]byte(`{"register":"РегистрНакопления.Остатки","mode":"balance","end":"2026-03-01T00:00:00","dimensions":["Склад"],"resources":["Количество"],"filters":[],"max_rows":10}`), &b)
	return b
}
func TestTotalsValidation(t *testing.T) {
	l := Limits{Rows: 100, Columns: 16, Parameters: 10}
	if !ValidTotals(totalsBody(), l) {
		t.Fatal("valid balance rejected")
	}
	cases := map[string]func(map[string]any){
		"expression": func(b map[string]any) {
			b["register"] = "РегистрНакопления.Остатки.Остатки"
		},
		"suffix":    func(b map[string]any) { b["resources"] = []any{"Количество.Остаток"} },
		"duplicate": func(b map[string]any) { b["resources"] = []any{"склад"} },
		"zero year": func(b map[string]any) { b["end"] = "0000-01-01T00:00:00" },
		"empty end": func(b map[string]any) { b["end"] = "0001-01-01T00:00:00" },
		"empty start": func(b map[string]any) {
			b["mode"] = "turnover"
			b["start"] = "0001-01-01T00:00:00"
			b["end"] = "0001-01-01T00:00:01"
		},
		"bad leap":        func(b map[string]any) { b["end"] = "2026-02-29T00:00:00" },
		"missing start":   func(b map[string]any) { b["mode"] = "turnover" },
		"balance start":   func(b map[string]any) { b["start"] = b["end"] },
		"equal boundary":  func(b map[string]any) { b["mode"] = "turnover"; b["start"] = b["end"] },
		"rows":            func(b map[string]any) { b["max_rows"] = float64(101) },
		"missing filters": func(b map[string]any) { delete(b, "filters") },
		"query":           func(b map[string]any) { b["query"] = "SELECT" },
		"filter duplicate": func(b map[string]any) {
			b["filters"] = []any{map[string]any{"name": "X", "value": map[string]any{"type": "boolean", "value": true}}, map[string]any{"name": "x", "value": map[string]any{"type": "boolean", "value": false}}}
		},
	}
	for n, change := range cases {
		t.Run(n, func(t *testing.T) {
			b := totalsBody()
			change(b)
			if ValidTotals(b, l) {
				t.Fatal("accepted")
			}
		})
	}
	b := totalsBody()
	b["mode"] = "turnover"
	b["start"] = "2026-02-01T00:00:00"
	if !ValidTotals(b, l) {
		t.Fatal("turnover rejected")
	}
	for _, limit := range []Limits{{Rows: 1, Columns: 16, Parameters: 10}, {Rows: 100, Columns: 1, Parameters: 10}, {Rows: 100, Columns: 16, Parameters: 1}} {
		if ValidTotals(b, limit) {
			t.Fatal("negotiated limit ignored")
		}
	}
}
func TestTotalsVersion(t *testing.T) {
	for v, want := range map[string]bool{"0.7.9": false, "0.8.0": true, "0.8.0-pilot": true, "1.0.0": true, "invalid": false,
		"0.8.0junk": false, "0.8.0.1": false, " 0.8.0": false, "0.8.0-": false, "0.8.0-local": true} {
		if TotalsSupported(v) != want {
			t.Fatal(v)
		}
	}
}
