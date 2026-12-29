# Removes the Microsoft 365 Copilot MSIX (package Microsoft.MicrosoftOfficeHub) provisioned
# and registered for every user.
#
# The removal cmdlets can report errors for removals that succeed, and Windows finishes
# removing the package in the background after they return. So the script removes
# best-effort, then waits for the package to be gone and exits 1603 only if it's still
# there when the wait runs out. Already absent counts as success.

$packageName = "Microsoft.MicrosoftOfficeHub"
$packageFamilyName = "Microsoft.MicrosoftOfficeHub_8wekyb3d8bbwe"
# Under Fleet's 5-minute script timeout, so a failure exits 1603 instead of being killed.
$timeoutSeconds = 240
$start = Get-Date

function Get-Provisioned {
  Get-AppxProvisionedPackage -Online -ErrorAction Stop | Where-Object { $_.DisplayName -eq $packageName }
}

function Get-Registered {
  Get-AppxPackage -AllUsers -Name $packageName -PackageTypeFilter Main -ErrorAction Stop |
    Where-Object { $_.PackageFamilyName -eq $packageFamilyName }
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
