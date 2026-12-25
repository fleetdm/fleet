# Uninstalls Infix PDF Editor (Inno Setup). Matches the ARP entry by DisplayName prefix and runs its silent uninstaller.
$softwareNameLike = "Infix PDF Editor*"

$machineKey = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*'
$machineKey32on64 = 'HKLM:\SOFTWARE\Wow6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'

$exitCode = 0

# Setup also installs the Infix PDF Printer (ActMask Virtual Printer SDK). Its
# uninstaller deletes the printer's folder but leaves its service, startup
# entry, port and programs behind, so remove them here, the way the SDK's own
# uninstaller does. Other vendors' printers can be built on the same SDK and
# share these, so they're left alone while another such printer is installed.
function Remove-InfixPrinter {
    $sys = "$env:windir\System32"
    $printDisp = "$sys\PrintDisp.exe"
    $printCtrl = "$sys\PrintCtrl.exe"

    Remove-Printer -Name "Infix PDF" -ErrorAction SilentlyContinue
    $others = @(Get-Printer -ErrorAction SilentlyContinue | Where-Object {
        $_.PortName -like "ActMask*" -or $_.DriverName -like "ActMask*" -or $_.PrintProcessor -like "ActMask*" })
    if ($others) {
        Write-Host "Leaving the ActMask printer components in place for: $(($others | ForEach-Object { $_.Name }) -join ', ')"
        return $true
    }

    $service = Get-CimInstance Win32_Service -Filter "Name = 'Printer Control'" -ErrorAction SilentlyContinue
    if ($service -and $service.PathName.Trim('"') -eq $printCtrl) {
        Write-Host "Removing the Printer Control service."
        Stop-Service -Name "Printer Control" -Force -ErrorAction SilentlyContinue
        & "$sys\sc.exe" delete "Printer Control" | Out-Null
    }
    Get-Process -ErrorAction SilentlyContinue |
        Where-Object { $_.Path -eq $printDisp -or $_.Path -eq $printCtrl } |
        Stop-Process -Force -ErrorAction SilentlyContinue

    foreach ($key in @(
        'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Run',
        'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run')) {
        if ((Get-ItemProperty $key -ErrorAction SilentlyContinue).PrintDisp) {
            Remove-ItemProperty -Path $key -Name PrintDisp -ErrorAction SilentlyContinue
        }
    }
    Get-PrinterPort -ErrorAction SilentlyContinue | Where-Object { $_.Name -like "ActMask*" } |
        Remove-PrinterPort -ErrorAction SilentlyContinue
    Get-PrinterDriver -ErrorAction SilentlyContinue | Where-Object { $_.Name -like "ActMask*" } |
        Remove-PrinterDriver -ErrorAction SilentlyContinue

    Start-Sleep -Seconds 2  # lets the stopped processes release their files
    foreach ($file in @($printDisp, "$printDisp.act", $printCtrl)) {
        Remove-Item -LiteralPath $file -Force -ErrorAction SilentlyContinue
    }

    $ok = $true
    if (Get-Service -Name "Printer Control" -ErrorAction SilentlyContinue) {
        Write-Host "Could not remove the Printer Control service."
        $ok = $false
    }
    if ((Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Run' -ErrorAction SilentlyContinue).PrintDisp) {
        Write-Host "Could not remove the PrintDisp startup entry."
        $ok = $false
    }
    return $ok
}

try {

[array]$uninstallKeys = Get-ChildItem `
    -Path @($machineKey, $machineKey32on64) `
    -ErrorAction SilentlyContinue |
        ForEach-Object { Get-ItemProperty $_.PSPath -ErrorAction SilentlyContinue }

$foundUninstaller = $false
foreach ($key in $uninstallKeys) {
    if ($key.DisplayName -like $softwareNameLike) {
        $foundUninstaller = $true
        $uninstallCommand = if ($key.QuietUninstallString) { $key.QuietUninstallString } else { $key.UninstallString }
        $uninstallArgs = "/VERYSILENT /SUPPRESSMSGBOXES /NORESTART"

        $splitArgs = $uninstallCommand.Split('"')
        if ($splitArgs.Length -gt 1) {
            if ($splitArgs.Length -eq 3) {
                $uninstallArgs = "$( $splitArgs[2] ) $uninstallArgs".Trim()
            } elseif ($splitArgs.Length -gt 3) {
                Throw "Uninstall command contains multiple quoted strings. Update the script.`nUninstall command: $uninstallCommand"
            }
            $uninstallCommand = $splitArgs[1]
        }
        Write-Host "Uninstall command: $uninstallCommand"
        Write-Host "Uninstall args: $uninstallArgs"

        $processOptions = @{ FilePath = $uninstallCommand; PassThru = $true; Wait = $true }
        if ($uninstallArgs -ne '') { $processOptions.ArgumentList = "$uninstallArgs" }
        $process = Start-Process @processOptions
        $exitCode = $process.ExitCode
        Write-Host "Uninstall exit code: $exitCode"
        if ($exitCode -eq 0) {
            # The printer's own uninstaller can still be running.
            for ($i = 0; $i -lt 60 -and (Test-Path "$env:windir\Infix PDF\unins000.exe"); $i++) { Start-Sleep -Seconds 1 }
            if (-not (Remove-InfixPrinter)) { $exitCode = 1 }
        }
        break
    }
}

if (-not $foundUninstaller) {
    Write-Host "Uninstaller for '$softwareNameLike' not found."
    $exitCode = 1
}

} catch {
    Write-Host "Error: $_"
    $exitCode = 1
}

if ($exitCode -eq 3010 -or $exitCode -eq 1641) { Exit 0 }
Exit $exitCode
