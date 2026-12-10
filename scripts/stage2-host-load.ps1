param(
    [Parameter(Mandatory)][int]$QemuPID,
    [Parameter(Mandatory)][string]$Output,
    [ValidateRange(1, 1800)][int]$Seconds = 360
)
$ErrorActionPreference = 'Stop'
if (Test-Path -LiteralPath $Output) { throw 'Evidence output already exists.' }
$qemu = Get-CimInstance Win32_Process -Filter "ProcessId=$QemuPID"
if (-not $qemu -or $qemu.Name -notmatch '^qemu-system-x86_64w?\.exe$') { throw 'Exact QEMU process required.' }
$identity = (Get-Process -Id $QemuPID).StartTime
Add-Type @'
using System;
using System.Runtime.InteropServices;
public static class Stage2Load {
 [DllImport("kernel32.dll")] public static extern bool GetSystemTimes(out long idle, out long kernel, out long user);
}
'@
$writer = [IO.StreamWriter]::new([IO.File]::Open($Output, [IO.FileMode]::CreateNew))
$deadline = (Get-Date).AddSeconds($Seconds)
try {
    while ((Get-Date) -lt $deadline) {
        $process = Get-Process -Id $QemuPID -ErrorAction SilentlyContinue
        if (-not $process -or $process.StartTime -ne $identity) { break }
        $idle = [long]0; $kernel = [long]0; $user = [long]0
        $ok = [Stage2Load]::GetSystemTimes([ref]$idle, [ref]$kernel, [ref]$user)
        $writer.WriteLine((@{
            utc = (Get-Date).ToUniversalTime().ToString('o'); unixMs = [DateTimeOffset]::Now.ToUnixTimeMilliseconds()
            qemuPID = $QemuPID; creationTime = $identity.ToUniversalTime().ToString('o')
            qemuCPUSeconds = $process.CPU; qemuWorkingSet = $process.WorkingSet64
            systemTimesOK = $ok; idle100ns = $idle; kernel100ns = $kernel; user100ns = $user
            logicalProcessors = [Environment]::ProcessorCount; windowTitle = $process.MainWindowTitle
        } | ConvertTo-Json -Compress))
        $writer.Flush()
        Start-Sleep -Milliseconds 500
    }
} finally { $writer.Dispose() }
