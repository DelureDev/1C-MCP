#Requires -Version 5.1
[CmdletBinding()]
param(
    [string]$Designer
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$src = Join-Path $PSScriptRoot 'src'
if (-not $Designer) {
    $installed = @(Get-Item -Path "$env:ProgramFiles\1cv8\*\bin\1cv8.exe" -ErrorAction SilentlyContinue)
    if ($installed.Count -ne 1) {
        throw 'Не удалось однозначно выбрать Конфигуратор x64. Укажите -Designer с полным путём к 1cv8.exe.'
    }
    $Designer = $installed[0].FullName
}
$exe = Get-Item -LiteralPath $Designer
if ($exe.Name -ine '1cv8.exe' -or $exe.PSIsContainer) { throw 'Нужен 1cv8.exe из каталога платформы.' }
$job = Join-Path $root ('bin\build-1c\' + [guid]::NewGuid().ToString('N'))
$ib = Join-Path $job 'empty'
if ($ib -match '[;"]') { throw 'Недопустимый путь к рабочему каталогу.' }
$null = New-Item -ItemType Directory -Path $job
$artifact = Join-Path $job 'OneCMCP.cfe'
# Only the generated empty infobase is used. Never pass a demo base to the build.
function Invoke-OneCDesignerStep([string]$Step, [string[]]$Arguments) {
    $log = Join-Path $job ($Step + '.log')
    $parts = $Arguments + @('/Out', $log)
    $quoted = foreach ($part in $parts) {
        if ($part.Contains('"')) { throw 'Недопустимая кавычка в аргументе.' }
        # CREATEINFOBASE parses the File value itself, including its quotes.
        if ($part -eq "File=$ib;") { 'File="' + $ib + '";' }
        elseif ($part -match '\s') { '"' + $part + '"' }
        else { $part }
    }
    $process = Start-Process -FilePath $exe.FullName -ArgumentList $quoted -PassThru -WindowStyle Hidden
    if (-not $process.WaitForExit(300000)) {
        throw "Истекло время ожидания. Проверьте процесс $($process.Id) и журнал $log"
    }
    if ($process.ExitCode -ne 0) { throw "Сбой шага $Step. Журнал $log" }
}

Write-Host "Рабочий каталог $job"
Invoke-OneCDesignerStep 'create' @('CREATEINFOBASE', "File=$ib;", '/Lru', '/VLru_RU')
if (-not (Test-Path -LiteralPath (Join-Path $ib '1Cv8.1CD') -PathType Leaf)) { throw 'Не создана сборочная база.' }
$common = @('DESIGNER', '/F', $ib, '/DisableStartupDialogs', '/DisableStartupMessages')
Invoke-OneCDesignerStep 'load' ($common + @('/LoadConfigFromFiles', $src, '-Extension', 'OneCMCP'))
Invoke-OneCDesignerStep 'syntax' ($common + @('/CheckModules', '-Server', '-Extension', 'OneCMCP'))
# Successful XML import and module checks alone do not guarantee schema compatibility.
Invoke-OneCDesignerStep 'validate' ($common + @('/CheckConfig', '-Server', '-ExtendedModulesCheck',
    '-HandlersExistence', '-IncorrectReferences', '-ConfigLogIntegrity', '-Extension', 'OneCMCP'))
Invoke-OneCDesignerStep 'apply' ($common + @('/UpdateDBCfg', '-Extension', 'OneCMCP'))
Invoke-OneCDesignerStep 'check' ($common + @('/CheckCanApplyConfigurationExtensions', '-Extension', 'OneCMCP'))
Invoke-OneCDesignerStep 'dump' ($common + @('/DumpCfg', $artifact, '-Extension', 'OneCMCP'))
if ((Get-Item -LiteralPath $artifact).Length -eq 0) { throw 'Получен пустой файл расширения.' }
Get-FileHash -LiteralPath $artifact -Algorithm SHA256
