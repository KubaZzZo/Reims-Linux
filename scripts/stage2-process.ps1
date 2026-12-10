# Bounded execution for the local SSH/SCP clients. Never stops a guest or QEMU.
function Invoke-Stage2Process {
    param(
        [Parameter(Mandatory)][string]$FilePath,
        [string[]]$Arguments = @(),
        [Parameter(Mandatory)][string]$LogPath,
        [Parameter(Mandatory)][datetime]$Deadline,
        [ValidateRange(1024, 16777216)][int]$MaxOutputBytes = 2097152
    )
    if ((Get-Date) -ge $Deadline) { throw 'Process budget expired before launch.' }
    $info = [Diagnostics.ProcessStartInfo]::new()
    $info.FileName = $FilePath
    $info.UseShellExecute = $false
    $info.CreateNoWindow = $true
    $info.RedirectStandardOutput = $true
    $info.RedirectStandardError = $true
    # Quote using the Windows CRT argv rules; no shell interprets these arguments.
    $quoted = foreach ($arg in $Arguments) {
        '"' + [regex]::Replace([regex]::Replace($arg, '(\\*)"', '$1$1\"'), '(\\+)$', '$1$1') + '"'
    }
    $info.Arguments = $quoted -join ' '
    $child = [Diagnostics.Process]::new()
    $child.StartInfo = $info
    $started = Get-Date
    $timedOut = $false
    $limited = $false
    $files = @()
    try {
        $files = @([IO.File]::Create($LogPath), [IO.File]::Create($LogPath + '.stderr.log'))
        if (-not $child.Start()) { throw 'Could not start local client.' }
        $childPID = $child.Id
        $streams = @($child.StandardOutput.BaseStream, $child.StandardError.BaseStream)
        $buffers = @([byte[]]::new(4096), [byte[]]::new(4096))
        $counts = @(0, 0)
        $done = @($false, $false)
        $reads = @($streams[0].ReadAsync($buffers[0], 0, 4096), $streams[1].ReadAsync($buffers[1], 0, 4096))
        while ($true) {
            for ($i = 0; $i -lt 2; $i++) {
                if (-not $done[$i] -and $reads[$i].IsCompleted) {
                    $size = $reads[$i].GetAwaiter().GetResult()
                    if ($size -eq 0) { $done[$i] = $true; continue }
                    $keep = [Math]::Min($size, $MaxOutputBytes - $counts[$i])
                    if ($keep -gt 0) { $files[$i].Write($buffers[$i], 0, $keep); $counts[$i] += $keep }
                    if ($keep -lt $size) { $limited = $true; break }
                    $reads[$i] = $streams[$i].ReadAsync($buffers[$i], 0, 4096)
                }
            }
            if ($limited -or (Get-Date) -ge $Deadline) {
                $timedOut = -not $limited
                if (-not $child.HasExited) { $child.Kill(); $null = $child.WaitForExit(1000) }
                break
            }
            if ($child.HasExited -and $done[0] -and $done[1]) { break }
            Start-Sleep -Milliseconds 20
        }
        $result = [pscustomobject]@{
            pid = $childPID; exitCode = $(if ($child.HasExited) { $child.ExitCode } else { $null })
            timedOut = $timedOut; outputLimited = $limited
            elapsedSeconds = ((Get-Date) - $started).TotalSeconds
            stdoutBytes = $counts[0]; stderrBytes = $counts[1]
            stoppedLocalClientOnly = ($timedOut -or $limited)
        }
        $result | ConvertTo-Json | Set-Content ($LogPath + '.process.json') -Encoding utf8
        return $result
    } finally {
        foreach ($file in $files) { $file.Dispose() }
        $child.Dispose()
    }
}
