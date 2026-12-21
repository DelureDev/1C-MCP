#Requires -Version 5.1
[CmdletBinding()]
param(
    [string]$UT = 'D:\1C-Demo\UT',
    [string]$BP = 'D:\1C-Demo\BP',
    [ValidateRange(1,65535)][int]$Port = 8443,
    [string]$Output = (Join-Path (Split-Path -Parent $PSScriptRoot) 'bin\stand'),
    [ValidateSet('ut', 'bp', 'both')][string]$Base = 'both'
)

$ErrorActionPreference = 'Stop'
$encoding = [Text.UTF8Encoding]::new($false)
$paths = [ordered]@{}
if ($Base -ne 'bp') { $paths['ut'] = $UT }
if ($Base -ne 'ut') { $paths['bp'] = $BP }
foreach ($key in @($paths.Keys)) {
    if ($paths[$key] -notmatch '^[A-Za-z]:\\' -or $paths[$key] -match '[;"\r\n]') {
        throw 'Укажите абсолютный локальный путь к каталогу файловой базы.'
    }
    $paths[$key] = [IO.Path]::GetFullPath($paths[$key]).TrimEnd('\')
    if ($paths[$key].Length -lt 4) { throw 'Нужен отдельный каталог для каждой базы.' }
}
if ($paths.ut -ieq $paths.bp) { throw 'Пути УТ и БП должны различаться.' }
$Output = [IO.Path]::GetFullPath($Output)
$template = [IO.File]::ReadAllText((Join-Path $PSScriptRoot 'iis\default.vrd.template'))
$plan = Join-Path $Output 'stand.json'
if (Test-Path -LiteralPath $plan) {
    $saved = [IO.File]::ReadAllText($plan) | ConvertFrom-Json
    if ($saved.ut.directory -ine $paths.ut -or $saved.bp.directory -ine $paths.bp -or $saved.port -ne $Port) {
        throw 'Здесь уже настроен другой стенд. Выберите новый каталог -Output.'
    }
    $saved
    return
}
if ((Test-Path -LiteralPath $Output) -and @(Get-ChildItem -LiteralPath $Output -Force).Count) {
    throw 'Каталог стенда занят. Укажите пустой каталог -Output.'
}
$null = [IO.Directory]::CreateDirectory($Output)
$settings = [ordered]@{port=$Port}
foreach ($key in $paths.Keys) {
    $folder = Join-Path $Output $key
    $null = [IO.Directory]::CreateDirectory($folder)
    $settings[$key] = [ordered]@{
        directory = $paths[$key]
        endpoint = "https://localhost:$Port/$key"
        instance = [guid]::NewGuid().ToString()
        revision = 'r1'
    }
    $vrd = $template.Replace('PUBLICATION',$key).Replace('DATABASE',[Security.SecurityElement]::Escape($paths[$key]))
    $null = [xml]$vrd
    [IO.File]::WriteAllText((Join-Path $folder 'default.vrd'), $vrd, $encoding)
}
[IO.File]::WriteAllText($plan, ($settings | ConvertTo-Json -Depth 4), $encoding)
Write-Host "Файлы для проверки и ручной публикации подготовлены в $Output. IIS и базы не изменялись."
[PSCustomObject]$settings
