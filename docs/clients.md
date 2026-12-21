# Подключение ИИ-клиента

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

Передайте JSON из `clients\agentport.json` в `configure` вашего приложения. Для всех инструментов стоит правило `ask`. Пример с Python SDK 0.3.1 разрешает один вызов `list_bases` в демо. Для него не нужен вход в ChatGPT.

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

## Проверка

Попросите вызвать `list_bases`, затем `get_capabilities` для выбранного `base_id`. В деморежиме аналитика видны `demo_ut` и `demo_bp`. Если вместо ответа открыт мастер, проверьте массив `args`. Должен быть указан абсолютный путь к `profile.json`. Пароль, адрес публикации и UUID в конфигурацию клиента не добавляются.

Сквозной прогон с моделью выполнен через AgentPort. JSON и TOML проверяются при сборке, доступность инструментов в отдельных версиях графических клиентов требует проверки на месте.
