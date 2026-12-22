package source

import (
	"strings"
	"testing"
)

func TestBSLLexicalBoundaries(t *testing.T) {
	raw := `
// Процедура Ложная()
&НаКлиенте
Асинх Процедура Заполнить(
  Строка, Знач Флаг = "СЕКРЕТ") Экспорт
    Вызвать(Строка);
    ОбщийМодуль
        .Помощник(Строка); // ВызватьЕще()
    Оповещение = Новый ОписаниеОповещения("Ответ", ЭтотОбъект);
    Запрос.Текст = "ВЫБРАТЬ ""Нельзя()"" КАК П
       |КонецПроцедуры
       |Функция Несуществующая()";
    Элемент.Вызвать(1);
    Документы.Тест.Цены();
КонецПроцедуры // конец

Function Вызвать(Строка)
    Return "СкрытыйТекст // строка";
EndFunction

Procedure Ответ(Ответ, Параметры) Export
EndProcedure
`
	m := &module{}
	if e := m.parse(raw, false); e != nil {
		t.Fatal(e)
	}
	if len(m.defs) != 3 || m.partial || m.defs[0].Name != "Заполнить" || !m.defs[0].Exported || m.defs[0].Start != 4 || m.defs[0].End != 15 || m.defs[1].Kind != "function" || m.defs[1].Start != 17 || m.defs[1].End != 19 || !m.defs[2].Exported {
		t.Fatalf("bad symbols: %+v", m.defs)
	}
	text := strings.Join(m.lines, "\n")
	for _, s := range []string{"СЕКРЕТ", "Несуществующая", "Ложная", "//", "Нельзя()", "СкрытыйТекст", "ВызватьЕще"} {
		if strings.Contains(text, s) {
			t.Fatal("unmasked string or comment", s)
		}
	}
	if len(m.lines) != 23 {
		t.Fatal(len(m.lines))
	}
	calls := m.defs[0].calls
	if len(calls) != 5 || calls[0].name != "Вызвать" || calls[1].receiver != "ОбщийМодуль" || calls[1].line != 8 || calls[2].kind != "callback" || calls[2].name != "Ответ" || calls[3].receiver != "Элемент" || calls[4].receiver != "Документы.Тест" {
		t.Fatalf("bad calls %+v", calls)
	}
}

func TestBSLCommentsBetweenStringContinuations(t *testing.T) {
	const raw = `Процедура Загрузить()
	Текст = "ВЫБРАТЬ
	// Документ.Пропустить " ЛожныйВызов()
	// ещё один комментарий
	|СЕКРЕТ ""поле"" ИЗ Документ.Источник
	|// КонецПроцедуры";
	Обработать(Текст);
КонецПроцедуры
Функция Далее()
	Возврат 1;
КонецФункции`
	for _, mode := range []struct {
		name string
		full bool
	}{{"structure", false}, {"full_text", true}} {
		t.Run(mode.name, func(t *testing.T) {
			var m module
			if err := m.parse(raw, mode.full); err != nil {
				t.Fatal(err)
			}
			text := strings.Join(m.lines, "\n")
			if mode.full {
				if text != raw || len(m.references) != 1 || m.references[0].Target != "Документ.Источник" || m.references[0].Line != 5 {
					t.Errorf("expected only the real literal reference, got %+v", m.references)
				}
			} else {
				for _, hidden := range []string{"Пропустить", "ЛожныйВызов", "комментарий", "СЕКРЕТ", "Источник"} {
					if strings.Contains(text, hidden) {
						t.Errorf("structure exposed %q", hidden)
					}
				}
				if len(m.references) != 0 {
					t.Error("structure indexed a reference from hidden text")
				}
			}
			if m.partial || len(m.defs) != 2 || m.defs[0].End != 8 || m.defs[1].Start != 9 {
				t.Fatal("a quote inside the comment broke the subsequent declarations")
			}
			if calls := m.defs[0].calls; len(calls) != 1 || calls[0].name != "Обработать" || calls[0].line != 7 {
				t.Errorf("unexpected calls: %+v", calls)
			}
		})
	}
}

func TestBSLConditionalAndIncomplete(t *testing.T) {
	m := &module{}
	if err := m.parse("Процедура Тест()\r\nКонецПроцедуры\r\n#Если Сервер Тогда\r\nПроцедура Тест()\r\nКонецПроцедуры\r\n#КонецЕсли\r\nПроцедура БезКонца()\r\n", true); err != nil {
		t.Fatal(err)
	}
	if !m.partial || len(m.defs) != 2 || len(m.find("ТЕСТ")) != 2 || m.defs[1].Start != 4 {
		t.Fatal("must not silently resolve duplicate or broken declaration")
	}
}
