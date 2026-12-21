package demo

import (
	"strings"

	"onec-mcp/internal/domain"
)

// These are intentionally invented configurations, not exports of vendor products.
// The MCP and HTTP adapters have no knowledge of the business names below.
type object struct {
	item      domain.MetadataItem
	members   []domain.Member
	recorders []string
	schema    []domain.ReportItem
}

func member(kind, path, synonym, typ string) domain.Member {
	t := domain.TypeInfo{Types: []string{}, Complete: true, Targets: []string{}}
	switch {
	case strings.Contains(typ, "."):
		t.Types = []string{"reference"}
		t.Targets = []string{typ}
	case typ != "":
		t.Types = []string{typ}
	}
	return domain.Member{Kind: kind, Path: path, Synonym: synonym, Type: t, Access: "read"}
}

func field(path, title, typ string) domain.Member { return member("field", path, title, typ) }
func obj(name, title string, fields ...domain.Member) object {
	kind, _, _ := strings.Cut(name, ".")
	return object{item: domain.MetadataItem{Object: name, Kind: kind, Synonym: title}, members: fields}
}
func part(kind, name, details string) domain.ReportItem {
	return domain.ReportItem{Kind: kind, Name: name, Description: details}
}

const (
	sku        = "Справочник.Номенклатура"
	company    = "Справочник.Организации"
	location   = "Справочник.Склады"
	units      = "Справочник.ЕдиницыИзмерения"
	accounts   = "ПланСчетов.УчетТоваров"
	dispatch   = "Документ.РасходнаяНакладная"
	acceptance = "Документ.ПриемВозврата"
	deliveries = "РегистрНакопления.ОтпускСоСкладов"
	sale       = "Документ.ПередачаПокупателю"
	correction = "Документ.КорректировкаРеализации"
	entries    = "РегистрБухгалтерии.ТоварныеПроводки"
)

// A fresh authorized catalog prevents edges from disclosing hidden targets.
func catalog(instance, login string) []object {
	common := []object{
		obj(company, "Организации", field("Наименование", "Полное наименование", "string")),
		obj(units, "Единицы измерения", field("Код", "Код ОКЕИ", "string"), field("Наименование", "Обозначение", "string")),
	}
	switch instance {
	case fixtures["demo_ut"].instance:
		common = append(common, tradeCatalog()...)
	case fixtures["demo_bp"].instance:
		common = append(common, accountingCatalog(login == "analyst")...)
	default:
		return nil
	}
	for i := range common {
		o := &common[i]
		if len(o.recorders) > 0 {
			m := field("Регистратор", "Документ движения", o.recorders[0])
			m.Type.Targets = o.recorders
			o.members = append(o.members, m)
		} else if o.item.Kind == "Документ" || o.item.Kind == "Справочник" || o.item.Kind == "ПланСчетов" {
			o.members = append(o.members, field("Ссылка", "Ссылка на объект", o.item.Object))
		}
	}
	return common
}

func document(name, title, product, quantity string, extras ...domain.Member) object {
	doc := obj(name, title,
		field("Дата", "Дата документа", "date"), field("Проведен", "Проведён", "boolean"),
		field("Организация", "Организация", company),
		member("table_part", "Товары", "Товарные строки", ""),
		member("table_field", "Товары."+product, "Товар", sku),
		member("table_field", "Товары."+quantity, "Количество в строке", "number"))
	doc.members = append(doc.members, extras...)
	return doc
}

func tradeCatalog() []object {
	r := obj(deliveries, "Отгрузки и возвраты покупателей в складских единицах",
		field("Период", "Момент движения", "date"), field("Активность", "Активная запись", "boolean"),
		member("dimension", "Номенклатура", "Товар", sku), member("dimension", "Склад", "Место отгрузки", location),
		member("dimension", "Организация", "Продавец", company),
		member("resource", "КоличествоВБазовыхЕдиницах", "Знаковое количество в базовой единице товара", "number"),
		member("virtual_table", "Обороты", "Обороты за период", ""),
		member("parameter", "Обороты.НачалоПериода", "Начало", "date"), member("parameter", "Обороты.КонецПериода", "Окончание", "date"))
	r.recorders = []string{dispatch, acceptance}
	report := obj("Отчет.ОтпускПоТоварам", "Отгрузки по товарам за вычетом возвратов", member("parameter", "Месяц", "Выбранный месяц", "date"))
	report.schema = []domain.ReportItem{
		part("dataset", "Движения", deliveries+" — записи по Период за месяц, группировка по Номенклатура."),
		part("filter", "Активные", "Активность = ИСТИНА. Начало <= Период < Граница."),
		part("parameter", "Начало", "Начало месяца"), part("parameter", "Граница", "Начало следующего месяца"),
		part("expression", "Отгружено", "СУММА(КоличествоВБазовыхЕдиницах). РасходнаяНакладная даёт плюс, ПриемВозврата уже записан с минусом. Базовая единица товара."),
	}
	return []object{
		obj(sku, "Ассортимент склада", field("Артикул", "Код поставщика", "string"), field("БазоваяЕдиница", "Единица хранения", units), field("Наименование", "Товар", "string")),
		obj(location, "Склады", field("Наименование", "Склад", "string")),
		document(dispatch, "Отгрузка покупателю", "Номенклатура", "Упаковок", field("Склад", "Склад отправления", location)),
		document(acceptance, "Возврат товара от клиента", "Номенклатура", "Упаковок", member("table_field", "Товары.Коэффициент", "Базовых единиц в упаковке", "number"), field("Склад", "Склад приёмки", location)),
		document("Документ.ЗаказКлиента", "Заказ на будущую отгрузку", "Номенклатура", "Заказано"),
		obj("РегистрСведений.ЦеныПредложений", "Прайс-лист для продаж", member("dimension", "Товар", "Позиция", sku), member("resource", "Цена", "Цена предложения", "number")),
		obj("Перечисление.ТипДоставки", "Условия доставки", member("enum_value", "Самовывоз", "Самовывоз", "")),
		obj("БизнесПроцесс.СогласованиеЗаказа", "Согласование заказа", field("Основание", "Заказ клиента", "Документ.ЗаказКлиента")),
		r, report,
	}
}

func accountingCatalog(extended bool) []object {
	r := obj(entries, "Бухгалтерские записи реализации и возврата товаров",
		field("Период", "Дата записи", "date"), field("Активность", "Действующая проводка", "boolean"),
		field("СчетДт", "Счёт дебета", accounts), field("СчетКт", "Счёт кредита", accounts),
		field("АналитикаДт", "Товар по дебету", sku), field("АналитикаКт", "Товар по кредиту", sku),
		member("dimension", "Организация", "Юридическое лицо", company),
		member("resource", "КоличествоДт", "Количество на стороне дебета в единице учёта", "number"),
		member("resource", "КоличествоКт", "Количество на стороне кредита в единице учёта", "number"),
		member("virtual_table", "ДвиженияССубконто", "Аналитика счетов", ""))
	r.recorders = []string{sale, correction}
	report := obj("Отчет.НатуральнаяРеализация", "Продажи и возвраты в единицах учёта", member("parameter", "Период", "Отчётный период", "date"))
	report.schema = []domain.ReportItem{
		part("dataset", "Проводки", entries+" — фактические отгрузки покупателям и их возвраты по Период."),
		part("filter", "Отбор", "Активность = ИСТИНА. Начало <= Период < Граница. Сопоставлять СчетДт и СчетКт по полю Код плана счетов."),
		part("parameter", "Начало", "Первый день месяца"), part("parameter", "Граница", "Первый день следующего месяца"),
		part("expression", "Реализация", "ПередачаПокупателю, Дт 90.02 Кт 41.01 — плюс КоличествоКт по товару АналитикаКт."),
		part("expression", "Возврат", "КорректировкаРеализации, Дт 41.01 Кт 90.02 — минус КоличествоДт по товару АналитикаДт. Обе величины хранятся положительными, суммировать по товару в единице учёта."),
	}
	product := obj(sku, "Товары бухгалтерского учёта", field("Наименование", "Позиция", "string"), field("ЕдиницаУчета", "Единица учёта", units), field("СчетУчета", "Счёт по умолчанию", accounts))
	items := []object{
		obj(accounts, "План счетов товарного учёта", field("Код", "Номер счёта", "string"), field("Наименование", "Счёт", "string")),
		document(sale, "Реализация товаров", "Позиция", "Количество"),
		document(correction, "Возврат по реализации", "Позиция", "Исправлено", field("ИсходныйДокумент", "Основание возврата", sale)),
		document("Документ.СчетНаОплату", "Счёт на оплату будущей продажи", "Позиция", "Количество"),
		r, report,
	}
	if extended {
		center := "Справочник.ЦентрыОтветственности"
		product.members = append(product.members, field("ОтветственныйЦентр", "Управленческий центр", center))
		items = append(items, obj(center, "Аналитика ответственности", field("Организация", "Владелец", company)))
	}
	return append(items, product)
}
