# Run in an elevated shell. Requires Python 3.12 and x64 MinGW gcc.exe on PATH.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$OutputDirectory,
    [Parameter(Mandatory)][ValidateRange(1,2147483647)][int]$QemuPID,
    [ValidateRange(1,86400)][int]$DurationSeconds = 180,
    [string]$SdlCsv,
    [string]$ClockPath
)

function Get-Stage2EtwClock {
    $code = "import runpy,sys,json; now,info=runpy.run_path(sys.argv[1])['counter_clock'](); print(json.dumps(dict(info,qpc=now())))"
    $value = & python.exe -B -c $code (Join-Path $PSScriptRoot 'stage2-clock.py')
    if ($LASTEXITCODE -ne 0) { throw 'Cannot read host QPC.' }
    $clock = $value | ConvertFrom-Json
    if ($clock.kind -ne 'qpc' -or [guid]$clock.boot_id -eq [guid]::Empty -or
        $clock.frequency_hz -le 0 -or $clock.qpc -le 0) { throw 'Invalid QPC identity.' }
    return $clock
}

function Write-Stage2EtwRecord($Path, $Data) {
    $bytes = [Text.Encoding]::UTF8.GetBytes(($Data | ConvertTo-Json -Depth 5))
    $stream = [IO.File]::Open($Path, 'CreateNew', 'Write', 'None')
    try { $stream.Write($bytes, 0, $bytes.Length) } finally { $stream.Dispose() }
}

function Invoke-Stage2Wpr([string[]]$Arguments) {
    # Windows PowerShell may wrap native stderr progress as ErrorRecord.
    $wpr = (Get-Item -LiteralPath (Join-Path $env:SystemRoot 'System32/wpr.exe') -ErrorAction Stop).FullName
    $ErrorActionPreference = 'Continue'
    $global:LASTEXITCODE = $null
    $result = & $wpr @Arguments 2>&1
    $code = $global:LASTEXITCODE
    if ($null -eq $code) { throw 'WPR exit status unavailable.' }
    return @{ code = $code; message = ($result | Out-String).Trim() }
}

function Assert-Stage2EtwIdle {
    $sessions = @(Get-EtwTraceSession -Name '*' -ErrorAction Stop)
    if (-not $sessions.Count -or ($sessions | Where-Object {
        -not $_.Name -or $_.Name -match '^(WPR|NT Kernel Logger$|ReimsP2)'
    })) {
        throw 'Existing or unknown ETW recording state.'
    }
    $status = Invoke-Stage2Wpr @('-status')
    if ($status.code -ne 0 -or $status.message -notmatch '(?m)^\s*WPR is not recording\s*\z') {
        throw "WPR busy or status unknown. $($status.message)"
    }
}

function Invoke-Stage2EtwRecording($Root, $Target, $Record, $Seconds) {
    $owned = $false
    $instance = $Record.instance
    $temporary = Join-Path $Root ($instance + '.etl')
    try {
        Assert-Stage2EtwIdle
        if ($Target.HasExited) { throw 'QEMU exited before recording.' }
        $start = Invoke-Stage2Wpr @('-start','GeneralProfile','-start','GPU','-start',
            'DesktopComposition','-filemode','-recordtempto',$Root,'-instancename',$instance)
        $owned = $null -ne $start.code -and $start.code -eq 0
        $Record.start = $start
        $Record.started_qpc = [Diagnostics.Stopwatch]::GetTimestamp()
        Write-Stage2EtwRecord (Join-Path $Root 'wpr-start.json') $Record
        if (-not $owned) { throw "WPR start failed. $($start.message)" }
        if ($Target.WaitForExit($Seconds * 1000)) { throw 'QEMU exited during recording.' }
    } finally {
        if ($owned) {
            $stop = Invoke-Stage2Wpr @('-stop',$temporary,'-instancename',$instance)
            $Record.stop = $stop
            Write-Stage2EtwRecord (Join-Path $Root 'wpr-stop.json') $Record
            if ($stop.code -ne 0) { throw "WPR stop failed for $instance. $($stop.message)" }
        }
    }
    if ($Target.HasExited) { throw 'QEMU identity lost at stop.' }
    [IO.File]::Move($temporary, $Record.etl)
}

function Start-Stage2Etw {
    $ErrorActionPreference = 'Stop'
    $root = (Get-Item -LiteralPath $OutputDirectory).FullName
    if (-not [IO.Directory]::Exists($root)) { throw 'OutputDirectory must exist.' }
    foreach ($name in 'host.etl','wpr-start.json','wpr-stop.json','etw-capture.json',
                      'present.jsonl','etw-evidence.json','wpr-request.json') {
        if (Test-Path -LiteralPath (Join-Path $root $name)) { throw "Existing output $name" }
    }
    $null = Get-Command gcc.exe -CommandType Application -ErrorAction Stop
    $target = Get-Process -Id $QemuPID -ErrorAction Stop
    $lock = [Threading.Mutex]::new($false, 'Global\ReimsStage2Etw')
    $held = $false
    try {
        $held = $lock.WaitOne(0)
        if (-not $held) { throw 'Conflicting Stage 2 recording.' }
        $imagePath = $target.MainModule.FileName
        if ([IO.Path]::GetFileName($imagePath) -notmatch '^qemu-system-[a-z0-9_-]+\.exe$') {
            throw 'Expected a QEMU system process.'
        }
        $before = Get-Stage2EtwClock
        $record = [ordered]@{
            pid = $QemuPID; image = $imagePath; created_filetime = $target.StartTime.ToFileTimeUtc()
            host_boot_id = $before.boot_id; qpc_hz = $before.frequency_hz
            before_qpc = $before.qpc; before_filetime = [DateTime]::UtcNow.ToFileTimeUtc()
            duration_seconds = $DurationSeconds; instance = 'ReimsP2' + [guid]::NewGuid().ToString('N')
            etl = Join-Path $root 'host.etl'
        }
        Write-Stage2EtwRecord (Join-Path $root 'wpr-request.json') $record
        Invoke-Stage2EtwRecording $root $target $record $DurationSeconds
        $after = Get-Stage2EtwClock
        if ($after.boot_id -ne $before.boot_id -or $after.frequency_hz -ne $before.frequency_hz) {
            throw 'QPC epoch changed.'
        }
        $record.after_qpc = $after.qpc
        $record.after_filetime = [DateTime]::UtcNow.ToFileTimeUtc()
        $record.bytes = (Get-Item -LiteralPath $record.etl).Length
        $capture = Join-Path $root 'etw-capture.json'
        Write-Stage2EtwRecord $capture $record
    } finally {
        if ($held) { $lock.ReleaseMutex() }
        $lock.Dispose()
        $target.Dispose()
    }
    $parameters = @('--etl',$record.etl,'--pid',$QemuPID,'--capture',$capture,
                    '--output',(Join-Path $root 'present.jsonl'))
    if ($SdlCsv) { $parameters += @('--sdl-csv',$SdlCsv) }
    if ($ClockPath) { $parameters += @('--clock',$ClockPath) }
    & python.exe -B (Join-Path $PSScriptRoot 'stage2-present.py') @parameters
    if ($LASTEXITCODE -ne 0) { throw 'ETW decode incomplete. Retain the ETL for inspection.' }
}

if ($MyInvocation.InvocationName -ne '.') { Start-Stage2Etw }
