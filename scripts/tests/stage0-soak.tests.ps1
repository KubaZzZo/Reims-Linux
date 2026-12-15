# Synthetic fixtures only. No QEMU process, guest, VM disk or real endpoint.
#requires -Version 7.2
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
Import-Module (Join-Path $PSScriptRoot '../stage0-soak.psm1') -Force
function Assert($condition, $message) { if (-not $condition) { throw $message } }

$stats = @{ failed_rd_operations = 0; failed_wr_operations = 3; failed_flush_operations = 0;
    invalid_rd_operations = 0; invalid_wr_operations = 0; invalid_flush_operations = 0 }
$disks = Get-Stage0DiskEvidence -Blocks @(@{ device = 'synthetic'; stats = $stats })
Assert ($disks.Count -eq 1 -and $disks[0].counts.failed_wr_operations -eq 3) 'Disk write error lost'
Assert ($disks[0].missing.Count -eq 0) 'Complete counters marked unavailable'
$missing = Get-Stage0DiskEvidence -Blocks @(@{ device = 'missing'; stats = @{} })
Assert ($missing[0].missing.Count -eq 6) 'Missing counters treated as zero'
$nulls = Get-Stage0DiskEvidence -Blocks @(@{ device = 'null'; stats = @{failed_rd_operations = $null} })
Assert ($nulls[0].missing.Count -eq 6) 'Null counters treated as zero'
$empty = Get-Stage0DiskEvidence -Blocks @()
Assert ($empty.Count -eq 0) 'Empty disk list not preserved'

# Drive the same implementation without letting a Windows scheduling pause
# consume the entire 200 ms fixture lifetime before its second sample.
function Invoke-FixtureSampling {
    param($DurationSeconds, $IntervalSeconds, $ReadSample, $WriteRecord,
        [double]$CollectionSeconds = 0, [double]$WaitDelaySeconds = 0)
    $clock = @{ elapsed = 0.0 }
    $read = {
        try { & $ReadSample } finally { $clock.elapsed += $CollectionSeconds }
    }.GetNewClosure()
    $elapsed = { $clock.elapsed }.GetNewClosure()
    $wait = { param($seconds) $clock.elapsed += $seconds + $WaitDelaySeconds }.GetNewClosure()
    Invoke-Stage0Sampling -DurationSeconds $DurationSeconds -IntervalSeconds $IntervalSeconds `
        -ReadSample $read -WriteRecord $WriteRecord -GetElapsedSeconds $elapsed -WaitInterval $wait
}

$records = [Collections.Generic.List[object]]::new()
$summary = Invoke-FixtureSampling -DurationSeconds 0.2 -IntervalSeconds 0.1 `
    -ReadSample { @{anomalies = @(); fatal = $null} } -WriteRecord { param($r) $records.Add($r) }
Assert ($summary.completed -and $summary.elapsed_seconds -ge 0.2 -and $summary.sample_count -ge 2) 'Duration not measured'
Assert ($summary.clean -and $summary.sample_count -eq 3 -and $summary.elapsed_seconds -eq 0.2) 'Fixture clock drifted'
Assert ($records[$records.Count - 1].kind -eq 'summary') 'Summary not last'
# Check the exact serialization path used by the command.
foreach ($record in $records) {
    $decoded = $record | ConvertTo-Json -Depth 40 -Compress | ConvertFrom-Json -AsHashtable
    Assert ($decoded.ContainsKey('kind')) 'Invalid JSONL record'
}
$bad = Invoke-FixtureSampling -DurationSeconds 1 -IntervalSeconds 0.1 `
    -ReadSample { @{anomalies = @('target_exited'); fatal = 'synthetic PID reused'} } -WriteRecord { param($r) }
Assert (-not $bad.completed -and -not $bad.clean -and $bad.sample_count -eq 1) 'Fatal identity change did not stop'
Assert ($bad.fatal -eq 'synthetic PID reused' -and $bad.anomaly_count -eq 1) 'Fatal reason lost'
$unavailable = Invoke-FixtureSampling -DurationSeconds 0.15 -IntervalSeconds 0.1 `
    -ReadSample { @{anomalies = @('qmp_query_failed:synthetic'); fatal = $null} } -WriteRecord { param($r) }
Assert ($unavailable.completed -and -not $unavailable.clean -and $unavailable.anomaly_count -gt 0) 'QMP failure falsely passed'
$failed = Invoke-FixtureSampling -DurationSeconds 1 -IntervalSeconds 0.1 `
    -ReadSample { throw 'synthetic provider error' } -WriteRecord { param($r) }
Assert (-not $failed.completed -and $failed.fatal -eq 'synthetic provider error') 'Unexpected error not summarized'
# A controlled host pause reproduced the original one-sample failure. The
# fixture must still exercise all three samples if host time advances by 250 ms.
$pause = @{ first = $true }
$paused = Invoke-FixtureSampling -DurationSeconds 0.2 -IntervalSeconds 0.1 `
    -ReadSample { if ($pause.first) { Start-Sleep -Milliseconds 250; $pause.first = $false }; @{anomalies = @(); fatal = $null} } `
    -WriteRecord { param($r) }
Assert ($paused.completed -and $paused.clean -and $paused.sample_count -eq 3) 'Host pause consumed fixture duration'
# Keep real scheduling delays visible as anomalies with deterministic coverage.
$slowRecords = [Collections.Generic.List[object]]::new()
$slow = Invoke-FixtureSampling -DurationSeconds 0.2 -IntervalSeconds 0.1 -CollectionSeconds 0.25 `
    -ReadSample { @{anomalies = @(); fatal = $null} } -WriteRecord { param($r) $slowRecords.Add($r) }
Assert ($slow.completed -and -not $slow.clean -and $slow.sample_count -eq 1) 'Slow collection falsely passed'
Assert ($slowRecords[0].anomalies -contains 'sample_collection_exceeds_two_intervals') 'Slow collection not reported'
$gapRecords = [Collections.Generic.List[object]]::new()
$gap = Invoke-FixtureSampling -DurationSeconds 0.2 -IntervalSeconds 0.1 -WaitDelaySeconds 0.25 `
    -ReadSample { @{anomalies = @(); fatal = $null} } -WriteRecord { param($r) $gapRecords.Add($r) }
Assert ($gap.completed -and -not $gap.clean -and $gap.maximum_sample_gap_seconds -ge 0.35) 'Scheduling gap falsely passed'
Assert ($gapRecords[1].anomalies -contains 'sampling_gap_exceeds_two_intervals') 'Scheduling gap not reported'
# Also exercise the default real-clock path. Sample-count coverage above is
# independent of elapsed host time, while this checks the real duration bound.
$real = Invoke-Stage0Sampling -DurationSeconds 0.2 -IntervalSeconds 0.1 `
    -ReadSample { @{anomalies = @(); fatal = $null} } -WriteRecord { param($r) }
Assert ($real.completed -and $real.elapsed_seconds -ge 0.2 -and $real.sample_count -ge 1) 'Real duration not measured'
Write-Output 'Synthetic sampling and disk-evidence tests passed.'
