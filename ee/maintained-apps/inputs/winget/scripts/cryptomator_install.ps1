# Learn more about .msi install scripts:
# http://fleetdm.com/learn-more-about/msi-install-scripts
#
# The Cryptomator MSI aborts with exit code 1603 when any cryptomator.exe is
# running, because a silent install can't ask the user to close it. Stop the
# app first. Unlocked vaults are locked without warning.

$logFile = "${env:TEMP}/fleet-install-software.log"

# 3010 = reboot required, 1641 = reboot initiated
$successCodes = @(0, 3010, 1641)

try {

$installDirs = @(Join-Path $env:ProgramFiles "Cryptomator")
$inst = New-Object -ComObject "WindowsInstaller.Installer"
foreach ($productCode in $inst.RelatedProducts('{BDA45523-42B1-4CAE-9354-A45475ED4775}')) {
  try { $installDirs += $inst.ProductInfo($productCode, "InstallLocation") } catch {}
}
$installDirs = $installDirs | Where-Object { $_ } |
  ForEach-Object { $_.TrimEnd('\') + '\' } | Select-Object -Unique

# The MSI's check matches cryptomator.exe by name, wherever it runs from.
$getRunning = {
  @(Get-Process -ErrorAction SilentlyContinue | Where-Object {
    $proc = $_
    $proc.Name -eq "Cryptomator" -or
      ($proc.Path -and ($installDirs | Where-Object { $proc.Path.StartsWith($_, [StringComparison]::OrdinalIgnoreCase) }))
  })
}
$running = & $getRunning
foreach ($proc in $running) {
  Write-Host "Stopping $($proc.Name) (PID $($proc.Id)) before installing."
  Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
}

# Wait-Process can return before the processes exit, so poll instead.
$stopwatch = [Diagnostics.Stopwatch]::StartNew()
while (($stillRunning = & $getRunning).Count -and $stopwatch.Elapsed.TotalSeconds -lt 30) {
  Start-Sleep -Seconds 1
}
if ($stillRunning.Count) {
  Write-Host "Error: Cryptomator is still running ($(($stillRunning | ForEach-Object { "$($_.Name) ($($_.Id))" }) -join ', ')). Quit it and try again."
  Exit 1
}

$installProcess = Start-Process msiexec.exe `
  -ArgumentList "/quiet /norestart /lv `"${logFile}`" /i `"${env:INSTALLER_PATH}`"" `
  -PassThru -Verb RunAs -Wait

Get-Content $logFile -Tail 500

if ($successCodes -contains $installProcess.ExitCode) {
  Exit 0
}

Exit $installProcess.ExitCode

} catch {
  Write-Host "Error: $_"
  Exit 1
}
