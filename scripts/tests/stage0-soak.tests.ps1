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

$records = [Collections.Generic.List[object]]::new()
$summary = Invoke-Stage0Sampling -DurationSeconds 0.2 -IntervalSeconds 0.1 `
    -ReadSample { @{anomalies = @(); fatal = $null} } -WriteRecord { param($r) $records.Add($r) }
Assert ($summary.completed -and $summary.elapsed_seconds -ge 0.2 -and $summary.sample_count -ge 2) 'Duration not measured'
Assert ($records[$records.Count - 1].kind -eq 'summary') 'Summary not last'
# Check the exact serialization path used by the command.
foreach ($record in $records) {
    $decoded = $record | ConvertTo-Json -Depth 40 -Compress | ConvertFrom-Json -AsHashtable
    Assert ($decoded.ContainsKey('kind')) 'Invalid JSONL record'
}
$bad = Invoke-Stage0Sampling -DurationSeconds 1 -IntervalSeconds 0.1 `
    -ReadSample { @{anomalies = @('target_exited'); fatal = 'synthetic PID reused'} } -WriteRecord { param($r) }
Assert (-not $bad.completed -and -not $bad.clean -and $bad.sample_count -eq 1) 'Fatal identity change did not stop'
Assert ($bad.fatal -eq 'synthetic PID reused' -and $bad.anomaly_count -eq 1) 'Fatal reason lost'
$unavailable = Invoke-Stage0Sampling -DurationSeconds 0.15 -IntervalSeconds 0.1 `
    -ReadSample { @{anomalies = @('qmp_query_failed:synthetic'); fatal = $null} } -WriteRecord { param($r) }
Assert ($unavailable.completed -and -not $unavailable.clean -and $unavailable.anomaly_count -gt 0) 'QMP failure falsely passed'
$failed = Invoke-Stage0Sampling -DurationSeconds 1 -IntervalSeconds 0.1 `
    -ReadSample { throw 'synthetic provider error' } -WriteRecord { param($r) }
Assert (-not $failed.completed -and $failed.fatal -eq 'synthetic provider error') 'Unexpected error not summarized'
Write-Output 'Synthetic sampling and disk-evidence tests passed.'
