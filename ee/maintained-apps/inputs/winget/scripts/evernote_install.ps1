# Learn more about .exe install scripts:
# http://fleetdm.com/learn-more-about/exe-install-scripts

$exeFilePath = "${env:INSTALLER_PATH}"
$timeoutMinutes = 3

try {

# Evernote's NSIS installer defaults to a per-user install; /allusers makes it
# machine-wide.

# A setup copy left waiting on a message box by an earlier run makes every new
# setup exit with code 2, so stop it. Evernote's own files carry the same version
# stamp, so match only images outside an install directory.
$installDirs = @(Get-ChildItem -Path @(
        'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall',
        'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall'
    ) -ErrorAction SilentlyContinue |
    ForEach-Object { Get-ItemProperty $_.PSPath -ErrorAction SilentlyContinue } |
    Where-Object { $_.DisplayName -like 'Evernote*' -and $_.InstallLocation } |
    ForEach-Object { $_.InstallLocation.TrimEnd('\') })
$programFiles = if (${env:ProgramFiles(x86)}) { ${env:ProgramFiles(x86)} } else { ${env:ProgramFiles} }
$installDirs += (Join-Path $programFiles 'Evernote')
$installDirs = @($installDirs | Select-Object -Unique)

$getStrandedSetup = {
    @(Get-Process -ErrorAction SilentlyContinue | Where-Object {
        $procPath = $_.Path
        if (-not $procPath) { return $false }
        $versionInfo = (Get-Item $procPath -ErrorAction SilentlyContinue).VersionInfo
        if ($versionInfo.ProductName -ne 'Evernote') { return $false }
        foreach ($dir in $installDirs) {
            if ($procPath.StartsWith("$dir\", [System.StringComparison]::OrdinalIgnoreCase)) { return $false }
        }
        return $true
    })
}
$stranded = & $getStrandedSetup
foreach ($proc in $stranded) {
    Write-Host "Stopping Evernote setup left behind by an earlier install (PID $($proc.Id))."
    & taskkill.exe /PID $proc.Id /T /F | Out-Null
}
$stranded | Wait-Process -Timeout 30 -ErrorAction SilentlyContinue

# Wait-Process reports a timeout as a non-terminating error, so confirm they
# really stopped rather than letting setup abort on the mutex again.
$stillRunning = & $getStrandedSetup
if ($stillRunning.Count) {
    Write-Host "Error: Evernote setup from an earlier install is still running ($(($stillRunning | ForEach-Object { "$($_.Name) ($($_.Id))" }) -join ', ')). Restart the host and try again."
    Exit 1
}

# Setup can't replace a running Evernote and waits on a prompt nobody can
# answer, so quit Evernote first. Unsaved changes are lost.
$getRunningApp = {
    @(Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | Where-Object {
        $procPath = $_.ExecutablePath
        if (-not $procPath) { return $false }
        foreach ($dir in $installDirs) {
            if ($procPath.StartsWith("$dir\", [System.StringComparison]::OrdinalIgnoreCase)) { return $true }
        }
        return $false
    })
}
$running = & $getRunningApp
if ($running.Count) {
    Write-Host "Stopping Evernote ($($running.Count) processes) before installing."
    foreach ($proc in $running) {
        Stop-Process -Id $proc.ProcessId -Force -ErrorAction SilentlyContinue
    }
    $deadline = (Get-Date).AddSeconds(30)
    while (($running = & $getRunningApp).Count -and (Get-Date) -lt $deadline) {
        Start-Sleep -Seconds 1
    }
    if ($running.Count) {
        $names = ($running | ForEach-Object { "$($_.Name) ($($_.ProcessId))" }) -join ', '
        Write-Host "Error: Evernote is still running ($names). Close it and try again."
        Exit 1
    }
}

# The NSIS self-extractor intermittently dies with 0xc0000005 (exit code
# -1073741819) and succeeds on the next run, so retry on that code only.
$maxAttempts = 3
$exitCode = 1

for ($attempt = 1; $attempt -le $maxAttempts; $attempt++) {
  $process = Start-Process -FilePath "$exeFilePath" -ArgumentList "/allusers /S" -PassThru
  # Without a cached handle, ExitCode is empty once the process has exited.
  $null = $process.Handle

  # Bound the run: setup stopped on one of its own message boxes would otherwise
  # hold the mutex for good and break every later install on this host.
  if (-not $process.WaitForExit($timeoutMinutes * 60 * 1000)) {
    Write-Host "The installer didn't finish within $timeoutMinutes minutes."
    & taskkill.exe /PID $process.Id /T /F | Out-Null
    Exit 1
  }

  $exitCode = $process.ExitCode

  Write-Host "Install exit code: $exitCode (attempt $attempt of $maxAttempts)"

  if ($exitCode -ne -1073741819) {
    Exit $exitCode
  }

  Start-Sleep -Seconds 10
}

Exit $exitCode

} catch {
  Write-Host "Error: $_"
  Exit 1
}
