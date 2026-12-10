param(
    [ValidateSet('check', 'package')][string]$Action = 'check',
    [string]$Go = 'go',
    [string]$HostExe = ''
)
$ErrorActionPreference = 'Stop'
$repoRoot = Split-Path -Parent $PSScriptRoot
Push-Location $repoRoot
try {
    New-Item -ItemType Directory -Force .debug/tmp, .debug/cache, .debug/runs | Out-Null
    $env:TEMP = (Resolve-Path .debug/tmp).Path
    $env:TMP = $env:TEMP
    $env:GOCACHE = Join-Path (Resolve-Path .debug/cache).Path 'go-build'
    $env:GOTOOLCHAIN = 'local'
    $goExe = (Get-Command $Go -CommandType Application -ErrorAction Stop | Select-Object -First 1).Source
    $env:GOROOT = Split-Path -Parent (Split-Path -Parent $goExe)
    $env:PATH = (Split-Path -Parent $goExe) + [IO.Path]::PathSeparator + $env:PATH
    if ($HostExe) {
        $env:REIMS_LINUX_HOST_EXE = (Resolve-Path -LiteralPath $HostExe).Path
    }
    & $goExe version
    if ($LASTEXITCODE) { throw 'Go version failed' }
    if ($Action -eq 'check') {
        & $goExe test ./...
        if ($LASTEXITCODE) { throw 'go test failed' }
        & $goExe vet ./...
        if ($LASTEXITCODE) { throw 'go vet failed' }
        & $goExe build ./...
        if ($LASTEXITCODE) { throw 'go build failed' }
        git diff --check
        if ($LASTEXITCODE) { throw 'git diff --check failed' }
        return
    }
    $stageRoot = Join-Path (Resolve-Path .debug/runs).Path ('stage1-package-' + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path (Join-Path $stageRoot 'bin') | Out-Null
    Copy-Item -LiteralPath plugin.json -Destination (Join-Path $stageRoot 'plugin.json')
    & $goExe build -trimpath -o (Join-Path $stageRoot 'bin/reims-linux-driver.exe') ./cmd/driver
    if ($LASTEXITCODE) { throw 'driver build failed' }
    if ($HostExe) {
        $packRoot = Join-Path $env:TEMP ('pack-host-' + [Guid]::NewGuid().ToString('N'))
        $archive = $stageRoot + '.zip'
        & $env:REIMS_LINUX_HOST_EXE --data-root $packRoot plugin pack --json --out $archive $stageRoot | Out-Host
        if ($LASTEXITCODE) { throw 'host plugin pack failed' }
        Write-Output "Package: $archive"
    }
    Write-Output "Host development link directory: $stageRoot"
} finally {
    Pop-Location
}
