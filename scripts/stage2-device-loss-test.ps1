# Offline only. Compile the backend, never call a native method or query a real event log.
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'stage2-device-loss.ps1')
$null = New-Stage2DeviceWin32Backend
$testRoot = Join-Path (Split-Path $PSScriptRoot) ('.debug/tmp/stage2-loss-tests-'+[guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $testRoot
$creation = 133900000000000000L
$processInfo = @{pid=4242; creationFileTimeUtc=$creation; creationTimeUtc=[datetime]::FromFileTimeUtc($creation).ToString('o')
    identityMatches=$true; alive=$true; imagePath='C:\synthetic\qemu-system-x86_64.exe'}
$counter = @{host='TEST'; bootId='aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee'; frequencyHz=10000000; startQpc=100}
function New-OfflineObserver {
    param([string]$Case)
    $state = @{tick=100; closed=$false}
    return [pscustomobject]@{simulation=$true; state=$state
        Open={ @{ok=$true; process=$processInfo; qpc=$counter} }.GetNewClosure()
        GetSnapshot={
            $state.tick+=100
            $p=$processInfo.Clone()
            if ($state.tick -ge 500) { $p.alive=$false }
            if ($Case -eq 'identity' -and $state.tick -eq 300) { $p.creationFileTimeUtc++ }
            $now=[datetime]::UtcNow
            @{qpc=$state.tick; utc=$now.ToString('o'); utcDateTime=$now; process=$p}
        }.GetNewClosure()
        GetEvents={
            if ($Case -eq 'error') { throw 'event log inaccessible' }
            if ($Case -eq 'empty' -or $state.tick -gt 200) { return }
            $stamp=[datetime]::UtcNow.ToString('o')
            foreach ($id in 1,2) {
                if ($id -eq 2 -and $Case -ne 'multiple') { break }
                @{provider='Display'; eventId=4101; recordId=$id; machineName='TEST'; timeCreatedUtc=$stamp
                  rawXml="<Event xmlns='http://schemas.microsoft.com/win/2004/08/events/event'><System><Provider Name='Display'/><EventID Qualifiers='0'>4101</EventID><EventRecordID>$id</EventRecordID><Channel>System</Channel><Computer>TEST</Computer><TimeCreated SystemTime='$stamp'/></System></Event>"}
            }
        }.GetNewClosure()
        Close={ $state.closed=$true }.GetNewClosure()
    }
}
foreach ($case in 'empty','multiple','identity','error','single') {
    $fake=New-OfflineObserver $case
    $obs=Invoke-Stage2DeviceLossObservation $fake 4242 $creation (Join-Path $testRoot 'unused.json') 2 1
    if (!$fake.state.closed -or $obs.valid -or !$obs.simulation) { throw "Unsafe simulated observation $case" }
    if ($case -eq 'multiple' -and $obs.tdrEvents.Count -ne 2) { throw 'Multiple events lost' }
    if ($case -eq 'identity' -and !$obs.observationErrors.Count) { throw 'Identity change missed' }
    if ($case -eq 'error' -and !$obs.eventLogErrors.Count) { throw 'Event log error missed' }
}
if ($obs.qemuExitObserved.firstAbsentQpc -ne 500 -or $obs.tdrEvents.Count -ne 1) { throw 'Bad exit or event bracket' }
function Write-OfflineRecord {
    param($Path,$Doc)
    $bytes=[Text.Encoding]::UTF8.GetBytes(($Doc | ConvertTo-Json -Depth 20 -Compress))
    $stream=[IO.File]::Open($Path,'CreateNew','Write','None')
    try { $stream.Write($bytes,0,$bytes.Length) } finally { $stream.Dispose() }
    return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash
}
# Exercise the production parser with a synthetic wire-format fixture in an isolated test directory.
foreach ($case in 'complete','simulation','xml','process','signature','ordering','missing-stop','driver','hash','disk','restart','guest','argv') {
    $dir=Join-Path $testRoot $case
    $null=New-Item -ItemType Directory $dir
    $tdr=$obs | ConvertTo-Json -Depth 20 | ConvertFrom-Json
    $tdr.valid=$true
    $tdr.simulation=($case -eq 'simulation')
    if ($case -eq 'xml') { $tdr.tdrEvents[0].rawXml='<Event/>' }
    $null=Write-OfflineRecord (Join-Path $dir 'tdr-observation.json') $tdr
    $common=@{schema=1; simulation=$false; target=$obs.target; vmIdentity='offline'; hostBootId=$counter.bootId; qpcFrequencyHz=$counter.frequencyHz}
    $disk=@{systemDiskPath='D:\test\os.qcow2'; varsPath='D:\test\vars.fd'}
    $line=$common+$disk+@{kind='qemu-log'; signature='EGL_CONTEXT_LOST'; message='device EGL_CONTEXT_LOST'; qpc=350; gpuMode='virgl'}
    if ($case -eq 'signature') { $line.message='timeout' }
    $hash=Write-OfflineRecord (Join-Path $dir 'process.jsonl') $line
    $signal=$common+@{logFile='process.jsonl'; logSha256=$hash; lineNumber=1; signature=$line.signature; qpcStart=340; qpcEnd=360
        source=@{kind='qemu-log'; process=$processInfo.Clone()}}
    if ($case -eq 'process') { $signal.source.process.pid++ }
    if ($case -eq 'ordering') { $signal.qpcStart=200 }
    $null=Write-OfflineRecord (Join-Path $dir 'qemu-affected.json') $signal
    $saved=$disk+@{phase='stopped'; systemDiskSha256=('a'*64); varsSha256=('b'*64)}
    $marker='c'*64
    $records=@{
        stop=@{kind='driver-stop'; phase='stopped'; qpc=510; lastAliveQpc=400}
        downgrade=@{kind='existing-driver-command-result'; plugin='community.reims-linux'; command='graphics-downgrade'; startedQpc=520; qpc=530
            before=($saved+@{gpu='virgl'}); after=($saved+@{gpu='2d';health='recovery-configured'}); preFaultGuestBootId='boot1';persistentMarkerSha256=$marker}
        'restart-2d'=@{kind='existing-driver-start-and-guest-probe'; startedQpc=540; qpc=550; gpuMode='2d'; newProcess=$processInfo.Clone()
            systemDiskSha256=$saved.systemDiskSha256; varsSha256=$saved.varsSha256; guest=@{running=$true;bootId='boot2';persistentMarkerSha256=$marker}
            argv=@('-device','virtio-vga,xres=1920,yres=1080','-display','sdl,gl=off','-blockdev','{"node-name":"osdisk","file":{"filename":"D:\\test\\os.qcow2"}}','-blockdev','{"node-name":"fw1","file":{"filename":"D:\\test\\vars.fd"}}')}
    }
    $restart=$records['restart-2d']
    $restart.newProcess.pid++
    $newTime=[datetime]::UtcNow.AddSeconds(1)
    $restart.newProcess.creationFileTimeUtc=$newTime.ToFileTimeUtc()
    $restart.newProcess.creationTimeUtc=$newTime.ToString('o')
    switch ($case) {
        'driver' { $records.downgrade.command='set' }
        'disk' { $records.downgrade.after.systemDiskSha256='d'*64 }
        'restart' { $restart.newProcess.Remove('pid') }
        'guest' { $restart.guest.bootId='boot1' }
        'argv' { $restart.argv[1]='virtio-vga-gl' }
        'missing-stop' { $records.Remove('stop') }
    }
    foreach ($name in $records.Keys) {
        $raw=$common+$records[$name]+@{exitCode=0}
        $hash=Write-OfflineRecord (Join-Path $dir "$name.raw.json") $raw
        if ($case -eq 'hash' -and $name -eq 'stop') { $hash='0'*64 }
        $manifest=$common+@{evidence=@{kind=$raw.kind; file="$name.raw.json"; sha256=$hash}}
        $null=Write-OfflineRecord (Join-Path $dir "$name.json") $manifest
    }
    $outputPath=Join-Path $dir 'analysis.json'
    $report=Invoke-Stage2DeviceLossAnalysis $dir $outputPath
    if ($report.valid -ne ($case -eq 'complete')) { throw "Unexpected result $case $($report.errors)" }
    $null=Write-OfflineRecord $outputPath $report
    $blocked=$false
    try { $null=Invoke-Stage2DeviceLossAnalysis $dir $outputPath } catch { $blocked=$true }
    if (!$blocked) { throw 'Existing analysis was not protected' }
    Write-Output "$case passed"
}
Write-Output "Offline fixtures in $testRoot"
