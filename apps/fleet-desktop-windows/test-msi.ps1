# Installs, repairs and uninstalls a Fleet Desktop MSI and checks what it leaves on
# the machine. Run elevated on a disposable machine (CI runs it on a GitHub runner):
# it creates a stub orbit.exe so the installer's fleetd check passes, and removes it
# afterwards.
#
# Usage:
#   .\test-msi.ps1 -MsiPath .\Installer\bin\x64\Release\fleet_desktop-v1.2.0-x64.msi

[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [string]$MsiPath
)

$ErrorActionPreference = "Stop"
$MsiPath = (Resolve-Path $MsiPath).Path

$LogDir = Join-Path ([IO.Path]::GetTempPath()) "fleet-desktop-msi-test"
New-Item -ItemType Directory -Force -Path $LogDir | Out-Null

$InstallDir = Join-Path $env:ProgramFiles "Fleet Desktop"
$Exe = Join-Path $InstallDir "FleetDesktop.exe"
$ShortcutDir = Join-Path $env:ProgramData "Microsoft\Windows\Start Menu\Programs\Fleet"
$Shortcut = Join-Path $ShortcutDir "Fleet Desktop.lnk"
$ProtocolKey = "HKLM:\SOFTWARE\Classes\fleet"
$AppKey = "HKLM:\SOFTWARE\FleetDM\FleetDesktop"
$OrbitDir = Join-Path $env:ProgramFiles "Orbit\bin\orbit"
$OrbitExe = Join-Path $OrbitDir "orbit.exe"
$WebView2Key = "HKLM:\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"

function Invoke-Msiexec {
    param([string[]]$Arguments, [string]$Name)
    $log = Join-Path $LogDir "$Name.log"
    $all = $Arguments + @("/qn", "/norestart", "/l*v", "`"$log`"")
    $process = Start-Process -FilePath msiexec.exe -ArgumentList $all -Wait -PassThru
    return [pscustomobject]@{ ExitCode = $process.ExitCode; Log = $log }
}

function Assert-True {
    param([bool]$Condition, [string]$Message, [string]$Log)
    if (-not $Condition) {
        if ($Log -and (Test-Path $Log)) {
            Write-Host "---- last lines of $Log ----"
            Get-Content $Log -Tail 60 | Write-Host
        }
        throw "FAIL: $Message"
    }
    Write-Host "ok: $Message"
}

function Test-LogContains {
    param([string]$Log, [string]$Text)
    return [bool](Select-String -Path $Log -SimpleMatch -Pattern $Text -Quiet)
}

$OrbitRoot = Join-Path $env:ProgramFiles "Orbit"
# The cleanup removes the whole Orbit folder, so refuse to run where one already exists.
if (Test-Path $OrbitRoot) { throw "$OrbitRoot already exists; run this on a machine without fleetd." }

try {
    # 1) Without fleetd the launch condition refuses the install.
    $result = Invoke-Msiexec -Arguments @("/i", "`"$MsiPath`"") -Name "install-without-orbit"
    Assert-True ($result.ExitCode -eq 1603) "install without orbit fails with 1603 (got $($result.ExitCode))" $result.Log
    Assert-True (Test-LogContains $result.Log "requires Fleet's orbit agent") "install without orbit logs the fleetd message" $result.Log
    Assert-True (-not (Test-Path $Exe)) "nothing is installed without orbit"

    # 2) With a stub orbit.exe the install succeeds. The runtime is read first: a successful
    # bootstrapper run would make it present afterwards.
    $webView2Version = (Get-ItemProperty -Path $WebView2Key -ErrorAction SilentlyContinue).pv
    New-Item -ItemType Directory -Force -Path $OrbitDir | Out-Null
    Set-Content -Path $OrbitExe -Value "stub"
    $result = Invoke-Msiexec -Arguments @("/i", "`"$MsiPath`"") -Name "install"
    Assert-True ($result.ExitCode -eq 0) "install succeeds (got $($result.ExitCode))" $result.Log
    Assert-True (Test-Path $Exe) "FleetDesktop.exe is installed"
    Assert-True (Test-Path (Join-Path $InstallDir "WebView2Loader.dll")) "WebView2Loader.dll is installed next to the EXE"

    $command = (Get-ItemProperty -Path "$ProtocolKey\shell\open\command").'(default)'
    Assert-True ($command -eq "`"$Exe`" `"%1`"") "fleet:// opens FleetDesktop.exe (got $command)"
    Assert-True ((Get-ItemProperty -Path "$AppKey\Capabilities").notify -eq 1) "notify capability is advertised"
    Assert-True ((Get-ItemProperty -Path $AppKey).StartMenuShortcut -eq 1) "Start Menu shortcut keypath is in HKLM"

    Assert-True (Test-Path $Shortcut) "all-users Start Menu shortcut exists"
    $target = (New-Object -ComObject WScript.Shell).CreateShortcut($Shortcut).TargetPath
    Assert-True ($target -eq $Exe) "shortcut targets FleetDesktop.exe (got $target)"

    # The bootstrapper only runs when the WebView2 runtime was missing.
    if ($webView2Version -and $webView2Version -ne "0.0.0.0") {
        Assert-True (Test-LogContains $result.Log "Skipping action: InstallWebView2Runtime (condition is false)") `
            "WebView2 bootstrapper is skipped when the runtime ($webView2Version) is present" $result.Log
    } else {
        Assert-True (Test-LogContains $result.Log "Doing action: InstallWebView2Runtime") `
            "WebView2 bootstrapper runs when the runtime is missing" $result.Log
    }

    # 3) Repair works with the HKLM keypaths.
    $result = Invoke-Msiexec -Arguments @("/i", "`"$MsiPath`"", "REINSTALL=ALL", "REINSTALLMODE=vomus") -Name "repair"
    Assert-True ($result.ExitCode -eq 0) "repair succeeds (got $($result.ExitCode))" $result.Log
    Assert-True ((Test-Path $Exe) -and (Test-Path $Shortcut)) "repair keeps the EXE and shortcut"

    # 4) Uninstall removes everything it added.
    $result = Invoke-Msiexec -Arguments @("/x", "`"$MsiPath`"") -Name "uninstall"
    Assert-True ($result.ExitCode -eq 0) "uninstall succeeds (got $($result.ExitCode))" $result.Log
    Assert-True (-not (Test-Path $Exe)) "uninstall removes FleetDesktop.exe"
    Assert-True (-not (Test-Path $ProtocolKey)) "uninstall removes the fleet:// registration"
    Assert-True (-not (Test-Path "$AppKey\Capabilities")) "uninstall removes the capabilities key"
    Assert-True (-not (Test-Path $ShortcutDir)) "uninstall removes the Start Menu folder"

    Write-Host "All MSI checks passed." -ForegroundColor Green
}
finally {
    Remove-Item -Path $OrbitRoot -Recurse -Force -ErrorAction SilentlyContinue
}
