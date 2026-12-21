#Requires -Version 5.1
[CmdletBinding(SupportsShouldProcess)]
param(
    [string]$Stand = (Join-Path (Split-Path -Parent $PSScriptRoot) 'bin\stand'),
    [string]$Profile = (Join-Path $env:LOCALAPPDATA 'OneCMCP\stand'),
    [ValidateSet('ut', 'bp', 'both')][string]$Base = 'both'
)
$ErrorActionPreference = 'Stop'
$exe = Join-Path (Split-Path -Parent $PSScriptRoot) 'bin\1c-mcp.exe'
$settings = [IO.File]::ReadAllText((Join-Path $Stand 'stand.json')) | ConvertFrom-Json
$port = [int]$settings.port
if ($port -lt 1 -or $port -gt 65535 -or $settings.ut.instance -eq $settings.bp.instance) {
    throw 'Проверьте порт и уникальность идентификаторов стенда.'
}
$labels = [ordered]@{ut='УТ · файловая демобаза'; bp='БП · файловая демобаза'}
$selected = @($labels.Keys | Where-Object { $Base -eq 'both' -or $Base -eq $_ })
if (-not $PSBoundParameters.ContainsKey('Base')) {
    $selected = @($selected | Where-Object { $null -ne $settings.$_ })
}
if ($selected.Count -eq 0) { throw 'В описании стенда нет выбранных баз.' }
# Check all selected URLs and IDs before prompting for any secrets.
$connections = foreach ($key in $selected) {
    if ($null -eq $settings.$key) { throw "В этом стенде нет базы $key." }
    $url = "https://localhost:$port/$key"
    $id = [guid]$settings.$key.instance
    if ($id -eq [guid]::Empty) { throw 'Пустой идентификатор базы.' }
    if ($settings.$key.endpoint -cne $url) { throw 'URL стенда должен указывать на локальную публикацию.' }
    [PSCustomObject]@{Key=$key; Url=$url; Instance=$id.ToString()}
}
if (-not $PSCmdlet.ShouldProcess(($connections.Url -join ', '), 'Подключить базы 1С и сохранить учётные данные в Windows')) {
    return
}
foreach ($connection in $connections) {
    $key = $connection.Key
    $url = $connection.Url
    $id = $connection.Instance
    Write-Host "$($labels[$key])  $url  $id"
    & $exe connect --base $key --label $labels[$key] --url $url --instance $id --dir $Profile
    if ($LASTEXITCODE -ne 0) { throw "Подключение $key не подтверждено." }
}
& $exe doctor --config (Join-Path $Profile 'profile.json')
if ($LASTEXITCODE -ne 0) { throw 'Проверка стенда не пройдена.' }
