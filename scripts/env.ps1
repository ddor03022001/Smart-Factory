# Dot-source before any go/docker work:  . .\scripts\env.ps1
# Keeps every cache on E: because C: has little free space.
$root = Split-Path -Parent $PSScriptRoot
$env:GOCACHE          = Join-Path $root ".cache\go-build"
$env:GOMODCACHE       = Join-Path $root ".cache\go-mod"
$env:GOPATH           = Join-Path $root ".cache\gopath"
$env:npm_config_cache = Join-Path $root ".cache\npm"
$env:GOFLAGS          = "-mod=mod"
if (-not $env:DATA_ROOT) { $env:DATA_ROOT = Join-Path $root ".data" }
New-Item -ItemType Directory -Force $env:GOCACHE, $env:GOMODCACHE, $env:npm_config_cache, $env:DATA_ROOT | Out-Null
Write-Host "GOCACHE=$env:GOCACHE`nDATA_ROOT=$env:DATA_ROOT"
