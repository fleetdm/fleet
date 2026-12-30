# SSMS 22 ships as a Visual Studio bootstrapper (vs_SSMS.exe) that downloads and
# installs the real payload via the Visual Studio Installer. --wait makes the
# bootstrapper block until the install completes and return its real exit code.
#
# The bootstrapper's default command only creates new instances, so it exits 1
# when SSMS 22 is already installed. An existing instance is updated in place
# instead. -all also finds an instance an earlier update left incomplete (for
# example, waiting on a reboot), which the default vswhere query hides.
$exeFilePath = "${env:INSTALLER_PATH}"
$vswhere = "${env:ProgramFiles(x86)}\Microsoft Visual Studio\Installer\vswhere.exe"
$ExpectedExitCodes = @(0, 1641, 3010)

try {

$instance = $null
if (Test-Path $vswhere) {
  $json = & $vswhere -all -products Microsoft.VisualStudio.Product.Ssms -version "[22.0,23.0)" -format json
  if ($LASTEXITCODE -ne 0) {
    Write-Host "vswhere.exe failed with exit code $LASTEXITCODE"
    Exit 1
  }
  $instances = $json | Out-String | ConvertFrom-Json
  $instance = $instances | Select-Object -First 1
}

if ($instance) {
  $installPath = $instance.installationPath
  $installedVersion = $instance.catalog.productDisplayVersion
  $targetVersion = (Get-Item $exeFilePath).VersionInfo.ProductVersion
  Write-Host "Found SQL Server Management Studio $installedVersion at: $installPath, updating it to $targetVersion"

  # The update can't replace files a running SSMS holds: it finishes with 3010
  # and leaves the instance waiting on a reboot. Fleet runs as SYSTEM, outside
  # the user's session, so it can't ask SSMS to close: stop it first. Unsaved
  # queries are lost. A same-version reinstall changes nothing, so SSMS is left
  # running.
  if ($installedVersion -ne $targetVersion) {
    foreach ($proc in @(Get-Process -Name "SSMS" -ErrorAction SilentlyContinue)) {
      Write-Host "Stopping $($proc.Name) (PID $($proc.Id)) before updating."
      Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
    }
    $sw = [Diagnostics.Stopwatch]::StartNew()
    while (@(Get-Process -Name "SSMS" -ErrorAction SilentlyContinue).Count -and $sw.Elapsed.TotalSeconds -lt 30) {
      Start-Sleep -Seconds 1
    }
  }

  $arguments = "update --installPath `"$installPath`" --quiet --wait --norestart --force"
} else {
  $arguments = "--quiet --wait --norestart"
}

$processOptions = @{
  FilePath = "$exeFilePath"
  ArgumentList = $arguments
  PassThru = $true
  Wait = $true
}

$process = Start-Process @processOptions
$exitCode = $process.ExitCode

Write-Host "Install exit code: $exitCode"
if ($ExpectedExitCodes -contains $exitCode) { Exit 0 }
Exit $exitCode

} catch {
  Write-Host "Error: $_"
  Exit 1
}
