# Learn more about install scripts:
# http://fleetdm.com/learn-more-about/install-scripts
#
# After a quiet install, the 1Password MSI opens 1Password as whoever ran it, and
# no MSI property turns that off. Fleet installs as SYSTEM, so this script removes
# that step with a transform. The MSI itself isn't changed.

$installerPath = "${env:INSTALLER_PATH}"
$workDir = Join-Path $env:TEMP "fleet-1password-$([guid]::NewGuid())"
$transformPath = Join-Path $workDir 'no-launch.mst'
$logFile = Join-Path $workDir 'install.log'
# 3010 = reboot required, 1641 = reboot initiated
$successCodes = @(0, 3010, 1641)
$exitCode = 0

function New-NoLaunchTransform($msiPath, $transformPath) {
    $copyPath = "$transformPath.msi"
    Copy-Item -LiteralPath $msiPath -Destination $copyPath -Force -ErrorAction Stop
    $msi = New-Object -ComObject 'WindowsInstaller.Installer'
    $original = $msi.OpenDatabase($msiPath, 0)
    $modified = $msi.OpenDatabase($copyPath, 1)
    $view = $modified.OpenView("DELETE FROM InstallExecuteSequence WHERE Action = 'Password.exe_silent'")
    $view.Execute()
    $view.Close()
    $modified.Commit()
    $created = $modified.GenerateTransform($original, $transformPath)
    if ($created) {
        $null = $modified.CreateTransformSummaryInfo($original, $transformPath, 0, 0)
    }
    # Release the databases so msiexec can open the package.
    foreach ($obj in @($view, $modified, $original, $msi)) {
        $null = [System.Runtime.InteropServices.Marshal]::ReleaseComObject($obj)
    }
    Remove-Item -LiteralPath $copyPath -Force -ErrorAction SilentlyContinue
    return $created
}

try {
    New-Item -ItemType Directory -Path $workDir -Force -ErrorAction Stop | Out-Null
    $msiArgs = "/quiet /norestart /lv `"$logFile`" /i `"$installerPath`""
    if (New-NoLaunchTransform $installerPath $transformPath) {
        $msiArgs += " TRANSFORMS=`"$transformPath`""
    } else {
        Write-Host "This version of 1Password doesn't open itself after a quiet install."
    }

    $process = Start-Process msiexec.exe -ArgumentList $msiArgs -Wait -PassThru -ErrorAction Stop
    Get-Content -LiteralPath $logFile -Tail 500 -ErrorAction SilentlyContinue
    if ($successCodes -notcontains $process.ExitCode) {
        $exitCode = $process.ExitCode
    }
} catch {
    Write-Host "Error: $_"
    $exitCode = 1
} finally {
    Remove-Item -LiteralPath $workDir -Recurse -Force -ErrorAction SilentlyContinue
}

Exit $exitCode
