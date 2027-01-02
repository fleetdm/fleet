# Removes the Microsoft 365 Copilot MSIX (package Microsoft.MicrosoftOfficeHub) provisioned
# and registered for every user.
#
# Microsoft's unified Copilot app replaces that MSIX: Edge Update installs "Copilot" to
# Program Files (x86)\Microsoft\Copilot and leaves a sparse Microsoft.MicrosoftOfficeHub
# package in its place. When it's present, this script runs its uninstaller first.
#
# The removal cmdlets can report errors for removals that succeed, and Windows finishes
# removing the package in the background after they return. So the script removes
# best-effort, then waits for the package to be gone and exits 1603 only if it's still
# there when the wait runs out. Already absent counts as success.

$packageName = "Microsoft.MicrosoftOfficeHub"
$packageFamilyName = "Microsoft.MicrosoftOfficeHub_8wekyb3d8bbwe"
# Under Fleet's 5-minute script timeout, so a failure exits 1603 instead of being killed.
$timeoutSeconds = 240
$unifiedAppTimeoutSeconds = 120
$start = Get-Date

function Get-Provisioned {
  Get-AppxProvisionedPackage -Online -ErrorAction Stop | Where-Object { $_.DisplayName -eq $packageName }
}

function Get-Registered {
  Get-AppxPackage -AllUsers -Name $packageName -PackageTypeFilter Main -ErrorAction Stop |
    Where-Object { $_.PackageFamilyName -eq $packageFamilyName }
}

# Matches the unified app the way the exists query does.
function Get-UnifiedAppEntries {
  foreach ($root in 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall',
                    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall') {
    foreach ($sub in @(Get-ChildItem -Path $root -ErrorAction SilentlyContinue)) {
      $key = Get-ItemProperty $sub.PSPath -ErrorAction SilentlyContinue
      $location = "$($key.InstallLocation)".TrimEnd('\')
      if ($key.DisplayName -eq 'Copilot' -and $key.Publisher -eq 'Microsoft Corporation' -and
          $location -like '*\Microsoft\Copilot\Application') {
        [PSCustomObject]@{ KeyPath = $sub.PSPath; Command = "$($key.UninstallString)"; Location = $location }
      }
    }
  }
}

function Remove-UnifiedApp {
  foreach ($entry in @(Get-UnifiedAppEntries)) {
    Write-Host "Removing Copilot ($($entry.KeyPath))"
    $exePath = ""
    $arguments = ""
    if ($entry.Command -match '(?i)msiexec(\.exe)?"?\s+/[IX]\s*(\{[0-9A-F-]{36}\})') {
      $exePath = "$env:SystemRoot\System32\msiexec.exe"
      $arguments = "/x $($matches[2]) /qn /norestart"
    } elseif ($entry.Command -match '^\s*"([^"]+)"\s*(.*)$') {
      $exePath = $matches[1]
      $arguments = $matches[2].Trim()
    } elseif ($entry.Command -match '(?i)^\s*(.+?\.exe)\s*(.*)$') {
      $exePath = $matches[1]
      $arguments = $matches[2].Trim()
    }
    if ($exePath -notlike '*\msiexec.exe' -and $arguments -notmatch '(?i)(^|\s)--force-uninstall($|\s)') {
      $arguments = "$arguments --force-uninstall".Trim()
    }
    if (-not $exePath -or -not (Test-Path -LiteralPath $exePath)) {
      Write-Host "  Uninstaller is missing: $($entry.Command)"
      continue
    }

    # The uninstaller fails if a closing process still holds a file it's deleting.
    for ($waited = 0; $waited -lt 30; $waited++) {
      $running = @(Get-Process -ErrorAction SilentlyContinue |
        Where-Object { $_.Path -and $_.Path.StartsWith("$($entry.Location)\", [System.StringComparison]::OrdinalIgnoreCase) })
      if ($running.Count -eq 0) { break }
      $running | Stop-Process -Force -ErrorAction SilentlyContinue
      Start-Sleep -Seconds 1
    }

    # Success is judged by the entry being gone afterwards, not by the exit code.
    Write-Host "  Uninstall command: $exePath $arguments"
    try {
      $process = Start-Process -FilePath $exePath -ArgumentList $arguments -NoNewWindow -PassThru -ErrorAction Stop
      # Reading Handle now keeps ExitCode available after WaitForExit(timeout).
      $null = $process.Handle
      if ($process.WaitForExit($unifiedAppTimeoutSeconds * 1000)) {
        Write-Host "  Uninstall exit code: $($process.ExitCode)"
      } else {
        Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
        Write-Host "  Timed out waiting for the uninstaller."
      }
    } catch {
      Write-Host "  Could not run the uninstaller: $_"
    }
  }
}

# A provisioned package or a signed-in user's copy counts as left behind. A signed-out
# user's copy counts unless Windows marked it "(pending removal)", which finishes at their
# next sign-in. A Staged entry isn't registered for anyone. The queries stop on errors so
# a failed query isn't read as nothing left.
function Test-PackagePresent {
  if (@(Get-Provisioned).Count -gt 0) {
    return $true
  }
  foreach ($package in @(Get-Registered)) {
    foreach ($user in @($package.PackageUserInformation)) {
      $state = $user.InstallState
      if ($state -like 'Staged*') {
        continue
      }
      if ($state -notlike '*(pending removal)' -or
          (Test-Path "Registry::HKEY_USERS\$($user.UserSecurityId.Sid)" -ErrorAction Stop)) {
        return $true
      }
    }
  }
  return $false
}

try {

  Remove-UnifiedApp
  $unifiedLeft = @(Get-UnifiedAppEntries)
  if ($unifiedLeft.Count -gt 0) {
    Write-Host "Copilot is still registered at: $(($unifiedLeft | ForEach-Object { $_.KeyPath }) -join ', ')"
    Exit 1603
  }

  Get-Process -ErrorAction SilentlyContinue |
    Where-Object { $_.Path -like "*\WindowsApps\${packageName}_*" } |
    Stop-Process -Force -ErrorAction SilentlyContinue

  foreach ($pkg in @(Get-Provisioned)) {
    Write-Host "Removing provisioned package: $($pkg.PackageName)"
    try {
      Remove-AppxProvisionedPackage -Online -PackageName $pkg.PackageName -AllUsers -ErrorAction Stop | Out-String | Write-Host
    } catch {
      Write-Host "Remove-AppxProvisionedPackage reported: $($_.Exception.Message)"
    }
    if ((New-TimeSpan -Start $start).TotalSeconds -gt $timeoutSeconds) { break }
  }

  foreach ($app in @(Get-Registered)) {
    Write-Host "Removing installed package: $($app.PackageFullName)"
    try {
      Remove-AppxPackage -Package $app.PackageFullName -AllUsers -ErrorAction Stop | Out-String | Write-Host
    } catch {
      Write-Host "Remove-AppxPackage reported: $($_.Exception.Message)"
    }
    if ((New-TimeSpan -Start $start).TotalSeconds -gt $timeoutSeconds) { break }
  }

  do {
    try {
      if (-not (Test-PackagePresent)) {
        Write-Host "$packageFamilyName is no longer present."
        Exit 0
      }
    } catch {
      Write-Host "Checking for $packageFamilyName failed, retrying: $($_.Exception.Message)"
    }
    Start-Sleep -Seconds 5
  } while ((New-TimeSpan -Start $start).TotalSeconds -lt $timeoutSeconds)

  Write-Host "$packageFamilyName is still present after removal attempts."
  Exit 1603

} catch {
  Write-Host "Error: $_"
  Exit 1603
}
