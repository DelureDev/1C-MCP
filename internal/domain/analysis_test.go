package domain

import (
	"encoding/json"
	"testing"
)

func TestReportParametersAndLimits(t *testing.T) {
	l := Limits{SnapshotRows: 10000, Columns: 3, Parameters: 3, PageSize: 25}
	const seed = `{"work":"report","job_id":"00000000-0000-4000-8000-000000000001","object":"Отчет.Склад","variant":"Запасы","parameters":[{"name":"Период","value":{"type":"period","start":"2024-02-29T00:00:00","end":"2024-02-29T23:59:59"}}],"filters":[{"field":"Склад.Наименование","op":"eq","value":{"type":"string","value":"Тест"}}],"fields":["Товар.Код","Остаток"],"group_by":["Товар.Код"],"max_rows":687}`
	for _, tc := range []struct {
		name, patch string
		want        bool
	}{
		{"projected", `{}`, true},
		{"variant", `{"group_by":[]}`, true},
		{"not snapshot", `{"work":"query"}`, false},
		{"free code", `{"expression":"Цена * 2"}`, false},
		{"empty job", `{"job_id":"00000000-0000-0000-0000-000000000000"}`, false},
		{"wrong class", `{"object":"Справочник.Склад"}`, false},
		{"wrong field", `{"fields":["Товар.Код","Сумма(Количество)"]}`, false},
		{"unselected group", `{"group_by":["Склад.Код"]}`, false},
		{"path collision", `{"fields":["Товар.Код","товаркод"]}`, false},
		{"date", `{"parameters":[{"name":"Дата","value":{"type":"date","value":"2025-02-29T00:00:00"}}]}`, false},
		{"backwards", `{"parameters":[{"name":"Период","value":{"type":"period","start":"2025-01-02T00:00:00","end":"2025-01-01T23:59:59"}}]}`, false},
		{"extra parameter key", `{"parameters":[{"name":"П","value":{"type":"number","value":"2","macro":true}}]}`, false},
		{"repeated parameter", `{"parameters":[{"name":"П","value":{"type":"number","value":"1"}},{"name":"п","value":{"type":"number","value":"2"}}]}`, false},
		{"bad filter", `{"filters":[{"field":"Склад.Код","op":"IN","value":{"type":"string","value":"строка"}}]}`, false},
		{"column cap", `{"fields":["Товар.Код","Начало","Конец","Приход"]}`, false},
		{"query cap", `{"max_rows":10001}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var d map[string]any
			for _, raw := range []string{seed, tc.patch} {
				if err := json.Unmarshal([]byte(raw), &d); err != nil {
					t.Fatal(err)
				}
			}
			if got := ValidAnalysis(RunReport, d, l); got != tc.want {
				t.Fatal("got", got)
			}
			if ValidAnalysis(Snapshot, d, l) || ValidAnalysis(CancelRead, d, l) || ValidAnalysis(ReportOptions, d, l) {
				t.Fatal("route confusion")
			}
		})
	}
}

func TestSnapshotSupportNegotiation(t *testing.T) {
	l := Limits{SnapshotRows: 1, SnapshotTimeout: 1, SnapshotBytes: 131072}
	i := Info{Limits: l, SnapshotEngine: "inline", Operations: []string{"query.validate", "query.execute", "query.snapshot"}}
	if !SupportsAnalysis(i, false) || SupportsAnalysis(i, true) {
		t.Fatal("should only allow snapshot")
	}
	i.Operations = append(i.Operations, "reports.execute")
	if SupportsAnalysis(i, true) {
		t.Fatal("schema right missing")
	}
	i.Operations = append(i.Operations, "reports.schema")
	if !SupportsAnalysis(i, true) {
		t.Fatal("reports expected")
	}
	for _, bad := range []Limits{{}, {SnapshotRows: 50001, SnapshotTimeout: 1, SnapshotBytes: 131072},
		{SnapshotRows: 1, SnapshotTimeout: 181, SnapshotBytes: 131072}, {SnapshotRows: 1, SnapshotTimeout: 12, SnapshotBytes: (16 << 20) + 1}} {
		i.Limits = bad
		if SupportsAnalysis(i, false) {
			t.Fatal("bad limits accepted")
		}
	}
	i.Limits = l
	i.SnapshotEngine = ""
	if SupportsAnalysis(i, false) {
		t.Fatal("missing engine")
	}
}
