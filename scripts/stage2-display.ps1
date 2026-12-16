<#
.SYNOPSIS
Synchronized SDL window resize, cross-monitor DPI, and screenshot evidence.

.DESCRIPTION
Only operates on one SDL_app window whose owner is the exact QEMU PID and
creation time supplied by the caller.  A process handle is retained throughout
the run.  The script never stops, starts, injects into, or selects another
process.  Every state is recorded with QPC ticks, monitor/DPI data, the actual
client rectangle, and consecutive client screenshots.  The original window
placement is restored and read back before exit whenever the held identity is
still valid.

This collector does not launch a browser or a guest probe.  Use
stage2-display-summary.py with browser, guest, and clock evidence to decide
whether the SDL states overlapped an active browser and passed guest geometry
and pixel checks.
#>
[CmdletBinding()]
param(
    [int]$QemuPid = 0,
    [string]$ProcessCreationTimeUtc = '',
    [string]$Output = '',
    [string]$WindowTitle = '',
    [ValidateRange(2, 10)][int]$FramesPerState = 3,
    [ValidateRange(0, 5000)][int]$FrameIntervalMs = 250,
    [ValidateRange(0, 5000)][int]$SettleMs = 500,
    [ValidateRange(5, 600)][int]$TimeoutSeconds = 60
)

function Convert-Stage2UtcToFileTime {
    param([Parameter(Mandatory)][string]$Value)
    $parsed = [DateTimeOffset]::Parse(
        $Value,
        [Globalization.CultureInfo]::InvariantCulture,
        [Globalization.DateTimeStyles]::RoundtripKind)
    if ($Value -notmatch '(Z|[+]00:00)$' -or $parsed.Offset -ne [TimeSpan]::Zero) {
        throw 'ProcessCreationTimeUtc must contain an explicit UTC offset.'
    }
    return $parsed.UtcDateTime.ToFileTimeUtc()
}

function Invoke-Stage2Backend {
    param(
        [Parameter(Mandatory)]$Backend,
        [Parameter(Mandatory)][string]$Method,
        [object[]]$Arguments = @()
    )
    $property = $Backend.PSObject.Properties[$Method]
    if ($null -eq $property -or $property.Value -isnot [scriptblock]) {
        throw "Display backend does not provide $Method."
    }
    $values = @(& $property.Value @Arguments)
    if ($values.Count -ne 1) {
        throw "Display backend method $Method returned $($values.Count) values."
    }
    return $values[0]
}

function Test-Stage2DisplaySnapshot {
    param(
        [Parameter(Mandatory)]$Snapshot,
        [Parameter(Mandatory)][int]$TargetPid,
        [Parameter(Mandatory)][long]$CreationFileTimeUtc,
        [string]$ExpectedHandle, [string]$ExpectedTitle
    )
    $errors = [Collections.Generic.List[string]]::new()
    if ($null -eq $Snapshot) {
        return [pscustomobject]@{ valid = $false; errors = @('snapshot_missing') }
    }
    if ($Snapshot.window.title -cne $ExpectedTitle -or !$Snapshot.window.visible -or $Snapshot.window.minimized -or
        $Snapshot.process.imagePath -notmatch '[\\/]qemu-system-x86_64w?\.exe$' -or !$Snapshot.monitor.handle -or
        $Snapshot.showCmd -notin @(1,3) -or $Snapshot.dpi.window -le 0 -or $Snapshot.dpi.window -ne $Snapshot.dpi.monitorEffective -or
        $Snapshot.windowRect.width -le 0 -or $Snapshot.windowRect.height -le 0 -or $Snapshot.qpcBefore -le 0 -or
        $Snapshot.qpcBefore -gt $Snapshot.qpc -or $Snapshot.qpc -gt $Snapshot.qpcAfter) { $errors.Add('invalid_snapshot') }
    if ($Snapshot.identityVerified -ne $true) { $errors.Add('identity_not_verified') }
    if ($null -eq $Snapshot.process -or
        [int]$Snapshot.process.pid -ne $TargetPid -or
        [long]$Snapshot.process.creationFileTimeUtc -ne $CreationFileTimeUtc -or
        $Snapshot.process.alive -ne $true -or
        $Snapshot.process.identityMatches -ne $true) {
        $errors.Add('process_identity_mismatch')
    }
    if ($null -eq $Snapshot.window -or
        $Snapshot.window.class -ne 'SDL_app' -or
        [int]$Snapshot.window.pid -ne $TargetPid -or
        $Snapshot.window.sameKnownWindow -ne $true) {
        $errors.Add('window_identity_mismatch')
    }
    if ($ExpectedHandle -and $Snapshot.window.handle -ne $ExpectedHandle) {
        $errors.Add('window_handle_changed')
    }
    if ($null -eq $Snapshot.clientRect -or
        [int]$Snapshot.clientRect.width -le 0 -or
        [int]$Snapshot.clientRect.height -le 0) {
        $errors.Add('client_rectangle_invalid')
    }
    if ($null -eq $Snapshot.dpi -or $Snapshot.dpi.valid -ne $true) {
        $errors.Add('dpi_identity_invalid')
    }
    return [pscustomobject]@{
        valid = ($errors.Count -eq 0)
        errors = @($errors)
    }
}

function Test-Stage2PlacementEqual {
    param($Left, $Right)
    if ($null -eq $Left -or $null -eq $Right) { return $false }
    if ([int]$Left.showCmd -ne [int]$Right.showCmd) { return $false }
    foreach ($name in @('windowRect', 'clientRect')) {
        $a = $Left.$name
        $b = $Right.$name
        if ($null -eq $a -or $null -eq $b) { return $false }
        foreach ($key in @('x', 'y', 'width', 'height')) {
            if ([int]$a.$key -ne [int]$b.$key) { return $false }
        }
    }
    if ([int]$Left.dpi.window -ne [int]$Right.dpi.window) { return $false }
    if ([string]$Left.monitor.handle -ne [string]$Right.monitor.handle) { return $false }
    return $true
}

function Get-Stage2FileHash {
    param([Parameter(Mandatory)][string]$Path)
    return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant()
}

function Invoke-Stage2CaptureSeries {
    param(
        [Parameter(Mandatory)]$Backend,
        [Parameter(Mandatory)][string]$Label,
        [Parameter(Mandatory)][string]$FrameDirectory,
        [Parameter(Mandatory)][string]$FrameRelativeDirectory,
        [Parameter(Mandatory)][int]$Frames,
        [Parameter(Mandatory)][int]$IntervalMilliseconds,
        [Parameter(Mandatory)][int]$TargetPid,
        [Parameter(Mandatory)][long]$CreationFileTimeUtc,
        [Parameter(Mandatory)][string]$ExpectedHandle, [string]$ExpectedTitle, $State
    )
    $lost = $false
    $lastTick = $State.qpcAfter
    $capturedFrames = [Collections.Generic.List[object]]::new()
    $errors = [Collections.Generic.List[string]]::new()
    $null = Invoke-Stage2Backend -Backend $Backend -Method 'ResetCapture'
    for ($index = 0; $index -lt $Frames; $index++) {
        $before = Invoke-Stage2Backend -Backend $Backend -Method 'GetSnapshot' -Arguments @("$Label-frame-$index-before")
        $beforeCheck = Test-Stage2DisplaySnapshot -Snapshot $before -TargetPid $TargetPid -CreationFileTimeUtc $CreationFileTimeUtc -ExpectedHandle $ExpectedHandle -ExpectedTitle $ExpectedTitle
        if (-not $beforeCheck.valid) {
            $lost = $true
            $errors.Add("frame_${index}_before_identity")
            break
        }
        if (!(Test-Stage2PlacementEqual $State $before) -or $before.qpcBefore -lt $lastTick) { $errors.Add('state_changed'); break }
        $fileName = ('{0}-{1:D3}.png' -f $Label, ($index + 1))
        $path = Join-Path $FrameDirectory $fileName
        if (Test-Path -LiteralPath $path) {
            $errors.Add("frame_${index}_exists")
            break
        }
        $capture = Invoke-Stage2Backend -Backend $Backend -Method 'Capture' -Arguments @($path)
        $after = Invoke-Stage2Backend -Backend $Backend -Method 'GetSnapshot' -Arguments @("$Label-frame-$index-after")
        $afterCheck = Test-Stage2DisplaySnapshot -Snapshot $after -TargetPid $TargetPid -CreationFileTimeUtc $CreationFileTimeUtc -ExpectedHandle $ExpectedHandle -ExpectedTitle $ExpectedTitle
        $frameErrors = [Collections.Generic.List[string]]::new()
        if (!$afterCheck.valid) { $lost = $true; $frameErrors.Add('identity_after_capture') }
        if (!(Test-Stage2PlacementEqual $State $after) -or $after.qpcBefore -lt $before.qpcAfter) { $frameErrors.Add('state_changed') }
        $lastTick = $after.qpcAfter
        if ($null -eq $capture -or $capture.ok -ne $true) { $frameErrors.Add('capture_failed') }
        if ([int]$before.clientRect.width -ne [int]$after.clientRect.width -or
            [int]$before.clientRect.height -ne [int]$after.clientRect.height) {
            $frameErrors.Add('client_changed_during_capture')
        }
        if (-not (Test-Path -LiteralPath $path -PathType Leaf)) {
            $frameErrors.Add('screenshot_missing')
        }
        if ($null -ne $capture -and
            ([int]$capture.width -ne [int]$before.clientRect.width -or
             [int]$capture.height -ne [int]$before.clientRect.height)) {
            $frameErrors.Add('screenshot_size_mismatch')
        }
        if ($null -ne $capture -and
            (($capture.nonBlackFraction -is [bool]) -or
             [double]$capture.nonBlackFraction -lt 0.02 -or
             [int]$capture.uniqueColors -lt 4)) {
            $frameErrors.Add('screenshot_not_meaningful')
        }
        $fileHash = ''
        $fileBytes = 0
        if (Test-Path -LiteralPath $path -PathType Leaf) {
            $fileHash = Get-Stage2FileHash -Path $path
            $fileBytes = (Get-Item -LiteralPath $path).Length
        }
        $capturedFrames.Add([ordered]@{
            index = $index
            file = ($FrameRelativeDirectory.TrimEnd('/') + '/' + $fileName)
            sha256 = $fileHash
            bytes = $fileBytes
            qpcBefore = [long]$before.qpcBefore
            qpc = [long]$before.qpc
            qpcAfter = [long]$after.qpcAfter
            utc = [string]$before.utc
            width = $(if ($null -ne $capture) { [int]$capture.width } else { 0 })
            height = $(if ($null -ne $capture) { [int]$capture.height } else { 0 })
            clientWidth = [int]$before.clientRect.width
            clientHeight = [int]$before.clientRect.height
            nonBlackFraction = $(if ($null -ne $capture) { [double]$capture.nonBlackFraction } else { 0.0 })
            uniqueColors = $(if ($null -ne $capture) { [int]$capture.uniqueColors } else { 0 })
            hasPrevious = $(if ($null -ne $capture) { [bool]$capture.hasPrevious } else { $false })
            changedFractionFromPrevious = $(if ($null -ne $capture -and $capture.hasPrevious) { [double]$capture.changedFraction } else { $null })
            pixelHash = $(if ($null -ne $capture) { [string]$capture.pixelHash } else { '' })
            stableStartQpc = [long]$before.qpcAfter
            stableEndQpc = [long]$after.qpcBefore
            errors = @($frameErrors)
            valid = ($frameErrors.Count -eq 0)
        })
        if ($frameErrors.Count -ne 0) {
            foreach ($item in $frameErrors) { $errors.Add("frame_${index}_$item") }
        }
        if ($lost) { break }
        if ($IntervalMilliseconds -gt 0 -and $index + 1 -lt $Frames) {
            Start-Sleep -Milliseconds $IntervalMilliseconds
        }
    }
    $continuous = $capturedFrames.Count -ge 2
    for ($i=1; $i -lt $capturedFrames.Count; $i++) {
        if ([double]$capturedFrames[$i].changedFractionFromPrevious -lt 0.0005) { $continuous = $false }
    }
    if (-not $continuous) { $errors.Add('continuous_change_not_observed') }
    return [pscustomobject]@{
        valid = ($errors.Count -eq 0 -and $capturedFrames.Count -eq $Frames)
        identityLost = $lost
        continuousChangeObserved = $continuous
        frames = $capturedFrames.ToArray()
        errors = @($errors)
    }
}

function Get-Stage2DisplayRequiredNames {
    return @(
        'resize-960x540',
        'resize-1440x810',
        'maximize',
        'restore',
        'cross-monitor-dpi',
        'cross-monitor-restore',
        'restore-final'
    )
}

function Invoke-Stage2DisplaySession {
    param(
        [Parameter(Mandatory)]$Backend,
        [Parameter(Mandatory)][int]$TargetPid,
        [Parameter(Mandatory)][long]$CreationFileTimeUtc,
        [Parameter(Mandatory)][string]$OutputPath,
        [string]$ExpectedWindowTitle = '',
        [int]$Frames = 3,
        [int]$IntervalMilliseconds = 250,
        [int]$SettleMilliseconds = 500,
        [int]$BudgetSeconds = 60
    )
    if ($TargetPid -le 0 -or $CreationFileTimeUtc -le 0 -or [string]::IsNullOrWhiteSpace($ExpectedWindowTitle)) {
        throw 'Exact QEMU and SDL identities required.'
    }
    $outputFull = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutputPath)
    if (Test-Path -LiteralPath $outputFull) { throw 'Evidence output already exists.' }
    $frameDirectory = $outputFull + '.frames'
    if (Test-Path -LiteralPath $frameDirectory) { throw 'Screenshot directory already exists.' }
    $null = New-Item -ItemType Directory -Path $frameDirectory -ErrorAction Stop
    $deadline = [Diagnostics.Stopwatch]::StartNew()
    $fatal = [Collections.Generic.List[string]]::new()
    $scenarios = [Collections.Generic.List[object]]::new()
    $restoreScenario = $initial = $initialCapture = $null
    $mutated = $lost = $false
    try {
        $opened = Invoke-Stage2Backend $Backend Open @($TargetPid, $CreationFileTimeUtc, $ExpectedWindowTitle)
        if (!$opened.ok -or !$opened.window.handle -or $opened.window.title -cne $ExpectedWindowTitle -or
            $opened.qpc.frequencyHz -le 0 -or !$opened.qpc.bootId -or !$opened.qpc.host) {
            throw 'QEMU, SDL or QPC identity unavailable.'
        }
        $identity = @{ TargetPid=$TargetPid; CreationFileTimeUtc=$CreationFileTimeUtc
            ExpectedHandle=$opened.window.handle; ExpectedTitle=$ExpectedWindowTitle }
        $captureArgs = $identity.Clone()
        $captureArgs.Backend = $Backend
        $captureArgs.FrameDirectory = $frameDirectory
        $captureArgs.FrameRelativeDirectory = [IO.Path]::GetFileName($frameDirectory)
        $captureArgs.Frames = $Frames
        $captureArgs.IntervalMilliseconds = $IntervalMilliseconds
        $initial = Invoke-Stage2Backend $Backend GetSnapshot @('initial')
        if (!(Test-Stage2DisplaySnapshot @identity -Snapshot $initial).valid) { throw 'Invalid initial SDL snapshot.' }
        try {
            $initialCapture = Invoke-Stage2CaptureSeries @captureArgs -Label initial -State $initial
            if (!$initialCapture.valid) { throw 'Invalid initial capture.' }
            $previous = $initialCapture.frames[-1].qpcAfter
            foreach ($name in Get-Stage2DisplayRequiredNames) {
                if ($deadline.Elapsed.TotalSeconds -ge $BudgetSeconds) { throw 'Display budget expired.' }
                $before = Invoke-Stage2Backend $Backend GetSnapshot @("$name-before")
                if (!(Test-Stage2DisplaySnapshot @identity -Snapshot $before).valid) {
                    $lost = $true
                    throw 'Target identity lost before action.'
                }
                if ($before.qpcBefore -lt $previous) { throw 'Regressed QPC.' }
                $mutated = $true
                $errors = [Collections.Generic.List[string]]::new()
                $plan = $width = $height = $null
                if ($name -match '^resize-([0-9]+)x([0-9]+)$') {
                    $width = [int]$Matches[1]
                    $height = [int]$Matches[2]
                    $action = Invoke-Stage2Backend $Backend ResizeClient @($width,$height)
                } elseif ($name -eq 'maximize') {
                    $action = Invoke-Stage2Backend $Backend Maximize
                } elseif ($name -eq 'cross-monitor-dpi') {
                    $plan = Invoke-Stage2Backend $Backend PlanCrossMonitorDpi
                    if (!$plan.available) {
                        $errors.Add('mixed_dpi_monitor_unavailable')
                        $action = @{ok=$false; error=$plan.reason}
                    } else {
                        $action = Invoke-Stage2Backend $Backend MoveToMonitor @($plan.targetHandleValue)
                    }
                } else {
                    $action = Invoke-Stage2Backend $Backend RestoreOriginal
                }
                if (!$action.ok) { $errors.Add('action_failed') }
                if ($SettleMilliseconds) { Start-Sleep -Milliseconds $SettleMilliseconds }
                $after = Invoke-Stage2Backend $Backend GetSnapshot @($name)
                $check = Test-Stage2DisplaySnapshot @identity -Snapshot $after
                if (!$check.valid) { $lost = $true; throw "identity_lost_during_$name" }
                if ($width -and ($after.clientRect.width -ne $width -or $after.clientRect.height -ne $height -or $after.showCmd -ne 1)) {
                    $errors.Add('requested_client_size_not_reached')
                } elseif ($name -eq 'maximize' -and $after.showCmd -ne 3) {
                    $errors.Add('not_maximized')
                } elseif ($name -like '*restore*' -and !(Test-Stage2PlacementEqual $initial $after)) {
                    $errors.Add('restore_readback_mismatch')
                } elseif ($plan -and ($after.monitor.handle -eq $before.monitor.handle -or
                    $after.monitor.handle -ne $plan.target.handle -or $after.dpi.window -eq $before.dpi.window -or
                    $after.dpi.window -ne $plan.target.effectiveDpi)) {
                    $errors.Add('dpi_transition_unverified')
                }
                $captures = Invoke-Stage2CaptureSeries @captureArgs -Label $name -State $after
                if (!$captures.valid) { $errors.Add('invalid_capture_series') }
                $end = Invoke-Stage2Backend $Backend GetSnapshot @("$name-end")
                $lost = !(Test-Stage2DisplaySnapshot @identity -Snapshot $end).valid -or $captures.identityLost
                if ($lost -or !(Test-Stage2PlacementEqual $after $end)) { $errors.Add('unstable_window') }
                if ($after.qpcBefore -lt $before.qpcAfter -or $end.qpcBefore -le $after.qpcAfter -or
                    ($captures.frames.Count -and $end.qpcBefore -lt $captures.frames[-1].qpcAfter)) { $errors.Add('invalid_qpc') }
                $previous = $end.qpcAfter
                $row = [ordered]@{ name=$name; requestedWidth=$width; requestedHeight=$height; beforeQpc=$before.qpcAfter
                    action=$action; plan=$plan; after=$after; end=$end; stableStartQpc=$after.qpcAfter; stableEndQpc=$end.qpcBefore
                    captures=$captures; errors=$errors.ToArray(); verified=($errors.Count -eq 0) }
                $scenarios.Add($row)
                if (!$row.verified) { $fatal.Add("unverified_$name") }
                if ($name -eq 'restore-final') { $restoreScenario = $row }
                if ($lost) { throw 'Target identity lost during capture.' }
            }
        } catch { $fatal.Add($_.Exception.Message) }
        if ($deadline.Elapsed.TotalSeconds -ge $BudgetSeconds) { $fatal.Add('timeout') }
        if ($mutated -and !$lost -and !$restoreScenario.verified) {
            try {
                $last = Invoke-Stage2Backend $Backend GetSnapshot @('cleanup-before')
                if (!(Test-Stage2DisplaySnapshot @identity -Snapshot $last).valid) { throw 'Unsafe to restore.' }
                $cleanup = Invoke-Stage2Backend $Backend RestoreOriginal
                if ($SettleMilliseconds) { Start-Sleep -Milliseconds $SettleMilliseconds }
                $last = Invoke-Stage2Backend $Backend GetSnapshot @('cleanup-after')
                $restoreScenario = @{action=$cleanup; after=$last; verified=($cleanup.ok -and
                    (Test-Stage2DisplaySnapshot @identity -Snapshot $last).valid -and (Test-Stage2PlacementEqual $initial $last))}
                if (!$restoreScenario.verified) { $fatal.Add('cleanup_readback_failed') }
            } catch { $fatal.Add($_.Exception.Message) }
        }
        return [ordered]@{
            schema=1; kind='stage2-display'; simulation=($Backend.simulation -isnot [bool] -or $Backend.simulation)
            ok=($fatal.Count -eq 0 -and $restoreScenario.verified); qpc=$opened.qpc
            target=@{pid=$TargetPid; creationFileTimeUtc=$CreationFileTimeUtc; window=$opened.window}
            settings=@{framesPerState=$Frames; frameIntervalMs=$IntervalMilliseconds; settleMs=$SettleMilliseconds; timeoutSeconds=$BudgetSeconds}
            initial=$initial; initialCapture=$initialCapture; scenarios=$scenarios.ToArray()
            restore=$restoreScenario; failures=$fatal.ToArray()
        }
    } finally { $null = Invoke-Stage2Backend $Backend Close }
}

function New-Stage2Win32DisplayBackend {
    Add-Type -AssemblyName System.Drawing
    $source = @'
using System;
using System.Collections.Generic;
using System.Drawing;
using System.Drawing.Imaging;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Text;

public static class Stage2DisplayNative
{
    private const uint PROCESS_QUERY_LIMITED_INFORMATION = 0x1000;
    private const uint WAIT_TIMEOUT = 0x102;
    private const uint SWP_NOZORDER = 0x0004;
    private const uint SWP_NOACTIVATE = 0x0010;
    private const int GWL_STYLE = -16;
    private const int GWL_EXSTYLE = -20;
    private const uint MONITOR_DEFAULTTONEAREST = 2;
    private const int SW_MAXIMIZE = 3;
    private const int SW_RESTORE = 9;
    private const uint PW_RENDERFULLCONTENT = 2;
    private const uint PW_CLIENTONLY = 1;

    [StructLayout(LayoutKind.Sequential)]
    private struct FILETIME { public uint low; public uint high; }
    [StructLayout(LayoutKind.Sequential)]
    private struct POINT { public int x; public int y; }
    [StructLayout(LayoutKind.Sequential)]
    private struct RECT { public int left; public int top; public int right; public int bottom; }
    [StructLayout(LayoutKind.Sequential)]
    private struct WINDOWPLACEMENT
    {
        public int length;
        public int flags;
        public int showCmd;
        public POINT minPosition;
        public POINT maxPosition;
        public RECT normalPosition;
    }
    [StructLayout(LayoutKind.Sequential)]
    private struct MONITORINFO
    {
        public int cbSize;
        public RECT monitor;
        public RECT work;
        public uint flags;
    }
    [StructLayout(LayoutKind.Sequential)]
    private struct BOOT_ENVIRONMENT
    {
        [MarshalAs(UnmanagedType.ByValArray, SizeConst = 16)]
        public byte[] identifier;
        public uint firmwareType;
        public ulong bootFlags;
    }

    private delegate bool EnumWindowsProc(IntPtr hwnd, IntPtr lParam);
    private delegate bool EnumMonitorsProc(IntPtr monitor, IntPtr hdc, IntPtr rect, IntPtr data);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern IntPtr OpenProcess(uint access, bool inherit, uint pid);
    [DllImport("kernel32.dll")]
    private static extern bool CloseHandle(IntPtr handle);
    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool GetProcessTimes(IntPtr process, out FILETIME creation, out FILETIME exit, out FILETIME kernel, out FILETIME user);
    [DllImport("kernel32.dll")]
    private static extern uint WaitForSingleObject(IntPtr handle, uint milliseconds);
    [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
    private static extern bool QueryFullProcessImageNameW(IntPtr process, uint flags, StringBuilder path, ref uint size);
    [DllImport("kernel32.dll")]
    private static extern bool QueryPerformanceCounter(out long value);
    [DllImport("kernel32.dll")]
    private static extern bool QueryPerformanceFrequency(out long value);
    [DllImport("ntdll.dll")]
    private static extern int NtQuerySystemInformation(uint informationClass, IntPtr information, uint length, out uint returned);
    [DllImport("user32.dll")]
    private static extern bool EnumWindows(EnumWindowsProc callback, IntPtr lParam);
    [DllImport("user32.dll")]
    private static extern uint GetWindowThreadProcessId(IntPtr hwnd, out uint pid);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern int GetClassNameW(IntPtr hwnd, StringBuilder name, int count);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern int GetWindowTextW(IntPtr hwnd, StringBuilder text, int count);
    [DllImport("user32.dll")]
    private static extern bool IsWindow(IntPtr hwnd);
    [DllImport("user32.dll")]
    private static extern bool IsWindowVisible(IntPtr hwnd);
    [DllImport("user32.dll")]
    private static extern bool IsIconic(IntPtr hwnd);
    [DllImport("user32.dll")]
    private static extern bool IsZoomed(IntPtr hwnd);
    [DllImport("user32.dll")]
    private static extern bool GetWindowRect(IntPtr hwnd, out RECT rect);
    [DllImport("user32.dll")]
    private static extern bool GetClientRect(IntPtr hwnd, out RECT rect);
    [DllImport("user32.dll")]
    private static extern bool ClientToScreen(IntPtr hwnd, ref POINT point);
    [DllImport("user32.dll", EntryPoint = "GetWindowLongPtrW")]
    private static extern IntPtr GetWindowLongPtr(IntPtr hwnd, int index);
    [DllImport("user32.dll", SetLastError = true)]
    private static extern bool AdjustWindowRectExForDpi(ref RECT rect, uint style, bool menu, uint exStyle, uint dpi);
    [DllImport("user32.dll", SetLastError = true)]
    private static extern bool SetWindowPos(IntPtr hwnd, IntPtr insertAfter, int x, int y, int width, int height, uint flags);
    [DllImport("user32.dll")]
    private static extern bool ShowWindow(IntPtr hwnd, int command);
    [DllImport("user32.dll", SetLastError = true)]
    private static extern bool GetWindowPlacement(IntPtr hwnd, ref WINDOWPLACEMENT placement);
    [DllImport("user32.dll", SetLastError = true)]
    private static extern bool SetWindowPlacement(IntPtr hwnd, ref WINDOWPLACEMENT placement);
    [DllImport("user32.dll")]
    private static extern IntPtr MonitorFromWindow(IntPtr hwnd, uint flags);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern bool GetMonitorInfoW(IntPtr monitor, ref MONITORINFO info);
    [DllImport("user32.dll")]
    private static extern bool EnumDisplayMonitors(IntPtr hdc, IntPtr clip, EnumMonitorsProc callback, IntPtr data);
    [DllImport("user32.dll")]
    private static extern uint GetDpiForWindow(IntPtr hwnd);
    [DllImport("shcore.dll")]
    private static extern int GetDpiForMonitor(IntPtr monitor, int dpiType, out uint dpiX, out uint dpiY);
    [DllImport("user32.dll", SetLastError = true)]
    private static extern IntPtr SetThreadDpiAwarenessContext(IntPtr context);
    [DllImport("user32.dll")]
    private static extern IntPtr GetThreadDpiAwarenessContext();
    [DllImport("user32.dll")]
    private static extern int GetAwarenessFromDpiAwarenessContext(IntPtr context);
    [DllImport("user32.dll")]
    private static extern bool PrintWindow(IntPtr hwnd, IntPtr hdc, uint flags);

    private static IntPtr processHandle = IntPtr.Zero;
    private static IntPtr windowHandle = IntPtr.Zero;
    private static IntPtr oldContext;
    private static int expectedPid;
    private static string windowTitle;
    private static long expectedCreation = 0;
    private static string expectedClass = "SDL_app";
    private static bool hasOriginal = false;
    private static WINDOWPLACEMENT originalPlacement;
    private static bool perMonitorAwareness = false;
    private static byte[] previousPixels;
    private static int previousWidth;
    private static int previousHeight;

    public class qpcInfo
    {
        public string kind { get; set; }
        public string host { get; set; }
        public string bootId { get; set; }
        public long frequencyHz { get; set; }
    }
    public class processInfo
    {
        public int pid { get; set; }
        public long creationFileTimeUtc { get; set; }
        public string creationTimeUtc { get; set; }
        public bool alive { get; set; }
        public bool identityMatches { get; set; }
        public string imagePath { get; set; }
    }
    public class windowInfo
    {
        public string handle { get; set; }
        public int pid { get; set; }
        public string @class { get; set; }
        public string title { get; set; }
        public bool visible { get; set; }
        public bool minimized { get; set; }
        public bool sameKnownWindow { get; set; }
    }
    public class rectInfo
    {
        public int x { get; set; }
        public int y { get; set; }
        public int width { get; set; }
        public int height { get; set; }
    }
    public class dpiInfo
    {
        public int window { get; set; }
        public int monitorEffective { get; set; }
        public bool awarenessPerMonitor { get; set; }
        public bool valid { get; set; }
        public string error { get; set; }
    }
    public class monitorInfo
    {
        public string handle { get; set; }
        public long handleValue { get; set; }
        public string device { get; set; }
        public int x { get; set; }
        public int y { get; set; }
        public int width { get; set; }
        public int height { get; set; }
        public int workX { get; set; }
        public int workY { get; set; }
        public int workWidth { get; set; }
        public int workHeight { get; set; }
        public int effectiveDpi { get; set; }
    }
    public class snapshot
    {
        public string label { get; set; }
        public long qpcBefore { get; set; }
        public long qpc { get; set; }
        public long qpcAfter { get; set; }
        public string utc { get; set; }
        public bool identityVerified { get; set; }
        public processInfo process { get; set; }
        public windowInfo window { get; set; }
        public rectInfo windowRect { get; set; }
        public rectInfo clientRect { get; set; }
        public int showCmd { get; set; }
        public dpiInfo dpi { get; set; }
        public monitorInfo monitor { get; set; }
        public string[] errors { get; set; }
    }
    public class openResult
    {
        public bool ok { get; set; }
        public qpcInfo qpc { get; set; }
        public processInfo process { get; set; }
        public windowInfo window { get; set; }
        public string[] errors { get; set; }
    }
    public class actionInfo
    {
        public bool ok { get; set; }
        public string error { get; set; }
    }
    public class monitorList
    {
        public monitorInfo[] monitors { get; set; }
        public string currentMonitorHandle { get; set; }
    }
    public class monitorPlan
    {
        public bool available { get; set; }
        public long targetHandleValue { get; set; }
        public monitorInfo target { get; set; }
        public string reason { get; set; }
    }
    public class captureInfo
    {
        public bool ok { get; set; }
        public int width { get; set; }
        public int height { get; set; }
        public double nonBlackFraction { get; set; }
        public int uniqueColors { get; set; }
        public bool hasPrevious { get; set; }
        public double changedFraction { get; set; }
        public string pixelHash { get; set; }
        public string error { get; set; }
    }

    private static long FileTime(FILETIME value)
    {
        return ((long)value.high << 32) | value.low;
    }
    private static string Hex(IntPtr value)
    {
        return "0x" + value.ToInt64().ToString("X");
    }
    private static string ClassName(IntPtr hwnd)
    {
        StringBuilder builder = new StringBuilder(256);
        return GetClassNameW(hwnd, builder, builder.Capacity) > 0 ? builder.ToString() : "";
    }
    private static string Title(IntPtr hwnd)
    {
        StringBuilder builder = new StringBuilder(2048);
        return GetWindowTextW(hwnd, builder, builder.Capacity) > 0 ? builder.ToString() : "";
    }
    private static bool IsAlive(IntPtr handle)
    {
        return WaitForSingleObject(handle, 0) == WAIT_TIMEOUT;
    }
    private static processInfo ReadProcess()
    {
        processInfo info = new processInfo();
        if (processHandle == IntPtr.Zero)
        {
            info.alive = false;
            info.identityMatches = false;
            return info;
        }
        FILETIME creation, exit, kernel, user;
        bool times = GetProcessTimes(processHandle, out creation, out exit, out kernel, out user);
        long creationValue = times ? FileTime(creation) : 0;
        bool alive = IsAlive(processHandle);
        info.pid = expectedPid;
        info.creationFileTimeUtc = creationValue;
        try
        {
            info.creationTimeUtc = creationValue > 0 ? DateTime.FromFileTimeUtc(creationValue).ToString("o") : "";
        }
        catch
        {
            info.creationTimeUtc = "";
        }
        info.alive = alive;
        info.identityMatches = alive && times && creationValue == expectedCreation;
        StringBuilder path = new StringBuilder(1024);
        uint length = (uint)path.Capacity;
        info.imagePath = QueryFullProcessImageNameW(processHandle, 0, path, ref length) ? path.ToString() : "";
        return info;
    }
    private static bool VerifyIdentity()
    {
        if (processHandle == IntPtr.Zero || windowHandle == IntPtr.Zero) return false;
        processInfo process = ReadProcess();
        if (!process.alive || !process.identityMatches || !IsWindow(windowHandle)) return false;
        uint pid;
        GetWindowThreadProcessId(windowHandle, out pid);
        return ClassName(windowHandle) == expectedClass &&
            pid == expectedPid && Title(windowHandle) == windowTitle &&
            IsWindowVisible(windowHandle) && !IsIconic(windowHandle) &&
            System.Text.RegularExpressions.Regex.IsMatch(process.imagePath, @"(?i)[\\/]qemu-system-x86_64w?\.exe$");
    }
    private static windowInfo ReadWindow()
    {
        windowInfo info = new windowInfo();
        info.handle = Hex(windowHandle);
        uint pid;
        GetWindowThreadProcessId(windowHandle, out pid);
        info.pid = (int)pid;
        info.@class = ClassName(windowHandle);
        info.title = Title(windowHandle);
        info.visible = IsWindowVisible(windowHandle);
        info.minimized = IsIconic(windowHandle);
        info.sameKnownWindow = IsWindow(windowHandle) && info.@class == expectedClass && VerifyIdentity();
        return info;
    }
    private static monitorInfo ReadMonitor(IntPtr monitor)
    {
        monitorInfo info = new monitorInfo();
        info.handle = Hex(monitor);
        info.handleValue = monitor.ToInt64();
        MONITORINFO mi = new MONITORINFO();
        mi.cbSize = Marshal.SizeOf(typeof(MONITORINFO));
        if (monitor != IntPtr.Zero && GetMonitorInfoW(monitor, ref mi))
        {
            info.device = "";
            info.x = mi.monitor.left;
            info.y = mi.monitor.top;
            info.width = mi.monitor.right - mi.monitor.left;
            info.height = mi.monitor.bottom - mi.monitor.top;
            info.workX = mi.work.left;
            info.workY = mi.work.top;
            info.workWidth = mi.work.right - mi.work.left;
            info.workHeight = mi.work.bottom - mi.work.top;
        }
        uint dx, dy;
        if (monitor != IntPtr.Zero && GetDpiForMonitor(monitor, 0, out dx, out dy) == 0)
        {
            info.effectiveDpi = (int)dx;
        }
        return info;
    }
    private static dpiInfo ReadDpi(IntPtr monitor)
    {
        dpiInfo info = new dpiInfo();
        info.window = (int)GetDpiForWindow(windowHandle);
        uint dx = 0, dy = 0;
        if (monitor != IntPtr.Zero && GetDpiForMonitor(monitor, 0, out dx, out dy) == 0)
        {
            info.monitorEffective = (int)dx;
        }
        info.awarenessPerMonitor = perMonitorAwareness;
        info.valid = info.window > 0 && info.monitorEffective > 0 && info.awarenessPerMonitor;
        info.error = info.valid ? "" : "per-monitor DPI awareness or DPI query unavailable";
        return info;
    }
    private static qpcInfo ReadQpc()
    {
        qpcInfo info = new qpcInfo();
        info.kind = "qpc";
        info.host = Environment.MachineName;
        long frequency;
        if (!QueryPerformanceFrequency(out frequency) || frequency <= 0)
        {
            throw new InvalidOperationException("QueryPerformanceFrequency failed");
        }
        info.frequencyHz = frequency;
        BOOT_ENVIRONMENT boot = new BOOT_ENVIRONMENT();
        boot.identifier = new byte[16];
        int size = Marshal.SizeOf(typeof(BOOT_ENVIRONMENT));
        IntPtr buffer = Marshal.AllocHGlobal(size);
        try
        {
            Marshal.StructureToPtr(boot, buffer, false);
            uint returned;
            int status = NtQuerySystemInformation(90, buffer, (uint)size, out returned);
            if (status < 0)
            {
                throw new InvalidOperationException("NtQuerySystemInformation(boot) failed: " + status);
            }
            boot = (BOOT_ENVIRONMENT)Marshal.PtrToStructure(buffer, typeof(BOOT_ENVIRONMENT));
        }
        finally
        {
            Marshal.FreeHGlobal(buffer);
        }
        info.bootId = new Guid(boot.identifier).ToString();
        return info;
    }
    private static long Now()
    {
        long value;
        if (!QueryPerformanceCounter(out value)) throw new InvalidOperationException("QueryPerformanceCounter failed");
        return value;
    }

    public static openResult Open(int pid, long creationFileTimeUtc, string expectedTitle)
    {
        Close();
        openResult result = new openResult();
        List<string> errors = new List<string>();
        try
        {
            result.qpc = ReadQpc();
            IntPtr candidateProcess = OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION | 0x00100000, false, (uint)pid);
            if (candidateProcess == IntPtr.Zero)
            {
                errors.Add("OpenProcess failed");
                result.ok = false;
                result.errors = errors.ToArray();
                return result;
            }
            FILETIME creation, exit, kernel, user;
            if (!GetProcessTimes(candidateProcess, out creation, out exit, out kernel, out user) ||
                FileTime(creation) != creationFileTimeUtc || !IsAlive(candidateProcess))
            {
                CloseHandle(candidateProcess);
                errors.Add("process identity mismatch");
                result.ok = false;
                result.errors = errors.ToArray();
                return result;
            }
            List<IntPtr> matches = new List<IntPtr>();
            bool enumerated = EnumWindows(delegate(IntPtr hwnd, IntPtr lParam)
            {
                uint ownerPid;
                GetWindowThreadProcessId(hwnd, out ownerPid);
                if ((int)ownerPid != pid || ClassName(hwnd) != "SDL_app") return true;
                string title = Title(hwnd);
                if (!String.IsNullOrEmpty(expectedTitle) && title != expectedTitle) return true;
                matches.Add(hwnd);
                return true;
            }, IntPtr.Zero);
            if (!enumerated || matches.Count != 1)
            {
                CloseHandle(candidateProcess);
                errors.Add("expected exactly one matching SDL window, found " + matches.Count);
                result.ok = false;
                result.errors = errors.ToArray();
                return result;
            }
            processHandle = candidateProcess;
            windowHandle = matches[0];
            expectedCreation = creationFileTimeUtc;
            expectedPid = pid;
            windowTitle = expectedTitle;
            oldContext = SetThreadDpiAwarenessContext(new IntPtr(-4));
            WINDOWPLACEMENT placement = new WINDOWPLACEMENT();
            placement.length = Marshal.SizeOf(typeof(WINDOWPLACEMENT));
            if (!GetWindowPlacement(windowHandle, ref placement))
            {
                Close();
                errors.Add("GetWindowPlacement failed");
                result.ok = false;
                result.errors = errors.ToArray();
                return result;
            }
            originalPlacement = placement;
            hasOriginal = true;
            int awareness = GetAwarenessFromDpiAwarenessContext(GetThreadDpiAwarenessContext());
            perMonitorAwareness = awareness == 2;
            if (!VerifyIdentity())
            {
                Close();
                errors.Add("window identity changed during open");
                result.ok = false;
                result.errors = errors.ToArray();
                return result;
            }
            result.process = ReadProcess();
            result.process.pid = pid;
            result.window = ReadWindow();
            result.ok = true;
            result.errors = new string[0];
            return result;
        }
        catch (Exception error)
        {
            Close();
            errors.Add(error.Message);
            result.ok = false;
            result.errors = errors.ToArray();
            return result;
        }
    }

    public static snapshot Snapshot(string label)
    {
        snapshot result = new snapshot();
        result.label = label ?? "";
        result.qpcBefore = Now();
        result.utc = DateTime.UtcNow.ToString("o");
        List<string> errors = new List<string>();
        bool verified = VerifyIdentity();
        result.identityVerified = verified;
        result.process = ReadProcess();
        result.window = ReadWindow();

        if (!verified) errors.Add("process or SDL window identity changed");
        RECT windowRect;
        if (GetWindowRect(windowHandle, out windowRect))
        {
            result.windowRect = new rectInfo { x = windowRect.left, y = windowRect.top,
                width = windowRect.right - windowRect.left, height = windowRect.bottom - windowRect.top };
        }
        else
        {
            result.windowRect = new rectInfo();
            errors.Add("GetWindowRect failed");
        }
        RECT clientRect;
        POINT origin = new POINT();
        if (GetClientRect(windowHandle, out clientRect) && ClientToScreen(windowHandle, ref origin))
        {
            result.clientRect = new rectInfo { x = origin.x, y = origin.y,
                width = clientRect.right - clientRect.left, height = clientRect.bottom - clientRect.top };
        }
        else
        {
            result.clientRect = new rectInfo();
            errors.Add("client rectangle query failed");
        }
        WINDOWPLACEMENT placement = new WINDOWPLACEMENT();
        placement.length = Marshal.SizeOf(typeof(WINDOWPLACEMENT));
        result.showCmd = GetWindowPlacement(windowHandle, ref placement) ? placement.showCmd : 0;
        IntPtr monitor = MonitorFromWindow(windowHandle, MONITOR_DEFAULTTONEAREST);
        result.monitor = ReadMonitor(monitor);
        result.dpi = ReadDpi(monitor);
        if (!result.dpi.valid) errors.Add(result.dpi.error);
        result.qpc = Now();
        result.qpcAfter = Now();
        result.errors = errors.ToArray();
        return result;
    }

    public static actionInfo ResizeClient(int width, int height)
    {
        actionInfo result = new actionInfo();
        if (width <= 0 || height <= 0 || !VerifyIdentity())
        {
            result.error = "invalid size or window identity";
            return result;
        }
        if (IsZoomed(windowHandle)) ShowWindow(windowHandle, SW_RESTORE);
        RECT rect = new RECT { left = 0, top = 0, right = width, bottom = height };
        uint style = (uint)GetWindowLongPtr(windowHandle, (int)GWL_STYLE).ToInt64();
        uint exStyle = (uint)GetWindowLongPtr(windowHandle, (int)GWL_EXSTYLE).ToInt64();
        int dpi = (int)GetDpiForWindow(windowHandle);
        if (dpi <= 0 || !AdjustWindowRectExForDpi(ref rect, style, false, exStyle, (uint)dpi))
        {
            result.error = "AdjustWindowRectExForDpi failed";
            return result;
        }
        RECT current;
        if (!GetWindowRect(windowHandle, out current) || !VerifyIdentity()) return result;
        if (!SetWindowPos(windowHandle, IntPtr.Zero, current.left, current.top,
            rect.right - rect.left, rect.bottom - rect.top, SWP_NOZORDER | SWP_NOACTIVATE))
        {
            result.error = "SetWindowPos failed";
            return result;
        }
        result.ok = true;
        result.error = "";
        return result;
    }

    public static actionInfo Maximize()
    {
        actionInfo result = new actionInfo();
        if (!VerifyIdentity())
        {
            result.error = "window identity changed";
            return result;
        }
        ShowWindow(windowHandle, SW_MAXIMIZE);
        result.ok = IsZoomed(windowHandle);
        result.error = result.ok ? "" : "ShowWindow(SW_MAXIMIZE) did not maximize";
        return result;
    }

    public static actionInfo RestoreOriginal()
    {
        actionInfo result = new actionInfo();
        if (!hasOriginal || !VerifyIdentity())
        {
            result.error = "original placement unavailable or identity changed";
            return result;
        }
        WINDOWPLACEMENT placement = originalPlacement;
        result.ok = SetWindowPlacement(windowHandle, ref placement);
        result.error = result.ok ? "" : "SetWindowPlacement failed";
        return result;
    }

    public static monitorList ListMonitors()
    {
        monitorList result = new monitorList();
        List<monitorInfo> monitors = new List<monitorInfo>();
        EnumDisplayMonitors(IntPtr.Zero, IntPtr.Zero, delegate(IntPtr monitor, IntPtr hdc, IntPtr rect, IntPtr data)
        {
            monitors.Add(ReadMonitor(monitor));
            return true;
        }, IntPtr.Zero);
        IntPtr current = MonitorFromWindow(windowHandle, MONITOR_DEFAULTTONEAREST);
        result.monitors = monitors.ToArray();
        result.currentMonitorHandle = Hex(current);
        return result;
    }

    public static monitorPlan PlanCrossMonitorDpi()
    {
        monitorPlan result = new monitorPlan();
        if (!VerifyIdentity())
        {
            result.reason = "window identity changed";
            return result;
        }
        IntPtr current = MonitorFromWindow(windowHandle, MONITOR_DEFAULTTONEAREST);
        monitorInfo currentInfo = ReadMonitor(current);
        monitorList list = ListMonitors();
        for (int index = 0; index < list.monitors.Length; index++)
        {
            monitorInfo candidate = list.monitors[index];
            if (candidate.handleValue == current.ToInt64()) continue;
            if (candidate.effectiveDpi > 0 && candidate.effectiveDpi != currentInfo.effectiveDpi)
            {
                result.available = true;
                result.targetHandleValue = candidate.handleValue;
                result.target = candidate;
                result.reason = "";
                return result;
            }
        }
        result.reason = "no second monitor with a different effective DPI";
        return result;
    }

    public static actionInfo MoveToMonitor(long targetHandleValue)
    {
        actionInfo result = new actionInfo();
        if (!VerifyIdentity())
        {
            result.error = "window identity changed";
            return result;
        }
        IntPtr target = new IntPtr(targetHandleValue);
        monitorInfo info = ReadMonitor(target);
        if (info.handleValue == 0 || info.workWidth <= 0 || info.workHeight <= 0)
        {
            result.error = "target monitor unavailable";
            return result;
        }
        if (IsZoomed(windowHandle)) ShowWindow(windowHandle, SW_RESTORE);
        RECT current;
        if (!GetWindowRect(windowHandle, out current))
        {
            result.error = "GetWindowRect failed";
            return result;
        }
        int width = current.right - current.left;
        int height = current.bottom - current.top;
        int x = info.workX + Math.Max(0, (info.workWidth - width) / 2);
        int y = info.workY + Math.Max(0, (info.workHeight - height) / 2);
        result.ok = VerifyIdentity() && SetWindowPos(windowHandle, IntPtr.Zero, x, y, 0, 0, SWP_NOZORDER | SWP_NOACTIVATE | 0x0001);
        result.error = result.ok ? "" : "SetWindowPos move failed";
        return result;
    }

    public static void ResetCaptureComparison()
    {
        previousPixels = null;
        previousWidth = 0;
        previousHeight = 0;
    }

    public static captureInfo Capture(string path)
    {
        captureInfo result = new captureInfo();
        if (!VerifyIdentity())
        {
            result.error = "window identity changed";
            return result;
        }
        RECT rect;
        if (!GetClientRect(windowHandle, out rect))
        {
            result.error = "GetClientRect failed";
            return result;
        }
        int width = rect.right - rect.left;
        int height = rect.bottom - rect.top;
        if (width <= 0 || height <= 0)
        {
            result.error = "empty client area";
            return result;
        }
        using (Bitmap bitmap = new Bitmap(width, height, PixelFormat.Format32bppRgb))
        using (Graphics graphics = Graphics.FromImage(bitmap))
        {
            IntPtr hdc = graphics.GetHdc();
            bool printed;
            try
            {
                printed = PrintWindow(windowHandle, hdc, PW_CLIENTONLY | PW_RENDERFULLCONTENT);
            }
            finally
            {
                graphics.ReleaseHdc(hdc);
            }
            if (!printed)
            {
                result.error = "PrintWindow failed";
                return result;
            }
            BitmapData data = bitmap.LockBits(new Rectangle(0, 0, width, height), ImageLockMode.ReadOnly, PixelFormat.Format32bppRgb);
            byte[] pixels = new byte[width * height * 4];
            try
            {
                for (int row = 0; row < height; row++)
                {
                    Marshal.Copy(IntPtr.Add(data.Scan0, row * data.Stride), pixels, row * width * 4, width * 4);
                }
            }
            finally
            {
                bitmap.UnlockBits(data);
            }
            long nonBlack = 0;
            HashSet<int> colors = new HashSet<int>();
            for (int offset = 0; offset < pixels.Length; offset += 4)
            {
                byte b = pixels[offset];
                byte g = pixels[offset + 1];
                byte r = pixels[offset + 2];
                if (Math.Max(r, Math.Max(g, b)) > 8) nonBlack++;
                int quantized = ((r >> 3) << 10) | ((g >> 3) << 5) | (b >> 3);
                if (colors.Count < 65536) colors.Add(quantized);
            }
            double changed = 0;
            if (previousPixels != null && previousWidth == width && previousHeight == height)
            {
                long changedPixels = 0;
                for (int offset = 0; offset < pixels.Length; offset += 4)
                {
                    int delta = Math.Abs(pixels[offset] - previousPixels[offset]) +
                        Math.Abs(pixels[offset + 1] - previousPixels[offset + 1]) +
                        Math.Abs(pixels[offset + 2] - previousPixels[offset + 2]);
                    if (delta >= 24) changedPixels++;
                }
                changed = (double)changedPixels / (width * height);
                result.hasPrevious = true;
            }
            using (SHA256 sha = SHA256.Create())
            {
                result.pixelHash = BitConverter.ToString(sha.ComputeHash(pixels)).Replace("-", "").ToLowerInvariant();
            }
            using (var file = new System.IO.FileStream(path, System.IO.FileMode.CreateNew, System.IO.FileAccess.Write, System.IO.FileShare.None))
                bitmap.Save(file, ImageFormat.Png);
            result.ok = true;
            result.width = width;
            result.height = height;
            result.nonBlackFraction = (double)nonBlack / (width * height);
            result.uniqueColors = colors.Count;
            result.changedFraction = changed;
            result.error = "";
            previousPixels = pixels;
            previousWidth = width;
            previousHeight = height;
            return result;
        }
    }

    public static void Close()
    {
        if (processHandle != IntPtr.Zero)
        {
            CloseHandle(processHandle);
            processHandle = IntPtr.Zero;
        }
        if (oldContext != IntPtr.Zero) SetThreadDpiAwarenessContext(oldContext);
        oldContext = IntPtr.Zero;
        windowHandle = IntPtr.Zero;
        expectedCreation = 0;
        hasOriginal = false;
        previousPixels = null;
    }
}
'@
    if (-not ('Stage2DisplayNative' -as [type])) {
        $references = @('System.Drawing.dll')
        if ($PSVersionTable.PSEdition -eq 'Core') {
            $references += 'System.Text.RegularExpressions.dll','System.Drawing.Common.dll','System.Drawing.Primitives.dll','System.Collections.dll','System.Security.Cryptography.dll'
            foreach ($dll in 'System.Private.Windows.Core.dll','System.Private.Windows.GdiPlus.dll') {
                if (Test-Path (Join-Path $PSHOME $dll)) { $references += $dll }
            }
        }
        Add-Type -TypeDefinition $source -Language CSharp -ReferencedAssemblies $references
    }
    return [pscustomobject]@{
        simulation = $false
        Open = { param([int]$TargetPid, [long]$Creation, [string]$Title) [Stage2DisplayNative]::Open($TargetPid, $Creation, $Title) }
        GetSnapshot = { param([string]$Label) [Stage2DisplayNative]::Snapshot($Label) }
        ResizeClient = { param([int]$Width, [int]$Height) [Stage2DisplayNative]::ResizeClient($Width, $Height) }
        Maximize = { [Stage2DisplayNative]::Maximize() }
        RestoreOriginal = { [Stage2DisplayNative]::RestoreOriginal() }
        PlanCrossMonitorDpi = { [Stage2DisplayNative]::PlanCrossMonitorDpi() }
        MoveToMonitor = { param([long]$HandleValue) [Stage2DisplayNative]::MoveToMonitor($HandleValue) }
        ResetCapture = { [Stage2DisplayNative]::ResetCaptureComparison() }
        Capture = { param([string]$Path) [Stage2DisplayNative]::Capture($Path) }
        Close = { [Stage2DisplayNative]::Close() }
    }
}

function Invoke-Stage2DisplayMain {
    if ($QemuPid -le 0) { throw 'QemuPid must be positive.' }
    if ([string]::IsNullOrWhiteSpace($ProcessCreationTimeUtc)) { throw 'ProcessCreationTimeUtc is required.' }
    if ([string]::IsNullOrWhiteSpace($Output)) { throw 'Output is required.' }
    if ([string]::IsNullOrWhiteSpace($WindowTitle)) {
        throw 'WindowTitle is required so an ambiguous SDL window is never selected.'
    }
    $Output = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Output)
    $creation = Convert-Stage2UtcToFileTime -Value $ProcessCreationTimeUtc
    $backend = New-Stage2Win32DisplayBackend
    $evidence = Invoke-Stage2DisplaySession -Backend $backend -TargetPid $QemuPid -CreationFileTimeUtc $creation -OutputPath $Output -ExpectedWindowTitle $WindowTitle -Frames $FramesPerState -IntervalMilliseconds $FrameIntervalMs -SettleMilliseconds $SettleMs -BudgetSeconds $TimeoutSeconds
    $json = $evidence | ConvertTo-Json -Depth 30
    $stream = [IO.File]::Open($Output, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::None)
    try {
        $writer = [IO.StreamWriter]::new($stream, [Text.UTF8Encoding]::new($false))
        try { $writer.Write($json) } finally { $writer.Dispose() }
    } finally {
        $stream.Dispose()
    }
    if (-not $evidence.ok) { exit 1 }
}

if ($MyInvocation.InvocationName -ne '.') {
    $ErrorActionPreference = 'Stop'
    Invoke-Stage2DisplayMain
}
