# Capture one existing VM. Repeats are interleaved pages within the guest workload.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidateSet('Present','Whpx','Baseline')][string]$Scenario,
    [Parameter(Mandatory)][ValidatePattern('\A[A-Za-z0-9_][A-Za-z0-9_-]{0,63}\z')][string]$Label,
    [Parameter(Mandatory)][ValidateRange(1,2147483647)][int]$QemuPID,
    [ValidateRange(1,3600)][int]$DurationSeconds = 180,
    [ValidateRange(1,6)][int]$Repeats = 1,
    [ValidateSet('kde-x11','xfce-x11')][string]$Session = 'kde-x11',
    [ValidateSet('enabled','disabled')][string]$Compositor = 'enabled',
    [Parameter(Mandatory)][string]$SSHKey,
    [Parameter(Mandatory)][string]$KnownHosts,
    [ValidateRange(1024,65535)][int]$SSHPort = 2226,
    [ValidatePattern('\A[a-z_][a-z0-9_-]{0,31}\z')][string]$GuestUser = 'stage2'
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 3
$helper = Join-Path $PSScriptRoot 'stage2-process.ps1'
. $helper

function Write-CaptureJson($Path, $Value) {
    $writer = [IO.StreamWriter]::new([IO.File]::Open($Path,'CreateNew','Write','None'))
    try { $writer.WriteLine(($Value | ConvertTo-Json -Depth 10)) } finally { $writer.Dispose() }
}
function Read-CaptureJson($Path) {
    ConvertFrom-Json -InputObject ([IO.File]::ReadAllText($Path))
}
function Get-CaptureIdentity {
    $process = Get-Process -Id $QemuPID -ErrorAction Stop
    if ($process.ProcessName -notmatch '^qemu-system-x86_64w?$' -or !$process.Path -or !$process.StartTime) {
        throw 'Missing or invalid QEMU process identity.'
    }
    $listeners = @(Get-NetTCPConnection -LocalPort $SSHPort -State Listen -ErrorAction Stop)
    if ($listeners.Count -ne 1 -or $listeners[0].LocalAddress -ne '127.0.0.1' -or
        $listeners[0].OwningProcess -ne $QemuPID -or $process.HasExited) {
        throw "SSH port $SSHPort must be bound exclusively to 127.0.0.1 by QEMU PID $QemuPID."
    }
    [ordered]@{qemu_pid=$QemuPID; executable=$process.Path; created_100ns=$process.StartTime.ToFileTimeUtc()
        ssh_port=$SSHPort; listener_owner=$listeners[0].OwningProcess; address=$listeners[0].LocalAddress}
}
function Assert-CaptureIdentity {
    $current = Get-CaptureIdentity
    if ($current.created_100ns -ne $launch.created_100ns -or $current.executable -ne $launch.executable) {
        throw 'QEMU identity changed during capture.'
    }
}
function Invoke-CaptureClient($Name, $Program, [string[]]$Argv, [int]$Seconds) {
    $result = Invoke-Stage2Process -FilePath $Program -Arguments $Argv -LogPath (Join-Path $run "$Name.log") -Deadline ((Get-Date).AddSeconds($Seconds))
    if ($result.exitCode -ne 0 -or $result.timedOut -or $result.outputLimited) { throw "$Name failed. See $Name.log.process.json" }
}

# Each background pipeline gets the same bounded runner as the foreground clients.
function Start-CaptureWorker($Name, [string[]]$Argv, $Seconds) {
    $pipeline = [PowerShell]::Create()
    $null = $pipeline.AddScript({
        param($HelperPath, $Parameters)
        $ErrorActionPreference = 'Stop'
        . $HelperPath
        $result = Invoke-Stage2Process @Parameters
        if ($result.exitCode -ne 0 -or $result.timedOut -or $result.outputLimited) { throw "Collector failed. See $($Parameters.LogPath).process.json" }
    }.ToString())
    $null = $pipeline.AddArgument($helper).AddArgument(@{
        FilePath=$python; Arguments=$Argv; LogPath=(Join-Path $run "$Name.log"); Deadline=(Get-Date).AddSeconds($Seconds)
    })
    $workers[$Name] = @{pipeline=$pipeline; ticket=$pipeline.BeginInvoke()}
}

$stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
$id = [guid]::NewGuid().ToString('N')
$guestLabel = $Label.Substring(0,[Math]::Min(47,$Label.Length)) + '-' + $id.Substring(0,16)
$remote = "/home/$GuestUser/stage2-p2-$id"
$base = Join-Path (Split-Path -Parent $PSScriptRoot) '.debug/runs'
$null = [IO.Directory]::CreateDirectory($base)
$root = Join-Path $base ('stage2-p2-{0}-{1}-{2}' -f $Label,$stamp,$id.Substring(0,8))
$null = New-Item -ItemType Directory -Path $root
Write-Output "Evidence: $root"
$manifest = [ordered]@{schema=1; scenario=$Scenario; label=$Label; qemu_pid=$QemuPID; runs=@()
    complete=$false; status='incomplete'; errors=@(); started_utc=[datetime]::UtcNow.ToString('o')}
try {
    $launch = Get-CaptureIdentity
    $Session = $Session.ToLowerInvariant()
    $Compositor = $Compositor.ToLowerInvariant()
    $etw = Join-Path $PSScriptRoot 'stage2-etw.ps1'
    if ($Scenario -eq 'Present' -and ![IO.File]::Exists($etw)) { throw "Missing $etw" }
    $python = (Get-Command python.exe -CommandType Application | Select-Object -First 1).Source
    $ssh = (Get-Command ssh.exe -CommandType Application | Select-Object -First 1).Source
    $scp = (Get-Command scp.exe -CommandType Application | Select-Object -First 1).Source
    $key = (Get-Item -LiteralPath $SSHKey).FullName
    $known = (Get-Item -LiteralPath $KnownHosts).FullName
    foreach ($file in @($key,$known)) {
        if (![IO.File]::Exists($file) -or !(Get-Item -LiteralPath $file).Length) { throw 'Missing SSH identity or known hosts file.' }
    }
    if ($known -match '[%$\r\n]' -or $key -eq $known) { throw 'Invalid KnownHosts path.' }
    $common = @('-F','none','-i',$key,'-o','BatchMode=yes','-o','IdentitiesOnly=yes','-o','ConnectTimeout=10',
        '-o','StrictHostKeyChecking=yes','-o','GlobalKnownHostsFile=none','-o','UpdateHostKeys=no',
        '-o',('UserKnownHostsFile="{0}"' -f $known.Replace('\','/')))
    $target = "$GuestUser@127.0.0.1"
    $sshArgs = @('-p',"$SSHPort") + $common + @($target)
    $scpArgs = @('-P',"$SSHPort") + $common
    $files = foreach ($leaf in 'stage2-compositor.py','stage2-repeat.py','stage2-browser-server.py','stage2-browser.html') {
        (Get-Item -LiteralPath (Join-Path $PSScriptRoot $leaf)).FullName
    }
    $row = [ordered]@{name='run-01'; label=$guestLabel; valid=$false; errors=@()}
    $manifest.runs = @($row)
    $run = Join-Path $root $row.name
    $hostDir = Join-Path $run 'host'
    $guestDir = Join-Path $run 'guest-results'
    $periodic = Join-Path $run 'clocks/periodic.json'
    $timer = Join-Path $hostDir 'timer.jsonl'
    $null = New-Item -ItemType Directory -Path $run,$hostDir,(Join-Path $run 'clocks')
    Write-CaptureJson (Join-Path $run 'launch.json') $launch
    Write-CaptureJson (Join-Path $run 'context.json') ([ordered]@{
        scenario=$Scenario; label=$guestLabel; qemu_pid=$QemuPID; created_100ns=$launch.created_100ns
        session=$Session; compositor=$Compositor; repeats=$Repeats; duration_seconds=$DurationSeconds
        guest_user=$GuestUser; ssh_port=$SSHPort; remote=$remote; started_utc=$manifest.started_utc
    })
    Invoke-CaptureClient 'mkdir' $ssh ($sshArgs + "mkdir -m 700 -- '$remote'") 30
    Assert-CaptureIdentity
    Invoke-CaptureClient 'upload' $scp ($scpArgs + $files + ('{0}:{1}/' -f $target,$remote)) 90
    Assert-CaptureIdentity

    $workers = @{}
    $recorder = $null
    $guestStarted = $false
    try {
        if ($Scenario -eq 'Present') {
            # Only the recorder owns WPR stop. Never put it under a kill-on-timeout runner.
            $etwArgs = @('-NoProfile','-NonInteractive','-File',('"{0}"' -f $etw),
                '-OutputDirectory',('"{0}"' -f $hostDir),'-QemuPID',"$QemuPID",'-DurationSeconds',"$DurationSeconds")
            $recorder = Start-Process -FilePath (Get-Process -Id $PID).Path -ArgumentList $etwArgs -PassThru -WindowStyle Hidden -RedirectStandardOutput (Join-Path $run 'etw.log') -RedirectStandardError (Join-Path $run 'etw.stderr.log')
            $null = $recorder.Handle # Preserve ExitCode in Windows PowerShell 5.1.
            $row.recorder_pid = $recorder.Id
            $startFile = Join-Path $hostDir 'wpr-start.json'
            $wait = [Diagnostics.Stopwatch]::StartNew()
            while ($true) {
                if ($recorder.HasExited -or $wait.Elapsed.TotalSeconds -gt 90) { throw 'WPR start not confirmed.' }
                try { if ([IO.File]::Exists($startFile)) { $start = Read-CaptureJson $startFile; break } }
                catch [IO.IOException] { } # CreateNew writer still holds the file.
                Start-Sleep -Milliseconds 100
            }
            if ($start.start.code -ne 0 -or $start.pid -ne $QemuPID -or $start.created_filetime -ne $launch.created_100ns -or !$start.instance) {
                throw 'Invalid WPR start or target identity.'
            }
            Assert-CaptureIdentity
        }
        $interval = [Math]::Min(10,$DurationSeconds)
        $rounds = 1 + [int][Math]::Ceiling($DurationSeconds / $interval)
        $timeout = $DurationSeconds + 60
        # stage2-clock.py appends its own remote Python command to this SSH argv.
        Start-CaptureWorker 'clock' (@('-B',(Join-Path $PSScriptRoot 'stage2-clock.py'),'--output',$periodic,
            '--rounds',"$rounds",'--interval',"$interval",'--timeout',"$timeout",'--',$ssh) + $sshArgs) ($timeout + 30)
        if ($Scenario -eq 'Whpx') {
            Start-CaptureWorker 'timer' @('-B',(Join-Path $PSScriptRoot 'stage2-timer.py'),'--pid',"$QemuPID",
                '--seconds',"$DurationSeconds",'--output',$timer) ($DurationSeconds + 90)
        }
        $guest = "cd -- '$remote' && python3 stage2-compositor.py --session $Session --compositor $Compositor --workload browser --repeats $Repeats --output guest-results --label $guestLabel --anchors"
        $guestStarted = $true
        Invoke-CaptureClient 'guest' $ssh ($sshArgs + $guest) ($DurationSeconds + 180 * $Repeats + 120)
    } catch { $row.errors += $_.Exception.Message }
    finally {
        if ($guestStarted) {
            try {
                Assert-CaptureIdentity
                if (Test-Path -LiteralPath $guestDir) { throw 'Guest download destination already exists.' }
                Invoke-CaptureClient 'download' $scp ($scpArgs + @('-r',('{0}:{1}/guest-results' -f $target,$remote),$guestDir)) 180
            } catch { $row.errors += $_.Exception.Message }
        }
        foreach ($worker in $workers.Values) {
            try { $null = $worker.pipeline.EndInvoke($worker.ticket) }
            catch { $row.errors += $_.Exception.Message }
            finally { $worker.pipeline.Dispose() }
        }
        if ($recorder) {
            try {
                if (!$recorder.WaitForExit(($DurationSeconds + 600) * 1000)) { throw "Recorder PID $($recorder.Id) still active. Left running." }
                $recorder.WaitForExit()
                if ($recorder.ExitCode -ne 0) { throw 'ETW failed. See etw.stderr.log.' }
            } catch { $row.errors += $_.Exception.Message }
            finally { $recorder.Dispose() }
        }
    }
    if ($row.errors.Count) { throw ($row.errors -join ' | ') }
    Assert-CaptureIdentity

    $clock = Read-CaptureJson $periodic
    $counter = $clock.host_counter
    if ($clock.valid -isnot [bool] -or !$clock.valid -or [guid]$clock.boot_id -eq [guid]::Empty -or
        $counter.kind -ne 'qpc' -or [guid]$counter.boot_id -eq [guid]::Empty -or $counter.frequency_hz -le 0 -or
        $clock.samples.Count -ne 12 * $rounds) { throw 'Missing periodic clock identity or samples.' }
    for ($i=0; $i -lt $clock.samples.Count; $i++) {
        $sample = $clock.samples[$i]
        if ($sample.batch -ne [Math]::Floor($i/12) -or $sample.guest.monotonic_ns -le 0 -or
            $sample.host_counter_before_tick -le 0 -or $sample.host_counter_after_tick -lt $sample.host_counter_before_tick) {
            throw "Invalid periodic clock sample $i."
        }
    }
    if ($Scenario -eq 'Present') {
        $capture = Read-CaptureJson (Join-Path $hostDir 'etw-capture.json')
        $summary = Read-CaptureJson (Join-Path $hostDir 'etw-evidence.json')
        if ($capture.instance -cne $start.instance -or $capture.stop.code -ne 0 -or $capture.pid -ne $QemuPID -or
            $capture.created_filetime -ne $launch.created_100ns -or $capture.host_boot_id -ne $counter.boot_id -or
            $capture.qpc_hz -ne $counter.frequency_hz -or $capture.bytes -le 0 -or
            $capture.bytes -ne (Get-Item -LiteralPath (Join-Path $hostDir 'host.etl')).Length -or
            !(Get-Item -LiteralPath (Join-Path $hostDir 'present.jsonl')).Length -or
            $summary.pid -ne $QemuPID -or $summary.host_boot_id -ne $counter.boot_id) { throw 'Invalid ETW capture.' }
    } elseif ($Scenario -eq 'Whpx') {
        $count = 0
        foreach ($line in [IO.File]::ReadLines($timer)) {
            $item = ConvertFrom-Json -InputObject $line
            if ($item.pid -ne $QemuPID -or $item.host_boot_id -ne $counter.boot_id -or $item.qpc_hz -ne $counter.frequency_hz) {
                throw 'Timer identity mismatch.'
            }
            if ($item.kind -eq 'timer_summary') { break }
            if ($item.kind -ne 'timer_sample' -or $item.valid -isnot [bool] -or !$item.valid -or
                $item.process.created_100ns -ne $launch.created_100ns -or $item.sequence -ne $count) { throw 'Invalid timer sample.' }
            $count++
        }
        if (!$count -or $item.kind -ne 'timer_summary' -or $item.sample_count -ne $count -or
            $item.complete -isnot [bool] -or !$item.complete -or $item.identity_stable -isnot [bool] -or !$item.identity_stable) {
            throw 'Incomplete timer capture.'
        }
    }
    $result = Read-CaptureJson (Join-Path $guestDir 'result.json')
    $context = Read-CaptureJson (Join-Path $guestDir 'compositor-context.json')
    $config = $context.args
    if ($result.passed -isnot [bool] -or !$result.passed -or $result.restoration.verified -isnot [bool] -or
        !$result.restoration.verified -or $context.boot_id -cne $clock.boot_id -or $config.label -cne $guestLabel -or
        $config.session -cne $Session -or $config.compositor -cne $Compositor -or $config.workload -cne 'browser' -or
        $config.repeats -ne $Repeats -or $config.anchors -isnot [bool] -or !$config.anchors) { throw 'Guest evidence mismatch.' }
    Invoke-CaptureClient 'profile' $python @('-B',(Join-Path $PSScriptRoot 'stage2-p2-profile.py'),$root) 120
    $profile = Read-CaptureJson (Join-Path $root 'profile.json')
    if ($profile.complete -isnot [bool] -or !$profile.complete -or $profile.runs.Count -ne 1 -or
        $profile.runs[0].run -cne $row.name -or $profile.runs[0].label -cne $guestLabel -or
        $profile.runs[0].boot_id -cne $clock.boot_id -or $profile.runs[0].repeat_count -ne $Repeats -or
        $profile.pages.Count -ne 2 * $Repeats) { throw 'Profile run identity mismatch.' }
    foreach ($page in $profile.pages) {
        if ($page.anchors -isnot [bool] -or !$page.anchors -or $page.guestBootId -cne $clock.boot_id) { throw 'Missing guest anchors.' }
    }
    $row.valid = $true
    $manifest.complete = $true
    $manifest.status = 'complete'
} catch {
    $manifest.errors = @($_.Exception.Message)
    if ($manifest.runs.Count -and !$row.errors.Count) { $row.errors = $manifest.errors }
    Write-Error $_.Exception.Message -ErrorAction Continue
} finally {
    $manifest.finished_utc = [datetime]::UtcNow.ToString('o')
    Write-CaptureJson (Join-Path $root 'manifest.json') $manifest
}
if (!$manifest.complete) { exit 1 }
