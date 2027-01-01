# Removes Commercial Vantage for every user, then the Lenovo Vantage Service and its
# add-ins. Lenovo SUHelper and policies under HKLM\SOFTWARE\Policies\Lenovo are kept.
#
# The removal cmdlets can report errors for removals that succeed, and both the app and
# the service finish uninstalling in the background. So the script waits for them to be
# gone and exits 1603 only if one is still there when the wait runs out.

$packageName = "E046963F.LenovoSettingsforEnterprise"
$serviceName = "LenovoVantageService"
$serviceDisplayName = "Lenovo Vantage Service"
# Under Fleet's 5-minute script timeout, so a failure exits 1603 instead of being killed.
$timeoutSeconds = 240
$timer = [Diagnostics.Stopwatch]::StartNew()

function Get-Provisioned {
  Get-AppxProvisionedPackage -Online -ErrorAction Stop | Where-Object { $_.DisplayName -eq $packageName }
}

function Get-Registered($type) {
  Get-AppxPackage -AllUsers -Name $packageName -PackageTypeFilter $type -ErrorAction Stop
}

# A signed-out user's copy marked "(pending removal)" is removed at their next sign-in,
# and a Staged copy isn't registered for anyone. The queries stop on errors so a failed
# query isn't read as nothing left.
function Test-AppPresent {
  if (@(Get-Provisioned).Count -gt 0) { return $true }
  foreach ($package in @(Get-Registered Main)) {
    foreach ($user in @($package.PackageUserInformation)) {
      $state = $user.InstallState
      if ($state -like 'Staged*') { continue }
      if ($state -notlike '*(pending removal)' -or
          (Test-Path "Registry::HKEY_USERS\$($user.UserSecurityId.Sid)" -ErrorAction Stop)) {
        return $true
      }
    }
  }
  return $false
}

function Get-ServiceEntry {
  Get-ItemProperty -Path @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*',
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'
  ) -ErrorAction SilentlyContinue |
    Where-Object { $_.DisplayName -eq $serviceDisplayName -and $_.Publisher -like 'Lenovo*' } |
    Select-Object -First 1
}

try {
  Get-Process -ErrorAction SilentlyContinue |
    Where-Object { $_.Path -like "*\WindowsApps\${packageName}_*" } |
    Stop-Process -Force -ErrorAction SilentlyContinue

  foreach ($pkg in @(Get-Provisioned)) {
    Write-Host "Removing provisioned package: $($pkg.PackageName)"
    try {
      Remove-AppxProvisionedPackage -Online -PackageName $pkg.PackageName -AllUsers -ErrorAction Stop | Out-Null
    } catch {
      Write-Host "Remove-AppxProvisionedPackage reported: $($_.Exception.Message)"
    }
  }
  # Removing the bundle for all users removes the app package in it.
  foreach ($type in @("Bundle", "Main")) {
    foreach ($app in @(Get-Registered $type)) {
      Write-Host "Removing installed package: $($app.PackageFullName)"
      try {
        Remove-AppxPackage -Package $app.PackageFullName -AllUsers -ErrorAction Stop | Out-Null
      } catch {
        Write-Host "Remove-AppxPackage reported: $($_.Exception.Message)"
      }
    }
  }

  $entry = Get-ServiceEntry
  if ($entry) {
    $command = $entry.QuietUninstallString
    if (-not $command) { throw "$serviceDisplayName has no quiet uninstall command." }
    if ($command -match '^\s*"([^"]+)"\s*(.*)$' -or $command -match '(?i)^\s*(.+?\.exe)\s*(.*)$') {
      $exePath = $Matches[1]
      $exeArgs = $Matches[2].Trim()
    } else {
      throw "Can't read the uninstall command: $command"
    }
    Write-Host "Uninstalling ${serviceDisplayName}: `"$exePath`" $exeArgs"
    $startArgs = @{ FilePath = $exePath; PassThru = $true; ErrorAction = 'Stop' }
    if ($exeArgs) { $startArgs.ArgumentList = $exeArgs }
    $null = Start-Process @startArgs
  } else {
    Write-Host "$serviceDisplayName has no uninstall entry."
  }

  $left = @()
  while ($true) {
    try {
      $left = @()
      if (Test-AppPresent) { $left += "Commercial Vantage" }
      if ((Get-ServiceEntry) -or
          (Get-Service -Name $serviceName -ErrorAction SilentlyContinue) -or
          (Get-Process -Name "VantageServiceUninst" -ErrorAction SilentlyContinue)) { $left += $serviceDisplayName }
      if ($left.Count -eq 0) {
        Write-Host "Commercial Vantage and the $serviceDisplayName are removed."
        Exit 0
      }
    } catch {
      $left = @("unknown")
      Write-Host "Checking what's left failed, retrying: $($_.Exception.Message)"
    }
    if ($timer.Elapsed.TotalSeconds -ge $timeoutSeconds) { break }
    Start-Sleep -Seconds 5
  }

  Write-Host "Still present after ${timeoutSeconds}s: $($left -join ', ')"
  Exit 1603
} catch {
  Write-Host "Error: $_"
  Exit 1603
}
