"""Static checks independent of Designer. Platform import and rights remain separate gates."""
from pathlib import Path
import os
import re
import unittest
from uuid import UUID
from xml.etree import ElementTree as ET

ROOT = Path(__file__).resolve().parents[2]
SRC = Path(os.environ.get("ONECMCP_TEST_SOURCE", ROOT / "onec" / "src"))
BSL = (SRC / "HTTPServices/OneCMCP_API/Ext/Module.bsl").read_text(encoding="utf-8-sig")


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
                                  "OneCMCP_Schema", "OneCMCP_Query", "OneCMCP_Settings", "OneCMCP_API"})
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
                                       ("POST", "/v1/query/execute")])
        settings = "InformationRegister.OneCMCP_Settings"
        schema = {("HTTPService.OneCMCP_API.URLTemplate.Schema.Method.POST", "Use")}
        self.assertEqual(grants("Schema"), schema)
        query = {(f"HTTPService.OneCMCP_API.URLTemplate.{name}.Method.POST", "Use")
                 for name in ("Validate", "Execute")}
        self.assertEqual(grants("Query"), query)
        self.assertEqual(grants("Access"), (expected - schema - query) | {(settings, "Read")})
        self.assertEqual(grants("Setup"), {(settings, r) for r in ["Read", "Update", "View", "Edit"]})
        for control in ["X-Call-Id", "X-Expected-Instance", "X-Expected-User", "X-Expected-Schema",
                        "ПравоДоступа(Право, Описание)", "ПользователиИнформационнойБазы.ТекущийПользователь()",
                        "РегистрыСведений.OneCMCP_Settings.Выбрать()", 'РольДоступна("OneCMCP_Setup")',
                        'РольДоступна("OneCMCP_Access")', 'ПравоДоступа("Администрирование", Метаданные)',
                        'ПравоДоступа("Изменение", Метаданные.РегистрыСведений.OneCMCP_Settings)']:
            self.assertIn(control, BSL)
        self.assertEqual(BSL.count(" Экспорт"), 7)
        self.assertIn('РольДоступна("OneCMCP_Schema")', BSL)
        self.assertIn('Сведения.operations.Найти("reports.schema")', BSL)
        self.assertIn('ПравоДоступа("Просмотр", Поле)', BSL)
        self.assertIn('Документ.Движения.Содержит(Объект)', BSL)
        self.assertNotRegex(BSL, r"(?i)\bНабор\.Запрос\b|\.СкомпоноватьРезультат\(|\.Создать\(")
        self.assertNotRegex(BSL, r"(?i)УстановитьПривилегированныйРежим|Вычислить\(|(?<!\.)\bВыполнить\(|\.(Установить|Записать|Удалить)\(")

    def test_query_gate(self):
        self.assertIn('РольДоступна("OneCMCP_Query") И Не ПравоДоступа("Администрирование", Метаданные)', BSL)
        self.assertIn("Сведения.operations.Найти(Операция)", BSL)
        self.assertEqual(len(re.findall(r"(?i)Новый\s+Запрос\b", BSL)), 1)
        self.assertEqual(len(re.findall(r"(?i)\.Выполнить\s*\(", BSL)), 1)
        reading = BSL.split("Функция ОбработатьЧтение(", 1)[1].split("КонецФункции", 1)[0]
        steps = ["ПроверкаЧтения(Данные", 'Операция = "query.validate"', "Не Проверка.valid",
                 "Новый Запрос", "Чтение.Текст = Разбор.Текст", "Чтение.УстановитьПараметр", "Чтение.Выполнить()"]
        positions = [reading.index(step) for step in steps]
        self.assertEqual(positions, sorted(positions))
        for marker in ["ПроверитьВыборку(Разбор, Данные.Текст", "Схема.ПакетЗапросов.Количество() = 1",
                       "ПроверитьВыборку(Разбор, Разбор.Текст", 'Принять(Разбор, "РАЗРЕШЕННЫЕ")']:
            self.assertIn(marker, BSL)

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
                                  ("Resource", "Ревизия"): ("xs:string", "64")})
        self.assertIn('Настройки.КлючНастройки <> "main"', BSL)
        self.assertEqual(BSL.count("Настройки.Следующий()"), 2)
        self.assertIn("ПроверенныйUUID(Настройки.ИдентификаторБазы)", BSL)
        self.assertIn("ПустаяСтрока(Ревизия)", BSL)
        self.assertIn('Описание.Имя = "OneCMCP_Settings"', BSL)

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
        tree = Parser(Language(tree_sitter_bsl.language())).parse(BSL.encode("utf-8"))
        self.assertFalse(tree.root_node.has_error)
        self.assertGreater(len(tree.root_node.children), 10)


if __name__ == "__main__":
    unittest.main()
