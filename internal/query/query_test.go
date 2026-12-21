package query

import (
	"context"
	"strings"
	"testing"
)

func num(s string) Value { return Value{Type: "number", Value: s} }
func str(s string) Value { return Value{Type: "string", Value: s} }
func fixture() map[string]Table {
	return map[string]Table{"Регистр.Записи": {Fields: map[string]string{"Товар.Имя": "string", "Дт.Код": "string", "КоличествоДт": "number", "КоличествоКт": "number", "Активность": "boolean"}}}
}
func TestConditionalGroupExact(t *testing.T) {
	text := `ВЫБРАТЬ РАЗРЕШЕННЫЕ ПЕРВЫЕ 5 ВЫБОР КОГДА О.Дт.Код = "90" ТОГДА О.Товар.Имя ИНАЧЕ "Возврат" КОНЕЦ КАК Товар, СУММА(ВЫБОР КОГДА О.Дт.Код = "90" ТОГДА О.КоличествоКт ИНАЧЕ -О.КоличествоДт КОНЕЦ) КАК Итого ИЗ Регистр.Записи КАК О ГДЕ О.Активность И (О.КоличествоДт >= &Мин ИЛИ НЕ О.Активность) СГРУППИРОВАТЬ ПО ВЫБОР КОГДА О.Дт.Код = "90" ТОГДА О.Товар.Имя ИНАЧЕ "Возврат" КОНЕЦ УПОРЯДОЧИТЬ ПО Итого УБЫВ, Товар ВОЗР`
	p, e := Compile(text, []Parameter{{Name: "Мин", Value: num("0")}}, fixture())
	if e != nil {
		t.Fatal(e)
	}
	rows := []map[string]Value{}
	for _, r := range []struct{ code, name, dt, kt string }{{"90", "А", "0", "0.1"}, {"90", "А", "0", "0.2"}, {"41", "А", "0.15", "0"}} {
		rows = append(rows, map[string]Value{"Дт.Код": str(r.code), "Товар.Имя": str(r.name), "КоличествоДт": num(r.dt), "КоличествоКт": num(r.kt), "Активность": {Type: "boolean", Value: true}})
	}
	got, e := p.Execute(context.Background(), rows)
	if e != nil {
		t.Fatal(e)
	}
	if len(got) != 2 || got[0][1].Value != "0.3" || got[1][1].Value != "-0.15" {
		t.Fatalf("%+v", got)
	}
}
func TestReject(t *testing.T) {
	for _, text := range []string{
		`ВЫБРАТЬ РАЗРЕШЕННЫЕ * ИЗ Регистр.Записи КАК О`,
		`ВЫБРАТЬ О.КоличествоДт ИЗ Регистр.Записи КАК О`,
		`ВЫБРАТЬ РАЗРЕШЕННЫЕ О.Секрет ИЗ Регистр.Записи КАК О`,
		`ВЫБРАТЬ РАЗРЕШЕННЫЕ СУММА(О.Товар.Имя) ИЗ Регистр.Записи КАК О`,
		`ВЫБРАТЬ РАЗРЕШЕННЫЕ О.Товар.Имя, СУММА(О.КоличествоДт) ИЗ Регистр.Записи КАК О`,
		`ВЫБРАТЬ РАЗРЕШЕННЫЕ СУММА(СУММА(О.КоличествоДт)) ИЗ Регистр.Записи КАК О`,
		`ВЫБРАТЬ РАЗРЕШЕННЫЕ &Нет ИЗ Регистр.Записи КАК О`,
		`ВЫБРАТЬ РАЗРЕШЕННЫЕ О.КоличествоДт ИЗ Регистр.Записи КАК О ОБЪЕДИНИТЬ ВЫБРАТЬ 1`,
		`ВЫБРАТЬ РАЗРЕШЕННЫЕ ВЫБОР КОНЕЦ ИЗ Регистр.Записи КАК О`,
		`ВЫБРАТЬ РАЗРЕШЕННЫЕ 1 ИЗ Регистр.Записи КАК О ГДЕ 1`,
	} {
		if _, e := Compile(text, nil, fixture()); e == nil {
			t.Errorf("accepted %s", text)
		}
	}
}
func TestLiteralsEmptyAndCancellation(t *testing.T) {
	p, e := Compile(`ВЫБРАТЬ РАЗРЕШЕННЫЕ "НЕ" КАК Слово, СУММА(КоличествоДт) КАК Сумма, КОЛИЧЕСТВО(*) КАК Число ИЗ Регистр.Записи КАК О`, nil, fixture())
	if e != nil {
		t.Fatal(e)
	}
	rows, e := p.Execute(context.Background(), nil)
	if e != nil || len(rows) != 1 || rows[0][0].Value != "НЕ" || rows[0][1].Value != "0" || rows[0][2].Value != "0" {
		t.Fatalf("%v %v", rows, e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, e = p.Execute(ctx, []map[string]Value{{}})
	if e == nil {
		t.Fatal("ignored cancellation")
	}
}
func TestCompileDoesNotReadRows(t *testing.T) {
	tables := fixture()
	v := tables["Регистр.Записи"]
	v.Rows = []map[string]Value{{"КоличествоДт": str("invalid")}}
	tables["Регистр.Записи"] = v
	p, e := Compile(`ВЫБРАТЬ РАЗРЕШЕННЫЕ КоличествоДт ИЗ Регистр.Записи КАК О`, nil, tables)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = p.Execute(context.Background(), v.Rows); e == nil {
		t.Fatal("accepted invalid cell")
	}
}
func FuzzCompile(f *testing.F) {
	f.Add(`ВЫБРАТЬ РАЗРЕШЕННЫЕ 1 ИЗ Регистр.Записи КАК О`)
	f.Add(`ВЫБОР`)
	f.Fuzz(func(t *testing.T, s string) { Compile(s, nil, fixture()) })
}

func TestLocalDates(t *testing.T) {
	for _, s := range []string{"2026-03-01T00:00:00", "2024-02-29T23:59:59"} {
		if !validValue(Value{Type: "date", Value: s}) {
			t.Errorf("rejected %s", s)
		}
	}
	for _, s := range []string{"2026-03-01T00:00:00Z", "2026-03-01T00:00:00+03:00", "2026-03-01T00:00:00.1", "2026-02-29T00:00:00", "2026-03-01T00:00"} {
		if validValue(Value{Type: "date", Value: s}) {
			t.Errorf("accepted %s", s)
		}
	}
}

func TestQuotedOperatorsAndResourceLimits(t *testing.T) {
	for _, expr := range []string{`1 "+" 2`, `ИСТИНА "ИЛИ" ЛОЖЬ`, strings.Repeat("1+", 1000) + "1", `"` + strings.Repeat("я", 4097) + `"`, strings.Repeat("9", 41), "01", "1.", "1 КАК " + strings.Repeat("я", 129)} {
		_, e := Compile("ВЫБРАТЬ РАЗРЕШЕННЫЕ "+expr+" ИЗ Регистр.Записи КАК О СГРУППИРОВАТЬ ПО 1", nil, fixture())
		if e == nil {
			t.Errorf("accepted invalid expression %.80s", expr)
		}
	}
}

func TestScaleGroupingAndOverflow(t *testing.T) {
	p, e := Compile(`ВЫБРАТЬ РАЗРЕШЕННЫЕ КоличествоДт КАК Ключ, СУММА(КоличествоКт) КАК Сумма, -СУММА(КоличествоКт) КАК Минус, СУММА(КоличествоКт)+0.100 КАК Плюс ИЗ Регистр.Записи КАК О СГРУППИРОВАТЬ ПО КоличествоДт`, nil, fixture())
	if e != nil {
		t.Fatal(e)
	}
	rows := []map[string]Value{{"КоличествоДт": num("1.0"), "КоличествоКт": num("1.20")}, {"КоличествоДт": num("1.00"), "КоличествоКт": num("0.10")}}
	got, e := p.Execute(context.Background(), rows)
	if e != nil {
		t.Fatal(e)
	}
	if len(got) != 1 || got[0][1].Value != "1.30" || got[0][2].Value != "-1.30" || got[0][3].Value != "1.400" {
		t.Fatalf("%v", got)
	}
	p, e = Compile("ВЫБРАТЬ РАЗРЕШЕННЫЕ "+strings.Repeat("9", 40)+"+1 ИЗ Регистр.Записи КАК О", nil, fixture())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = p.Execute(context.Background(), []map[string]Value{{}}); e == nil {
		t.Fatal("overflow accepted")
	}
}

func TestEmptyReference(t *testing.T) {
	tables := map[string]Table{"Справочник.Тест": {Fields: map[string]string{"Ссылка": "reference"}}}
	empty := Value{Type: "empty_reference", Object: "Справочник.Тест"}
	p, e := Compile(`ВЫБРАТЬ РАЗРЕШЕННЫЕ Ссылка ИЗ Справочник.Тест КАК О ГДЕ Ссылка = &Пусто`, []Parameter{{Name: "Пусто", Value: empty}}, tables)
	if e != nil {
		t.Fatal(e)
	}
	got, e := p.Execute(context.Background(), []map[string]Value{{"Ссылка": empty}})
	if e != nil || len(got) != 1 {
		t.Fatalf("%v %v", got, e)
	}
}
