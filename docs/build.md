# Сборка из исходников

Команды относятся к архиву исходников. В готовом комплекте Windows ничего собирать не нужно.

Для сервера нужны Windows x64 и Go 1.26.1 или новее в ветке 1.26. Для упаковки нужен Python 3.11+. Для CFE нужен Конфигуратор x64. Проверены Go 1.26.12, Python 3.13 и платформа 8.3.27.2074. Команды запускаются из корня исходников.

```powershell
$env:CGO_ENABLED = '0'
go mod verify
go vet ./...
go test -count=1 ./...
go build -trimpath -buildvcs=false -o bin/1c-mcp.exe ./cmd/onec-mcp
.\bin\1c-mcp.exe setup --demo analyst
```

Для отдельной проверки XML, ролей и синтаксиса BSL создайте локальную виртуальную среду.

```powershell
python -m venv .venv
.\.venv\Scripts\python.exe -m pip install -r tests/onec/requirements.txt
.\.venv\Scripts\python.exe -B tests/onec/test_extension.py
```

## Подготовить архивы

Вариант `--demo-only` работает без 1С. Для полной поставки укажите путь к установленному Конфигуратору вместо приведённого примера. Каждой сборке нужен свободный выходной каталог.

```powershell
python -B release/build.py --demo-only --out dist/ci
python -B release/build.py --designer 'C:\Program Files\1cv8\8.3.27.2074\bin\1cv8.exe' --out dist/v0.4.0-dev
```

Сценарий копирует только файлы из `release/files.txt`, сверяет оба справочника с отдельными контрактами MCP, проверяет внутренние ссылки, собирает EXE в отдельном каталоге, запускает тесты и добавляет уведомления о лицензиях зависимостей. Для полной сборки сценарий вызывает `onec/Build-Standard.ps1`. Конфигуратор создаёт пустую временную базу и загружает XML расширения. Существующие информационные базы не используются.

После упаковки сценарий распаковывает комплект, проверяет манифест, оба демопрофиля, настройки клиентов, протокол MCP и результаты тестовых запросов. В выходном каталоге останутся два ZIP и `SHA256SUMS.txt`. Для отдельной проверки укажите `python -B tests/smoke.py <путь-к-распакованной-папке>`.

Workflow в `.github/workflows/check.yml` выполняет проверку на Windows и сборку демо без платформы 1С. Ручной запуск сохраняет демо как временный артефакт проверки. Для действий выбраны фиксированные ревизии [checkout](https://github.com/actions/checkout), [setup-go](https://github.com/actions/setup-go), [setup-python](https://github.com/actions/setup-python) и [upload-artifact](https://github.com/actions/upload-artifact). Workflow не публикует релизы.
