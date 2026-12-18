param(
    [ValidateSet('check', 'package', 'verify-package')][string]$Action = 'check',
    [string]$Go = 'go',
    [string]$HostExe = '',
    [string[]]$CompatibilityHost = @(),
    [switch]$VerifyUpgrade
)
$ErrorActionPreference = 'Stop'
$repoRoot = Split-Path -Parent $PSScriptRoot
Push-Location $repoRoot
try {
    if ($Action -eq 'verify-package' -and -not $HostExe) {
        throw 'verify-package requires -HostExe pointing to a trusted Windows x64 Reims-Go build'
    }
    if (($CompatibilityHost.Count -or $VerifyUpgrade) -and $Action -ne 'verify-package') {
        throw 'Use -CompatibilityHost and -VerifyUpgrade only with verify-package'
    }
    $additionalHosts = foreach ($path in $CompatibilityHost) { (Resolve-Path -LiteralPath $path).Path }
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
    $target = & $goExe env GOOS GOARCH
    if ($LASTEXITCODE -or ($target -join '/') -ne 'windows/amd64') { throw 'Package requires GOOS=windows and GOARCH=amd64' }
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
        if ($Action -eq 'verify-package') {
            $tests = '^TestPackagedHost$'
            if ($VerifyUpgrade) {
                # Build the older driver from its own module, without changing the checkout.
                $revision = '5bc0ddbe41c4802a1492981ed56a9a2ffd9ff7c1'
                $source = $stageRoot + '-baseline'
                $oldStage = $stageRoot + '-0.1.0'
                git archive --format=zip "--output=$source.zip" $revision -- go.mod go.sum plugin.json cmd/driver internal
                if ($LASTEXITCODE) { throw "Missing upgrade baseline $revision or git archive failed" }
                Expand-Archive -LiteralPath "$source.zip" -DestinationPath $source
                New-Item -ItemType Directory -Path "$oldStage/bin" | Out-Null
                Copy-Item -LiteralPath "$source/plugin.json" -Destination $oldStage
                & $goExe build -C $source -buildvcs=false -mod=readonly -trimpath -o "$oldStage/bin/reims-linux-driver.exe" ./cmd/driver
                if ($LASTEXITCODE) { throw 'Upgrade baseline build failed' }
                & $env:REIMS_LINUX_HOST_EXE --data-root $packRoot plugin pack --json --out "$oldStage.zip" $oldStage | Out-Host
                if ($LASTEXITCODE) { throw 'Upgrade baseline pack failed' }
                Write-Output "Baseline $revision SHA256: $((Get-FileHash -LiteralPath "$oldStage.zip" -Algorithm SHA256).Hash)"
                $tests = '^TestPackaged(Host|Upgrade)$'
            }
            $previousStage = $env:REIMS_LINUX_TEST_PACKAGE
            $packHost = $env:REIMS_LINUX_HOST_EXE
            try {
                $env:REIMS_LINUX_TEST_PACKAGE = $stageRoot
                Write-Output "ZIP SHA256: $((Get-FileHash -LiteralPath $archive -Algorithm SHA256).Hash)"
                foreach ($candidate in (@($packHost) + @($additionalHosts) | Select-Object -Unique)) {
                    $env:REIMS_LINUX_HOST_EXE = $candidate
                    Write-Output "Testing $candidate SHA256: $((Get-FileHash -LiteralPath $candidate -Algorithm SHA256).Hash)"
                    & $goExe test -count=1 -v -run $tests ./internal/driver
                    if ($LASTEXITCODE) { throw "packaged host acceptance failed for $candidate" }
                }
            } finally {
                $env:REIMS_LINUX_HOST_EXE = $packHost
                $env:REIMS_LINUX_TEST_PACKAGE = $previousStage
            }
        }
    }
    Write-Output "Host development link directory: $stageRoot"
} finally {
    Pop-Location
}
