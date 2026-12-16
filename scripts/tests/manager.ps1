# Exercise the packaged GUI subsystem with inherited pipes and no console.
$ErrorActionPreference = 'Stop'
$directory = Get-ChildItem "$PSScriptRoot/../../.debug/runs" -Filter 'stage1-package-*-desktop' -Directory |
    Sort-Object LastWriteTime -Descending | Select-Object -First 1
$manager = Join-Path $directory.FullName 'reims-manager.exe'
$start = [Diagnostics.ProcessStartInfo]::new($manager, 'sample')
$start.UseShellExecute = $false
$start.CreateNoWindow = $true
$start.RedirectStandardInput = $true
$start.RedirectStandardOutput = $true
$process = [Diagnostics.Process]::Start($start)
try {
    $line = $process.StandardOutput.ReadLineAsync()
    if (-not $line.Wait(15000)) { throw 'Manager failed to request inventory' }
    $request = $line.Result | ConvertFrom-Json
    if ($request.Action -ne 'list' -or $request.Name -ne 'sample') { throw 'Invalid manager request' }
    $process.StandardInput.WriteLine('{"VMs":[{"Name":"sample","State":"stopped","SSH":2226}]}')
    $process.StandardInput.Flush()
    Start-Sleep -Milliseconds 500
    if (-not $process.CloseMainWindow() -or -not $process.WaitForExit(10000) -or $process.ExitCode -ne 0) {
        throw 'Manager did not exit cleanly'
    }
} finally {
    if (-not $process.HasExited) { $process.Kill() }
    $process.Dispose()
}
