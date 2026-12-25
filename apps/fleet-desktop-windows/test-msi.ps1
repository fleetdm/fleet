# Installs, repairs and uninstalls a Fleet Desktop MSI and checks what it leaves on the machine. Run elevated on a disposable machine (CI
# runs it on a GitHub runner): it creates a stub orbit.exe so the installer's fleetd check passes, and removes it afterwards.
#
# Usage:
#   .\test-msi.ps1 -MsiPath .\Installer\bin\x64\Release\fleet_desktop-v1.3.0-x64.msi
#   .\test-msi.ps1 -MsiPath <arm64 MSI> -OtherArchMsiPath <x64 MSI>   # on Windows on ARM, which runs both

[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [string]$MsiPath,

    # The other architecture's MSI. When given, the two must replace each other: Windows on ARM runs either package, and they share an
    # upgrade code.
    [string]$OtherArchMsiPath
)

$ErrorActionPreference = "Stop"
$MsiPath = (Resolve-Path $MsiPath).Path
if ($OtherArchMsiPath) { $OtherArchMsiPath = (Resolve-Path $OtherArchMsiPath).Path }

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

function Test-LogHasText {
    param([string]$Log, [string]$Text)
    return [bool](Select-String -Path $Log -SimpleMatch -Pattern $Text -Quiet)
}

# The PE machine an MSI's EXE must have, from the platform in the package's summary information ("x64;1033" or "Arm64;1033").
function Get-ExpectedMachine {
    param([string]$Path)
    $installer = New-Object -ComObject WindowsInstaller.Installer
    $database = $installer.GetType().InvokeMember("OpenDatabase", "InvokeMethod", $null, $installer, @($Path, 0))
    $summary = $database.GetType().InvokeMember("SummaryInformation", "GetProperty", $null, $database, @(0))
    $platform = ($summary.GetType().InvokeMember("Property", "GetProperty", $null, $summary, @(7)) -split ";")[0]
    # Release the database so msiexec can open the package.
    $null = [Runtime.InteropServices.Marshal]::ReleaseComObject($summary)
    $null = [Runtime.InteropServices.Marshal]::ReleaseComObject($database)
    switch ($platform) {
        "x64" { return 0x8664 }
        "Arm64" { return 0xAA64 }
        default { throw "unexpected MSI platform '$platform' in $Path" }
    }
}

function Get-PeMachine {
    param([string]$Path)
    $stream = [IO.File]::OpenRead($Path)
    try {
        $reader = New-Object IO.BinaryReader($stream)
        $stream.Position = 0x3C
        $stream.Position = $reader.ReadInt32() + 4
        return $reader.ReadUInt16()
    }
    finally {
        $stream.Dispose()
    }
}

function Get-InstalledProduct {
    Get-ChildItem "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall" |
        Get-ItemProperty | Where-Object { $_.PSObject.Properties["DisplayName"] -and $_.DisplayName -eq "Fleet Desktop" }
}

$OrbitRoot = Join-Path $env:ProgramFiles "Orbit"
# The cleanup removes the whole Orbit folder, so refuse to run where one already exists.
if (Test-Path $OrbitRoot) { throw "$OrbitRoot already exists; run this on a machine without fleetd." }

try {
    # 1) Without fleetd the launch condition refuses the install.
    $result = Invoke-Msiexec -Arguments @("/i", "`"$MsiPath`"") -Name "install-without-orbit"
    Assert-True ($result.ExitCode -eq 1603) "install without orbit fails with 1603 (got $($result.ExitCode))" $result.Log
    Assert-True (Test-LogHasText $result.Log "requires Fleet's orbit agent") "install without orbit logs the fleetd message" $result.Log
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
    # Nothing to close on a first install, and in an interactive install each close action would show a console window.
    foreach ($action in @("CloseFleetDesktop", "WaitForFleetDesktopExit")) {
        Assert-True (Test-LogHasText $result.Log "Skipping action: $action (condition is false)") "$action is skipped on a first install" $result.Log
    }

    $command = (Get-ItemProperty -Path "$ProtocolKey\shell\open\command").'(default)'
    Assert-True ($command -eq "`"$Exe`" `"%1`"") "fleet:// opens FleetDesktop.exe (got $command)"
    Assert-True ((Get-ItemProperty -Path "$AppKey\Capabilities").notify -eq 1) "notify capability is advertised"
    Assert-True ((Get-ItemProperty -Path $AppKey).StartMenuShortcut -eq 1) "Start Menu shortcut keypath is in HKLM"

    Assert-True (Test-Path $Shortcut) "all-users Start Menu shortcut exists"
    $target = (New-Object -ComObject WScript.Shell).CreateShortcut($Shortcut).TargetPath
    Assert-True ($target -eq $Exe) "shortcut targets FleetDesktop.exe (got $target)"

    # The bootstrapper only runs when the WebView2 runtime was missing.
    if ($webView2Version -and $webView2Version -ne "0.0.0.0") {
        Assert-True (Test-LogHasText $result.Log "Skipping action: InstallWebView2Runtime (condition is false)") `
            "WebView2 bootstrapper is skipped when the runtime ($webView2Version) is present" $result.Log
    } else {
        Assert-True (Test-LogHasText $result.Log "Doing action: InstallWebView2Runtime") `
            "WebView2 bootstrapper runs when the runtime is missing" $result.Log
    }

    # 3) Repair works with the HKLM keypaths.
    $result = Invoke-Msiexec -Arguments @("/i", "`"$MsiPath`"", "REINSTALL=ALL", "REINSTALLMODE=vomus") -Name "repair"
    Assert-True ($result.ExitCode -eq 0) "repair succeeds (got $($result.ExitCode))" $result.Log
    Assert-True ((Test-Path $Exe) -and (Test-Path $Shortcut)) "repair keeps the EXE and shortcut"
    Assert-True (Test-LogHasText $result.Log "Doing action: CloseFleetDesktop") "repair closes the app first" $result.Log

    # 4) Uninstall removes everything it added.
    $result = Invoke-Msiexec -Arguments @("/x", "`"$MsiPath`"") -Name "uninstall"
    Assert-True ($result.ExitCode -eq 0) "uninstall succeeds (got $($result.ExitCode))" $result.Log
    Assert-True (-not (Test-Path $Exe)) "uninstall removes FleetDesktop.exe"
    Assert-True (Test-LogHasText $result.Log "Doing action: CloseFleetDesktop") "uninstall closes the app first" $result.Log
    Assert-True (-not (Test-Path $ProtocolKey)) "uninstall removes the fleet:// registration"
    Assert-True (-not (Test-Path "$AppKey\Capabilities")) "uninstall removes the capabilities key"
    Assert-True (-not (Test-Path $ShortcutDir)) "uninstall removes the Start Menu folder"

    # 5) Each architecture's package replaces the other's install.
    if ($OtherArchMsiPath) {
        $sequence = @($OtherArchMsiPath, $MsiPath, $OtherArchMsiPath)
        for ($i = 0; $i -lt $sequence.Count; $i++) {
            $msi = $sequence[$i]
            $name = [IO.Path]::GetFileNameWithoutExtension($msi)
            $result = Invoke-Msiexec -Arguments @("/i", "`"$msi`"") -Name "cross-arch-$($i + 1)-$name"
            $what = if ($i -eq 0) { "installs" } else { "replaces the other architecture's install" }
            Assert-True ($result.ExitCode -eq 0) "$name $what (got $($result.ExitCode))" $result.Log
            $machine = Get-PeMachine $Exe
            Assert-True ($machine -eq (Get-ExpectedMachine $msi)) ("{0} leaves its own FleetDesktop.exe (machine 0x{1:X4})" -f $name, $machine)
            $products = @(Get-InstalledProduct)
            Assert-True ($products.Count -eq 1) "$name leaves one Fleet Desktop installed (got $($products.Count))"
            if ($i -gt 0) {
                # The replaced package's uninstall logs its own close action, so a skip line can only be the new package's.
                $closes = (Test-LogHasText $result.Log "Doing action: CloseFleetDesktop") -and
                    -not (Test-LogHasText $result.Log "Skipping action: CloseFleetDesktop")
                Assert-True $closes "$name closes the app before replacing it" $result.Log
            }
        }
        $result = Invoke-Msiexec -Arguments @("/x", "`"$OtherArchMsiPath`"") -Name "uninstall-other-arch"
        Assert-True ($result.ExitCode -eq 0) "uninstall succeeds (got $($result.ExitCode))" $result.Log
        Assert-True (-not (Test-Path $Exe)) "uninstall removes FleetDesktop.exe"
    }

    Write-Host "All MSI checks passed." -ForegroundColor Green
}
finally {
    Remove-Item -Path $OrbitRoot -Recurse -Force -ErrorAction SilentlyContinue
}
