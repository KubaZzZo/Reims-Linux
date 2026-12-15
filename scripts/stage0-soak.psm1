# Read-only QMP and sampling helpers. No dependency on Pester or QEMU binaries.
Set-StrictMode -Version Latest

function Get-Stage0QmpSnapshot {
    [CmdletBinding()]
    param([Parameter(Mandatory)][string]$SocketPath, [ValidateRange(1, 60)][int]$TimeoutSeconds = 10)
    $socket = [Net.Sockets.Socket]::new([Net.Sockets.AddressFamily]::Unix,
        [Net.Sockets.SocketType]::Stream, [Net.Sockets.ProtocolType]::Unspecified)
    $timer = [Diagnostics.Stopwatch]::StartNew()
    $stream = $reader = $writer = $null
    $events = [Collections.Generic.List[object]]::new()
    function Read-Reply {
        $remaining = $TimeoutSeconds - $timer.Elapsed.TotalSeconds
        if ($remaining -le 0) { throw 'QMP snapshot deadline exceeded' }
        $line = $reader.ReadLineAsync().WaitAsync([TimeSpan]::FromSeconds($remaining)).GetAwaiter().GetResult()
        if ($null -eq $line) { throw 'QMP closed the connection' }
        return ConvertFrom-Json -InputObject $line -AsHashtable -ErrorAction Stop
    }
    try {
        $connect = $socket.ConnectAsync([Net.Sockets.UnixDomainSocketEndPoint]::new($SocketPath))
        $connect.WaitAsync([TimeSpan]::FromSeconds($TimeoutSeconds)).GetAwaiter().GetResult() | Out-Null
        $stream = [Net.Sockets.NetworkStream]::new($socket, $false)
        $stream.WriteTimeout = $TimeoutSeconds * 1000
        $reader = [IO.StreamReader]::new($stream, [Text.Encoding]::UTF8, $false, 4096, $true)
        $writer = [IO.StreamWriter]::new($stream, [Text.UTF8Encoding]::new($false), 4096, $true)
        $writer.AutoFlush = $true
        $greeting = Read-Reply
        if (-not $greeting.ContainsKey('QMP')) { throw 'Missing QMP greeting' }
        $result = @{ greeting = $greeting['QMP']; events = $events }
        $sequence = 0
        # Intentionally a fixed list: no caller-supplied QMP command or guest input.
        foreach ($command in @('qmp_capabilities', 'query-status', 'query-blockstats', 'query-block')) {
            $sequence++
            $writer.WriteLine((@{execute = $command; id = $sequence} | ConvertTo-Json -Compress))
            $eventCount = 0
            do {
                $reply = Read-Reply
                if ($reply.ContainsKey('event')) {
                    $events.Add($reply)
                    $eventCount++
                    if ($eventCount -gt 128) { throw 'QMP event flood' }
                } else { break }
            } while ($true)
            if ($reply['id'] -ne $sequence) { throw 'QMP reply ID mismatch' }
            if ($reply.ContainsKey('error')) {
                throw ('QMP {0}: {1}' -f $command, ($reply['error'] | ConvertTo-Json -Compress))
            }
            if (-not $reply.ContainsKey('return')) { throw 'QMP reply missing return' }
            $result[$command] = $reply['return']
        }
        return $result
    } finally {
        if ($writer) { $writer.Dispose() }
        if ($reader) { $reader.Dispose() }
        if ($stream) { $stream.Dispose() }
        $socket.Dispose()
    }
}

function Get-Stage0DiskEvidence {
    param([AllowEmptyCollection()][object[]]$Blocks)
    $required = @('failed_rd_operations', 'failed_wr_operations', 'failed_flush_operations',
        'invalid_rd_operations', 'invalid_wr_operations', 'invalid_flush_operations')
    $rows = @(
        foreach ($block in $Blocks) {
            $stats = $block['stats']
            $counts = @{}
            $missing = @()
            foreach ($name in $required) {
                if ($null -eq $stats -or -not $stats.ContainsKey($name) -or
                    $null -eq $stats[$name] -or $stats[$name] -is [string] -or
                    $stats[$name] -is [bool] -or [decimal]$stats[$name] -lt 0) {
                    $missing += $name
                } else { $counts[$name] = [decimal]$stats[$name] }
            }
            [ordered]@{ device = $block['device']; node_name = $block['node-name'];
                counts = $counts; missing = $missing }
        }
    )
    return ,$rows
}

function Invoke-Stage0Sampling {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][double]$DurationSeconds,
        [Parameter(Mandatory)][double]$IntervalSeconds,
        [Parameter(Mandatory)][scriptblock]$ReadSample,
        [Parameter(Mandatory)][scriptblock]$WriteRecord,
        # Fixture timing can be independent of host scheduling. Normal callers
        # use the real monotonic stopwatch and sleep below.
        [scriptblock]$GetElapsedSeconds,
        [scriptblock]$WaitInterval
    )
    if ($DurationSeconds -le 0 -or $IntervalSeconds -le 0) { throw 'Duration and interval must be positive' }
    $timer = [Diagnostics.Stopwatch]::StartNew()
    if ($null -eq $GetElapsedSeconds) {
        $GetElapsedSeconds = { $timer.Elapsed.TotalSeconds }.GetNewClosure()
    }
    if ($null -eq $WaitInterval) {
        $WaitInterval = { param($seconds) Start-Sleep -Milliseconds ([int][Math]::Ceiling($seconds * 1000)) }
    }
    $started = [DateTime]::UtcNow
    $samples = 0
    $anomalies = 0
    $fatal = $null
    $lastElapsed = $null
    $maxGap = 0.0
    try {
        do {
            $sampleStarted = & $GetElapsedSeconds
            $sample = & $ReadSample
            $sample['kind'] = 'sample'
            $sample['utc'] = [DateTime]::UtcNow.ToString('o')
            $sample['elapsed_seconds'] = & $GetElapsedSeconds
            $sample['collection_seconds'] = $sample['elapsed_seconds'] - $sampleStarted
            if ($sample['collection_seconds'] -gt $IntervalSeconds * 2) {
                $sample['anomalies'] += 'sample_collection_exceeds_two_intervals'
            }
            if ($null -ne $lastElapsed) {
                $gap = $sample['elapsed_seconds'] - $lastElapsed
                $maxGap = [Math]::Max($maxGap, $gap)
                if ($gap -gt $IntervalSeconds * 2) {
                    $sample['anomalies'] += 'sampling_gap_exceeds_two_intervals'
                }
            }
            $lastElapsed = $sample['elapsed_seconds']
            $anomalies += @($sample['anomalies']).Count
            $samples++
            & $WriteRecord $sample
            if ($sample['fatal']) { $fatal = [string]$sample['fatal']; break }
            if ((& $GetElapsedSeconds) -ge $DurationSeconds) { break }
            $wait = [Math]::Min($IntervalSeconds, $DurationSeconds - (& $GetElapsedSeconds))
            & $WaitInterval $wait
        } while ($true)
    } catch {
        $fatal = $_.Exception.Message
        $anomalies++
    } finally {
        $elapsed = & $GetElapsedSeconds
        $summary = [ordered]@{ kind = 'summary'; started_utc = $started.ToString('o');
            finished_utc = [DateTime]::UtcNow.ToString('o'); requested_seconds = $DurationSeconds;
            elapsed_seconds = $elapsed; sample_count = $samples; anomaly_count = $anomalies;
            maximum_sample_gap_seconds = $maxGap; fatal = $fatal;
            completed = ($null -eq $fatal -and $elapsed -ge $DurationSeconds);
            clean = ($null -eq $fatal -and $anomalies -eq 0 -and $elapsed -ge $DurationSeconds) }
        & $WriteRecord $summary
    }
    return $summary
}

Export-ModuleMember -Function Get-Stage0QmpSnapshot, Get-Stage0DiskEvidence, Invoke-Stage0Sampling
