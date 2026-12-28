package developer

import (
	"bytes"
	"encoding/binary"
	"unicode/utf16"
)

// Designer exports the main configuration. A test executes the database
// configuration. A closed file may still contain pending Designer changes.
func (c config) needsParity() bool {
	return c.Personal || c.AllowDatabaseUpdate || c.AllowRestore || c.AllowExtensions || len(c.Suites) != 0
}

var databaseMismatch = &fault{Code: "DATABASE_CONFIG_MISMATCH", Message: "Основная конфигурация отличается от конфигурации БД. Для тестов или применения нужен закрытый образ без отложенных изменений. Автоматического обновления нет."}

// On the qualified Russian build CompareCfg also returns exit 0 for
// differences. Require a fresh UTF-16LE report with the complete legend and
// no entries. Do not send the report (it can name out-of-scope objects).
func checkParity(report string) *fault {
	const legend = "\ufeff\r\n\t***- Объект изменен\r\n" +
		"\t-->- Объект присутствует только в основной конфигурации\r\n" +
		"\t<--- Объект присутствует только в конфигурации базы данных\r\n" +
		"\t^- Порядок объекта изменен\r\n\r\n"
	expected, err := binary.Append(nil, binary.LittleEndian, utf16.Encode([]rune(legend)))
	if err != nil {
		return incomplete
	}
	actual, err := readSmall(report, 8<<20)
	if err != nil || !bytes.HasPrefix(actual, expected) || len(actual)%2 != 0 {
		return incomplete
	}
	if len(actual) != len(expected) {
		return databaseMismatch
	}
	return nil
}
