# Learn more about .exe install scripts:
# http://fleetdm.com/learn-more-about/exe-install-scripts

$exeFilePath = "${env:INSTALLER_PATH}"

$installTimeoutSeconds = 420
$registrationTimeoutSeconds = 120

# The installer is x86, so on 64-bit Windows it registers under Wow6432Node.
$machineKey = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*'
$machineKey32on64 = 'HKLM:\SOFTWARE\Wow6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'

function Get-LenovoSystemUpdateEntry {
    Get-ChildItem -Path @($machineKey, $machineKey32on64) -ErrorAction SilentlyContinue |
        ForEach-Object { Get-ItemProperty $_.PSPath -ErrorAction SilentlyContinue } |
        Where-Object { $_.DisplayName -eq "Lenovo System Update" } |
        Select-Object -First 1
}

$pf32 = if (${env:ProgramFiles(x86)}) { ${env:ProgramFiles(x86)} } else { $env:ProgramFiles }
$installDirs = @(Join-Path $pf32 'Lenovo\System Update')

function Test-UnderInstallDir {
    param([string]$Path)
    if (-not $Path) { return $false }
    $Path = $Path.TrimStart('"')
    foreach ($dir in $installDirs) {
        if ($Path.StartsWith($dir.TrimEnd('\') + '\', [StringComparison]::OrdinalIgnoreCase)) { return $true }
    }
    return $false
}

# Setup can't replace files held by SUService, Tvsukernel.exe, or UACSdk.exe and
# exits 5. Older uninstalls left those processes running with no app registered.
function Stop-SystemUpdate {
    Get-CimInstance Win32_Service -ErrorAction SilentlyContinue |
        Where-Object { Test-UnderInstallDir $_.PathName } |
        ForEach-Object {
            $name = $_.Name
            Write-Host "Stopping service $name."
            # Stop-Service can wait forever on a hung stop; the process kill below covers that.
            try {
                $svc = Get-Service -Name $name -ErrorAction Stop
                if ($svc.Status -ne 'Stopped') {
                    $svc.Stop()
                    $svc.WaitForStatus('Stopped', [TimeSpan]::FromSeconds(30))
                }
            } catch { Write-Host "Service $name did not stop cleanly: $($_.Exception.Message)" }
        }
    for ($i = 0; $i -lt 10; $i++) {
        $procs = @(Get-CimInstance Win32_Process -ErrorAction SilentlyContinue |
            Where-Object { Test-UnderInstallDir $_.ExecutablePath })
        if ($procs.Count -eq 0) { return }
        foreach ($p in $procs) {
            Write-Host "Stopping $($p.Name) (PID $($p.ProcessId))."
            Stop-Process -Id $p.ProcessId -Force -ErrorAction SilentlyContinue
        }
        Start-Sleep -Seconds 2
    }
}

try {

$existing = Get-LenovoSystemUpdateEntry
if ($existing -and $existing.InstallLocation) {
    $registeredDir = $existing.InstallLocation.Trim('"').TrimEnd('\')
    # Never widen the process match beyond this app's own folder.
    if ((Split-Path $registeredDir -Leaf) -eq 'System Update') { $installDirs += $registeredDir }
}
Stop-SystemUpdate

# -Wait also waits on descendants, so wait on the installer process alone.
$process = Start-Process -FilePath "$exeFilePath" `
  -ArgumentList "/VERYSILENT /SUPPRESSMSGBOXES /NORESTART" `
  -PassThru
# Keeps .ExitCode readable after the process ends.
$null = $process.Handle

$killed = $false
if (-not $process.WaitForExit($installTimeoutSeconds * 1000)) {
  Write-Host "Installer process did not exit within ${installTimeoutSeconds}s, stopping it."
  Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
  $null = $process.WaitForExit(30 * 1000)
  $killed = $true
}

$exitCode = $null
if ($process.HasExited) {
  $exitCode = $process.ExitCode
  Write-Host "Install exit code: $exitCode"
}

# The installer can return before the ARP entry is written.
$elapsed = 0
while (-not (Get-LenovoSystemUpdateEntry) -and ($elapsed -lt $registrationTimeoutSeconds)) {
  Start-Sleep -Seconds 5
  $elapsed += 5
  Write-Host "Waiting for Lenovo System Update to register... ($elapsed seconds)"
}

$entry = Get-LenovoSystemUpdateEntry
if (-not $entry) {
  Write-Host "Lenovo System Update did not register in Add/Remove Programs."
  Exit 1
}
Write-Host "Registered '$($entry.DisplayName)' by '$($entry.Publisher)', version $($entry.DisplayVersion)."

# Registration above is the success signal; a killed process's code means nothing.
if ($killed -or $null -eq $exitCode) { Exit 0 }

# 3010 (reboot required) and 1641 (reboot initiated) are successful installs.
if ($exitCode -eq 3010 -or $exitCode -eq 1641) { Exit 0 }

Exit $exitCode

} catch {
  Write-Host "Error: $_"
  Exit 1
}
