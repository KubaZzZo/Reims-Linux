#requires -Version 7.2
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidateRange(1, 2147483647)][int]$QemuPid,
    [Parameter(Mandatory)][DateTimeOffset]$ExpectedStartTimeUtc,
    [Parameter(Mandatory)][string]$QmpSocket,
    [ValidateRange(0.001, 10080)][double]$DurationMinutes = 60,
    [ValidateRange(0.1, 3600)][double]$IntervalSeconds = 30,
    [ValidateRange(1, 60)][int]$QueryTimeoutSeconds = 10,
    [string]$OutputRoot = (Join-Path $PSScriptRoot '../.debug/runs')
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
if (-not $IsWindows) { throw 'This entry point samples Windows hosts only; use PowerShell 7.2+ on Windows.' }
Import-Module (Join-Path $PSScriptRoot 'stage0-soak.psm1') -Force

function Get-Target {
    $target = Get-Process -Id $QemuPid -ErrorAction Stop
    try {
        if ($target.ProcessName -ne 'qemu-system-x86_64' -or
            $target.StartTime.ToUniversalTime().Ticks -ne $ExpectedStartTimeUtc.UtcDateTime.Ticks) {
            throw 'QEMU PID/creation-time identity mismatch; refusing to query or sample the replacement process.'
        }
        return $target
    } catch { $target.Dispose(); throw }
}

# Absolute, local, existing AF_UNIX path only. The operator must map it to this PID's launch/lease.
if ($QmpSocket -notmatch '^[A-Za-z]:[\\/]' -or $QmpSocket.StartsWith('\\')) {
    throw 'QmpSocket must be an absolute local drive path to the existing QMP AF_UNIX endpoint.'
}
$socketPath = [IO.Path]::GetFullPath($QmpSocket)
if (-not (Test-Path -LiteralPath $socketPath -PathType Leaf)) { throw 'Existing QMP socket path not found.' }
$target = Get-Target
try {
    $identity = [ordered]@{ pid = $QemuPid; creation_time_utc = $target.StartTime.ToUniversalTime().ToString('o');
        process_name = $target.ProcessName; executable = $target.Path; qmp_socket = $socketPath }
} finally { $target.Dispose() }

# Unique evidence files: never overwrite prior evidence. No disk/VM paths are opened for writing.
$output = [IO.Path]::GetFullPath($OutputRoot)
New-Item -ItemType Directory -Path $output -Force | Out-Null
$evidencePath = Join-Path $output ('stage0-soak-{0}-{1}.jsonl' -f $QemuPid, [guid]::NewGuid().ToString('N'))
$file = [IO.File]::Open($evidencePath, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::Read)
$evidenceWriter = [IO.StreamWriter]::new($file, [Text.UTF8Encoding]::new($false))
$evidenceWriter.AutoFlush = $true
$writeRecord = {
    param($record)
    $evidenceWriter.WriteLine(($record | ConvertTo-Json -Depth 40 -Compress))
}
$previous = @{ cpu_seconds = $null; elapsed = $null; disk = @{} }
$cpuTimer = [Diagnostics.Stopwatch]::StartNew()
$readSample = {
    $row = @{ identity = $identity; anomalies = @(); fatal = $null; qmp = $null;
        disk_errors = @(); host = $null; process = $null }
    $process = $null
    try {
        $process = Get-Target
        $cpu = $process.TotalProcessorTime.TotalSeconds
        $elapsed = $cpuTimer.Elapsed.TotalSeconds
        $cpuPercent = $null
        if ($null -ne $previous.cpu_seconds -and $elapsed -gt $previous.elapsed) {
            $cpuPercent = 100 * ($cpu - $previous.cpu_seconds) / ($elapsed - $previous.elapsed) / [Environment]::ProcessorCount
        }
        $row.process = @{ cpu_seconds = $cpu; cpu_percent_host_capacity = $cpuPercent;
            working_set_bytes = $process.WorkingSet64; private_bytes = $process.PrivateMemorySize64;
            logical_processors = [Environment]::ProcessorCount }
        $previous.cpu_seconds = $cpu
        $previous.elapsed = $elapsed
    } catch {
        $row.fatal = $_.Exception.Message
        $row.anomalies += 'target_exited_or_identity_unavailable'
        return $row
    } finally { if ($process) { $process.Dispose() } }
    try {
        $row.qmp = Get-Stage0QmpSnapshot -SocketPath $socketPath -TimeoutSeconds $QueryTimeoutSeconds
        $status = $row.qmp['query-status']
        if ($status['status'] -ne 'running' -or $status['running'] -ne $true) {
            $row.anomalies += 'qmp_not_running'
        }
        foreach ($event in $row.qmp.events) {
            if ($event['event'] -in @('BLOCK_IO_ERROR', 'GUEST_PANICKED', 'SHUTDOWN', 'STOP', 'RESET', 'WATCHDOG')) {
                $row.anomalies += ('qmp_event:' + $event['event'])
            }
        }
        $row.disk_errors = Get-Stage0DiskEvidence -Blocks @($row.qmp['query-blockstats'])
        if ($row.disk_errors.Count -eq 0) { $row.anomalies += 'disk_error_counters_unavailable' }
        foreach ($disk in $row.disk_errors) {
            if ($disk.missing.Count) { $row.anomalies += 'disk_error_counters_incomplete' }
            foreach ($name in $disk.counts.Keys) {
                $key = '{0}/{1}/{2}' -f $disk.device, $disk.node_name, $name
                $count = $disk.counts[$name]
                if ($count -gt 0) { $row.anomalies += "disk_error:$key=$count" }
                if ($previous.disk.ContainsKey($key) -and $count -lt $previous.disk[$key]) {
                    $row.anomalies += "disk_counter_reset:$key"
                }
                $previous.disk[$key] = $count
            }
        }
        foreach ($block in $row.qmp['query-block']) {
            $ioStatus = $block['io-status']
            if ($ioStatus -and $ioStatus -ne 'ok') { $row.anomalies += ('disk_io_status:' + $ioStatus) }
        }
    } catch { $row.anomalies += ('qmp_query_failed:' + $_.Exception.Message) }
    try {
        $os = Get-CimInstance -ClassName Win32_OperatingSystem -OperationTimeoutSec $QueryTimeoutSeconds
        $cpu = Get-CimInstance -ClassName Win32_PerfFormattedData_PerfOS_Processor -Filter "Name='_Total'" -OperationTimeoutSec $QueryTimeoutSeconds
        if ($null -eq $cpu.PercentProcessorTime -or $null -eq $os.FreePhysicalMemory -or $null -eq $os.TotalVisibleMemorySize) {
            throw 'Host CPU/memory counters missing'
        }
        $row.host = @{ cpu_percent = [double]$cpu.PercentProcessorTime;
            total_memory_bytes = [long]$os.TotalVisibleMemorySize * 1024;
            free_memory_bytes = [long]$os.FreePhysicalMemory * 1024 }
    } catch { $row.anomalies += ('host_metrics_unavailable:' + $_.Exception.Message) }
    try { $process = Get-Target } catch {
        $row.fatal = $_.Exception.Message
        $row.anomalies += 'target_exited_or_identity_changed_during_sample'
    } finally { if ($process) { $process.Dispose() } }
    return $row
}

Write-Output "Evidence: $evidencePath"
try {
    & $writeRecord @{ kind = 'start'; utc = [DateTime]::UtcNow.ToString('o'); identity = $identity;
        requested_seconds = $DurationMinutes * 60; interval_seconds = $IntervalSeconds;
        query_timeout_seconds = $QueryTimeoutSeconds; powershell = $PSVersionTable.PSVersion.ToString();
        scope = 'Read-only periodic observations; endpoint mapping supplied by operator; gaps are not continuously monitored.' }
    $summary = Invoke-Stage0Sampling -DurationSeconds ($DurationMinutes * 60) -IntervalSeconds $IntervalSeconds `
        -ReadSample $readSample -WriteRecord $writeRecord
    $summary | ConvertTo-Json -Compress
    if (-not $summary.clean) { exit 2 }
} finally { $evidenceWriter.Dispose(); $file.Dispose() }
