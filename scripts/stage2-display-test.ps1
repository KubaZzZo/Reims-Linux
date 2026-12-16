$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Drawing
. (Join-Path $PSScriptRoot 'stage2-display.ps1')

$repo = Split-Path -Parent $PSScriptRoot
$testRoot = Join-Path $repo ('.debug/tmp/stage2-display-tests-' + [Guid]::NewGuid().ToString('N'))
$null = [IO.Directory]::CreateDirectory($testRoot)

function Assert-Stage2DisplayCondition {
    param([bool]$Condition, [string]$Message)
    if (-not $Condition) { throw $Message }
}

function Write-Stage2DisplayTestJson {
    param([string]$Path, $Value)
    $json = $Value | ConvertTo-Json -Depth 40
    $file = [IO.File]::Open($Path,'CreateNew','Write','None')
    try { $bytes = [Text.Encoding]::UTF8.GetBytes($json); $file.Write($bytes,0,$bytes.Length) } finally { $file.Dispose() }
}

function New-Stage2DisplayTestPng {
    param(
        [Parameter(Mandatory)][string]$Path,
        [Parameter(Mandatory)][int]$Width,
        [Parameter(Mandatory)][int]$Height,
        [Parameter(Mandatory)][int]$Variant
    )
    $bitmap = [Drawing.Bitmap]::new($Width, $Height)
    $graphics = [Drawing.Graphics]::FromImage($bitmap)
    try {
        $graphics.Clear([Drawing.Color]::FromArgb(20, 35, 60))
        $colors = @(
            [Drawing.Color]::FromArgb(240, 110, 30),
            [Drawing.Color]::FromArgb(40, 180, 230),
            [Drawing.Color]::FromArgb(210, 215, 225),
            [Drawing.Color]::FromArgb(90, 220, 120)
        )
        for ($index = 0; $index -lt $colors.Count; $index++) {
            $brush = [Drawing.SolidBrush]::new($colors[$index])
            try {
                $left = [int](($Variant * 43 + $index * 71) % [Math]::Max(1, $Width - 80))
                $top = [int](($index * [Math]::Max(1, $Height / 5)) % [Math]::Max(1, $Height - 50))
                $barWidth = [Math]::Max(32, [int]($Width * 0.24))
                $barHeight = [Math]::Max(24, [int]($Height * 0.16))
                $graphics.FillRectangle($brush, $left, $top, $barWidth, $barHeight)
            } finally {
                $brush.Dispose()
            }
        }
        $stream = [IO.File]::Open($Path,'CreateNew','Write','None')
        try { $bitmap.Save($stream, [Drawing.Imaging.ImageFormat]::Png) } finally { $stream.Dispose() }
    } finally {
        $graphics.Dispose()
        $bitmap.Dispose()
    }
}

function New-Stage2FakeDisplayBackend {
    param(
        [long]$Creation = 133900000000000000,
        [int]$TargetPid = 4242,
        [bool]$Simulation = $false,
        [bool]$WrongOpenIdentity = $false,
        [bool]$FailResize = $false,
        [bool]$NoMixedDpi = $false,
        [bool]$BadRestore = $false,
        [bool]$LoseIdentityAfterResize = $false
    )
    $state = @{
        qpc = 90000000L
        increment = 400000L
        frequency = 10000000L
        bootId = '11111111-2222-3333-4444-555555555555'
        host = 'TEST-HOST'
        initialWidth = 1200
        initialHeight = 675
        width = 1200
        height = 675
        showCmd = 1
        monitorIndex = 0
        captureCount = 0
        captureHadPrevious = $false
        mutationCount = 0
        identityLost = $false
        closed = $false
    }
    $snapshot = {
        param([string]$Label)
        $before = $state.qpc
        $state.qpc += $state.increment
        $after = $state.qpc
        $identity = -not $state.identityLost
        $monitorHandle = if ($state.monitorIndex -eq 0) { '0x10' } else { '0x20' }
        $monitorX = if ($state.monitorIndex -eq 0) { 0 } else { 1920 }
        $dpi = if ($state.monitorIndex -eq 0 -or $NoMixedDpi) { 96 } else { 144 }
        $processCreation = if ($WrongOpenIdentity) { $Creation + 1 } else { $Creation }
        [ordered]@{
            label = $Label
            qpcBefore = [long]$before
            qpc = [long](($before + $after) / 2)
            qpcAfter = [long]$after
            utc = [DateTime]::UtcNow.ToString('o')
            identityVerified = [bool]$identity
            process = [ordered]@{
                pid = $TargetPid
                creationFileTimeUtc = [long]$processCreation
                creationTimeUtc = [DateTime]::FromFileTimeUtc($processCreation).ToString('o')
                alive = $true
                identityMatches = [bool]$identity
                imagePath = 'C:\synthetic\qemu-system-x86_64.exe'
            }
            window = [ordered]@{
                handle = '0x100'
                pid = $TargetPid
                class = 'SDL_app'
                title = 'QEMU (stage2-test-0)'
                visible = $true
                minimized = $false
                sameKnownWindow = [bool]$identity
            }
            windowRect = [ordered]@{
                x = $(if ($state.monitorIndex -eq 0) { 100 } else { 2020 })
                y = 120
                width = $state.width + 16
                height = $state.height + 39
            }
            clientRect = [ordered]@{
                x = $(if ($state.monitorIndex -eq 0) { 108 } else { 2028 })
                y = 151
                width = $state.width
                height = $state.height
            }
            showCmd = [int]$state.showCmd
            dpi = [ordered]@{
                window = [int]$dpi
                monitorEffective = [int]$dpi
                awarenessPerMonitor = $true
                valid = $true
                error = ''
            }
            monitor = [ordered]@{
                handle = $monitorHandle
                handleValue = [long]$(if ($state.monitorIndex -eq 0) { 16 } else { 32 })
                device = 'TEST-DISPLAY'
                x = $monitorX
                y = 0
                width = 1920
                height = 1080
                workX = $monitorX
                workY = 0
                workWidth = 1920
                workHeight = 1040
                effectiveDpi = [int]$dpi
            }
            errors = @()
        }
    }.GetNewClosure()
    return [pscustomobject]@{
        simulation = $Simulation
        state = $state
        Open = {
            param([int]$RequestedPid, [long]$RequestedCreation, [string]$Title)
            if ($WrongOpenIdentity -or $RequestedPid -ne $TargetPid -or $RequestedCreation -ne $Creation) {
                return [ordered]@{ ok = $false; qpc = $null; process = $null; window = $null; errors = @('process identity mismatch') }
            }
            [ordered]@{
                ok = $true
                qpc = [ordered]@{ kind = 'qpc'; host = $state.host; bootId = $state.bootId; frequencyHz = [long]$state.frequency }
                process = [ordered]@{
                    pid = $TargetPid; creationFileTimeUtc = $Creation
                    creationTimeUtc = [DateTime]::FromFileTimeUtc($Creation).ToString('o')
                    alive = $true; identityMatches = $true; imagePath = 'C:\synthetic\qemu-system-x86_64.exe'
                }
                window = [ordered]@{
                    handle = '0x100'; pid = $TargetPid; class = 'SDL_app'
                    title = 'QEMU (stage2-test-0)'; visible = $true; minimized = $false; sameKnownWindow = $true
                }
                errors = @()
            }
        }.GetNewClosure()
        GetSnapshot = $snapshot
        ResizeClient = {
            param([int]$Width, [int]$Height)
            $state.mutationCount++
            $state.showCmd = 1
            if ($FailResize -and $Width -eq 960) {
                $state.width = 1024
                $state.height = 576
            } else {
                $state.width = $Width
                $state.height = $Height
            }
            if ($LoseIdentityAfterResize) { $state.identityLost = $true }
            [ordered]@{ ok = $true; error = '' }
        }.GetNewClosure()
        Maximize = {
            $state.mutationCount++
            $state.width = 1920
            $state.height = 1040
            $state.showCmd = 3
            [ordered]@{ ok = $true; error = '' }
        }.GetNewClosure()
        RestoreOriginal = {
            $state.mutationCount++
            $state.width = $state.initialWidth
            $state.height = $state.initialHeight
            $state.monitorIndex = 0
            $state.showCmd = 1
            if ($BadRestore) { $state.width = $state.initialWidth + 5 }
            [ordered]@{ ok = $true; error = '' }
        }.GetNewClosure()
        PlanCrossMonitorDpi = {
            if ($NoMixedDpi) {
                return [ordered]@{ available = $false; targetHandleValue = 0; target = $null; reason = 'no second DPI' }
            }
            [ordered]@{
                available = $true; targetHandleValue = 32
                target = [ordered]@{ handle = '0x20'; effectiveDpi = 144 }
                reason = ''
            }
        }.GetNewClosure()
        MoveToMonitor = {
            param([long]$HandleValue)
            $state.mutationCount++
            if ($NoMixedDpi -or $HandleValue -ne 32) { return [ordered]@{ ok = $false; error = 'target monitor unavailable' } }
            $state.monitorIndex = 1
            $state.showCmd = 1
            [ordered]@{ ok = $true; error = '' }
        }.GetNewClosure()
        ResetCapture = {
            $state.captureCount = 0
            $state.captureHadPrevious = $false
            $true
        }.GetNewClosure()
        Capture = {
            param([string]$Path)
            $width = $state.width
            $height = $state.height
            $variant = $state.captureCount + 1
            New-Stage2DisplayTestPng -Path $Path -Width $width -Height $height -Variant $variant
            $hasPrevious = $state.captureHadPrevious
            $state.captureHadPrevious = $true
            $state.captureCount++
            [ordered]@{
                ok = $true
                width = $width
                height = $height
                nonBlackFraction = 0.9
                uniqueColors = 12
                hasPrevious = [bool]$hasPrevious
                changedFraction = $(if ($hasPrevious) { 0.2 } else { 0.0 })
                pixelHash = ('synthetic-' + $variant)
                error = ''
            }
        }.GetNewClosure()
        Close = {
            $state.closed = $true
            $true
        }.GetNewClosure()
    }
}

function Invoke-Stage2DisplayFixture {
    param(
        [string]$Name,
        [Parameter(Mandatory)]$Backend,
        [int]$Frames = 2
    )
    $output = Join-Path $testRoot ($Name + '.json')
    $evidence = Invoke-Stage2DisplaySession -Backend $Backend -TargetPid 4242 `
        -CreationFileTimeUtc 133900000000000000 -OutputPath $output `
        -ExpectedWindowTitle 'QEMU (stage2-test-0)' -Frames $Frames `
        -IntervalMilliseconds 0 -SettleMilliseconds 0 -BudgetSeconds 60
    Write-Stage2DisplayTestJson -Path $output -Value $evidence
    return [pscustomobject]@{ path = $output; evidence = $evidence }
}

try {
    $null = New-Stage2Win32DisplayBackend
    $happy = Invoke-Stage2DisplayFixture -Name 'happy' -Backend (New-Stage2FakeDisplayBackend)
    Assert-Stage2DisplayCondition $happy.evidence.ok 'Happy display run did not pass.'
    $names = @($happy.evidence.scenarios | ForEach-Object { $_.name })
    foreach ($required in (Get-Stage2DisplayRequiredNames)) {
        Assert-Stage2DisplayCondition ($names -contains $required) "Missing scenario $required."
    }
    $cross = @($happy.evidence.scenarios | Where-Object { $_.name -eq 'cross-monitor-dpi' })[0]
    Assert-Stage2DisplayCondition ($cross.after.dpi.window -eq 144) 'Cross-monitor DPI transition was not recorded.'
    $final = $happy.evidence.restore
    Assert-Stage2DisplayCondition (Test-Stage2PlacementEqual -Left $final.after -Right $happy.evidence.initial) 'Restore readback differs from initial.'
    $screenshotCount = @(Get-ChildItem -LiteralPath ($happy.path + '.frames') -Filter '*.png').Count
    Assert-Stage2DisplayCondition ($screenshotCount -eq 16) "Expected 16 saved screenshots, found $screenshotCount."
    Write-Output 'display happy path passed'

    $wrong = New-Stage2FakeDisplayBackend -WrongOpenIdentity $true
    $wrongPath = Join-Path $testRoot 'wrong-identity.json'
    $failedOpen = $false
    try {
        $null = Invoke-Stage2DisplaySession -Backend $wrong -TargetPid 4242 -CreationFileTimeUtc 133900000000000000 `
            -OutputPath $wrongPath -ExpectedWindowTitle 'QEMU (stage2-test-0)' -Frames 2 -IntervalMilliseconds 0 -SettleMilliseconds 0 -BudgetSeconds 30
    } catch {
        $failedOpen = $true
    }
    Assert-Stage2DisplayCondition $failedOpen 'Wrong process identity was not refused.'
    Assert-Stage2DisplayCondition ($wrong.state.mutationCount -eq 0) 'Window was mutated before exact identity was established.'
    Write-Output 'wrong identity refusal passed'

    $tooSmall = Invoke-Stage2DisplayFixture -Name 'size-failure' -Backend (New-Stage2FakeDisplayBackend -FailResize $true)
    Assert-Stage2DisplayCondition (-not $tooSmall.evidence.ok) 'Actual client mismatch was incorrectly accepted.'
    $sizeScenario = @($tooSmall.evidence.scenarios | Where-Object { $_.name -eq 'resize-960x540' })[0]
    Assert-Stage2DisplayCondition ($sizeScenario.errors -contains 'requested_client_size_not_reached') 'Actual client mismatch was not retained.'
    Write-Output 'actual client mismatch retention passed'

    $noDpi = Invoke-Stage2DisplayFixture -Name 'no-dpi' -Backend (New-Stage2FakeDisplayBackend -NoMixedDpi $true)
    Assert-Stage2DisplayCondition (-not $noDpi.evidence.ok) 'Missing mixed-DPI monitor was incorrectly accepted.'
    $noDpiScenario = @($noDpi.evidence.scenarios | Where-Object { $_.name -eq 'cross-monitor-dpi' })[0]
    Assert-Stage2DisplayCondition ($noDpiScenario.errors -contains 'mixed_dpi_monitor_unavailable') 'Unavailable cross-DPI state was not retained.'
    Write-Output 'missing mixed-DPI refusal passed'

    $badRestore = Invoke-Stage2DisplayFixture -Name 'bad-restore' -Backend (New-Stage2FakeDisplayBackend -BadRestore $true)
    Assert-Stage2DisplayCondition (-not $badRestore.evidence.ok) 'Bad restore readback was incorrectly accepted.'
    $restoreScenario = @($badRestore.evidence.scenarios | Where-Object { $_.name -eq 'restore' })[0]
    Assert-Stage2DisplayCondition ($restoreScenario.errors -contains 'restore_readback_mismatch') 'Restore mismatch was not retained.'
    Write-Output 'restore readback refusal passed'

    $lost = New-Stage2FakeDisplayBackend -LoseIdentityAfterResize $true
    $lostFixture = Invoke-Stage2DisplayFixture -Name 'lost-identity' -Backend $lost
    Assert-Stage2DisplayCondition (-not $lostFixture.evidence.ok) 'Lost process identity was incorrectly accepted.'
    Assert-Stage2DisplayCondition ($lost.state.mutationCount -eq 1) 'Further window mutations occurred after identity loss.'
    Write-Output 'mid-run identity loss containment passed'

    $static = New-Stage2FakeDisplayBackend
    $originalCapture = $static.Capture
    $static.Capture = {
        param($Path)
        $frame = & $originalCapture $Path
        $frame.changedFraction = 0
        return $frame
    }.GetNewClosure()
    $frozen = Invoke-Stage2DisplayFixture 'frozen' $static
    Assert-Stage2DisplayCondition (!$frozen.evidence.ok -and !$static.state.mutationCount) 'Static screenshots accepted'
    $broken = New-Stage2FakeDisplayBackend
    $broken.Maximize = { throw 'simulated exception' }
    $failure = Invoke-Stage2DisplayFixture 'exception' $broken
    Assert-Stage2DisplayCondition (!$failure.evidence.ok -and $failure.evidence.restore.verified -and $broken.state.closed) 'Exception cleanup failed'
    $blocked = $false
    try { $null = Invoke-Stage2DisplayFixture 'happy' (New-Stage2FakeDisplayBackend) } catch { $blocked = $true }
    Assert-Stage2DisplayCondition $blocked 'Existing evidence overwritten'
    $trial = Join-Path $testRoot '01-mixed'
    $null = New-Item -ItemType Directory $trial
    New-Stage2DisplayTestPng (Join-Path $trial 'browser.png') 1920 1080 1
    # Synthesize the exact repeat files. No Firefox, xdotool, SSH or server runs.
    @'
import json, pathlib, runpy, sys
root = pathlib.Path(sys.argv[1])
trial = root/'01-mixed'
summary = runpy.run_path(sys.argv[2])
def write(path, data):
    with path.open('x') as f:
        json.dump(data,f)
boot = 'guest-boot-display'
page = 'aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee'
clock = dict(schema=2, valid=True, boot_id=boot, host_counter=dict(kind='qpc',frequency_hz=10**7,
    boot_id='11111111-2222-3333-4444-555555555555',host='TEST-HOST'),samples=[dict(
    host_counter_before_tick=t-5,host_counter_after_tick=t+5,host_before_ns=t*100,
    host_wall_before_tick=t-10,host_wall_before_end_tick=t-6,guest=dict(monotonic_ns=t*100,unix_ns=t*100))
    for t in (10**7,10**8,4*10**8)])
write(root/'clock.json',clock)
res = dict(command=['xrandr','--current'],code=0,stdout='Screen 0: current 1920 x 1080, maximum 8192 x 8192\nVirtual-1 connected primary 1920x1080+0+0\n   1920x1080  60.00*+')
write(root/'context.json',dict(resolution=res,boot_id=boot,label='test',environment=dict(XDG_SESSION_TYPE='x11')))
write(trial/'screen-result.json',res)
write(trial/'screenshot-result.json',dict(command=['gnome-screenshot','-f','/trial/01-mixed/browser.png'],code=0))
geometry = dict(width=1920,height=1080,dpr=1,screenWidth=1920,screenHeight=1080)
frames = [dict(index=i,raf=t,callbackStart=t+.2,drawMs=1,interval=20 if i else None,measured=t>2100,
               visibility='visible',**geometry) for i,t in enumerate(range(100,22101,20))]
log, samples = [], []
for i,t in enumerate([0,40,80,4100,8100,12100,16100,20100,22200,22300,22400]):
    row = dict(sequence=i,guestBootId=boot,pageId=page,guestReceiveMonotonicNs=str((6005+t)*10**6),
               guestSendMonotonicNs=str((6006+t)*10**6),phase='before-warmup' if i<3 else 'measuring' if i<8 else 'after-measurement')
    log.append(row)
    samples.append(dict(row,browserBeforeMs=t,browserAfterMs=t+10))
with (trial/'browser-anchors.jsonl').open('x') as f:
    for row in log:
        print(json.dumps(row),file=f)
write(trial/'input-injection.json',dict(sequence=3,pageId=page,guestBootId=boot,measuringAnchor=log[3],sent=True,attempts=1,
    anchor_observed_guest_monotonic_ns='15000000000',send_before_guest_monotonic_ns='15010000000',send_after_guest_monotonic_ns='15020000000',
    results=[dict(command=['xdotool','search','--onlyvisible','--pid','777'],code=0,stdout='123\n'),
             dict(command=['xdotool','windowactivate','--sync','123'],code=0),
             dict(command=['xdotool','key','--clearmodifiers',*'abcde'],code=0)]))
browser = dict(mode='test',schemaVersion=2,workload='mixed',utc='2026-12-16T00:00:00Z',timeOrigin=1,
    validVisibleRun=True,visibility='visible',visibilityChanges=[dict(state='visible',time=0)],resizeEvents=[],
    viewport=geometry,canvas=dict(width=1920,height=1080),frames=frames,frameIntervals=dict(count=1000,samples=[20]*1000),
    inputSamples=[dict(key=k) for k in 'abcde'],webgl=dict(available=True,pixelPass=True,contextLost=False,finalError=0,centerPixel=[242,115,31,255]),
    browserGuestAnchors=dict(schemaVersion=1,pageId=page,guestBootId=boot,timeOrigin=1,samples=samples,errors=[],valid=True))
write(trial/'browser.json',browser)
def check(label,code=1,display='happy',clock='clock',folder=trial):
    output = root/(label+'.json')
    actual = summary['main'](['--display',str(root/(display+'.json')),'--browser',str(folder/'browser.json'),
        '--clock',str(root/(clock+'.json')),'--drift-ppm','1000','--output',str(output)])
    assert actual == code,(label,actual,output.read_text()[:500])
    if code != 2:
        result = json.loads(output.read_text())
        assert result['valid'] == (code==0) and (code or len(result['associations'])==7)
    print(label,'passed')
check('summary',0)
check('summary',2,display='wrong-identity')
doc=json.loads((root/'happy.json').read_text())
doc['simulation']=True
write(root/'sim.json',doc)
check('reject-simulation',display='sim')
doc['simulation']=False
doc['scenarios'][0]['after']['window']['title']='other'
write(root/'other.json',doc)
check('reject-title',display='other')
doc['scenarios'][0]['after']['window']['title']=doc['target']['window']['title']
first, second=doc['initialCapture']['frames']
second.update(file=first['file'],sha256=first['sha256'])
write(root/'still.json',doc)
check('reject-static-pixels',display='still')
clock['host_counter']['boot_id']='other'
write(root/'wrong-clock.json',clock)
check('reject-clock',clock='wrong-clock')
for label in ['pixel','inactive','missing']:
    other=root/('bad-'+label+'-mixed')
    other.mkdir()
    if label=='pixel': browser['webgl']['centerPixel'][0]=0
    if label=='inactive': browser['frames'][155]['visibility']='hidden'
    write(other/'browser.json',browser)
    check('reject-'+label,folder=other)
    browser['webgl']['centerPixel'][0]=242
    browser['frames'][155]['visibility']='visible'
'@ | python -B - $testRoot (Join-Path $PSScriptRoot 'stage2-display-summary.py')
    if ($LASTEXITCODE) { throw 'Offline display summary tests failed' }
    Write-Output "Evidence: $testRoot"
} catch { throw }
