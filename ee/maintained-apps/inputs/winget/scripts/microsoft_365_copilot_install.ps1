# The installer is a bootstrapper that downloads the latest Microsoft 365 Copilot MSIX
# and, with --provision, provisions it for every user on the host. Windows registers a
# provisioned package for the signed-in user; if it doesn't, or the user still has an
# older copy (Windows 11 ships the app), register it for them.

$exeFilePath = "${env:INSTALLER_PATH}"
$packageName = "Microsoft.MicrosoftOfficeHub"
$packageFamilyName = "Microsoft.MicrosoftOfficeHub_8wekyb3d8bbwe"
$taskName = "fleet-install-microsoft-365-copilot"
$installTimeoutSeconds = 900
$expectedExitCodes = @(0, 1641, 3010)

function Write-Diag {
  Write-Host "=== DIAG (temporary)"
  Get-AppxProvisionedPackage -Online | Where-Object { $_.DisplayName -eq $packageName } | ForEach-Object {
    Write-Host "provisioned: $($_.PackageName) at $($_.InstallLocation)"
    try {
      [xml]$m = Get-Content -LiteralPath ([Environment]::ExpandEnvironmentVariables("$($_.InstallLocation)")) -Raw
      $m.Bundle.Packages.Package | Where-Object { $_.Type -eq 'application' } | ForEach-Object { Write-Host "  bundle entry: $($_.Type) $($_.Architecture) $($_.Version) $($_.FileName)" }
    } catch { Write-Host "  manifest read failed: $_" }
  }
  Write-Host "whoami: $(whoami); console user: $userName"
  Get-AppxPackage -AllUsers -Name $packageName | ForEach-Object {
    Write-Host "package: $($_.PackageFullName) sig=$($_.SignatureKind) nonremovable=$($_.NonRemovable)"
    $_.PackageUserInformation | ForEach-Object { Write-Host "  user: $($_.UserSecurityId.Username) $($_.InstallState)" }
    try {
      $x = [xml](Get-Content (Join-Path $_.InstallLocation 'AppxManifest.xml') -Raw)
      Write-Host "  DisplayName: $($x.Package.Properties.DisplayName) | PublisherDisplayName: $($x.Package.Properties.PublisherDisplayName)"
    } catch { Write-Host "  manifest read failed: $_" }
  }
  $osq = Get-Command osqueryi, 'C:\Program Files\osquery\osqueryi.exe' -ErrorAction SilentlyContinue | Select-Object -First 1
  if ($osq) {
    Write-Host "osqueryi: $($osq.Source)"
    & $osq.Source --json "SELECT name, version, publisher, install_location FROM programs WHERE install_location LIKE '%MicrosoftOfficeHub%' OR name LIKE '%OfficeHub%' OR name LIKE '%Microsoft 365%';" | ForEach-Object { Write-Host "  $_" }
  } else { Write-Host "osqueryi not on PATH" }
  $log = Get-ChildItem "$env:TEMP", "$env:SystemRoot\Temp", "$env:SystemRoot\SystemTemp" -Filter "xpd_M365CopilotDesktopInstaller_*.log" -ErrorAction SilentlyContinue |
    Sort-Object LastWriteTime -Descending | Select-Object -First 1
  if ($log) {
    Select-String -Path $log.FullName -Pattern 'HighestVersion|VersionDifference|InstallType|Sentinel_|Ring|Skipp|already' |
      Select-Object -Last 12 | ForEach-Object { Write-Host "  log: $($_.Line.Substring(0, [Math]::Min(400, $_.Line.Length)))" }
  }
  Exit 1
}

try {

  # Uninstalling for all users leaves that version marked for removal at each user's
  # next sign-in. Clear those marks so reinstalling the same version isn't undone.
  Get-ChildItem 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Appx\AppxAllUserStore\EndOfLife' -ErrorAction SilentlyContinue |
    Get-ChildItem -ErrorAction SilentlyContinue |
    Where-Object { $_.PSChildName -like "${packageName}_*" } |
    Remove-Item -Recurse -Force -ErrorAction SilentlyContinue

  $installStart = Get-Date
  $process = Start-Process -FilePath $exeFilePath -ArgumentList "--quiet --provision" -PassThru
  # Keeps .ExitCode readable after the process ends.
  $null = $process.Handle
  if (-not $process.WaitForExit($installTimeoutSeconds * 1000)) {
    Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
    Write-Host "Error: the installer did not finish within ${installTimeoutSeconds}s."
    Exit 1
  }
  Write-Host "Install exit code: $($process.ExitCode)"
  if ($expectedExitCodes -notcontains $process.ExitCode) {
    # The exit code alone doesn't say what failed; the bootstrapper's log does.
    $log = Get-ChildItem "$env:TEMP", "$env:SystemRoot\Temp" -Filter "xpd_M365CopilotDesktopInstaller_*.log" -ErrorAction SilentlyContinue |
      Where-Object { $_.LastWriteTime -ge $installStart } |
      Sort-Object LastWriteTime -Descending | Select-Object -First 1
    if ($log) {
      Write-Host "Installer log ($($log.FullName)):"
      Get-Content $log.FullName -Tail 40 | ForEach-Object { Write-Host $_ }
    }
    Exit $process.ExitCode
  }

  $provisioned = @(Get-AppxProvisionedPackage -Online | Where-Object { $_.DisplayName -eq $packageName })
  if (-not $provisioned) {
    Write-Host "Error: $packageName isn't provisioned after the install."
    Exit 1
  }
  # A provisioned bundle's version can differ from the app package's version, which is
  # what Get-AppxPackage reports, so read the app version from the bundle manifest.
  $appVersions = foreach ($p in $provisioned) {
    $manifestPath = [Environment]::ExpandEnvironmentVariables("$($p.InstallLocation)")
    $manifest = $null
    try { [xml]$manifest = Get-Content -LiteralPath $manifestPath -Raw -ErrorAction Stop } catch { }
    $versions = @()
    if ($manifest -and $manifest.Bundle) {
      $versions = @($manifest.Bundle.Packages.Package | Where-Object { $_.Type -eq 'application' } | ForEach-Object { [version]$_.Version })
    } elseif ($manifest -and $manifest.Package) {
      $versions = @([version]$manifest.Package.Identity.Version)
    }
    Write-Host "Provisioned $($p.PackageName) (app version $(if ($versions) { $versions -join ', ' } else { 'unknown' }))."
    if ($versions) { ($versions | Sort-Object)[0] } else { [version]$p.Version }
  }
  $provisionedVersion = @($appVersions | Sort-Object -Descending)[0]

  $userName = (Get-CimInstance Win32_ComputerSystem).UserName
  if (-not $userName -or $userName -notlike "*\*") {
    Write-Host "No interactive user logged on; each user gets the app at sign-in."
    Exit 0
  }

  $registered = {
    @(Get-AppxPackage -User $userName -Name $packageName |
      Where-Object { [version]$_.Version -ge $provisionedVersion }).Count -gt 0
  }
  $startDate = Get-Date
  while (-not (& $registered) -and (New-TimeSpan -Start $startDate).TotalSeconds -lt 30) {
    Start-Sleep -Seconds 2
  }
  if (& $registered) {
    Write-Host "Registered for '$userName'."
    Write-Diag
  }

  Write-Host "Registering $packageFamilyName $provisionedVersion for '$userName' via scheduled task..."
  $action = New-ScheduledTaskAction -Execute "powershell.exe" `
    -Argument "-NoProfile -WindowStyle Hidden -Command `"Add-AppxPackage -RegisterByFamilyName -MainPackage '$packageFamilyName'`""
  $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
  $principal = New-ScheduledTaskPrincipal -UserId $userName -RunLevel Highest
  $task = New-ScheduledTask -Action $action -Settings $settings -Principal $principal
  Register-ScheduledTask -TaskName $taskName -InputObject $task -User $userName -Force | Out-Null
  Start-ScheduledTask -TaskName $taskName

  $startDate = Get-Date
  while (-not (& $registered)) {
    if ((New-TimeSpan -Start $startDate).TotalSeconds -gt 90) {
      Stop-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue
      Write-Host "Error: Microsoft 365 Copilot $provisionedVersion wasn't registered for '$userName' within 90s."
      $userVersions = @(Get-AppxPackage -User $userName -Name $packageName | ForEach-Object { $_.Version })
      Write-Host "Registered for '$userName': $(if ($userVersions) { $userVersions -join ', ' } else { 'none' })."
      Get-WinEvent -FilterHashtable @{ LogName = 'Microsoft-Windows-AppXDeploymentServer/Operational'; Level = 2; StartTime = $installStart } -ErrorAction SilentlyContinue |
        Where-Object { $_.Message -like "*$packageName*" } | Select-Object -First 5 |
        ForEach-Object { Write-Host "AppX error $($_.Id): $($_.Message)" }
      Exit 1
    }
    Start-Sleep -Seconds 2
  }
  Write-Host "Registered for '$userName'."
  Write-Diag

} catch {
  Write-Host "Error: $_"
  Exit 1
} finally {
  Unregister-ScheduledTask -TaskName $taskName -Confirm:$false -ErrorAction SilentlyContinue | Out-Null
}
