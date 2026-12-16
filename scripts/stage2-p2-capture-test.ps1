# Offline integration. Only the copied repo contains the process/transport doubles.
$ErrorActionPreference = 'Stop'
$repo = Join-Path (Split-Path $PSScriptRoot) ('.debug/tmp/p2 test-' + [guid]::NewGuid().ToString('N').Substring(0,10))
$bin = Join-Path $repo 'scripts'
$null = New-Item -ItemType Directory -Path $bin
Write-Output "Offline fixtures: $repo"
foreach ($leaf in 'stage2-p2-capture.ps1','stage2-clock.py','stage2-p2-profile.py','stage2-p2-profile-test.py',
                   'stage2-compositor.py','stage2-repeat.py','stage2-browser-server.py','stage2-browser.html') {
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot $leaf) -Destination $bin
}
function Write-Fixture($Name, $Value) { [IO.File]::WriteAllText((Join-Path $bin $Name),$Value) }
Write-Fixture 'ssh key' 'offline'
Write-Fixture 'known hosts' 'offline'
$runner = [IO.File]::ReadAllText((Join-Path $PSScriptRoot 'stage2-process.ps1'))
Write-Fixture 'stage2-process.ps1' ($runner.Replace('Invoke-Stage2Process','Invoke-OfflineProcess') + [Environment]::NewLine + @'
function Get-Process($Id) {
    if ($Id -eq $PID) { return Microsoft.PowerShell.Management\Get-Process -Id $PID }
    [pscustomobject]@{ProcessName='qemu-system-x86_64'; Path='X:\qemu-system-x86_64.exe'; HasExited=$false; StartTime=[datetime]::FromFileTimeUtc(133000000000000000)}
}
function Get-NetTCPConnection($LocalPort,$State) {
    if ($LocalPort -ne 4567 -or $State -ne 'Listen') { throw 'Incorrect listener query' }
    [pscustomobject]@{LocalAddress='127.0.0.1'; OwningProcess=42 + [int]($env:P2_CASE -eq 'owner')}
}
function Invoke-Stage2Process($FilePath,[string[]]$Arguments,$LogPath,$Deadline) {
    $driver = Join-Path $PSScriptRoot 'offline.py'
    $name = [IO.Path]::GetFileName($FilePath)
    if ($name -in 'ssh.exe','scp.exe') {
        $Arguments = @('-B',$driver,$name) + $Arguments
    } elseif ($Arguments[1] -like '*stage2-clock.py') {
        $i = [array]::IndexOf($Arguments,'--') + 1
        if ($i -eq 0 -or $Arguments[$i] -notlike '*ssh.exe') { throw 'Clock transport missing' }
        $Arguments = $Arguments[0..($i-1)] + @($FilePath,'-B',$driver,'clock') + $Arguments[($i+1)..($Arguments.Length-1)]
    } elseif ($Arguments[1] -notmatch 'stage2-(timer|p2-profile)\.py$') { throw 'Unexpected client' }
    Invoke-OfflineProcess (Get-Command python.exe | Select-Object -First 1).Source $Arguments $LogPath $Deadline
}
'@)
Write-Fixture 'offline.py' @'
import json, os, runpy, shlex, shutil, sys, time
from pathlib import Path
base = Path(__file__).parent
case = os.environ['P2_CASE']
boot = '10000000-0000-4000-8000-000000000001'
client, *a = sys.argv[1:]
target = 'tester@127.0.0.1'
assert a[:4] == ['-P' if client == 'scp.exe' else '-p', '4567', '-F', 'none']
assert a[a.index('-i')+1] == str(base/'ssh key')
assert {'StrictHostKeyChecking=yes', 'IdentitiesOnly=yes', 'BatchMode=yes', 'GlobalKnownHostsFile=none',
        f'UserKnownHostsFile="{(base/"known hosts").as_posix()}"'} <= set(a)
if client == 'clock':
    assert a[-2] == target and a[-1] == runpy.run_path(str(base/'stage2-clock.py'))['REMOTE']
    print(json.dumps(dict(boot_id=boot)), flush=True)
    for line in sys.stdin:
        print(json.dumps(dict(unix_ns=time.time_ns(), monotonic_ns=time.monotonic_ns())), flush=True)
    sys.exit()
if client == 'scp.exe':
    if '-r' in a:
        assert a[-2].startswith(target+':/home/tester/') and a[-2].endswith('/guest-results')
        shutil.copytree(base/Path(a[-2]).parent.name/'guest-results', a[-1])
    else:
        assert a[-1].startswith(target+':/home/tester/')
        folder = base/Path(a[-1]).name
        for p in a[-5:-1]: shutil.copy(p, folder)
    sys.exit()
assert a[-2] == target
cmd = shlex.split(a[-1])
if cmd[0] == 'mkdir':
    assert cmd[:4] == ['mkdir','-m','700','--'] and cmd[-1].startswith('/home/tester/stage2-p2-')
    (base/Path(cmd[-1]).name).mkdir()
    sys.exit()
folder = base/Path(cmd[2]).name
assert {p.name for p in folder.iterdir()} == {'stage2-compositor.py','stage2-repeat.py','stage2-browser-server.py','stage2-browser.html'}
assert cmd[3:6] == ['&&','python3','stage2-compositor.py']
args = runpy.run_path(str(base/'stage2-compositor.py'))['arguments'](cmd[6:])
assert args.anchors and args.output.name == 'guest-results' and args.workload == 'browser'
assert args.repeats == 2 and len(args.label) == 64
make = runpy.run_path(str(base/'stage2-p2-profile-test.py'))['make_run']
guest = make(base,folder.name,args.label,args.repeats,boot,case != 'anchors')
record = dict(boot_id=boot if case != 'boot' else 'other',args=vars(args),passed=True,restoration=dict(verified=True))
for name in ('compositor-context.json','result.json'):
    (guest/name).write_text(json.dumps(record, default=str))
if case == 'guest': sys.exit(7)
'@
Write-Fixture 'stage2-timer.py' @'
import json, runpy, sys, os
from pathlib import Path
info = runpy.run_path(str(Path(__file__).with_name('stage2-clock.py')))['counter_clock']()[1]
assert sys.argv[1:6] == ['--pid','42','--seconds','1','--output']
with open(sys.argv[6], 'x') as out:
    if os.environ['P2_CASE'] != 'empty':
        common = dict(pid=42, host_boot_id=info['boot_id'], qpc_hz=info['frequency_hz'])
        print(json.dumps(dict(**common, kind='timer_sample', sequence=0, valid=True, process=dict(created_100ns=133000000000000000))),file=out)
        print(json.dumps(dict(**common, kind='timer_summary', sample_count=1, complete=True, identity_stable=True)),file=out)
'@
Write-Fixture 'stage2-etw.ps1' @'
param($OutputDirectory,[int]$QemuPID,[int]$DurationSeconds)
$ErrorActionPreference='Stop'
if ($QemuPID -ne 42 -or $DurationSeconds -ne 1 -or !(Test-Path $OutputDirectory)) { throw 'Bad recorder arguments' }
$clock = & python.exe -B -c "import json,runpy,sys; print(json.dumps(runpy.run_path(sys.argv[1])['counter_clock']()[1]))" (Join-Path $PSScriptRoot 'stage2-clock.py') | ConvertFrom-Json
$record = @{pid=42; created_filetime=133000000000000000; instance='offline'; start=@{code=[int]($env:P2_CASE -eq 'start')}
    host_boot_id=$clock.boot_id; qpc_hz=$clock.frequency_hz; bytes=1; stop=@{code=0}}
$record | ConvertTo-Json | Set-Content (Join-Path $OutputDirectory 'wpr-start.json') -Encoding utf8
Start-Sleep -Seconds 1
foreach ($name in 'host.etl','present.jsonl') { [IO.File]::WriteAllText((Join-Path $OutputDirectory $name),'1') }
foreach ($name in 'etw-capture.json','etw-evidence.json') { $record | ConvertTo-Json | Set-Content (Join-Path $OutputDirectory $name) -Encoding utf8 }
'@
$oldCase = $env:P2_CASE
$engine = (Get-Process -Id $PID).Path
try {
    foreach ($case in 'Baseline','Whpx','Present','owner','start','guest','boot','empty','anchors') {
        $env:P2_CASE = $case
        $scenario = switch ($case) { 'start' {'Present'} 'empty' {'Whpx'} 'Whpx' {'Whpx'} 'Present' {'Present'} default {'Baseline'} }
        $success = $case -in 'Baseline','Whpx','Present'
        $ErrorActionPreference = 'Continue'
        $output = & $engine -NoProfile -NonInteractive -File (Join-Path $bin 'stage2-p2-capture.ps1') -Scenario $scenario -Label ('a'*64) -QemuPID 42 -SSHPort 4567 -GuestUser tester -SSHKey (Join-Path $bin 'ssh key') -KnownHosts (Join-Path $bin 'known hosts') -DurationSeconds 1 -Repeats 2 2> (Join-Path $repo "$case.err")
        $code = $LASTEXITCODE
        $ErrorActionPreference = 'Stop'
        $root = ($output | Where-Object { $_ -like 'Evidence: *' }) -replace '^Evidence: ',''
        if (!$root) { throw (Get-Content (Join-Path $repo "$case.err") -Raw) }
        $m = Get-Content -Raw (Join-Path $root 'manifest.json') | ConvertFrom-Json
        if ($code -ne [int](!$success) -or $m.complete -ne $success) { throw "$case exit $code $root $($m.errors)" }
        if ($case -eq 'owner') {
            if ($m.runs.Count -or $m.errors -notmatch 'SSH port') { throw 'Wrong listener was accepted' }
        } else {
            $run = Join-Path $root 'run-01'
            if ($m.runs.Count -ne 1 -or $m.runs[0].valid -ne $success) { throw 'Expected one capture' }
            if ((Test-Path (Join-Path $run 'guest-results/result.json')) -ne ($case -ne 'start')) { throw "Unexpected guest evidence for $case" }
            if ($success) {
                $profile = Get-Content -Raw (Join-Path $root 'profile.json') | ConvertFrom-Json
                if ($profile.pages.Count -ne 4 -or $profile.runs[0].repeat_count -ne 2) { throw 'Repeat/profile mismatch' }
            }
        }
        Write-Output "$case passed $($m.errors)"
    }
} finally { $env:P2_CASE = $oldCase }
