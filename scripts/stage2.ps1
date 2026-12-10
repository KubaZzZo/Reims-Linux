param(
    [ValidateSet('inventory', 'collect', 'shutdown')][string]$Action = 'inventory',
    [string]$SSHKey = '',
    [ValidateRange(1024, 65535)][int]$SSHPort = 2226,
    [ValidatePattern('^[a-z_][a-z0-9_-]*$')][string]$GuestUser = 'stage2',
    [ValidatePattern('^[a-zA-Z0-9_-]+$')][string]$Label = 'manual',
    [string]$KnownHosts = '',
    [ValidateRange(30, 600)][int]$ShutdownTimeoutSeconds = 180,
    [int]$QemuPID = 0
)
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'stage2-process.ps1')
$repoRoot = Split-Path -Parent $PSScriptRoot
$runs = Join-Path $repoRoot '.debug/runs'
New-Item -ItemType Directory -Force $runs | Out-Null
$output = Join-Path $runs ('stage2-' + $Label + '-' + (Get-Date -Format 'yyyyMMdd-HHmmss') + '-' + [Guid]::NewGuid().ToString('N').Substring(0, 8))
New-Item -ItemType Directory -Path $output | Out-Null
@{ action = $Action; label = $Label; utc = (Get-Date).ToUniversalTime().ToString('o'); sshPort = $SSHPort; guestUser = $GuestUser } | ConvertTo-Json | Set-Content (Join-Path $output 'context.json') -Encoding utf8

if ($Action -eq 'inventory') {
    Get-CimInstance Win32_OperatingSystem | Select-Object Caption, Version, BuildNumber, TotalVisibleMemorySize, FreePhysicalMemory | ConvertTo-Json | Set-Content (Join-Path $output 'host-os.json')
    Get-CimInstance Win32_Processor | Select-Object Name, NumberOfCores, NumberOfLogicalProcessors | ConvertTo-Json | Set-Content (Join-Path $output 'host-cpu.json')
    Get-CimInstance Win32_VideoController | Select-Object Name, PNPDeviceID, DriverVersion, Status | ConvertTo-Json | Set-Content (Join-Path $output 'host-adapters.json')
    Write-Output "Evidence: $output"
    return
}
if (-not $SSHKey -or -not $KnownHosts) { throw 'collect/shutdown require an existing SSHKey and a task-private KnownHosts path.' }
$keyPath = (Resolve-Path -LiteralPath $SSHKey).Path
$knownPath = [IO.Path]::GetFullPath($KnownHosts)
$ssh = (Get-Command ssh.exe -ErrorAction Stop).Source
$scp = (Get-Command scp.exe -ErrorAction Stop).Source
$sshArgs = @('-p', "$SSHPort", '-i', $keyPath, '-o', 'BatchMode=yes', '-o', 'ConnectTimeout=10', '-o', 'StrictHostKeyChecking=yes', '-o', "UserKnownHostsFile=$knownPath")
$scpArgs = @('-P', "$SSHPort", '-i', $keyPath, '-o', 'BatchMode=yes', '-o', 'ConnectTimeout=10', '-o', 'StrictHostKeyChecking=yes', '-o', "UserKnownHostsFile=$knownPath")
$target = "${GuestUser}@127.0.0.1"

function Invoke-Client([string]$Client, [string[]]$ClientArgs, [string]$LogName, [datetime]$Deadline) {
    $result = Invoke-Stage2Process -FilePath $Client -Arguments $ClientArgs -LogPath (Join-Path $output $LogName) -Deadline $Deadline
    if ($result.timedOut -or $result.outputLimited -or $result.exitCode -ne 0) { throw "Local client failed, exceeded output limit or total timeout; see $LogName.process.json. QEMU was not stopped." }
}
function Invoke-SSH([string]$Command, [string]$LogName, [datetime]$Deadline) {
    Invoke-Client $ssh ($sshArgs + @($target, $Command)) $LogName $Deadline
}

if ($Action -eq 'shutdown') {
    if ($QemuPID -le 0) { throw 'shutdown requires the exact task-owned QemuPID to wait for; it never terminates a process.' }
    $process = Get-CimInstance Win32_Process -Filter "ProcessId=$QemuPID"
    if (-not $process -or $process.Name -notmatch '^qemu-system-x86_64w?\.exe$') { throw 'The specified PID is not running QEMU.' }
    $started = (Get-Process -Id $QemuPID).StartTime
    $process | Select-Object ProcessId, Name, CreationDate, ExecutablePath, CommandLine | ConvertTo-Json | Set-Content (Join-Path $output 'qemu-before-shutdown.json')
    $deadline = (Get-Date).AddSeconds($ShutdownTimeoutSeconds)
    Invoke-SSH 'findmnt --json /; cat /proc/sys/kernel/random/boot_id; sync; sudo -n systemctl poweroff --no-block' 'shutdown.txt' $deadline
    do {
        $current = Get-Process -Id $QemuPID -ErrorAction SilentlyContinue
        if (-not $current -or $current.StartTime -ne $started) {
            @{ exited = $true; forced = $false; utc = (Get-Date).ToUniversalTime().ToString('o') } | ConvertTo-Json | Set-Content (Join-Path $output 'shutdown-result.json')
            Write-Output "Normal guest shutdown observed. Evidence: $output"
            return
        }
    Start-Sleep -Milliseconds 200
    } while ((Get-Date) -lt $deadline)
    throw "Normal shutdown timed out after $ShutdownTimeoutSeconds seconds. QEMU was not forced or killed; inspect $output."
}

$remote = "/home/$GuestUser/stage2-evidence-$([Guid]::NewGuid().ToString('N'))"
Invoke-Client $scp ($scpArgs + @((Join-Path $PSScriptRoot 'stage2-guest.sh'), "${target}:stage2-guest.sh")) 'copy-script.txt' ((Get-Date).AddSeconds(60))
# Run in the already active desktop environment. The caller must first export
# that session's DISPLAY/XAUTHORITY/etc in ~/.stage2-desktop-env (shell format).
Invoke-SSH "test -f ~/.stage2-desktop-env && . ~/.stage2-desktop-env && bash ~/stage2-guest.sh '$remote' '$Label'" 'guest-probes.json' ((Get-Date).AddSeconds(600))
Invoke-Client $scp ($scpArgs + @('-r', "${target}:$remote", $output)) 'copy-evidence.txt' ((Get-Date).AddSeconds(120))
Get-ChildItem -LiteralPath $output -File -Recurse | Get-FileHash -Algorithm SHA256 | Select-Object Path, Hash | ConvertTo-Json | Set-Content (Join-Path $output 'SHA256SUMS.json')
Write-Output "Evidence: $output"
