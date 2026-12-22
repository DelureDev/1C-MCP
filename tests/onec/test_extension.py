"""Static checks independent of Designer. Platform import and rights remain separate gates."""
from pathlib import Path
import os
import re
import unittest
from uuid import UUID
from xml.etree import ElementTree as ET

ROOT = Path(__file__).resolve().parents[2]
SRC = Path(os.environ.get("ONECMCP_TEST_SOURCE", ROOT / "onec" / "src"))
API = (SRC / "HTTPServices/OneCMCP_API/Ext/Module.bsl").read_text(encoding="utf-8-sig")
ENGINE = (SRC / "CommonModules/OneCMCP_Server/Ext/Module.bsl").read_text(encoding="utf-8-sig")
BSL = API + "\n" + ENGINE


def load(path):
    root = ET.parse(path).getroot()
    for element in root.iter():
        element.tag = element.tag.rsplit("}", 1)[-1]
    return root


def grants(role):
    rights = load(SRC / f"Roles/OneCMCP_{role}/Ext/Rights.xml")
    return {(node.findtext("name"), right.findtext("name"))
            for node in rights.findall("object") for right in node.findall("right")
            if right.findtext("value") == "true"}


class ExtensionSources(unittest.TestCase):
    def test_graph(self):
        config = load(SRC / "Configuration.xml").find("Configuration")
        self.assertEqual(config.findtext("Properties/Name"), "OneCMCP")
        self.assertFalse(list(config.find("Properties/DefaultRoles")))
        self.assertIn('"' + config.findtext("Properties/Version") + '"', BSL)
        self.assertEqual(config.findtext("Properties/KeepMappingToExtendedConfigurationObjectsByIDs"), "false")
        linked = set()
        for child in config.find("ChildObjects"):
            node = load(SRC / (child.tag + "s") / (child.text + ".xml")).find(child.tag)
            self.assertEqual(node.findtext("Properties/Name"), child.text)
            linked.add(child.text)
        self.assertEqual(linked, {"Русский", "OneCMCP_Access", "OneCMCP_Setup",
                                  "OneCMCP_Schema", "OneCMCP_Query", "OneCMCP_Settings", "OneCMCP_API",
                                  "OneCMCP_Write", "OneCMCP_WriteRules", "OneCMCP_WriteLog",
                                  "OneCMCP_Analysis", "OneCMCP_Server"})
        self.assertEqual(config.findtext("Properties/ConfigurationExtensionCompatibilityMode"), "Version8_3_12")
        ids = []
        for path in SRC.rglob("*.xml"):
            for node in load(path).iter():
                if "uuid" in node.attrib:
                    ids.append(UUID(node.attrib["uuid"]))
                if node.tag in {"ObjectId", "TypeId", "ValueId"}:
                    ids.append(UUID(node.text))
        self.assertEqual(len(ids), len(set(ids)))
        self.assertNotIn(UUID(int=0), ids)

    def test_discovery_methods_and_permissions(self):
        service = load(SRC / "HTTPServices/OneCMCP_API.xml").find("HTTPService")
        self.assertEqual(service.findtext("Properties/RootURL"), "onec_mcp")
        self.assertEqual(service.findtext("Properties/ReuseSessions"), "DontUse")
        expected = set()
        routes = []
        for template in service.findall("ChildObjects/URLTemplate"):
            name = template.findtext("Properties/Name")
            for method in template.findall("ChildObjects/Method"):
                verb = method.findtext("Properties/HTTPMethod")
                handler = method.findtext("Properties/Handler")
                self.assertEqual(verb, method.findtext("Properties/Name"))
                self.assertIn(f"Функция {handler}(Запрос) Экспорт", BSL)
                expected.add((f"HTTPService.OneCMCP_API.URLTemplate.{name}.Method.{verb}", "Use"))
                routes.append((verb, template.findtext("Properties/Template")))
        self.assertCountEqual(routes, [("GET", "/v1/info"), ("POST", "/v1/metadata/search"),
                                       ("POST", "/v1/metadata/describe"), ("POST", "/v1/metadata/relations"),
                                       ("POST", "/v1/reports/schema"), ("POST", "/v1/query/validate"),
                                       ("POST", "/v1/query/execute"), ("POST", "/v1/write")])
        settings = "InformationRegister.OneCMCP_Settings"
        schema = {("HTTPService.OneCMCP_API.URLTemplate.Schema.Method.POST", "Use")}
        self.assertEqual(grants("Schema"), schema)
        query = {(f"HTTPService.OneCMCP_API.URLTemplate.{name}.Method.POST", "Use")
                 for name in ("Validate", "Execute")}
        self.assertEqual(grants("Query"), query)
        write = {("HTTPService.OneCMCP_API.URLTemplate.Write.Method.POST", "Use")}
        rules, log = ("InformationRegister.OneCMCP_" + name for name in ("WriteRules", "WriteLog"))
        self.assertEqual(grants("Write"), write | {(rules, "Read"), (log, "Read"), (log, "Update")})
        self.assertEqual(grants("Access"), (expected - schema - query - write) | {(settings, "Read")})
        self.assertEqual(grants("Setup"), {(obj, r) for obj in [settings, rules]
                                           for r in ["Read", "Update", "View", "Edit"]}
                         | {(log, "Read"), (log, "View")})
        for control in ["X-Call-Id", "X-Expected-Instance", "X-Expected-User", "X-Expected-Schema",
                        "ПравоДоступа(Право, Описание)", "ПользователиИнформационнойБазы.ТекущийПользователь()",
                        "РегистрыСведений.OneCMCP_Settings.Выбрать()", 'РольДоступна("OneCMCP_Setup")',
                        'РольДоступна("OneCMCP_Access")', 'ПравоДоступа("Администрирование", Метаданные)',
                        'ПравоДоступа("Изменение", Метаданные.РегистрыСведений.OneCMCP_Settings)']:
            self.assertIn(control, BSL)
        self.assertEqual(API.count(" Экспорт"), 8)
        self.assertEqual(API.count("OneCMCP_Server.Обработать(Запрос,"), 8)
        self.assertEqual(re.findall(r"(?:Функция|Процедура) (\w+)\(.*?\) Экспорт", ENGINE),
                         ["Обработать", "ФоновоеЧтение"])
        self.assertEqual(grants("Analysis"), set())
        module = load(SRC / "CommonModules/OneCMCP_Server.xml").find("CommonModule/Properties")
        self.assertEqual(module.findtext("Server"), "true")
        for prop in ("Global", "Privileged", "ClientManagedApplication", "ExternalConnection",
                     "ClientOrdinaryApplication", "ServerCall"):
            self.assertEqual(module.findtext(prop), "false")
        self.assertIn('РольДоступна("OneCMCP_Schema")', BSL)
        self.assertIn('Сведения.operations.Найти("reports.schema")', BSL)
        self.assertIn('ПравоДоступа("Просмотр", Поле)', BSL)
        self.assertIn('Документ.Движения.Содержит(Объект)', BSL)
        self.assertNotRegex(BSL, r"(?i)\bНабор\.Запрос\b|\.СкомпоноватьРезультат\(|\.Создать\(")
        self.assertNotRegex(BSL, r"(?i)УстановитьПривилегированныйРежим|Вычислить\(|(?<!\.)\bВыполнить\(|ОбменДанными\.Загрузка")
        read, write = BSL.split("#Область УправляемаяЗапись")
        self.assertNotRegex(read, r"(?i)\.(Установить|Записать|УстановитьПометкуУдаления)\(")
        self.assertEqual(re.findall(r"(?i)(\w+)\.Удалить\((.*?)\)", read), [("Доступные", "Имя")])
        self.assertIn("Доступные = Новый Соответствие;", read)
        self.assertEqual(re.findall(r"(\w+)\.Удалить\(", write), ["Стек"])
        self.assertEqual(re.findall(r"(\w+)\.Записать\(", write), ["Объект"] * 4 + ["Журнал"])

    def test_write_guard_and_ledger(self):
        for marker in ['РольДоступна("OneCMCP_Write")', 'Сведения.operations.Найти("write")',
                       'Не ПравоДоступа("Изменение", Метаданные.РегистрыСведений.OneCMCP_WriteRules)',
                       'ПравоДоступа("Редактирование", Реквизит)', 'ПравоДоступа("Редактирование", Часть)',
                       'Разрешены.Найти(Префикс + Имя)', 'Объект.ПроверитьЗаполнение()', 'Объект.ВерсияДанных',
                       'Журнал.ХешЗапроса = Дайджест', 'ОтменитьТранзакцию()', 'СтрДлина(Значение) <= 16384',
                       'СтрНачинаетсяС(НРег(Имя), "регистрсведений.onecmcp_")']:
            self.assertIn(marker, BSL)
        plan = BSL.split("Функция ПодготовитьИлиЗаписать(", 1)[1].split("КонецФункции", 1)[0]
        steps = ["ПолномочияЗаписи(", "Если Журнал.Выбран()", "Блокировка.Заблокировать()",
                 "Ссылка.ПолучитьОбъект()", 'Данные.Получить("expected_version") = Версия',
                 "ЗаполнитьИзменение(", "Если Не Запись Тогда", "ЗаписатьИзменение(", "Журнал.Записать(Ложь)"]
        positions = [plan.index(s) for s in steps]
        self.assertEqual(positions, sorted(positions))
        for name, dimensions in [("WriteRules", ["Пользователь", "Источник", "Действие"]),
                                 ("WriteLog", ["Пользователь", "КлючЗапроса"])]:
            obj = load(SRC / f"InformationRegisters/OneCMCP_{name}.xml").find("InformationRegister")
            self.assertEqual(obj.findtext("Properties/DataLockControlMode"), "Managed")
            self.assertEqual([x.findtext("Properties/Name") for x in obj.findall("ChildObjects/Dimension")], dimensions)

    def test_write_rejection_is_opt_in_and_requires_rollback(self):
        def ordered(text, *tokens):
            for token in tokens:
                self.assertIn(token, text)
                text = text.split(token, 1)[1]

        apply = BSL.split("Функция ПодготовитьИлиЗаписать(", 1)[1].split("КонецФункции", 1)[0]
        ordered(apply, 'Данные.Получить("diagnostics")', 'Требовать(Запись И ТипЗнч(СДиагностикой)',
                "ПолномочияЗаписи(", "Если Журнал.Выбран()", 'Данные.Получить("expected_version") = Версия',
                "Если Не Запись Тогда", "Если СДиагностикой = Истина", "Диагностика = Новый Структура",
                "ЗаписатьИзменение(", "Журнал.Записать(")
        ordered(BSL, "Процедура ЗаписатьИзменение(", "ПолучитьСообщенияПользователю(Истина)",
                'Диагностика.Этап = "validation"', "Объект.ПроверитьЗаполнение()",
                "ПолучитьСообщенияПользователю(Истина)", '?(Действие = "post", "post", "write")',
                'Диагностика.Этап = ""', "ДанныеОтвета = ПодготовитьИлиЗаписать(", "ОтказHTTP = 500",
                "ЗафиксироватьТранзакцию()", "Исключение", "Сообщения = ПолучитьСообщенияПользователю(Истина)",
                "Отменена = ОтменитьЗапись()", "Если ОтказHTTP = 500 Или Не Отменена", '"unknown"',
                'Диагностика.Этап <> ""', "УспехHTTP(КодВызова, ОтказЗаписи(")
        ordered(BSL, "Функция ОтменитьЗапись()", "Если Не ТранзакцияАктивна()", "Возврат Ложь",
                "ОтменитьТранзакцию()", "Возврат Не ТранзакцияАктивна()", "Исключение", "Возврат Ложь")
        rejection = BSL.split("Функция ОтказЗаписи(", 1)[1].split("КонецФункции", 1)[0]
        ordered(rejection, "ДоступныйОбъект(", "СобратьПоля(", "Мин(Сообщения.Количество(), 32)",
                "МестоПричины(", "Встречены.Получить(", "Причины.Количество() = 8",
                '"VALIDATION_FAILED", "WRITE_FAILED"', '"rejected", Истина')
        self.assertNotIn(".Текст", rejection)
        self.assertNotIn("ОписаниеОшибки", rejection)

    def test_native_document_basis(self):
        def body(name):
            return BSL.split("Функция " + name + "(", 1)[1].split("КонецФункции", 1)[0]

        def ordered(text, *tokens):
            offsets = [text.index(t) for t in tokens]
            self.assertEqual(offsets, sorted(offsets))

        self.assertIn('Категория = "Документ" И ПравоДоступа("Добавление", Описание)', body("ДоступноДействие"))
        ordered(body("ОписаниеПравила"), '"#basis:"', '"Документ."', 'ДоступныйОбъект(Источник)',
                'Описание.ВводитсяНаОсновании', 'СтрСравнить(Основание.ПолноеИмя(), Источник)',
                'Основания.Добавить(Источник)', 'Основания.Количество() = 0', '"basis_objects"')
        ordered(body("ПодготовитьИлиЗаписать"), 'Данные.Получить("rows") = Неопределено',
                'ПолномочияЗаписи(', 'Журнал.ХешЗапроса = Дайджест', 'ЗаполнитьНаОсновании(',
                'ЗаполнитьИзменение(', 'Если Не Запись Тогда', 'ЗаписатьИзменение(', 'Журнал.Записать(')
        ordered(body("ЗаполнитьНаОсновании"), 'Основание.Количество() = 2', 'Правило.basis_objects.Найти(',
                'ДоступныйОбъект(Источник)', 'РежимБлокировкиДанных.Разделяемый', 'Блокировка.Заблокировать()',
                'Ссылка.ПолучитьОбъект()', 'ДокументОснование.Проведен И Не ДокументОснование.ПометкаУдаления',
                'ВерсияЗаписи(ДокументОснование)', 'Данные.Получить("expected_version") = Версия',
                'Объект.Заполнить(Ссылка)', 'Объект.ЭтоНовый()', 'Возврат Версия')
        self.assertEqual(BSL.count(".Заполнить("), 1)

    def test_query_gate(self):
        self.assertIn('РольДоступна("OneCMCP_Query") И Не ПравоДоступа("Администрирование", Метаданные)', BSL)
        self.assertIn("Сведения.operations.Найти(Операция)", BSL)
        # Only the query gate handles user text. The separate key lookup
        # has one audited statement restricted to references from native DCS.
        lookup = ENGINE.split("Процедура РаскрытьКлючСКД(", 1)[1].split("КонецПроцедуры", 1)[0]
        self.assertEqual(BSL.count(lookup), 1)
        gated = BSL.replace(lookup, "")
        self.assertEqual(len(re.findall(r"(?i)Новый\s+Запрос\b", gated)), 1)
        self.assertEqual(re.findall(r"(?i)(\w+)\.Выполнить\s*\(", gated), ["Чтение", "Компоновщик", "ФоновыеЗадания"])
        self.assertEqual(re.findall(r"(?i)(\w+)\s*=\s*Новый\s+Запрос\b", lookup), ["КлючиСКД"])
        self.assertEqual(re.findall(r"(?i)(\w+)\.Выполнить\s*\(", lookup), ["КлючиСКД"])

        def ordered(fn, *steps):
            body = BSL.split("Функция " + fn + "(", 1)[1].split("КонецФункции", 1)[0]
            positions = [body.index(step) for step in steps]
            self.assertEqual(positions, sorted(positions))

        ordered("ОбработатьЧтение", "ПроверкаЧтения(Данные", 'Операция = "query.validate"',
                "Не Проверка.valid", "ИсполнитьЗапрос(Разбор")
        ordered("ПрочитатьСнимок", 'Данные.Работа = "query"', "ПроверкаЧтения(Данные",
                "Требовать(Проверка.valid)", "ИсполнитьЗапрос(Разбор")
        self.assertEqual(ENGINE.count("ИсполнитьЗапрос("), 3)  # two callers plus declaration
        ordered("ИсполнитьЗапрос", "Новый Запрос", "Чтение.Текст = Разбор.Текст",
                "Чтение.УстановитьПараметр", "Чтение.Выполнить()", "РезультатЧтения(")
        for marker in ["ПроверитьВыборку(Разбор, Данные.Текст", "Схема.ПакетЗапросов.Количество() = 1",
                       "ПроверитьВыборку(Разбор, Разбор.Текст", 'Принять(Разбор, "РАЗРЕШЕННЫЕ")']:
            self.assertIn(marker, BSL)

    def test_register_totals_policy(self):
        def body(name):
            return BSL.split("Функция " + name + "(", 1)[1].split("КонецФункции", 1)[0]

        self.assertIn("РазобратьЧтение(Тело, Лимиты, Операция)", body("ПрочитатьЧтение"))
        packet = body("РазобратьЧтение")
        for marker in ('Операция = "query.execute"', "Глубина = 0", "АргументыИтогов(Данные, Лимиты, Ключей)"):
            self.assertIn(marker, packet)
        for marker in ("Осталось = 0", "Лимиты.max_columns", "Лимиты.max_parameters", "Лимиты.max_rows",
                       "Условия.Количество() <= 8", "Измерения.Количество() >= 1", "Ресурсы.Количество() >= 1"):
            self.assertIn(marker, body("АргументыИтогов"))
        for marker in ("ПроверитьИмя(Имя)", "Коллекция.Найти(Имя)", "СтрСравнить(Реквизит.Имя, Имя)",
                       "Встречены.Получить(ВРег(Имя))"):
            self.assertIn(marker, body("ПолеИтогов"))
        self.assertIn("ЗначениеЗаполнено(Момент)", body("ГраницаИтогов"))
        source = body("ПодготовитьИтоги")
        for marker in ('"РегистрНакопления"', "ДоступныйОбъект(Источник)", 'Не ПравоДоступа("Изменение", Описание)',
                       "НачалоПериодаИтогов < КонецПериодаИтогов", "КонецПериодаИтогов - 1",
                       "ВидРегистраНакопления.Остатки", "ТипИзмерения.types_complete", "Описание.Измерения",
                       "Описание.Ресурсы", 'Ресурс.Тип.СодержитТип(Тип("Число"))',
                       "Измерение.Тип.СодержитТип(ТипЗнч(Значение))", "Разбор.Параметры.Вставить(Ключ, Значение)",
                       "ВЫБРАТЬ РАЗРЕШЕННЫЕ ПЕРВЫЕ", "Данные.Предел + 1", "СГРУППИРОВАТЬ ПО", "УПОРЯДОЧИТЬ ПО",
                       "Схема.ПакетЗапросов.Количество() = 1"):
            self.assertIn(marker, source)
        self.assertNotIn("Получить(", source.split("Разбор.Текст =", 1)[1])
        self.assertNotIn("Новый Запрос", source)

    def test_live_analytics_policy(self):
        def body(name):
            return BSL.split("Функция " + name + "(", 1)[1].split("КонецФункции", 1)[0]
        scope = body("БлокЧтения")
        for marker in ('Глубина = 0', 'Принять(Разбор, "РАЗРЕШЕННЫЕ")', 'Разбор.Соединения < Лимиты.max_joins',
                       'Разбор.Блок = Блок', 'Разбор.Блок = Родитель', 'Разбор.Блок', 'Группы.Получить'):
            self.assertIn(marker, scope)
        for marker in ('Разбор.СчетИсточников < Лимиты.max_sources', 'Глубина < Лимиты.max_subquery_depth', 'ПоляИсточника(Разбор, Источник)',
                       'СРЕЗПОСЛЕДНИХ', 'СРЕЗПЕРВЫХ', 'Части[0] = "РегистрСведений"', 'ПараметрыСреза('):
            self.assertIn(marker, body("ДобавитьИсточникЧтения"))
        self.assertIn('Не ПравоДоступа("Изменение", Объект)', body("ПоляИсточника"))
        self.assertIn('Уровень < 8 И Разбор.Узлы < 1024', body("ОперандЧтения"))
        self.assertIn('Ответ.sources = Разбор.Источники', body("ПроверкаЧтения"))
        for marker in ('ПериодичностьРегистраСведений.Непериодический', 'Новый ОписаниеТипов("Дата")',
                       'ЗначениеЗаполнено(Момент)', 'ФильтрИзмерений(Разбор, Объект)'):
            self.assertIn(marker, BSL.split("Процедура ПараметрыСреза(", 1)[1].split("КонецПроцедуры", 1)[0])

        filters = BSL.split("Процедура ФильтрИзмерений(", 1)[1].split("КонецПроцедуры", 1)[0]
        self.assertIn("Объект.Измерения", filters)
        self.assertIn("ЗначениеОтбора(Разбор, Измерение.Тип)", filters)

    def test_packet_boundaries(self):
        def fn(n):
            return BSL.split("Функция " + n + "(", 1)[1].split("КонецФункции", 1)[0]
        parser = BSL.split("Процедура ПроверитьВыборку(", 1)[1].split("КонецПроцедуры", 1)[0]
        self.assertIn("Разбор.Временные = Новый Соответствие", parser)
        self.assertLess(parser.index("Разбор.СчетИсточников = 0"), parser.index("Для ШагПакета"))
        self.assertIn("ШагПакета < 8", parser)
        self.assertIn("Разбор.Шаг = Разбор.Слова.ВГраница()", parser)
        self.assertLess(parser.index("ОбъединениеЧтения"), parser.index("Разбор.Временные.Вставить"))
        self.assertIn("Схема.ПакетЗапросов.Количество() = Шагов", fn("ПроверкаЧтения"))
        self.assertIn("Разбор.Шагов = Шагов", fn("ПроверкаЧтения"))
        self.assertIn("СогласоватьТипы(Первая.Типы[Индекс], Следующая.Типы[Индекс])", fn("ОбъединениеЧтения"))
        self.assertIn("Первая.Типы.Количество() = Следующая.Типы.Количество()", fn("ОбъединениеЧтения"))
        self.assertIn("Разбор.Временные.Получить(Назначение) = Неопределено", fn("БлокЧтения"))

    def test_virtual_sources_and_limits(self):
        def fn(n):
            return BSL.split("Функция " + n + "(", 1)[1].split("КонецФункции", 1)[0]
        for marker in ('ВидРегистраНакопления.Остатки', 'ДатаОт <= ДатаДо', 'ЗначениеЗаполнено(ДатаОт)',
                       'Объект.Ресурсы', 'ФильтрИзмерений(Разбор, Объект)', 'НАЧАЛЬНЫЙОСТАТОК,КОНЕЧНЫЙОСТАТОК'):
            self.assertIn(marker, fn("ПоляНакопления"))
        for marker in ('ПравоДоступа("Просмотр", Часть)', 'ПравоДоступа("Просмотр", Реквизит)', 'ССЫЛКА', 'НОМЕРСТРОКИ'):
            self.assertIn(marker, fn("ПоляСтрок"))
        for marker in ('Заданы.Получить(Ключ) = Неопределено', 'Минимум.Свойство(Ключ)', 'ЧисловойПредел <= Максимум[Ключ]'):
            self.assertIn(marker, fn("ПределыЧтения"))

    def test_table_part_read_policy(self):
        body = BSL.split("Процедура ПроверитьСтрокиОбъекта(", 1)[1].split("КонецПроцедуры", 1)[0]
        for marker in ('Части[0] = "Документ"', 'Части[0] = "Справочник"', 'ДоступныйОбъект(',
                       'Не ПравоДоступа("Изменение", Владелец)', 'ПравоДоступа("Просмотр", Часть)',
                       'Часть.Реквизиты.Найти(Имя)', 'ПравоДоступа("Просмотр", Реквизит)',
                       'ПроверитьИмя(Имя)', 'Не Ссылка.Пустая()', 'Лимиты.max_columns',
                       'Цел(ПослеСтроки) = ПослеСтроки', 'Разбор.Шаг = Разбор.Слова.ВГраница()'):
            self.assertIn(marker, body)
        self.assertEqual(re.findall(r'Разбор[.]Имена[.]Вставить\("([^"]+)"', body), ["ССЫЛКА", "ПОСЛЕ"])
        tail = body.split("Разбор.Шаг = ИзТаблицы + 4;", 1)[1]
        self.assertEqual(re.findall(r'Принять\(Разбор, "([^"]+)"\)', tail),
                         ["ГДЕ", "Т.ССЫЛКА", "=", "&ССЫЛКА", "И", "Т.НОМЕРСТРОКИ", ">", "&ПОСЛЕ",
                          "УПОРЯДОЧИТЬ", "ПО", "Т.НОМЕРСТРОКИ", "НОМЕРСТРОКИ", "ВОЗР"])

    def test_schema_text_limit(self):
        block = BSL.split("Процедура СтрокаСхемы(", 1)[1].split("КонецПроцедуры", 1)[0]
        self.assertIn("Текст = Пояснение;", block)
        self.assertIn("Если СтрДлина(Текст) > 4096 Тогда", block)
        self.assertIn("Лев(Текст, 4096 - СтрДлина(Метка)) + Метка", block)
        self.assertIn("[сокращено]", block)
        self.assertIn("Лев(Имя, 256), Текст)", block)
        self.assertNotIn("768", block)

    def test_instance_register(self):
        register = load(SRC / "InformationRegisters/OneCMCP_Settings.xml").find("InformationRegister")
        self.assertEqual(register.findtext("Properties/WriteMode"), "Independent")
        self.assertEqual(register.findtext("Properties/InformationRegisterPeriodicity"), "Nonperiodical")
        self.assertEqual(register.findtext("Properties/UseStandardCommands"), "true")
        fields = {(field.tag, field.findtext("Properties/Name")):
                  (field.findtext("Properties/Type/Type"), field.findtext("Properties/Type/StringQualifiers/Length"))
                  for field in register.find("ChildObjects")}
        self.assertEqual(fields, {("Dimension", "КлючНастройки"): ("xs:string", "4"),
                                  ("Resource", "ИдентификаторБазы"): ("xs:string", "36"),
                                  ("Resource", "Ревизия"): ("xs:string", "64"),
                                  ("Resource", "ПределыЧтения"): ("xs:string", "512"),
                                  ("Resource", "РазрешенныеОтчеты"): ("xs:string", "1024")})
        self.assertIn('Настройки.КлючНастройки <> "main"', BSL)
        self.assertEqual(BSL.count("Настройки.Следующий()"), 2)
        self.assertIn("ПроверенныйUUID(Настройки.ИдентификаторБазы)", BSL)
        self.assertIn("ПустаяСтрока(Ревизия)", BSL)
        self.assertIn('Лев(НРег(Описание.Имя), 8) = "onecmcp_"', BSL)

    def test_iis_scope(self):
        point = load(ROOT / "onec/iis/default.vrd.template")
        self.assertEqual(point.get("enable"), "false")
        self.assertNotRegex(point.get("ib"), r"(?i)usr|pwd")
        for key in ["ws", "standardOData"]:
            self.assertEqual(point.find(key).get("enable"), "false")
        services = point.find("httpServices")
        self.assertEqual(services.get("publishByDefault"), "false")
        self.assertEqual(services.get("publishExtensionsByDefault"), "false")
        self.assertEqual(len(services), 1)
        self.assertEqual(services[0].get("name"), "OneCMCP_API")
        self.assertEqual(services[0].get("rootUrl"), "onec_mcp")
        self.assertEqual(services[0].get("enable"), "true")

    def test_bsl_syntax(self):
        from tree_sitter import Language, Parser
        import tree_sitter_bsl
        parser = Parser(Language(tree_sitter_bsl.language()))
        for name, text, count in (("API", API, 8), ("engine", ENGINE, 10)):
            with self.subTest(name=name):
                tree = parser.parse(text.encode("utf-8"))
                self.assertFalse(tree.root_node.has_error)
                self.assertGreaterEqual(len(tree.root_node.children), count)

    def test_analysis_is_closed_and_nonprivileged(self):
        def fn(n):
            return ENGINE.split("Функция " + n + "(", 1)[1].split("КонецФункции", 1)[0]

        session = fn("СведенияСеанса")
        for need in ('РольДоступна("OneCMCP_Analysis") И РольДоступна("OneCMCP_Query")',
                     'РольДоступна("OneCMCP_Schema")', 'РазрешенныеОтчеты.Количество() > 0',
                     'Сериализовать(ИменаРолей)', 'Сериализовать(РазрешенныеОтчеты)'):
            self.assertIn(need, session)
        for need in ('Имена.Найти(Имя)', 'ДоступныйОбъект(Имя)', 'Объект.ОсновнаяСхемаКомпоновкиДанных.Имя',
                     'Тип("НаборДанныхЗапросСхемыКомпоновкиДанных")'):
            self.assertIn(need, fn("СхемаДляВыполнения"))
        self.assertIn('Параметр.ОграничениеИспользования', fn("ВидПараметраСКД"))
        self.assertIn('Не ПустаяСтрока(Параметр.Выражение)', fn("ВидПараметраСКД"))
        self.assertIn('СокрЛП(Параметр.Выражение) = "ТекущаяДатаСеанса()"', ENGINE)
        self.assertIn('Параметр.Значение = ТекущаяДатаСеанса()', ENGINE)
        self.assertEqual(re.findall(r'(?m)^\s*Параметр\.Выражение = ([^;]+);', ENGINE), ['""'])
        for need in ('ПроверитьПутьСКД(Поля, Путь)', 'НастроитьПараметрыСКД(',
                     'СравнениеСКД(', 'Новый ПолеКомпоновкиДанных(Путь)',
                     'ПолеГруппы = Группа.Выбор.Элементы.Добавить(', 'ПолеГруппы.Использование = Истина', 'РасположениеИтоговКомпоновкиДанных.Нет'):
            self.assertIn(need, fn("ПодготовитьВариантСКД"))
        run = fn("ИсполнитьСКД")
        self.assertIn('Процессор.Инициализировать(Макет, Новый Структура, Расшифровка, Ложь)', run)
        self.assertIn('Если Таблица.Количество() > Данные.Предел Тогда', run)
        self.assertIn('Если НомерЭлемента > 1000000 Тогда', run)
        self.assertIn('СрокИстек(Сведения)', run)
        self.assertIn('Вывод.ВывестиЭлемент(Элемент)', run)
        self.assertNotIn('Вывод.Вывести(', run)
        self.assertIn('Осталось = 0', fn("АргументыОтчета"))
        self.assertIn('Ключей - 2', fn("АргументыЗадания"))
        self.assertIn('Операция = "query.execute"', fn("РазобратьЧтение"))

    def test_result_bytes_use_the_same_encoding_at_every_depth(self):
        for text in ("ПараметрыЗаписиJSON(ПереносСтрокJSON.Нет)",
                     'Новый Структура("ok,call_id,data", Истина, КодВызова, Данные), Истина)',
                     "Сериализовать(Ряд, Истина)", "Сериализовать(Колонки, Истина)",
                     'Причина = "bytes"', "Если Байт > ЛимитБайт Тогда"):
            self.assertIn(text, ENGINE)

    def test_variant_keys_are_bounded_and_typed(self):
        src = ENGINE.split("Процедура РаскрытьКлючСКД(", 1)[1].split("КонецПроцедуры", 1)[0]
        for need in ('Части[1] = "Код" Или Части[1] = "Наименование"', "Мин(Таблица.Количество(), Предел)",
                     'СтрНачинаетсяС(Имя, "Справочник.")', "ДоступныйОбъект(Имя)",
                     'Не ПравоДоступа("Изменение", Объект)', 'Источник = Имя', 'Объект.ПолноеИмя()',
                     'ВЫБРАТЬ РАЗРЕШЕННЫЕ', 'Пачка.Количество() < 512', 'Т.Ссылка В (&Ссылки)',
                     'КлючиСКД.УстановитьПараметр("Ссылки", Пачка)', 'Требовать(Выборка.Следующий())'):
            self.assertIn(need, src)
        self.assertEqual(re.findall(r"КлючиСКД\.Текст\s*=\s*(.*?);", " ".join(src.split())), [
            '"ВЫБРАТЬ РАЗРЕШЕННЫЕ Т.Ссылка, Т." + Реквизит + " КАК КлючСтроки ИЗ " '
            '+ Источник + " КАК Т ГДЕ Т.Ссылка В (&Ссылки)"'])
        self.assertIn('Реквизит = ?(Части[1] = "Код", "Код", "Наименование");', src)
        self.assertNotIn("Путь", src.split("КлючиСКД.Текст = ", 1)[1])
        self.assertIn('Данные.Отчет.Получить("group_by").Количество() = 0', ENGINE)

    def test_job_lifecycle(self):
        bg = ENGINE.split("#Область ФоновоеЧтение", 1)[1].split("#КонецОбласти", 1)[0]
        self.assertNotIn("Записать(", bg)
        for marker in ('Сведения.instance_id + "|" + Сведения.user_id + "|" + Идентификатор',
                       'Работа.Ключ = Ключ И Работа.ИмяМетода = "OneCMCP_Server.ФоновоеЧтение"',
                       'Сведения.schema_revision = Ревизия', 'Сведения.user_id = Пользователь',
                       'Сведения.instance_id = Экземпляр', 'Сведения.operations.Найти("query.snapshot")',
                       'Сведения.operations.Найти("reports.execute")', 'Работа.Отменить()',
                       'СостояниеФоновогоЗадания.Отменено', 'Работа.ОжидатьЗавершенияВыполнения(',
                       'ФоновыеЗадания.Выполнить("OneCMCP_Server.ФоновоеЧтение", Аргументы, Ключ',
                       'Если Сведения.snapshot_engine = "inline"', 'СостояниеФоновогоЗадания.ЗавершеноАварийно',
                       '"cancel_requested"', '"unknown"', 'СрокИстек(Сведения)'):
            self.assertIn(marker, bg)


if __name__ == "__main__":
    unittest.main()
