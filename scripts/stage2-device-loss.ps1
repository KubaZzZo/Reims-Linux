<#
.SYNOPSIS
Passively observe Windows TDR events and exact QEMU identity, then analytically
validate an existing device-loss recovery evidence bundle.

.DESCRIPTION
Observe mode reads the local System event log and a held, read-only process
handle.  It never stops or starts QEMU, changes a VM setting, starts a process,
calls graphics-downgrade, or triggers/waits for a TDR.

Analyze mode performs no system operations.  It reads an evidence directory
containing tdr-observation.json, qemu-affected.json, stop.json,
downgrade.json, restart-2d.json, and the raw files referenced by those JSON
documents.  The report passes only when one host boot and one exact QEMU
identity link a real Display/4101 TDR to a QEMU-specific device-loss signal,
then to an observed stop, the existing graphics-downgrade action, and a 2D
restart from the same system disk and UEFI variables.
#>
[CmdletBinding()]
param(
    [ValidateSet('observe', 'analyze')][string]$Mode = '',
    [int]$QemuPid = 0,
    [string]$ProcessCreationTimeUtc = '',
    [string]$Output = '',
    [ValidateRange(1, 3600)][int]$Seconds = 60,
    [ValidateRange(100, 10000)][int]$IntervalMs = 500,
    [string]$EvidenceDirectory = ''
)

function Convert-Stage2DeviceUtcToFileTime {
    param([Parameter(Mandatory)][string]$Value)
    $parsed = [DateTimeOffset]::Parse(
        $Value,
        [Globalization.CultureInfo]::InvariantCulture,
        [Globalization.DateTimeStyles]::RoundtripKind)
    if ($Value -notmatch '(Z|[+]00:00)$' -or $parsed.Offset -ne [TimeSpan]::Zero) { throw 'UTC offset is required.' }
    return $parsed.UtcDateTime.ToFileTimeUtc()
}

function Invoke-Stage2DeviceBackend {
    param(
        [Parameter(Mandatory)]$Backend,
        [Parameter(Mandatory)][string]$Method,
        [object[]]$Arguments = @()
    )
    $property = $Backend.PSObject.Properties[$Method]
    if ($null -eq $property -or $property.Value -isnot [scriptblock]) {
        throw "Device-loss backend does not provide $Method."
    }
    $values = @(& $property.Value @Arguments)
    if ($Method -eq 'GetEvents') { return $values }
    if ($values.Count -gt 1) { throw "Backend method $Method returned multiple values." }
    if ($values.Count -eq 1) { return $values[0] }
    return $null
}

function Test-Stage2DeviceProcess {
    param(
        $Process,
        [int]$TargetPid,
        [long]$CreationFileTimeUtc,
        [switch]$MustBeAlive
    )
    if ($null -eq $Process -or $TargetPid -le 0 -or $CreationFileTimeUtc -le 0 -or
        $Process.identityMatches -isnot [bool] -or $Process.alive -isnot [bool] -or
        ($Process.alive -and $Process.imagePath -notmatch '[\\/]qemu-system-x86_64w?\.exe$')) { return $false }
    if ([int]$Process.pid -ne $TargetPid -or
        [long]$Process.creationFileTimeUtc -ne $CreationFileTimeUtc -or
        $Process.identityMatches -ne $true) {
        return $false
    }
    if ($MustBeAlive -and $Process.alive -ne $true) { return $false }
    return $true
}

function Invoke-Stage2DeviceLossObservation {
    param(
        [Parameter(Mandatory)]$Backend,
        [Parameter(Mandatory)][int]$TargetPid,
        [Parameter(Mandatory)][long]$CreationFileTimeUtc,
        [Parameter(Mandatory)][string]$OutputPath,
        [int]$DurationSeconds = 60,
        [int]$PollIntervalMs = 500
    )
    $outputFull = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutputPath)
    if (Test-Path -LiteralPath $outputFull) { throw 'Evidence output already exists.' }
    if (-not [IO.Directory]::Exists([IO.Path]::GetDirectoryName($outputFull))) {
        throw 'Evidence output parent directory must already exist.'
    }
    $opened = $false
    $fatal = [Collections.Generic.List[string]]::new()
    $polls = [Collections.Generic.List[object]]::new()
    $events = [Collections.Generic.List[object]]::new()
    $eventErrors = [Collections.Generic.List[string]]::new()
    $seenEvents = [Collections.Generic.HashSet[string]]::new()
    $openResult = $null
    $exitObserved = $null
    $lastPresentQpc = $null
    $firstAbsentQpc = $null
    $startedUtc = [DateTime]::UtcNow
    $cursorUtc = $startedUtc
    $deadline = $startedUtc.AddSeconds($DurationSeconds)
    $sequence = 0
    try {
        $openResult = Invoke-Stage2DeviceBackend -Backend $Backend -Method 'Open' -Arguments @($TargetPid, $CreationFileTimeUtc)
        $opened = $true
        if (!$openResult.ok -or !$openResult.qpc.host -or !$openResult.qpc.bootId -or $openResult.qpc.frequencyHz -le 0 -or
            !(Test-Stage2DeviceProcess $openResult.process $TargetPid $CreationFileTimeUtc -MustBeAlive)) {
            $fatal.Add('target_identity_open_failed')
            throw 'Exact QEMU identity was not established.'
        }
        $startedUtc = $cursorUtc = [DateTime]::UtcNow
        $previous = $openResult.qpc.startQpc
        while ([DateTime]::UtcNow -lt $deadline) {
            $before = Invoke-Stage2DeviceBackend -Backend $Backend -Method 'GetSnapshot'
            $identityFailuresBefore = [Collections.Generic.List[string]]::new()
            if (-not (Test-Stage2DeviceProcess -Process $before.process -TargetPid $TargetPid -CreationFileTimeUtc $CreationFileTimeUtc)) {
                $identityFailuresBefore.Add('target_identity_changed')
            }
            $pollEvents = @()
            try {
                $pollEvents = @(Invoke-Stage2DeviceBackend -Backend $Backend -Method 'GetEvents' -Arguments @($cursorUtc))
            } catch {
                $eventErrors.Add('event_log_read_failed')
            }
            $after = Invoke-Stage2DeviceBackend -Backend $Backend -Method 'GetSnapshot'
            if (-not (Test-Stage2DeviceProcess -Process $after.process -TargetPid $TargetPid -CreationFileTimeUtc $CreationFileTimeUtc)) {
                $identityFailuresBefore.Add('target_identity_changed')
            }
            if ($identityFailuresBefore.Count -or $before.qpc -lt $previous -or $after.qpc -lt $before.qpc) {
                $fatal.Add('identity_or_counter_changed')
                break
            }
            $previous = $after.qpc
            $poll = [ordered]@{
                sequence = $sequence
                qpcBefore = [long]$before.qpc
                qpc = [long]$after.qpc
                utc = [string]$after.utc
                processBefore = $before.process
                processAfter = $after.process
                eventCount = 0
                eventKeys = @()
                errors = @($identityFailuresBefore)
            }
            $pollKeys = [Collections.Generic.List[string]]::new()
            foreach ($item in $pollEvents) {
                if ($null -eq $item) { continue }
                $key = ('{0}:{1}' -f [string]$item.provider, [string]$item.recordId)
                if ($seenEvents.Add($key)) {
                    $cutoff = $null
                    try {
                        $cutoff = [DateTimeOffset]::Parse(
                            [string]$item.timeCreatedUtc,
                            [Globalization.CultureInfo]::InvariantCulture,
                            [Globalization.DateTimeStyles]::RoundtripKind).UtcDateTime
                    } catch {
                        $cutoff = $null
                    }
                    $eventRecord = [ordered]@{
                        key = $key
                        provider = [string]$item.provider
                        eventId = [int]$item.eventId
                        recordId = [long]$item.recordId
                        timeCreatedUtc = [string]$item.timeCreatedUtc
                        machineName = [string]$item.machineName
                        level = [int]$item.level
                        message = [string]$item.message
                        eventData = @($item.eventData)
                        rawXml = [string]$item.rawXml
                        observedBeforeQpc = [long]$before.qpc
                        observedAfterQpc = [long]$after.qpc
                        process = $after.process
                        observedIdentityMatches = [bool](
                            (Test-Stage2DeviceProcess -Process $before.process -TargetPid $TargetPid -CreationFileTimeUtc $CreationFileTimeUtc) -and
                            (Test-Stage2DeviceProcess -Process $after.process -TargetPid $TargetPid -CreationFileTimeUtc $CreationFileTimeUtc))
                        timeWithinObservation = [bool](
                            $null -ne $cutoff -and $cutoff -ge $startedUtc -and $cutoff -le $after.utcDateTime)
                    }
                    $events.Add($eventRecord)
                    $pollKeys.Add($key)
                    if ($null -ne $cutoff -and $cutoff -gt $cursorUtc) { $cursorUtc = $cutoff }
                }
            }
            $poll.eventCount = $pollKeys.Count
            $poll.eventKeys = @($pollKeys)
            if ($before.process.alive) { $lastPresentQpc = [long]$before.qpc }
            if ($after.process.alive -eq $true -and
                (Test-Stage2DeviceProcess -Process $after.process -TargetPid $TargetPid -CreationFileTimeUtc $CreationFileTimeUtc)) {
                $lastPresentQpc = [long]$after.qpc
            } elseif ($after.process.alive -ne $true -and $null -ne $lastPresentQpc -and $null -eq $firstAbsentQpc) {
                $firstAbsentQpc = if ($before.process.alive) { $after.qpc } else { $before.qpc }
            }
            $polls.Add($poll)
            $sequence++
            if (!$after.process.alive) { break }
            $remaining = ($deadline - [DateTime]::UtcNow).TotalMilliseconds
            if ($remaining -le 0) { break }
            Start-Sleep -Milliseconds ([Math]::Min($PollIntervalMs, [Math]::Max(1, [int]$remaining)))
        }
        if ($eventErrors.Count -ne 0) { $fatal.Add('system_event_log_not_observed') }
        if ($polls.Count -eq 0) { $fatal.Add('no_poll_completed') }
        if ($null -ne $lastPresentQpc -and $null -ne $firstAbsentQpc) {
            $exitObserved = [ordered]@{
                lastPresentQpc = [long]$lastPresentQpc
                firstAbsentQpc = [long]$firstAbsentQpc
            }
        }
        $finished = Invoke-Stage2DeviceBackend -Backend $Backend -Method 'GetSnapshot'
        $candidate = @($events | Where-Object { $_.provider -eq 'Display' -and $_.eventId -eq 4101 -and
            $_.recordId -gt 0 -and $_.timeWithinObservation -and $_.observedIdentityMatches -and $_.process.alive -and $_.rawXml })
        $valid = ($candidate.Count -eq 1 -and $finished.qpc -ge $previous -and $fatal.Count -eq 0 -and
            $openResult.ok -eq $true -and
            (Test-Stage2DeviceProcess -Process $openResult.process -TargetPid $TargetPid -CreationFileTimeUtc $CreationFileTimeUtc) -and
            (Test-Stage2DeviceProcess -Process $finished.process -TargetPid $TargetPid -CreationFileTimeUtc $CreationFileTimeUtc))
        return [ordered]@{
            schema = 1
            kind = 'stage2-device-loss-observation'
            simulation = ($Backend.simulation -isnot [bool] -or $Backend.simulation)
            valid = ($valid -and $Backend.simulation -is [bool] -and !$Backend.simulation)
            observationErrors = $fatal.ToArray()
            hostBootId = [string]$openResult.qpc.bootId
            hostName = [string]$openResult.qpc.host
            qpcFrequencyHz = [long]$openResult.qpc.frequencyHz
            target = [ordered]@{
                pid = $TargetPid
                creationTimeUtc = [string]$openResult.process.creationTimeUtc
                creationFileTimeUtc = $CreationFileTimeUtc
                imagePath = [string]$openResult.process.imagePath
            }
            startedQpc = [long]$openResult.qpc.startQpc
            startedUtc = $startedUtc.ToString('o')
            finishedQpc = [long]$finished.qpc
            finishedUtc = [string]$finished.utc
            polls = $polls.ToArray()
            tdrEvents = $events.ToArray()
            qemuExitObserved = $exitObserved
            eventLogErrors = @($eventErrors)
            limitations = 'This observer is read-only. It never stops or starts QEMU and does not invoke graphics-downgrade. It records event-log detection brackets and exact process identity only.'
        }
    } finally {
        if ($opened) {
            try { $null = Invoke-Stage2DeviceBackend -Backend $Backend -Method 'Close' } catch {}
        }
    }
}

function New-Stage2DeviceWin32Backend {
    $source = @'
using System;
using System.Runtime.InteropServices;
using System.Text;

public static class Stage2DeviceNative
{
    private const uint PROCESS_QUERY_LIMITED_INFORMATION = 0x1000;
    private const uint WAIT_TIMEOUT = 0x102;

    [StructLayout(LayoutKind.Sequential)]
    private struct FILETIME { public uint low; public uint high; }
    [StructLayout(LayoutKind.Sequential)]
    private struct BOOT_ENVIRONMENT
    {
        [MarshalAs(UnmanagedType.ByValArray, SizeConst = 16)]
        public byte[] identifier;
        public uint firmwareType;
        public ulong bootFlags;
    }

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern IntPtr OpenProcess(uint access, bool inherit, uint pid);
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
    [DllImport("kernel32.dll")]
    private static extern bool CloseHandle(IntPtr handle);

    private static IntPtr handle = IntPtr.Zero;
    private static int targetPid = 0;
    private static long expectedCreation = 0;

    public class qpcInfo
    {
        public string kind { get; set; }
        public string host { get; set; }
        public string bootId { get; set; }
        public long frequencyHz { get; set; }
        public long startQpc { get; set; }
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
    public class openInfo
    {
        public bool ok { get; set; }
        public qpcInfo qpc { get; set; }
        public processInfo process { get; set; }
        public string error { get; set; }
    }
    public class snapshotInfo
    {
        public long qpc { get; set; }
        public string utc { get; set; }
        public DateTime utcDateTime { get; set; }
        public processInfo process { get; set; }
    }

    private static long FileTime(FILETIME value) { return ((long)value.high << 32) | value.low; }
    private static long Now()
    {
        long value;
        if (!QueryPerformanceCounter(out value)) throw new InvalidOperationException("QueryPerformanceCounter failed");
        return value;
    }
    private static processInfo ReadProcess()
    {
        processInfo info = new processInfo();
        info.pid = targetPid;
        if (handle == IntPtr.Zero)
        {
            info.alive = false;
            info.identityMatches = false;
            return info;
        }
        FILETIME creation, exit, kernel, user;
        bool read = GetProcessTimes(handle, out creation, out exit, out kernel, out user);
        long value = read ? FileTime(creation) : 0;
        info.creationFileTimeUtc = value;
        info.identityMatches = read && value == expectedCreation;
        uint status = WaitForSingleObject(handle, 0);
        if (status != 0 && status != WAIT_TIMEOUT) info.identityMatches = false;
        info.alive = status == WAIT_TIMEOUT;
        try { info.creationTimeUtc = value > 0 ? DateTime.FromFileTimeUtc(value).ToString("o") : ""; }
        catch { info.creationTimeUtc = ""; }
        StringBuilder path = new StringBuilder(1024);
        uint size = (uint)path.Capacity;
        info.imagePath = QueryFullProcessImageNameW(handle, 0, path, ref size) ? path.ToString() : "";
        return info;
    }
    private static qpcInfo ReadQpc()
    {
        qpcInfo info = new qpcInfo();
        info.kind = "qpc";
        info.host = Environment.MachineName;
        long frequency;
        if (!QueryPerformanceFrequency(out frequency) || frequency <= 0)
            throw new InvalidOperationException("QueryPerformanceFrequency failed");
        info.frequencyHz = frequency;
        info.startQpc = Now();
        BOOT_ENVIRONMENT boot = new BOOT_ENVIRONMENT();
        boot.identifier = new byte[16];
        int size = Marshal.SizeOf(typeof(BOOT_ENVIRONMENT));
        IntPtr buffer = Marshal.AllocHGlobal(size);
        try
        {
            Marshal.StructureToPtr(boot, buffer, false);
            uint returned;
            int status = NtQuerySystemInformation(90, buffer, (uint)size, out returned);
            if (status < 0) throw new InvalidOperationException("QPC boot identity unavailable");
            boot = (BOOT_ENVIRONMENT)Marshal.PtrToStructure(buffer, typeof(BOOT_ENVIRONMENT));
        }
        finally
        {
            Marshal.FreeHGlobal(buffer);
        }
        info.bootId = new Guid(boot.identifier).ToString();
        return info;
    }

    public static openInfo Open(int pid, long creationFileTimeUtc)
    {
        Close();
        openInfo result = new openInfo();
        try
        {
            result.qpc = ReadQpc();
            handle = OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION | 0x00100000, false, (uint)pid);
            if (handle == IntPtr.Zero)
            {
                result.error = "OpenProcess failed";
                return result;
            }
            targetPid = pid;
            expectedCreation = creationFileTimeUtc;
            result.process = ReadProcess();
            result.ok = result.process.identityMatches && result.process.alive;
            result.error = result.ok ? "" : "exact process identity is not running";
            if (!result.ok) Close();
            return result;
        }
        catch (Exception error)
        {
            Close();
            result.error = error.Message;
            return result;
        }
    }

    public static snapshotInfo Snapshot()
    {
        snapshotInfo result = new snapshotInfo();
        result.utcDateTime = DateTime.UtcNow;
        result.utc = result.utcDateTime.ToString("o");
        result.qpc = Now();
        result.process = ReadProcess();
        return result;
    }

    public static void Close()
    {
        if (handle != IntPtr.Zero)
        {
            CloseHandle(handle);
            handle = IntPtr.Zero;
        }
        targetPid = 0;
        expectedCreation = 0;
    }
}
'@
    if (-not ('Stage2DeviceNative' -as [type])) {
        Add-Type -TypeDefinition $source -Language CSharp
    }
    return [pscustomobject]@{
        simulation = $false
        Open = { param([int]$TargetPid, [long]$Creation) [Stage2DeviceNative]::Open($TargetPid, $Creation) }
        GetSnapshot = { [Stage2DeviceNative]::Snapshot() }
        GetEvents = {
            param([DateTime]$SinceUtc)
            $filter = @{
                LogName = 'System'
                ProviderName = 'Display'
                Id = 4101
                StartTime = $SinceUtc.ToLocalTime()
            }
            try { $found = @(Get-WinEvent -FilterHashtable $filter -MaxEvents 101 -ErrorAction Stop) }
            catch {
                if ($_.FullyQualifiedErrorId -like 'NoMatchingEventsFound,*') { return }
                throw
            }
            if ($found.Count -gt 100) { throw 'Truncated event log query.' }
            foreach ($item in $found) {
                $data = @()
                if ($null -ne $item.Properties) {
                    $data = @($item.Properties | ForEach-Object { [string]$_.Value })
                }
                [pscustomobject]@{
                    provider = [string]$item.ProviderName
                    eventId = [int]$item.Id
                    recordId = [long]$item.RecordId
                    timeCreatedUtc = $item.TimeCreated.ToUniversalTime().ToString('o')
                    machineName = [string]$item.MachineName
                    level = [int]$item.Level
                    message = [string]$item.Message
                    eventData = @($data)
                    rawXml = [string]$item.ToXml()
                }
            }
        }
        Close = { [Stage2DeviceNative]::Close() }
    }
}

function Read-Stage2DeviceJson {
    param([Parameter(Mandatory)][string]$Path)
    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { throw "Missing evidence file." }
    try {
        $options = @{}
        if ((Get-Command ConvertFrom-Json).Parameters.ContainsKey('DateKind')) { $options.DateKind = 'String' }
        return (Get-Content -LiteralPath $Path -Raw -Encoding utf8 | ConvertFrom-Json @options)
    } catch {
        throw 'Invalid evidence JSON.'
    }
}

function Resolve-Stage2DeviceRawFile {
    param([Parameter(Mandatory)][string]$Root, [Parameter(Mandatory)][string]$Relative)
    if ([string]::IsNullOrWhiteSpace($Relative) -or [IO.Path]::IsPathRooted($Relative)) {
        throw 'Raw evidence path must be relative.'
    }
    if ($Relative -match '[:/\\]' -or $Relative -in '.', '..') { throw 'Raw evidence must be a sibling file.' }
    $rootFull = [IO.Path]::GetFullPath($Root).TrimEnd('\', '/') + [IO.Path]::DirectorySeparatorChar
    $candidate = [IO.Path]::GetFullPath((Join-Path $Root $Relative))
    if (-not $candidate.StartsWith($rootFull, [StringComparison]::OrdinalIgnoreCase)) {
        throw 'Raw evidence path escapes evidence directory.'
    }
    if (-not (Test-Path -LiteralPath $candidate -PathType Leaf)) { throw 'Raw evidence file is missing.' }
    if ((Get-Item -LiteralPath $candidate).Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Redirected evidence.' }
    if ((Get-Item -LiteralPath $candidate).Length -gt 16MB) { throw 'Raw evidence file is excessive.' }
    return $candidate
}

function Get-Stage2DeviceUtc {
    param($Value)
    if ($Value -is [datetime]) { return $Value.ToUniversalTime() }
    if ($Value -notmatch '(Z|[+]00:00)$') { throw 'Explicit UTC required.' }
    return [DateTimeOffset]::Parse($Value,[Globalization.CultureInfo]::InvariantCulture).UtcDateTime
}

function Assert-Stage2PositiveCounters {
    param($Record,[string[]]$Fields)
    foreach ($key in $Fields) {
        $value = $Record.$key
        if (($value -isnot [long] -and $value -isnot [int]) -or $value -le 0) { throw "Invalid or missing $key." }
    }
}

function Assert-Stage2DeviceIdentity {
    param($Record,$Observation,$Vm)
    Assert-Stage2PositiveCounters $Record @('schema','qpcFrequencyHz')
    Assert-Stage2PositiveCounters $Record.target @('pid','creationFileTimeUtc')
    if ($Record.schema -ne 1 -or $Record.simulation -isnot [bool] -or $Record.simulation -or
        $Record.hostBootId -ne $Observation.hostBootId -or $Record.qpcFrequencyHz -ne $Observation.qpcFrequencyHz -or
        $Record.target.pid -ne $Observation.target.pid -or $Record.target.creationFileTimeUtc -ne $Observation.target.creationFileTimeUtc -or
        [string]::IsNullOrWhiteSpace($Vm) -or $Record.vmIdentity -cne $Vm) { throw 'Missing or inconsistent host, VM or original process identity.' }
}

function Read-Stage2DeviceRecord {
    param($Root,$Name,$Observation,$Vm)
    $doc = Read-Stage2DeviceJson (Join-Path $Root "$Name.json")
    Assert-Stage2DeviceIdentity $doc $Observation $Vm
    $file = Resolve-Stage2DeviceRawFile $Root $doc.evidence.file
    if ((Get-FileHash -LiteralPath $file -Algorithm SHA256).Hash -ne $doc.evidence.sha256) { throw 'Raw record hash mismatch.' }
    $raw = Read-Stage2DeviceJson $file
    Assert-Stage2DeviceIdentity $raw $Observation $Vm
    Assert-Stage2PositiveCounters $raw @('qpc')
    if ($raw.kind -ne $doc.evidence.kind -or $raw.exitCode -isnot [ValueType] -or $raw.exitCode -is [bool] -or
        $raw.exitCode -ne 0 -or $raw.qpc -le 0) { throw 'Missing or unsuccessful raw driver result.' }
    return $raw
}

function Invoke-Stage2DeviceLossAnalysis {
    param([Parameter(Mandatory)][string]$EvidenceRoot,[Parameter(Mandatory)][string]$OutputPath)
    if (Test-Path -LiteralPath $OutputPath) { throw 'Analysis output already exists.' }
    $root = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($EvidenceRoot)
    $checks = [ordered]@{tdr_event=$false; qemu_affected=$false; stop=$false; graphics_downgrade=$false; restart_2d_same_disk=$false}
    $errors = @()
    $stage = 'tdr_event'
    $obs = $restart = $null
    try {
        $obs = Read-Stage2DeviceJson (Join-Path $root 'tdr-observation.json')
        $target = $obs.target
        Assert-Stage2PositiveCounters $obs @('qpcFrequencyHz','startedQpc','finishedQpc')
        Assert-Stage2PositiveCounters $target @('pid','creationFileTimeUtc')
        if ($obs.schema -ne 1 -or $obs.kind -ne 'stage2-device-loss-observation' -or $obs.valid -isnot [bool] -or !$obs.valid -or
            $obs.simulation -isnot [bool] -or $obs.simulation -or !$obs.hostName -or [guid]$obs.hostBootId -eq [guid]::Empty -or
            $obs.qpcFrequencyHz -le 0 -or $obs.startedQpc -le 0 -or $obs.finishedQpc -le $obs.startedQpc -or
            $null -eq $obs.observationErrors -or $null -eq $obs.eventLogErrors -or
            $obs.observationErrors.Count -or $obs.eventLogErrors.Count -or $obs.tdrEvents.Count -ne 1 -or !$obs.polls.Count -or
            $target.imagePath -notmatch '[\\/]qemu-system-x86_64w?\.exe$') { throw 'Incomplete observation or ambiguous event.' }
        $event = $obs.tdrEvents[0]
        Assert-Stage2PositiveCounters $event @('observedBeforeQpc','observedAfterQpc','recordId')
        if ($event.observedIdentityMatches -isnot [bool] -or !$event.observedIdentityMatches -or
            $event.timeWithinObservation -isnot [bool] -or !$event.timeWithinObservation) { throw 'Unverified event.' }
        $time = Get-Stage2DeviceUtc $event.timeCreatedUtc
        if (!$event.rawXml -or $event.rawXml -match '<!DOCTYPE') { throw 'Missing or invalid event XML.' }
        $xml = [xml]$event.rawXml
        $system = $xml.Event.System
        if ($system.Channel -ne 'System' -or $system.Provider.Name -ne 'Display' -or $system.SelectSingleNode("*[local-name()='EventID']").InnerText -ne '4101' -or
            $system.EventRecordID -ne [string]$event.recordId -or $event.recordId -le 0 -or $event.provider -ne 'Display' -or
            $event.eventId -ne 4101 -or $event.machineName -ne $system.Computer -or ($event.machineName -split '\.')[0] -ne $obs.hostName -or
            (Get-Stage2DeviceUtc $system.TimeCreated.SystemTime) -ne $time -or $time -lt (Get-Stage2DeviceUtc $obs.startedUtc) -or
            $time -gt (Get-Stage2DeviceUtc $obs.finishedUtc) -or $event.key -ne "Display:$($event.recordId)" -or
            (Get-Stage2DeviceUtc $target.creationTimeUtc).ToFileTimeUtc() -ne $target.creationFileTimeUtc -or
            $target.creationFileTimeUtc -gt $time.ToFileTimeUtc()) { throw 'System Display/4101 XML, host or UTC mismatch.' }
        $lastTick = $obs.startedQpc
        $lastAlive = $null
        foreach ($sample in $obs.polls) {
            Assert-Stage2PositiveCounters $sample @('qpcBefore','qpc')
            if ($sample.qpcBefore -lt $lastTick -or $sample.qpc -lt $sample.qpcBefore -or
                $sample.qpc -gt $obs.finishedQpc -or $null -eq $sample.errors -or $sample.errors.Count -or
                !(Test-Stage2DeviceProcess $sample.processBefore $target.pid $target.creationFileTimeUtc) -or
                !(Test-Stage2DeviceProcess $sample.processAfter $target.pid $target.creationFileTimeUtc)) { throw 'Invalid poll or changed QEMU identity.' }
            $lastTick = $sample.qpc
            if ($sample.processAfter.alive) { $lastAlive = $lastTick }
            elseif ($lastTick -ne $obs.polls[-1].qpc) { throw 'Unexpected samples after exit.' }
        }
        $polls = @($obs.polls | Where-Object { $_.eventKeys -contains $event.key })
        $poll = $polls[0]
        if ($polls.Count -ne 1 -or $poll.errors.Count -or $poll.qpcBefore -ne $event.observedBeforeQpc -or
            $poll.qpc -ne $event.observedAfterQpc -or $poll.qpcBefore -lt $obs.startedQpc -or $poll.qpc -lt $poll.qpcBefore -or
            $poll.qpc -gt $obs.finishedQpc -or (Get-Stage2DeviceUtc $poll.utc) -lt $time) { throw 'TDR detection bracket unavailable.' }
        foreach ($proc in $poll.processBefore,$poll.processAfter,$event.process) {
            if (!(Test-Stage2DeviceProcess $proc $target.pid $target.creationFileTimeUtc -MustBeAlive) -or
                $target.imagePath -ne $proc.imagePath) { throw 'QEMU identity changed.' }
        }
        $checks.tdr_event = $true
        $stage = 'qemu_affected'
        $effect = Read-Stage2DeviceJson (Join-Path $root 'qemu-affected.json')
        $vm = $effect.vmIdentity
        Assert-Stage2DeviceIdentity $effect $obs $vm
        Assert-Stage2PositiveCounters $effect @('lineNumber','qpcStart','qpcEnd')
        $path = Resolve-Stage2DeviceRawFile $root $effect.logFile
        if ($effect.source.kind -notin 'existing-driver-log','qemu-log' -or $effect.source.process.pid -ne $target.pid -or
            $effect.source.process.creationFileTimeUtc -ne $target.creationFileTimeUtc -or
            (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash -ne $effect.logSha256 -or
            $effect.signature -cnotin 'DXGI_ERROR_DEVICE_REMOVED','DXGI_ERROR_DEVICE_RESET','VK_ERROR_DEVICE_LOST','EGL_CONTEXT_LOST' -or
            $effect.lineNumber -lt 1 -or $effect.qpcStart -le $poll.qpc -or $effect.qpcEnd -lt $effect.qpcStart -or
            $effect.qpcEnd -gt $obs.finishedQpc) { throw 'Unbound or out-of-order QEMU device-loss signal.' }
        # Require a saved process-scoped log entry. A substring in a historical log is insufficient.
        $line = @(Get-Content -LiteralPath $path -Encoding utf8)[$effect.lineNumber-1] | ConvertFrom-Json
        Assert-Stage2DeviceIdentity $line $obs $vm
        Assert-Stage2PositiveCounters $line @('qpc')
        if ($line.signature -cne $effect.signature -or $line.qpc -lt $effect.qpcStart -or $line.qpc -gt $effect.qpcEnd -or
            $line.kind -ne $effect.source.kind -or $line.message -cnotmatch ("\b"+$effect.signature+"\b") -or
            !$line.systemDiskPath -or !$line.varsPath -or $line.gpuMode -notin 'virgl','venus') { throw 'No matching raw accelerated-process log entry.' }
        $checks.qemu_affected = $true
        $stage = 'stop'
        $stop = Read-Stage2DeviceRecord $root 'stop' $obs $vm
        Assert-Stage2PositiveCounters $stop @('lastAliveQpc')
        if ($stop.qpc -le $lastAlive -or $stop.kind -notin 'driver-stop','qemu-exit-observation' -or $stop.phase -ne 'stopped' -or
            $stop.lastAliveQpc -lt $effect.qpcEnd -or $stop.qpc -le $stop.lastAliveQpc -or
            ($obs.qemuExitObserved -and ($obs.qemuExitObserved.lastPresentQpc -gt $stop.qpc -or
                $obs.qemuExitObserved.firstAbsentQpc -le $effect.qpcEnd))) { throw 'Stopped process not established after device loss.' }
        $checks.stop = $true
        $stage = 'graphics_downgrade'
        $down = Read-Stage2DeviceRecord $root 'downgrade' $obs $vm
        Assert-Stage2PositiveCounters $down @('startedQpc')
        $before = $down.before
        $after = $down.after
        if ($down.kind -ne 'existing-driver-command-result' -or $down.command -cne 'graphics-downgrade' -or
            $down.plugin -cne 'community.reims-linux' -or $down.startedQpc -le $stop.qpc -or $down.qpc -lt $down.startedQpc -or
            $before.phase -ne 'stopped' -or $after.phase -ne 'stopped' -or $before.gpu -notin 'auto','virgl','venus' -or
            $after.gpu -ne '2d' -or $after.health -ne 'recovery-configured' -or !$down.preFaultGuestBootId -or
            $down.persistentMarkerSha256 -notmatch '^[0-9a-f]{64}$') { throw 'Existing stopped-VM graphics-downgrade not proven.' }
        foreach ($key in 'systemDisk','vars') {
            $hash = $key+'Sha256'
            $file = $key+'Path'
            if ($before.$hash -notmatch '^[0-9a-f]{64}$' -or $before.$hash -ne $after.$hash -or
                $before.$file -ne $line.$file -or $after.$file -ne $line.$file -or ![IO.Path]::IsPathRooted($line.$file)) {
                throw 'Disk or VARS identity changed.'
            }
        }
        $checks.graphics_downgrade = $true
        $stage = 'restart_2d_same_disk'
        $restart = Read-Stage2DeviceRecord $root 'restart-2d' $obs $vm
        $new = $restart.newProcess
        Assert-Stage2PositiveCounters $restart @('startedQpc')
        Assert-Stage2PositiveCounters $new @('pid','creationFileTimeUtc')
        if ((Get-Stage2DeviceUtc $new.creationTimeUtc).ToFileTimeUtc() -ne $new.creationFileTimeUtc -or
            (Get-Stage2DeviceUtc $new.creationTimeUtc) -le $time -or $restart.kind -ne 'existing-driver-start-and-guest-probe' -or $restart.startedQpc -le $down.qpc -or
            $restart.qpc -le $restart.startedQpc -or $restart.gpuMode -ne '2d' -or
            $new.creationFileTimeUtc -le $target.creationFileTimeUtc -or !(Test-Stage2DeviceProcess $new $new.pid $new.creationFileTimeUtc -MustBeAlive) -or
            $restart.systemDiskSha256 -ne $after.systemDiskSha256 -or $restart.varsSha256 -ne $after.varsSha256 -or
            $restart.guest.running -isnot [bool] -or !$restart.guest.running -or !$restart.guest.bootId -or
            $restart.guest.bootId -eq $down.preFaultGuestBootId -or $restart.guest.persistentMarkerSha256 -ne $down.persistentMarkerSha256) {
            throw 'Distinct 2D restart, pre-launch hashes or guest persistence missing.'
        }
        $argv = $restart.argv
        $devices = @()
        $displays = @()
        $blocks = @{}
        for ($i=0; $i -lt $argv.Count; $i++) {
            switch ($argv[$i]) {
                '-device' { if ($argv[$i+1] -like 'virtio-vga*') { $devices += $argv[$i+1] } }
                '-display' { $displays += $argv[$i+1] }
                '-blockdev' {
                    $block = $argv[$i+1] | ConvertFrom-Json
                    $blocks.Add($block.'node-name',$block.file.filename)
                }
            }
        }
        if ($devices.Count -ne 1 -or $devices[0] -notmatch '^virtio-vga(,xres=\d+,yres=\d+)?$' -or
            $displays.Count -ne 1 -or $displays[0] -ne 'sdl,gl=off' -or $blocks.osdisk -ne $after.systemDiskPath -or
            $blocks.fw1 -ne $after.varsPath) { throw '2D launch argv or disk/VARS paths differ.' }
        $checks.restart_2d_same_disk = $true
    } catch { $errors += $stage + ': ' + $_.Exception.Message }
    return [ordered]@{schema=1; kind='stage2-device-loss-analysis'; valid=($errors.Count -eq 0); checks=$checks
        errors=$errors; originalQemu=$obs.target; restartQemu=$restart.newProcess
        limitations='Saved evidence only. Display/4101 has no per-process attribution. Ordered process-specific evidence supports correlation, not causality or authenticity.'}
}

function Invoke-Stage2DeviceLossMain {
    if ([string]::IsNullOrWhiteSpace($Mode)) { throw 'Mode is required.' }
    if ([string]::IsNullOrWhiteSpace($Output)) { throw 'Output is required.' }
    $Output = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Output)
    $report = $null
    if ($Mode -eq 'observe') {
        if ($QemuPid -le 0 -or [string]::IsNullOrWhiteSpace($ProcessCreationTimeUtc)) {
            throw 'Observe mode requires QemuPid and ProcessCreationTimeUtc.'
        }
        $creation = Convert-Stage2DeviceUtcToFileTime -Value $ProcessCreationTimeUtc
        $backend = New-Stage2DeviceWin32Backend
        $report = Invoke-Stage2DeviceLossObservation -Backend $backend -TargetPid $QemuPid -CreationFileTimeUtc $creation -OutputPath $Output -DurationSeconds $Seconds -PollIntervalMs $IntervalMs
    } else {
        if ([string]::IsNullOrWhiteSpace($EvidenceDirectory)) { throw 'Analyze mode requires EvidenceDirectory.' }
        $report = Invoke-Stage2DeviceLossAnalysis -EvidenceRoot $EvidenceDirectory -OutputPath $Output
    }
    $json = $report | ConvertTo-Json -Depth 30
    $stream = [IO.File]::Open($Output, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::None)
    try {
        $writer = [IO.StreamWriter]::new($stream, [Text.UTF8Encoding]::new($false))
        try { $writer.Write($json) } finally { $writer.Dispose() }
    } finally {
        $stream.Dispose()
    }
    if ($report.valid -ne $true) { exit 1 }
}

if ($MyInvocation.InvocationName -ne '.') {
    $ErrorActionPreference = 'Stop'
    Invoke-Stage2DeviceLossMain
}
