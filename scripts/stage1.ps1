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
    New-Item -ItemType Directory -Path (Join-Path $stageRoot 'ui') | Out-Null
    Copy-Item -LiteralPath ui/tools.html -Destination (Join-Path $stageRoot 'ui/tools.html')
    $csc = Join-Path $env:windir 'Microsoft.NET/Framework64/v4.0.30319/csc.exe'
    $bin = $stageRoot + '-desktop'
    New-Item -ItemType Directory -Path $bin | Out-Null
    & $csc /nologo /target:winexe /codepage:65001 /r:System.Web.Extensions.dll "/out:$bin/reims-manager.exe" (Resolve-Path cmd/manager/Manager.cs).Path
    if ($LASTEXITCODE) { throw 'manager build failed' }
    foreach ($tool in 'reims-share','reims-tools') {
        & $goExe build -trimpath -o (Join-Path $bin "$tool.exe") "./cmd/$tool"
        if ($LASTEXITCODE) { throw "$tool build failed" }
    }
    $previousOS = $env:GOOS
    try {
        $env:GOOS = 'linux'
        foreach ($tool in 'reims-guest','reims-share') {
            & $goExe build -trimpath -o (Join-Path $bin $tool) "./cmd/$tool"
            if ($LASTEXITCODE) { throw "$tool build failed" }
        }
    } finally { $env:GOOS = $previousOS }
    $hashes = foreach ($name in 'reims-manager.exe','reims-share.exe','reims-tools.exe','reims-guest','reims-share') {
        (Get-FileHash -LiteralPath (Join-Path $bin $name) -Algorithm SHA256).Hash
    }
    $flags = '-X reims-linux/internal/driver.desktopHashes=' + ($hashes -join ',')
    & $goExe build -trimpath -ldflags $flags -o (Join-Path $stageRoot 'bin/reims-linux-driver.exe') ./cmd/driver
    if ($LASTEXITCODE) { throw 'driver build failed' }
    Write-Output "Desktop tools (copy contents to plugin data directory under desktop): $bin"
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
