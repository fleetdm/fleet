# Learn more about install scripts:
# http://fleetdm.com/learn-more-about/install-scripts
#
# Texmaker's upgrade code can change between versions, and then its MSI leaves the
# old version installed. This script adds the old version's code with a transform,
# so Windows Installer replaces it, and restores it if the install fails.

$installerPath = "${env:INSTALLER_PATH}"
$workDir = Join-Path $env:TEMP "fleet-texmaker-$([guid]::NewGuid())"
$transformPath = Join-Path $workDir 'replace-old-versions.mst'
$logFile = Join-Path $workDir 'install.log'
# The x64 MSI registers in the 32-bit view
$uninstallKeys = @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall',
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall'
)
# 3010 = reboot required, 1641 = reboot initiated
$successCodes = @(0, 3010, 1641)
$exitCode = 0

function Remove-ComReference($objects) {
    foreach ($obj in $objects) {
        $null = [System.Runtime.InteropServices.Marshal]::ReleaseComObject($obj)
    }
}

function Get-MsiProperty($msi, $msiPath, $name) {
    $database = $msi.OpenDatabase($msiPath, 0)
    $view = $database.OpenView("SELECT Value FROM Property WHERE Property = '$name'")
    $null = $view.Execute()
    $value = $view.Fetch().StringData(1)
    $null = $view.Close()
    Remove-ComReference @($view, $database)
    return $value
}

function New-UpgradeTransform($msi, $msiPath, $upgradeCodes, $version, $transformPath) {
    $copyPath = "$transformPath.msi"
    Copy-Item -LiteralPath $msiPath -Destination $copyPath -Force -ErrorAction Stop
    $original = $msi.OpenDatabase($msiPath, 0)
    $modified = $msi.OpenDatabase($copyPath, 1)
    foreach ($code in $upgradeCodes) {
        # 256 = include VersionMin in the range
        $view = $modified.OpenView("INSERT INTO Upgrade (UpgradeCode, VersionMin, VersionMax, Attributes, ActionProperty) VALUES ('$code', '0.0.0', '$version', 256, 'FLEET_OLD_VERSIONS')")
        $null = $view.Execute()
        $null = $view.Close()
        Remove-ComReference @($view)
    }
    $null = $modified.Commit()
    $null = $modified.GenerateTransform($original, $transformPath)
    $null = $modified.CreateTransformSummaryInfo($original, $transformPath, 0, 0)
    # Release the databases so msiexec can open the package.
    Remove-ComReference @($modified, $original)
    Remove-Item -LiteralPath $copyPath -Force -ErrorAction SilentlyContinue
}

try {
    New-Item -ItemType Directory -Path $workDir -Force -ErrorAction Stop | Out-Null
    $msiArgs = "/quiet /norestart /lv `"$logFile`" /i `"$installerPath`""

    $msi = New-Object -ComObject 'WindowsInstaller.Installer'
    $productCode = Get-MsiProperty $msi $installerPath 'ProductCode'
    $upgradeCode = Get-MsiProperty $msi $installerPath 'UpgradeCode'
    $version = Get-MsiProperty $msi $installerPath 'ProductVersion'

    $installed = @(Get-ChildItem $uninstallKeys -ErrorAction SilentlyContinue |
        Get-ItemProperty -ErrorAction SilentlyContinue |
        Where-Object { $_.DisplayName -like 'Texmaker * (64-bit)' -and $_.Publisher -eq 'Texmaker' -and $_.WindowsInstaller -eq 1 } |
        ForEach-Object { $_.PSChildName })
    $otherCodes = @($installed | Where-Object { $_ -ne $productCode })

    if ($installed -contains $productCode) {
        # The MSI only replaces other versions the first time it's installed. All
        # versions share a folder, so remove the others, then repair this one. Repair
        # even if there are none, in case an earlier run failed after removing them.
        foreach ($otherCode in $otherCodes) {
            Write-Host "Removing Texmaker $($msi.ProductInfo($otherCode, 'VersionString')) ($otherCode)"
            $process = Start-Process msiexec.exe -ArgumentList "/quiet /norestart /x $otherCode" -Wait -PassThru -ErrorAction Stop
            if ($successCodes -notcontains $process.ExitCode) {
                Write-Host "Removal exited $($process.ExitCode)"
                Exit $process.ExitCode
            }
        }
        $msiArgs += " REINSTALL=ALL REINSTALLMODE=amus"
    } elseif ($otherCodes.Count -gt 0) {
        $oldUpgradeCodes = @($otherCodes |
            ForEach-Object { Get-MsiProperty $msi $msi.ProductInfo($_, 'LocalPackage') 'UpgradeCode' } |
            Where-Object { $_ -ne $upgradeCode } | Select-Object -Unique)
        if ($oldUpgradeCodes.Count -gt 0) {
            New-UpgradeTransform $msi $installerPath $oldUpgradeCodes $version $transformPath
            $msiArgs += " TRANSFORMS=`"$transformPath`""
        }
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
