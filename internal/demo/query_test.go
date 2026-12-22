package demo

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"onec-mcp/internal/app"
	"onec-mcp/internal/domain"
	"onec-mcp/internal/onec"
	"onec-mcp/internal/profile"
	"onec-mcp/internal/query"
)

func selection(base, text string, n int, params ...query.Parameter) map[string]any {
	if params == nil {
		params = []query.Parameter{}
	}
	return map[string]any{"base_id": base, "query": text, "parameters": params, "max_rows": n}
}

func TestValidationAndExecutionPolicy(t *testing.T) {
	s := testService(t, profile.Accountant)
	const valid = "ВЫБРАТЬ РАЗРЕШЕННЫЕ Р.Период ИЗ " + entries + " КАК Р"
	const byDate = valid + " ГДЕ Р.Период >= &Дата"
	for _, tc := range []struct {
		text, code string
		params     []query.Parameter
	}{
		{valid + " ДЛЯ ИЗМЕНЕНИЯ", "UNSUPPORTED", nil},
		{valid + "; " + valid, "SYNTAX", nil},
		{"ВЫБРАТЬ * ИЗ " + entries + " КАК Р", "READ_POLICY", nil},
		{"Выполнить(1)", "SYNTAX", nil},
		{valid + " ГДЕ Р.Невидимое = 1", "UNKNOWN_OR_FORBIDDEN", nil},
		{"ВЫБРАТЬ РАЗРЕШЕННЫЕ Т.ОтветственныйЦентр ИЗ " + sku + " КАК Т", "UNKNOWN_OR_FORBIDDEN", nil},
		{byDate, "PARAMETER", nil},
		{byDate, "PARAMETER", []query.Parameter{{Name: "Дата", Value: str("2026-03-01")}}},
		{byDate, "PARAMETER", []query.Parameter{{Name: "Дата", Value: cell("date", "2026-02-31T00:00:00")}}},
		{byDate, "PARAMETER", []query.Parameter{{Name: "Дата", Value: cell("date", "2026-03-01T00:00:00")}, {Name: "дата", Value: cell("date", "2026-04-01T00:00:00")}}},
	} {
		args := selection("demo_bp", tc.text, 5, tc.params...)
		res := invoke(t, s, app.Validate, args)
		if res["valid"] != false || len(res["sources"].([]any)) != 0 || res["issues"].([]any)[0].(map[string]any)["code"] != tc.code {
			t.Fatalf("%s: %v", tc.text, res)
		}
		if got := s.Invoke(t.Context(), app.Execute, args); got.Error != domain.InvalidQuery || got.Data != nil {
			t.Fatal(got)
		}
	}
	if got := s.Invoke(t.Context(), app.Execute, selection("demo_bp", valid, 201)); got.Error != domain.Invalid {
		t.Fatal(got)
	}
	// The direct POST cannot bypass validation, even with no previous MCP call.
	f := fixtures["demo_bp"]
	h := f.handler("test", func(string, string) {})
	body := `{"query":"Выполнить(1)","parameters":[],"max_rows":1}`
	r := httptest.NewRequest(http.MethodPost, onec.Root+domain.Execute.Path, strings.NewReader(body))
	r.SetBasicAuth("accountant", "test")
	r.Header.Set("X-Call-Id", domain.CallID())
	r.Header.Set("X-Expected-Instance", f.instance)
	r.Header.Set("X-Expected-User", f.users["accountant"])
	r.Header.Set("X-Expected-Schema", f.revision)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 422 || !strings.Contains(w.Body.String(), `"execution":"not_started"`) {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestRowsBytesPrecisionAndEmpty(t *testing.T) {
	s := testService(t, profile.Analyst)
	const start = "ВЫБРАТЬ РАЗРЕШЕННЫЕ "
	const from = " ИЗ " + deliveries + " КАК Р"
	for _, tc := range []struct {
		expr, where string
		limit, n    int
		reason      string
	}{
		{"ПЕРВЫЕ 5 Р.Период", "", 5, 5, "none"}, {"Р.Период", "", 5, 5, "rows"},
		{"Р.Период", "", 20, 20, "none"}, {"Р.Период", " ГДЕ ЛОЖЬ", 1, 0, "none"},
		{"ПЕРВЫЕ 6 Р.Период", "", 5, 5, "rows"},
	} {
		d := invoke(t, s, app.Execute, selection("demo_ut", start+tc.expr+from+tc.where, tc.limit))
		if d["cut_reason"] != tc.reason || d["row_count"] != float64(tc.n) || d["truncated"] != (tc.reason != "none") {
			t.Fatal(d)
		}
	}
	p := query.Parameter{Name: "Сумма", Value: cell("number", "9007199254740993.10")}
	d := invoke(t, s, app.Execute, selection("demo_ut", start+"ПЕРВЫЕ 1 &Сумма КАК Точно, ЛОЖЬ КАК Флаг, \"\" КАК Пусто"+from, 1, p))
	row := d["rows"].([]any)[0].([]any)
	for j, want := range []any{"9007199254740993.10", false, ""} {
		if row[j].(map[string]any)["value"] != want {
			t.Fatal(row)
		}
	}
	p = query.Parameter{Name: "Строка", Value: str(strings.Repeat("Б", 4096))}
	d = invoke(t, s, app.Execute, selection("demo_ut", start+"&Строка КАК Текст"+from, 20, p))
	if d["cut_reason"] != "bytes" || d["row_count"].(float64) < 1 || d["row_count"].(float64) >= 20 {
		t.Fatal(d["row_count"])
	}
}

func TestRightsBeforeAggregationAndLookup(t *testing.T) {
	analyst, accountant := testService(t, profile.Analyst), testService(t, profile.Accountant)
	const byOrg = `ВЫБРАТЬ РАЗРЕШЕННЫЕ Р.Организация.Наименование КАК Фирма, СУММА(Р.КоличествоКт) КАК Всего ИЗ ` + entries + ` КАК Р ГДЕ Р.АналитикаКт.Наименование = "Фонарь" СГРУППИРОВАТЬ ПО Р.Организация.Наименование УПОРЯДОЧИТЬ ПО Фирма ВОЗР`
	a := selection("demo_bp", byOrg, 10)
	first := invoke(t, analyst, app.Execute, a)
	second := invoke(t, accountant, app.Execute, a)
	if first["row_count"] != float64(2) || !strings.Contains(fmt.Sprint(first), "Юг") || second["row_count"] != float64(1) || strings.Contains(fmt.Sprint(second), "Юг") || !strings.Contains(fmt.Sprint(second), "60") {
		t.Fatal(first, second)
	}
	hidden := invoke(t, analyst, app.Execute, selection("demo_bp", `ВЫБРАТЬ РАЗРЕШЕННЫЕ Р.Регистратор ИЗ `+entries+` КАК Р ГДЕ Р.Организация.Наименование = "Юг"`, 1))["rows"].([]any)[0].([]any)[0]
	for tool, args := range map[string]map[string]any{
		app.ObjectData: {"base_id": "demo_bp", "reference": hidden, "fields": []string{"Организация"}},
		app.Movements:  {"base_id": "demo_bp", "document": hidden, "register": entries, "fields": []string{"Период"}, "max_rows": 2},
	} {
		if d := invoke(t, accountant, tool, args); d["row_count"] != float64(0) {
			t.Fatal(d)
		}
	}
	for _, expr := range []string{"Р.АналитикаКт ИНАЧЕ &Пусто", "&Пусто ИНАЧЕ Р.АналитикаКт"} {
		args := selection("demo_bp", "ВЫБРАТЬ РАЗРЕШЕННЫЕ ВЫБОР КОГДА Р.Активность ТОГДА "+expr+" КОНЕЦ КАК Товар ИЗ "+entries+" КАК Р", 30, query.Parameter{Name: "Пусто", Value: query.Value{Type: "empty_reference", Object: sku}})
		d := invoke(t, analyst, app.Execute, args)
		raw, _ := json.Marshal(d["rows"])
		if !strings.Contains(string(raw), `"type":"empty_reference"`) {
			t.Fatal(string(raw))
		}
	}
}

func TestPhysicalColumnsAndLimits(t *testing.T) {
	for base, f := range fixtures {
		for login := range f.users {
			s := testService(t, login)
			for name, table := range tables(catalog(f.instance, login)) {
				if strings.Count(name, ".") == 2 {
					rows := visibleRows(f.instance, login, name)
					direct := []string{}
					for field := range table.Fields {
						direct = append(direct, field)
					}
					d := invoke(t, s, app.TablePart, map[string]any{"base_id": base, "reference": rows[0]["Ссылка"], "section": "Товары", "fields": direct, "after_line": 0, "max_rows": f.rows})
					if d["row_count"] == float64(0) || d["truncated"] != false {
						t.Fatal(name, d)
					}
					continue
				}
				fields := []string{}
				for field := range table.Fields {
					fields = append(fields, fmt.Sprintf("Р.%s КАК Поле%d", field, len(fields)))
				}
				d := invoke(t, s, app.Execute, selection(base, "ВЫБРАТЬ РАЗРЕШЕННЫЕ "+strings.Join(fields, ", ")+" ИЗ "+name+" КАК Р", f.rows))
				if d["row_count"] == float64(0) || d["truncated"] != false {
					t.Fatal(name, d)
				}
			}
		}
	}
}

func TestAccountantRankingWithNoExplicitFilter(t *testing.T) {
	raw, err := os.ReadFile("../mcp/testdata/1v-queries.json")
	if err != nil {
		t.Fatal(err)
	}
	var queries []map[string]any
	if err := json.Unmarshal(raw, &queries); err != nil {
		t.Fatal(err)
	}
	s := testService(t, profile.Accountant)
	for _, args := range queries {
		if args["base_id"] != "demo_bp" {
			continue
		}
		d := invoke(t, s, app.Execute, args)
		want := []string{"Рюкзак 74", "Термос 68", "Палатка 62", "Коврик 58", "Компас 58"}
		rows := d["rows"].([]any)
		if len(rows) != len(want) {
			t.Fatal(d)
		}
		for i, r := range rows {
			row := r.([]any)
			if fmt.Sprint(row[0].(map[string]any)["value"], " ", row[1].(map[string]any)["value"]) != want[i] {
				t.Fatal(d)
			}
		}
		return
	}
	t.Fatal("missing model query")
}

func TestReturnLinesReconcileWithPostedQuantity(t *testing.T) {
	s := testService(t, profile.Analyst)
	docs := visibleRows(fixtures["demo_ut"].instance, "analyst", acceptance)
	if len(docs) == 0 {
		t.Fatal("expected returns")
	}
	for _, doc := range docs {
		lines := invoke(t, s, app.TablePart, map[string]any{
			"base_id": "demo_ut", "reference": doc["Ссылка"], "section": "Товары",
			"fields": []string{"Упаковок", "Коэффициент"}, "after_line": 0, "max_rows": 10,
		})
		mov := invoke(t, s, app.Movements, map[string]any{
			"base_id": "demo_ut", "document": doc["Ссылка"], "register": deliveries,
			"fields": []string{"КоличествоВБазовыхЕдиницах"}, "max_rows": 10,
		})
		number := func(cell any) float64 {
			n, err := strconv.ParseFloat(cell.(map[string]any)["value"].(string), 64)
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		var qty float64
		for _, raw := range lines["rows"].([]any) {
			row := raw.([]any)
			qty -= number(row[1]) * number(row[2])
		}
		if qty >= 0 || qty != number(mov["rows"].([]any)[0].([]any)[0]) {
			t.Fatal(lines, mov)
		}
	}
}

func TestTablePartKeysetAndPolicy(t *testing.T) {
	analyst := testService(t, profile.Analyst)
	accountant := testService(t, profile.Accountant)
	for _, base := range []string{"demo_ut", "demo_bp"} {
		f := fixtures[base]
		source := dispatch
		field := "Номенклатура"
		if base == "demo_bp" {
			source = sale
			field = "Позиция"
		}
		docs := visibleRows(f.instance, "analyst", source)
		reference := docs[0]["Ссылка"]
		args := map[string]any{"base_id": base, "reference": reference, "section": "Товары", "fields": []string{field}, "after_line": 0, "max_rows": 1}
		first := invoke(t, analyst, app.TablePart, args)
		if first["truncated"] != true || first["row_count"] != float64(1) {
			t.Fatal(first)
		}
		rows := first["rows"].([]any)
		row := rows[0].([]any)
		if row[0].(map[string]any)["value"] != "1" {
			t.Fatal(first)
		}
		args["after_line"] = 1
		second := invoke(t, analyst, app.TablePart, args)
		if second["truncated"] != false || second["row_count"] != float64(1) || second["rows"].([]any)[0].([]any)[0].(map[string]any)["value"] != "2" {
			t.Fatal(second)
		}
		args["after_line"] = 2
		if end := invoke(t, analyst, app.TablePart, args); end["row_count"] != float64(0) {
			t.Fatal(end)
		}
		text := "ВЫБРАТЬ РАЗРЕШЕННЫЕ Т.НомерСтроки, Т." + field + " ИЗ " + source + ".Товары КАК Т ГДЕ Т.Ссылка = &Ссылка И Т.НомерСтроки > &После УПОРЯДОЧИТЬ ПО Т.НомерСтроки"
		params := []query.Parameter{{Name: "Ссылка", Value: reference}, {Name: "После", Value: cell("number", "0")}}
		invoke(t, analyst, app.Execute, selection(base, text, 1, params...))
		for _, bad := range []string{strings.Replace(text, "Т.Ссылка = &Ссылка И ", "", 1), strings.Replace(text, " > &После", " >= &После", 1), strings.Replace(text, "Т."+field, "Т."+field+".Наименование", 1), strings.Replace(text, " И Т.НомерСтроки > &После", " ИЛИ Т.НомерСтроки > &После", 1)} {
			if result := analyst.Invoke(t.Context(), app.Execute, selection(base, bad, 1, params...)); result.OK {
				t.Fatal(bad)
			}
		}
		if base == "demo_bp" {
			for _, doc := range docs {
				if doc["Организация.Наименование"].Value != "Юг" {
					continue
				}
				args["reference"] = doc["Ссылка"]
				args["after_line"] = 0
				if hidden := invoke(t, accountant, app.TablePart, args); hidden["row_count"] != float64(0) {
					t.Fatal(hidden)
				}
			}
		}
	}
}
