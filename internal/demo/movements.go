package demo

import (
	"crypto/sha256"
	_ "embed"
	"encoding/csv"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"onec-mcp/internal/query"
)

//go:embed movements.csv
var movements string

// Only these physical sources and paths have backing records in the demo.
// Compiling a query depends on metadata alone, including the caller's rights.
func tables(objects []object) map[string]query.Table {
	result := map[string]query.Table{}
	for _, o := range objects {
		name := o.item.Object
		switch name {
		case deliveries, entries, dispatch, acceptance, sale, correction, sku, company, units, accounts, location:
		default:
			continue
		}
		fields := map[string]string{}
		for _, m := range o.members {
			if m.Access != "read" || len(m.Type.Types) != 1 || (m.Kind != "field" && m.Kind != "dimension" && m.Kind != "resource") {
				continue
			}
			switch m.Path {
			case "ОтветственныйЦентр", "ИсходныйДокумент":
				continue
			}
			fields[m.Path] = m.Type.Types[0]
			if len(m.Type.Targets) == 1 {
				switch m.Type.Targets[0] {
				case sku, company, location, units:
					fields[m.Path+".Наименование"] = "string"
				case accounts:
					fields[m.Path+".Код"] = "string"
				}
			}
		}
		result[name] = query.Table{Fields: fields}
		if o.item.Kind == "Документ" || o.item.Kind == "Справочник" {
			for _, section := range o.members {
				if section.Kind != "table_part" || section.Access != "read" {
					continue
				}
				tf := map[string]string{"Ссылка": "reference", "НомерСтроки": "number"}
				for _, m := range o.members {
					prefix := section.Path + "."
					if m.Kind == "table_field" && m.Access == "read" && len(m.Type.Types) == 1 && strings.HasPrefix(m.Path, prefix) {
						direct := strings.TrimPrefix(m.Path, prefix)
						if !strings.Contains(direct, ".") {
							tf[direct] = m.Type.Types[0]
						}
					}
				}
				result[name+"."+section.Path] = query.Table{Fields: tf}
			}
		}
	}
	return result
}

func cell(typ string, v any) query.Value { return query.Value{Type: typ, Value: v} }
func str(v string) query.Value           { return cell("string", v) }
func ref(base, object, key string) query.Value {
	// Derive stable, distinct synthetic IDs without exposing row numbers.
	sum := sha256.Sum256([]byte(base + "|" + object + "|" + key))
	sum[6] = sum[6]&15 | 64
	sum[8] = sum[8]&63 | 128
	return query.Value{Type: "reference", Object: object, ID: fmt.Sprintf("%x-%x-%x-%x-%x", sum[:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])}
}

type record = map[string]query.Value

// Apply the simulated row restriction before constructing references, filtering,
// aggregation, counting and limiting. The accountant has access to Север only.
func visibleRows(instance, login, source string) []record {
	base := "demo_ut"
	if instance == fixtures["demo_bp"].instance {
		base = "demo_bp"
	}
	data, err := csv.NewReader(strings.NewReader(movements)).ReadAll()
	if err != nil {
		panic("invalid embedded demo data")
	}
	rows := []record{}
	seen := map[string]bool{}
	add := func(obj, key string, row record) {
		if source != obj || seen[key] {
			return
		}
		seen[key] = true
		if obj != entries && obj != deliveries {
			row["Ссылка"] = ref(base, obj, key)
			// A self-reference exposes the same name or account code as the object.
			switch obj {
			case company, location, units, sku:
				row["Ссылка.Наименование"] = row["Наименование"]
			case accounts:
				row["Ссылка.Код"] = row["Код"]
			}
		}
		rows = append(rows, row)
	}
	for i, r := range data[1:] {
		if r[0] != base || (login == "accountant" && r[3] != "Север") {
			continue
		}
		key := strconv.Itoa(i + 1)
		date, active, org, product, qty, dt, kt := cell("date", r[1]), cell("boolean", r[2] == "1"), r[3], r[4], r[5], r[6], r[7]
		companyRef := ref(base, company, org)
		doc := record{"Дата": date, "Проведен": active, "Организация": companyRef, "Организация.Наименование": str(org)}
		row := record{"Период": date, "Активность": active, "Организация": companyRef, "Организация.Наименование": str(org)}
		add(company, org, record{"Наименование": str(org)})
		add(units, "шт", record{"Код": str("796"), "Наименование": str("шт")})
		item := record{"Наименование": str(product)}
		docName, reg := dispatch, deliveries
		if base == "demo_ut" {
			if strings.HasPrefix(qty, "-") {
				docName = acceptance
			}
			warehouse := "Склад " + org
			add(location, warehouse, record{"Наименование": str(warehouse)})
			for _, v := range []record{doc, row} {
				v["Склад"] = ref(base, location, warehouse)
				v["Склад.Наименование"] = str(warehouse)
			}
			item["Артикул"] = str("ДЕМО-" + product)
			item["БазоваяЕдиница"] = ref(base, units, "шт")
			item["БазоваяЕдиница.Наименование"] = str("шт")
			row["Номенклатура"] = ref(base, sku, product)
			row["Номенклатура.Наименование"] = str(product)
			row["КоличествоВБазовыхЕдиницах"] = cell("number", qty)
		} else {
			docName, reg = sale, entries
			if dt == "41.01" {
				docName = correction
			}
			item["ЕдиницаУчета"] = ref(base, units, "шт")
			item["ЕдиницаУчета.Наименование"] = str("шт")
			item["СчетУчета"] = ref(base, accounts, "41.01")
			item["СчетУчета.Код"] = str("41.01")
			for side, code := range map[string]string{"Дт": dt, "Кт": kt} {
				add(accounts, code, record{"Код": str(code), "Наименование": str("Счёт " + code)})
				row["Счет"+side] = ref(base, accounts, code)
				row["Счет"+side+".Код"] = str(code)
				name, n := "", "0"
				// The goods side alone carries the product and quantity.
				if code == "41.01" || code == "43.01" {
					name, n = product, qty
					row["Аналитика"+side] = ref(base, sku, product)
				} else {
					row["Аналитика"+side] = query.Value{Type: "empty_reference", Object: sku}
				}
				row["Аналитика"+side+".Наименование"] = str(name)
				row["Количество"+side] = cell("number", n)
			}
		}
		row["Регистратор"] = ref(base, docName, key)
		if source == docName+".Товары" {
			// Two synthetic lines share the fixture quantity without changing totals.
			half, ok := new(big.Rat).SetString(qty)
			if !ok {
				panic("invalid embedded demo quantity")
			}
			// returns.bsl applies the minus sign when posting, not in the document.
			if docName == acceptance {
				half.Abs(half)
			}
			half.Quo(half, big.NewRat(2, 1))
			value := cell("number", half.FloatString(3))
			for line := 1; line <= 2; line++ {
				entry := record{"Ссылка": row["Регистратор"], "НомерСтроки": cell("number", strconv.Itoa(line))}
				if base == "demo_ut" {
					entry["Номенклатура"], entry["Упаковок"] = ref(base, sku, product), value
					entry["Коэффициент"] = cell("number", "1")
				} else {
					entry["Позиция"], entry["Количество"], entry["Исправлено"] = ref(base, sku, product), value, value
				}
				rows = append(rows, entry)
			}
		}
		add(sku, product, item)
		add(docName, key, doc)
		add(reg, key, row)
	}
	return rows
}
