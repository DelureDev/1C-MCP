# Подключение ИИ-клиента

Модель выбирается в клиенте или его приложении. Если используете AgentPort, приложение передаёт модель в SDK при запуске задачи. В настройках `onec` находятся команда запуска сервера и его аргументы. Для демо не нужны учётные данные 1С. Само подключение MCP не запускает диалог и не выбирает тариф.

Для [работы в Конфигураторе на отдельной копии](https://github.com/DelureDev/1C-MCP/blob/v0.7.0-dev/docs/developer.md) создайте профиль `dev-init` и подключите его как `onec_dev`. Используйте созданный в этом профиле `clients\codex.toml` или команду `serve --stdio --developer --config`. После перезапуска клиента вызовите `dev_capabilities`. Здесь перечислены только разрешённые разработчику модули, типы действий и тесты. Обычный сервер `onec` можно оставить подключённым отдельно.

Мастер создаёт фрагменты с путями к вашей копии `1c-mcp.exe`. В деморежиме аналитика откройте в Проводнике `%APPDATA%\OneCMCP\demo\analyst\clients`. Для своего профиля укажите каталог через команду `clients`. Копируйте только настройки сервера `onec`. Если блок с таким именем уже существует, сначала сравните содержимое.

| Клиент | Фрагмент | Где используется |
|---|---|---|
| Claude Desktop | `claude-desktop.json` | `%APPDATA%\Claude\claude_desktop_config.json` |
| Cursor | `cursor.json` | `%USERPROFILE%\.cursor\mcp.json` либо `.cursor/mcp.json` конкретного проекта |
| Codex | `codex.toml` | `config.toml` в каталоге Codex, обычно `%USERPROFILE%\.codex` |
| AgentPort | `agentport.json` | Приложение с SDK AgentPort, вызов `configure` |

## Claude Desktop и Cursor

Если в файле клиента уже есть `mcpServers`, перенесите в него только объект `onec`. В новом файле можно использовать весь фрагмент. Сохраните изменения и перезапустите клиент. Пример структуры для установки в `C:\Tools\1C MCP` приведён ниже. Мастер подставляет ваши пути автоматически.

```json
{
  "mcpServers": {
    "onec": {
      "command": "C:\\Tools\\1C MCP\\bin\\1c-mcp.exe",
      "args": ["serve", "--stdio", "--config", "C:\\Tools\\Demo\\profile.json"]
    }
  }
}
```

Справка по локальным серверам есть в [документации MCP для Claude Desktop](https://modelcontextprotocol.io/docs/2026-07-28/develop/connect-local-servers) и [руководстве Cursor](https://cursor.com/guides/coding-agent-mcp).

## Codex

Перенесите секцию `[mcp_servers.onec]` из `codex.toml` в свой `config.toml`. Вместо ручного редактирования можно выбрать команду CLI. В PowerShell из папки распакованного архива выполните команды ниже.

```powershell
$exe = (Resolve-Path .\bin\1c-mcp.exe).Path
$p = "$env:APPDATA\OneCMCP\demo\analyst\profile.json"
codex mcp add onec -- $exe serve --stdio --config $p
codex mcp get onec
```

Используйте только один из двух способов. Если задали свой `CODEX_HOME`, проверьте, где клиент читает настройки.

## AgentPort

Передайте JSON из `clients\agentport.json` в `configure` вашего приложения. По умолчанию для всех инструментов действует `ask`. При явном `clients --allow-writes` четыре инструмента записи получают `allow`. Убедитесь, что в 1С настроены правила для нужного пользователя. Пример с Python SDK 0.7.0 разрешает один вызов `list_bases` в демо. Для него не нужен вход в ChatGPT.

```python
import asyncio
import json
import os
from pathlib import Path
from agentport import AgentPort

async def main():
    folder = Path(os.environ["APPDATA"]) / "OneCMCP/demo/analyst/clients"
    config = json.loads((folder / "agentport.json").read_text(encoding="utf-8"))
    async with AgentPort("1C MCP demo", profile="example") as client:
        await client.configure(config)
        client.on_approval(lambda req: req["server"] == "onec"
                           and req["name"] == "onec.list_bases" and req["arguments"] == {})
        response = await client.call_tool("onec.list_bases", {})
        print(response["structuredContent"]["data"]["bases"])

asyncio.run(main())
```

В приложении с моделью показывайте пользователю базу, текст запроса, параметры и лимиты перед разрешением вызовов. Что уйдёт модели, зависит от приложения. [Проект AgentPort](https://github.com/DelureDev/AgentPort).

## Изучение кода 1С

Для подключённой базы укажите `--sources` с абсолютным путём к локальному разрешению при генерации `clients`. Пример настройки есть в `docs/sources.md` полного комплекта. Проверьте `source_status` и `can_read_source` у конкретной базы. Идентификаторы модулей и курсоры действуют внутри одного процесса. После смены разрешения пересоздайте фрагмент, перезапустите сервер и повторите поиск. Не пересылайте модуль целиком, когда достаточно нескольких строк. Уточните политику передачи кода провайдеру и хранения истории диалога.

## Аналитика в подключённой 1С

Для фрагмента с большими выборками и отчётами используйте `clients --allow-analysis` с `--config` и `--dir`. Этот флаг включает инструменты обычных запросов. Опциональный `--export-dir` задаёт существующий локальный каталог для `export_read`. Все новые инструменты остаются в режиме `ask`. Примеры настройки есть в `docs/reports.md` комплекта с расширением 1С. В деморежиме эти флаги не применяются.

Оставляйте текущий процесс MCP открытым до завершения чтения. Последующие вызовы должны идти в тот же процесс с прежним `job_id`. Перезапуск приложения или повторный `configure` может уничтожить сохранённые страницы. После прерывания сначала проверьте `get_read_status`. При `unknown` проверьте саму 1С перед новым расчётом.

## Проверка

Попросите вызвать `list_bases`, затем `get_capabilities` для выбранного `base_id`. В деморежиме аналитика видны `demo_ut` и `demo_bp`. Если вместо ответа открыт мастер, проверьте массив `args`. Должен быть указан абсолютный путь к `profile.json`. Пароль, адрес публикации и UUID в конфигурацию клиента не добавляются.

Для прикладного профиля ранее выполнялся сквозной прогон с моделью через AgentPort. В v0.7.0-dev режим разработчика проверялся через локальный Codex app-server и MCP по stdio без повторного вызова внешней модели. JSON и TOML проверяются при сборке, доступность инструментов в отдельных версиях графических клиентов требует проверки на месте.
