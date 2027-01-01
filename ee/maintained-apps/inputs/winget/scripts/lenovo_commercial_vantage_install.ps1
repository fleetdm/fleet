# Installs Commercial Vantage, the Lenovo Vantage Service, and its add-ins for every user.
# Lenovo's installer first removes Lenovo Vantage and Lenovo Settings, which can't be on
# the same host. It gives users the app at their next sign-in, so this script also
# registers it for users who are signed in now.

$packageName = "E046963F.LenovoSettingsforEnterprise"
$packageFamilyName = "E046963F.LenovoSettingsforEnterprise_k1h2ywk1493x8"
$serviceName = "LenovoVantageService"
$taskName = "fleet-install-lenovo-commercial-vantage"
$installTimeoutSeconds = 2400
$registerTimeoutSeconds = 120
# Under Fleet's 1-hour limit with time left for one more user, so cleanup always runs.
$registerDeadlineSeconds = 3300
$scriptTimer = [Diagnostics.Stopwatch]::StartNew()
$repositoryPath = "Software\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\Repository\Packages"
$workDir = Join-Path $env:TEMP ("fleet-lcv-" + [guid]::NewGuid().ToString("N"))
$exitCode = 0

function Register-ForUser($userAccount, $version) {
  $sid = (New-Object System.Security.Principal.NTAccount($userAccount)).Translate(
    [System.Security.Principal.SecurityIdentifier]).Value
  # Windows lists the package a few seconds before it writes the user's registry entry,
  # which is what software inventory reads. Wait for both.
  $registered = {
    @(Get-AppxPackage -User $userAccount -Name $packageName -ErrorAction SilentlyContinue |
      Where-Object {
        [version]$_.Version -ge $version -and
        (Test-Path -LiteralPath "Registry::HKEY_USERS\$sid\$repositoryPath\$($_.PackageFullName)")
      }).Count -gt 0
  }

  # Windows usually registers a newly provisioned package for signed-in users by itself.
  $timer = [Diagnostics.Stopwatch]::StartNew()
  while (-not (& $registered) -and $timer.Elapsed.TotalSeconds -lt 30) { Start-Sleep -Seconds 2 }
  if (& $registered) {
    Write-Host "Commercial Vantage is registered for '$userAccount'."
    return
  }

  $action = New-ScheduledTaskAction -Execute "powershell.exe" `
    -Argument "-NoProfile -WindowStyle Hidden -Command `"Add-AppxPackage -RegisterByFamilyName -MainPackage '$packageFamilyName'`""
  $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
  $principal = New-ScheduledTaskPrincipal -UserId $userAccount -LogonType Interactive
  $task = New-ScheduledTask -Action $action -Settings $settings -Principal $principal
  Register-ScheduledTask -TaskName $taskName -InputObject $task -Force -ErrorAction Stop | Out-Null
  Start-ScheduledTask -TaskName $taskName -ErrorAction Stop

  $timer.Restart()
  while (-not (& $registered)) {
    if ($timer.Elapsed.TotalSeconds -gt $registerTimeoutSeconds) {
      Stop-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue
      throw "Commercial Vantage wasn't registered for '$userAccount' within ${registerTimeoutSeconds}s. They get it at their next sign-in."
    }
    Start-Sleep -Seconds 2
  }
  Write-Host "Registered Commercial Vantage for '$userAccount'."
}

try {
  if (-not $env:INSTALLER_PATH) { throw "INSTALLER_PATH is not set." }

  # Only SYSTEM and Administrators can write to the folder the installer runs from.
  $security = New-Object System.Security.AccessControl.DirectorySecurity
  $security.SetAccessRuleProtection($true, $false)
  foreach ($sid in @("S-1-5-18", "S-1-5-32-544")) {
    $security.AddAccessRule((New-Object System.Security.AccessControl.FileSystemAccessRule(
      (New-Object System.Security.Principal.SecurityIdentifier($sid)), "FullControl",
      "ContainerInherit, ObjectInherit", "None", "Allow")))
  }
  [void][System.IO.Directory]::CreateDirectory($workDir, $security)

  Add-Type -AssemblyName System.IO.Compression.FileSystem
  [System.IO.Compression.ZipFile]::ExtractToDirectory($env:INSTALLER_PATH, $workDir)
  $installer = Join-Path $workDir "VantageInstaller.exe"
  if (-not (Test-Path -LiteralPath $installer)) { throw "VantageInstaller.exe not found in the zip." }

  # The version being installed, so an older copy left in place isn't taken for success.
  $bundle = Get-ChildItem -LiteralPath (Join-Path $workDir "AppPackage") -Filter "*.msixbundle" | Select-Object -First 1
  if (-not $bundle) { throw "The Commercial Vantage package was not found in the zip." }
  $archive = [System.IO.Compression.ZipFile]::OpenRead($bundle.FullName)
  try {
    $reader = New-Object System.IO.StreamReader($archive.GetEntry("AppxMetadata/AppxBundleManifest.xml").Open())
    $bundleVersion = [version]([xml]$reader.ReadToEnd()).Bundle.Identity.Version
  } finally {
    $archive.Dispose()
  }

  # The arguments are case-sensitive, and the installer exits 0 if it doesn't recognize them.
  $logFile = Join-Path $workDir "fleet-install.log"
  $process = Start-Process -FilePath $installer -ArgumentList "Install -Vantage" `
    -WorkingDirectory $workDir -RedirectStandardOutput $logFile -WindowStyle Hidden -PassThru
  # Keeps .ExitCode readable after the process ends.
  $null = $process.Handle
  $finished = $process.WaitForExit($installTimeoutSeconds * 1000)
  if (-not $finished) { & taskkill.exe /F /T /PID $process.Id 2>&1 | Out-Null }
  Get-Content -LiteralPath $logFile -ErrorAction SilentlyContinue | ForEach-Object { Write-Host $_ }
  if (-not $finished) { throw "The installer did not finish within ${installTimeoutSeconds}s." }
  Write-Host "Install exit code: $($process.ExitCode)"
  # 3010 = reboot required, 1641 = reboot initiated
  if ($process.ExitCode -notin @(0, 3010, 1641)) { throw "The installer failed." }

  $versions = @(Get-AppxProvisionedPackage -Online -ErrorAction Stop |
    Where-Object { $_.DisplayName -eq $packageName } |
    ForEach-Object { [version]$_.Version } | Sort-Object -Descending)
  if ($versions.Count -eq 0) { throw "Commercial Vantage isn't provisioned after the install." }
  if ($versions[0] -lt $bundleVersion) {
    throw "Commercial Vantage $($versions[0]) is still provisioned instead of $bundleVersion."
  }
  if (-not (Get-Service -Name $serviceName -ErrorAction SilentlyContinue)) {
    throw "The Lenovo Vantage Service isn't installed after the install."
  }
  Write-Host "Provisioned Commercial Vantage $($versions[0])."

  # Removing the previous copy marks its version for removal at each user's next sign-in.
  # Clear those marks so reinstalling the same version isn't undone.
  Get-ChildItem 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Appx\AppxAllUserStore\EndOfLife' -ErrorAction SilentlyContinue |
    Get-ChildItem -ErrorAction SilentlyContinue |
    Where-Object { $_.PSChildName -like "${packageName}_*" } |
    Remove-Item -Recurse -Force -ErrorAction SilentlyContinue

  $users = @(Get-CimInstance Win32_Process -Filter 'name = "explorer.exe"' -ErrorAction SilentlyContinue |
    Invoke-CimMethod -MethodName GetOwner -ErrorAction SilentlyContinue |
    Where-Object { $_.User } |
    ForEach-Object { "$($_.Domain)\$($_.User)" } |
    Sort-Object -Unique)
  if ($users.Count -eq 0) { Write-Host "No user is signed in. Each user gets the app at their next sign-in." }
  foreach ($userAccount in $users) {
    try {
      if ($scriptTimer.Elapsed.TotalSeconds -gt $registerDeadlineSeconds) {
        throw "No time left to register Commercial Vantage for '$userAccount'. They get it at their next sign-in."
      }
      Register-ForUser $userAccount $versions[0]
    } catch {
      Write-Host "Error: $_"
      $exitCode = 1
    }
  }
} catch {
  Write-Host "Error: $_"
  $exitCode = 1
} finally {
  Unregister-ScheduledTask -TaskName $taskName -Confirm:$false -ErrorAction SilentlyContinue | Out-Null
  Remove-Item -LiteralPath $workDir -Recurse -Force -ErrorAction SilentlyContinue
}

Exit $exitCode
