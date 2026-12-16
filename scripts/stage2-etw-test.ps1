# Offline only. Replace WPR and session enumeration before exercising capture.
$ErrorActionPreference = 'Stop'
$testRoot = Join-Path (Split-Path -Parent $PSScriptRoot) ('.debug/tmp/etw-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $testRoot
. (Join-Path $PSScriptRoot 'stage2-etw.ps1') -OutputDirectory $testRoot -QemuPID 42

function Assert-Stage2Test($Condition, $Message) {
    if (-not $Condition) { throw $Message }
}
function Get-EtwTraceSession($Name) {
    Assert-Stage2Test ($Name -eq '*') 'Session enumeration must be explicit.'
    if ($case -eq 'conflict') { return @{Name='WPR_initiated_System_Collector'} }
    return @{Name='unrelated'}
}
function Invoke-Stage2Wpr([string[]]$Arguments) {
    $calls.Add(($Arguments -join ' '))
    if ($Arguments[0] -eq '-status') {
        if ($case -eq 'unknown') { return @{code=0; message='unknown'} }
        if ($case -eq 'busy') { return @{code=0; message='WPR is recording'} }
        return @{code=0; message="Microsoft Windows Performance Recorder Version 10.0.26100" +
            [Environment]::NewLine + 'WPR is not recording'}
    }
    Assert-Stage2Test ($Arguments[-2] -eq '-instancename' -and $Arguments[-1] -eq $token) 'Wrong instance.'
    if ($Arguments[0] -eq '-start') {
        if ($case -eq 'start-error') { return @{code=1; message='denied'} }
        return @{code=0; message='started'}
    }
    Assert-Stage2Test ($Arguments[0] -eq '-stop') 'Unexpected WPR operation.'
    if ($case -eq 'stop-error') { return @{code=1; message='stop failed'} }
    Write-Stage2EtwRecord $Arguments[1] @{mock=$true}
    return @{code=0; message='stopped'}
}
try {
    $clock = Get-Stage2EtwClock
    $reference = & python.exe -B -c "import runpy,sys; print(runpy.run_path(sys.argv[1])['counter_clock']()[1]['boot_id'])" (Join-Path $PSScriptRoot 'stage2-clock.py')
    Assert-Stage2Test ($LASTEXITCODE -eq 0 -and $clock.boot_id -ceq $reference) 'Clock UUID mismatch.'
    Assert-Stage2Test ($clock.frequency_hz -eq [Diagnostics.Stopwatch]::Frequency) 'Clock frequency mismatch.'
    foreach ($case in 'conflict','busy','unknown','start-error','exit','stop-error','collision','success') {
        $folder = Join-Path $testRoot $case
        $null = New-Item -ItemType Directory -Path $folder
        $token = 'ReimsP2' + [guid]::NewGuid().ToString('N')
        $calls = [Collections.Generic.List[string]]::new()
        $target = [pscustomobject]@{HasExited=$false; Exits=($case -eq 'exit')}
        $target | Add-Member -MemberType ScriptMethod -Name WaitForExit -Value { param($ms) return $this.Exits }
        $record = [ordered]@{instance=$token; etl=(Join-Path $folder 'host.etl')}
        if ($case -eq 'collision') { Write-Stage2EtwRecord $record.etl @{prior=1} }
        $fault = $null
        try { Invoke-Stage2EtwRecording $folder $target $record 1 } catch { $fault = $_ }
        Assert-Stage2Test (($null -eq $fault) -eq ($case -eq 'success')) "Unexpected $case result $fault"
        $starts = @($calls | Where-Object { $_ -like '-start *' }).Count
        $stops = @($calls | Where-Object { $_ -like '-stop *' }).Count
        Assert-Stage2Test ($starts -eq [int]($case -notin 'busy','unknown','conflict')) "Start count for $case"
        Assert-Stage2Test ($stops -eq [int]($case -in 'success','collision','stop-error','exit')) "Stop count for $case"
        if ($case -eq 'collision') {
            Assert-Stage2Test ((Get-Content -LiteralPath $record.etl -Raw | ConvertFrom-Json).prior -eq 1) 'Overwrote ETL.'
        }
    }
    Write-Output 'Stage 2 offline WPR tests passed (8 scenarios and clock UUID).'
} finally {
    if ((Split-Path -Parent $testRoot) -eq (Join-Path (Split-Path -Parent $PSScriptRoot) '.debug/tmp') -and
        (Split-Path -Leaf $testRoot) -match '^etw-[0-9a-f]{32}$') {
        Remove-Item -LiteralPath $testRoot -Recurse -Force
    }
}
