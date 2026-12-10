$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'stage2-process.ps1')
$repo = Split-Path -Parent $PSScriptRoot
$testRoot = Join-Path $repo ('.debug/tmp/stage2-process-tests-' + [Guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory $testRoot
$client = (Get-Command powershell.exe).Source
$stub = Join-Path $testRoot 'stub.ps1'
@'
param([string]$Mode)
Write-Output 'connected'
if ($Mode -eq 'hang') { Start-Sleep -Seconds 30 }
if ($Mode -eq 'fail') { Write-Error 'remote failed'; exit 7 }
if ($Mode -eq 'flood') { for ($i=0; $i -lt 10000; $i++) { Write-Output ('x' * 1000) } }
exit 0
'@ | Set-Content $stub
# This stand-in represents an unrelated/QEMU process: the runner must not touch it.
$sentinel = Start-Process $client -ArgumentList @('-NoProfile', '-Command', 'Start-Sleep -Seconds 30') -WindowStyle Hidden -PassThru
try {
    foreach ($mode in @('success', 'fail', 'hang', 'flood')) {
        $budget = if ($mode -eq 'hang') { 5 } else { 10 }
        $timer = [Diagnostics.Stopwatch]::StartNew()
        $log = Join-Path $testRoot ($mode + '.txt')
        $r = Invoke-Stage2Process -FilePath $client -Arguments @('-NoProfile', '-File', $stub, $mode) -LogPath $log -Deadline ((Get-Date).AddSeconds($budget)) -MaxOutputBytes 8192
        if ($timer.Elapsed.TotalSeconds -gt ($budget + 2)) { throw 'Total process deadline was bypassed' }
        if ($sentinel.HasExited) { throw 'Unrelated process was terminated' }
        if ($mode -eq 'success' -and $r.exitCode -ne 0) { throw 'Success was not preserved' }
        if ($mode -eq 'fail' -and $r.exitCode -ne 7) { throw 'Nonzero status was lost' }
        if ($mode -eq 'hang' -and -not $r.timedOut) { throw 'Connected but stalled client did not time out' }
        if ($mode -eq 'hang' -and (Get-Content -Raw $log) -notmatch 'connected') { throw 'Client did not reach connected state before timeout' }
        if ($mode -eq 'flood' -and -not $r.outputLimited) { throw 'Output was not bounded' }
        if ($r.stdoutBytes -gt 8192 -or $r.stderrBytes -gt 8192) { throw 'Output limit exceeded' }
        Write-Output "$mode passed in $($timer.Elapsed.TotalSeconds.ToString('F2'))s"
    }
} finally {
    # Only this test's local sentinel, never an existing QEMU or guest.
    if (-not $sentinel.HasExited) { $sentinel.Kill(); $sentinel.WaitForExit() }
    $sentinel.Dispose()
}
Write-Output "Evidence: $testRoot"
