# MSIX: provision machine-wide so the app is available to all users at sign-in, then
# opportunistically register for the currently logged-on console user (via a scheduled
# task in their session) so the app is immediately visible without requiring sign-out.
#
# The Fleet agent runs as Local System on Windows, and Add-AppxPackage cannot run in that
# context (HRESULT 0x80073CF9). The scheduled task is the supported way to register a
# package in a user session from a system-context script.

$softwareName = "Claude"
$taskName = "fleet-install-$softwareName.msix"
$taskRunning = 267009  # SCHED_S_TASK_RUNNING
$stageDir = $null
$serviceName = "CoworkVMService"
$serviceStopped = $false

try {

  $msixPath = $env:INSTALLER_PATH
  if (-not $msixPath) {
    throw "INSTALLER_PATH is not set"
  }

  Add-Type -AssemblyName System.IO.Compression.FileSystem
  $zip = [System.IO.Compression.ZipFile]::OpenRead($msixPath)
  try {
    $reader = New-Object System.IO.StreamReader($zip.GetEntry("AppxManifest.xml").Open())
    [xml]$manifest = $reader.ReadToEnd()
    $reader.Dispose()
  } finally {
    $zip.Dispose()
  }
  $identity = $manifest.Package.Identity

  # Claude updates itself, so the host may already be on a newer version than this installer.
  # Windows won't provision an older version over it (0xc1570118 when the newer version is
  # provisioned, "Element not found" when it's installed only for a user).
  $newer = @(Get-AppxProvisionedPackage -Online | Where-Object { $_.DisplayName -eq $identity.Name }) +
    @(Get-AppxPackage -AllUsers -Name $identity.Name) |
    Where-Object { [version]$_.Version -gt [version]$identity.Version } |
    Sort-Object { [version]$_.Version } -Descending |
    Select-Object -First 1
  if ($newer) {
    Write-Host "$softwareName $($newer.Version) is already on this host, which is newer than this installer ($($identity.Version))."

    # A copy registered only for other users isn't available to the console user, not even
    # after they sign in again, so register the copy that's already on the host for them.
    $userName = (Get-CimInstance Win32_ComputerSystem).UserName
    if (-not $userName -or $userName -notlike "*\*") {
      Write-Host "No interactive user logged on. Nothing to install."
      Exit 0
    }
    $registered = {
      Get-AppxPackage -User $userName -Name $identity.Name |
        Where-Object { [version]$_.Version -ge [version]$identity.Version }
    }
    if (& $registered) {
      Write-Host "It's already registered for '$userName'. Nothing to install."
      Exit 0
    }

    $familyName = (Get-AppxPackage -AllUsers -Name $identity.Name | Select-Object -First 1).PackageFamilyName
    Write-Host "Registering $familyName for '$userName' via scheduled task..."
    $action = New-ScheduledTaskAction -Execute "powershell.exe" `
      -Argument "-NoProfile -WindowStyle Hidden -Command `"Add-AppxPackage -RegisterByFamilyName -MainPackage '$familyName'`""
    $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
    $principal = New-ScheduledTaskPrincipal -UserId $userName -RunLevel Highest
    $task = New-ScheduledTask -Action $action -Settings $settings -Principal $principal
    Register-ScheduledTask -TaskName $taskName -InputObject $task -User $userName -Force | Out-Null
    Start-ScheduledTask -TaskName $taskName

    $startDate = Get-Date
    while (-not (& $registered)) {
      if ((New-TimeSpan -Start $startDate).TotalSeconds -gt 90) {
        Stop-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue
        Write-Host "Error: $softwareName wasn't registered for '$userName' within 90s."
        Exit 1
      }
      Start-Sleep -Seconds 2
    }
    Write-Host "Registered $softwareName for '$userName'."
    Exit 0
  }

  # Once Claude has been opened, its background service keeps the installed version in use,
  # even after Claude is closed, and Windows won't update a package that's in use.
  $service = Get-Service -Name $serviceName -ErrorAction SilentlyContinue
  if ($service -and $service.Status -ne "Stopped") {
    Write-Host "Stopping $serviceName so Claude can be updated..."
    $serviceStopped = $true
    try {
      Stop-Service -Name $serviceName -Force -NoWait -ErrorAction Stop
      $service.WaitForStatus("Stopped", [TimeSpan]::FromSeconds(30))
    } catch {
      Write-Host "Could not stop ${serviceName}: $($_.Exception.Message)"
    }
  }

  Write-Host "Provisioning MSIX for all users..."
  $result = Add-AppxProvisionedPackage -Online -PackagePath $msixPath -SkipLicense -Regions "all" -ErrorAction Stop
  $result | Out-String | Write-Host

  # Claude's Cowork feature requires the Virtual Machine Platform optional feature. Enabling
  # an optional feature requires administrator privileges, which standard users don't have,
  # so it must be done here in the machine context (the Fleet agent runs as Local System) and
  # not in the per-user scheduled task below. -NoRestart defers the reboot that may be needed
  # for the feature to become fully active.
  # See https://support.claude.com/en/articles/12622703-deploy-claude-desktop-for-windows
  try {
    $vmp = Get-WindowsOptionalFeature -Online -FeatureName VirtualMachinePlatform -ErrorAction Stop
    if ($vmp.State -eq "Enabled") {
      Write-Host "Virtual Machine Platform already enabled (required for Cowork)."
    } else {
      Write-Host "Enabling Virtual Machine Platform (required for Cowork)..."
      Enable-WindowsOptionalFeature -Online -FeatureName VirtualMachinePlatform -All -NoRestart -ErrorAction Stop | Out-Null
      Write-Host "Virtual Machine Platform enabled; a restart may be required for Cowork to become available."
    }
  } catch {
    Write-Host "Could not enable Virtual Machine Platform: $($_.Exception.Message). Cowork may be unavailable until it is enabled."
  }

  # Win32_ComputerSystem.UserName returns the console user (DOMAIN\User) or null when no
  # interactive session is active. Other RDP/fast-user-switch sessions won't get the
  # immediate registration; those users will pick it up from the provisioned install at
  # their next sign-in.
  $userName = (Get-CimInstance Win32_ComputerSystem).UserName
  if (-not $userName -or $userName -notlike "*\*") {
    Write-Host "No interactive user logged on; provisioned install will register for each user at sign-in."
    Start-Sleep -Seconds 5
    Exit 0
  }

  Write-Host "Registering MSIX for logged-on user '$userName' via scheduled task..."

  # The task runs elevated as that user, so stage its script in a new folder only SYSTEM
  # and Administrators can write to. Add-AppxPackage reads the package as that user, who
  # can't read Fleet's installer directory, so stage a copy of the package there too.
  $sid = (New-Object System.Security.Principal.NTAccount($userName)).Translate(
    [System.Security.Principal.SecurityIdentifier]).Value
  $security = New-Object System.Security.AccessControl.DirectorySecurity
  $security.SetAccessRuleProtection($true, $false)
  foreach ($grant in @(@("S-1-5-18", "FullControl"), @("S-1-5-32-544", "FullControl"), @($sid, "ReadAndExecute"))) {
    $security.AddAccessRule((New-Object System.Security.AccessControl.FileSystemAccessRule(
      (New-Object System.Security.Principal.SecurityIdentifier($grant[0])), $grant[1],
      "ContainerInherit, ObjectInherit", "None", "Allow")))
  }
  $stageDir = Join-Path $env:ProgramData ("fleet-claude-" + [guid]::NewGuid().ToString("N"))
  [void][System.IO.Directory]::CreateDirectory($stageDir, $security)
  $stagedMsix = Join-Path $stageDir (Split-Path $msixPath -Leaf)
  Copy-Item -LiteralPath $msixPath -Destination $stagedMsix -Force -ErrorAction Stop
  $scriptPath = Join-Path $stageDir "install-$softwareName.ps1"

  $userScript = @'
param([string]$MsixPath)
try {
  Add-AppxPackage -Path $MsixPath -ErrorAction Stop | Out-String | Write-Host
} catch {
  Write-Host "Add-AppxPackage failed: $($_.Exception.Message)"
  exit 1
}
'@

  Set-Content -Path $scriptPath -Value $userScript -Force

  $action = New-ScheduledTaskAction -Execute "powershell.exe" `
    -Argument "-NoProfile -WindowStyle Hidden -ExecutionPolicy Bypass -File `"$scriptPath`" `"$stagedMsix`""
  $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
  $principal = New-ScheduledTaskPrincipal -UserId $userName -RunLevel Highest
  $task = New-ScheduledTask -Action $action -Settings $settings -Principal $principal
  Register-ScheduledTask -TaskName $taskName -InputObject $task -User $userName -Force | Out-Null

  $startDate = Get-Date
  $lastRun = (Get-ScheduledTaskInfo -TaskName $taskName -ErrorAction Stop).LastRunTime
  Start-ScheduledTask -TaskName $taskName

  # Wait for a result rather than for the "Running" state, which a fast task can
  # enter and leave between polls. A task that's still queued hasn't updated
  # LastRunTime yet.
  $code = $null
  Start-Sleep -Seconds 2
  while ($true) {
    $info = Get-ScheduledTaskInfo -TaskName $taskName -ErrorAction Stop
    $state = (Get-ScheduledTask -TaskName $taskName -ErrorAction Stop).State
    if ($info.LastRunTime -ne $lastRun -and $state -ne "Running" -and $info.LastTaskResult -ne $taskRunning) {
      $code = $info.LastTaskResult
      break
    }
    if ((New-TimeSpan -Start $startDate).TotalSeconds -gt 90) {
      Stop-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue
      Write-Host "Per-user registration task did not complete within 90s; provisioned install is still valid."
      break
    }
    Start-Sleep -Seconds 2
  }

  if ($code -eq 0) {
    Write-Host "Per-user registration completed for '$userName'."
  } elseif ($null -ne $code) {
    Write-Host "Per-user registration did not complete cleanly (exit code: $code). Provisioned install is still valid."
  }

  # Windows won't update the app for a user who has it open. Don't report success if
  # they're still on the old version.
  $registered = @(Get-AppxPackage -User $userName -Name $identity.Name)
  if ($registered -and -not ($registered | Where-Object { [version]$_.Version -ge [version]$identity.Version })) {
    Write-Host "Error: '$userName' is still on $softwareName $($registered[0].Version). Close $softwareName and try again."
    Exit 1
  }

  Start-Sleep -Seconds 5
  Exit 0

} catch {
  Write-Host "Error: $_"
  Exit 1
} finally {
  Unregister-ScheduledTask -TaskName $taskName -Confirm:$false -ErrorAction SilentlyContinue | Out-Null
  if ($stageDir -and (Test-Path -LiteralPath $stageDir)) {
    Remove-Item -LiteralPath $stageDir -Recurse -Force -ErrorAction SilentlyContinue
  }
  # The update usually starts the service again. If it didn't, or the install failed, start
  # it here so that Cowork keeps working.
  if ($serviceStopped -and (Get-Service -Name $serviceName -ErrorAction SilentlyContinue)) {
    try {
      Start-Service -Name $serviceName -ErrorAction Stop
    } catch {
      Write-Host "Could not start ${serviceName}: $($_.Exception.Message)"
    }
  }
}
