package source

import (
	"reflect"
	"testing"
)

// An edit must not consume neighboring code, annotations or apparent declarations inside strings.
func TestDeveloperSpans(t *testing.T) {
	src := "\ufeff// Процедура X()\r\n&НаКлиенте\r\nПроцедура Пуск()\r\n\tС = \"строка\r\n|КонецПроцедуры\";\r\nКонецПроцедуры // ok\r\n\r\nFunction Size() Export\r\n Return 2;\r\nEndFunction\r\n"
	got, err := ProcedureSpans(src)
	want := []ProcedureSpan{{"Пуск", "procedure", "&НаКлиенте", 3, 6}, {"Size", "function", "", 8, 10}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("wrong safe spans: %+v %v", got, err)
	}
	for _, bad := range []string{"Процедура Ошибка()", "Функция Ошибка()\nКонецПроцедуры", "Процедура А()\n\"не закрыта\nКонецПроцедуры", "x\x00", "Процедура X()\nПроцедура Y()\nКонецПроцедуры"} {
		if _, e := ProcedureSpans(bad); e == nil {
			t.Errorf("accepted incomplete module: %q", bad)
		}
	}
}
