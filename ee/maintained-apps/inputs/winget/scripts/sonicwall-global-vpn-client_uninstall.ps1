$timeoutSeconds = 600

function Stop-ProcessTree {
    param([int]$ParentId)
    Get-CimInstance Win32_Process -Filter "ParentProcessId = $ParentId" -ErrorAction SilentlyContinue |
        ForEach-Object { Stop-ProcessTree -ParentId $_.ProcessId }
    Stop-Process -Id $ParentId -Force -ErrorAction SilentlyContinue
}

# 5.x registers under the "SonicWall Global VPN Client" key; 4.x was an MSI
# registered under its ProductCode.
function Get-GvcEntries {
    $paths = @(
        'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall',
        'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall'
    )
    foreach ($p in $paths) {
        Get-ItemProperty "$p\*" -ErrorAction SilentlyContinue | Where-Object {
            $_.DisplayName -eq 'Global VPN Client' -and $_.Publisher -like '*SonicWall*'
        }
    }
}

function Invoke-Uninstaller {
    param([string]$FilePath, [string]$Arguments)
    $psi = New-Object System.Diagnostics.ProcessStartInfo
    $psi.FileName = $FilePath
    $psi.Arguments = $Arguments
    $psi.UseShellExecute = $false
    $process = [System.Diagnostics.Process]::Start($psi)
    if (-not $process.WaitForExit($timeoutSeconds * 1000)) {
        Write-Host "Uninstaller did not finish within $timeoutSeconds seconds. Stopping it."
        Stop-ProcessTree -ParentId $process.Id
        return 1
    }
    return $process.ExitCode
}

# The uninstaller removes the GVC virtual adapter but leaves its driver
# package, the SWVNIC kernel service and SWVNIC.sys. Returns $false if any of
# them couldn't be removed or scheduled for removal.
function Remove-SwvnicDriver {
    $serviceName = 'SWVNIC'
    $ok = $true
    $packages = @(Get-WindowsDriver -Online -ErrorAction SilentlyContinue | Where-Object {
        (Split-Path -Leaf $_.OriginalFileName) -eq 'swvnic.inf' -and $_.ProviderName -like '*SonicWall*'
    })
    foreach ($package in $packages) {
        Write-Host "Removing driver package $($package.Driver) (swvnic.inf $($package.Version))."
        & pnputil.exe /delete-driver $package.Driver /uninstall /force | Out-Null
        Write-Host "pnputil exited $LASTEXITCODE."
        if (@(0, 3010) -notcontains $LASTEXITCODE) {
            Write-Host "Error: couldn't remove driver package $($package.Driver)."
            $ok = $false
        }
    }

    $serviceKey = "HKLM:\SYSTEM\CurrentControlSet\Services\$serviceName"
    $driverFile = Join-Path $env:SystemRoot 'System32\drivers\SWVNIC.sys'
    if (Test-Path -LiteralPath $serviceKey) {
        $imagePath = [string](Get-ItemProperty -LiteralPath $serviceKey -ErrorAction SilentlyContinue).ImagePath
        if ($imagePath -notmatch '(?i)(^|\\)drivers\\SWVNIC\.sys$') {
            Write-Host "Leaving the $serviceName service: its ImagePath is '$imagePath'."
            return $ok
        }
        Write-Host "Deleting the $serviceName service."
        & sc.exe stop $serviceName 2>&1 | Out-Null
        & sc.exe delete $serviceName 2>&1 | Out-Null
    }
    if (Test-Path -LiteralPath $driverFile) {
        Remove-Item -LiteralPath $driverFile -Force -ErrorAction SilentlyContinue
    }
    if (Test-Path -LiteralPath $driverFile) {
        Add-Type -Namespace FleetGvc -Name Native -MemberDefinition '[DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)] public static extern bool MoveFileEx(string existing, string replacement, int flags);'
        # $null would be passed as an empty string, which MoveFileEx rejects.
        if ([FleetGvc.Native]::MoveFileEx($driverFile, [NullString]::Value, 4)) {  # MOVEFILE_DELAY_UNTIL_REBOOT
            Write-Host "$driverFile is in use; it will be deleted at the next restart."
        } else {
            Write-Host "Error: couldn't delete $driverFile."
            $ok = $false
        }
    }

    $serviceLeft = (Test-Path -LiteralPath $serviceKey) -and
        -not (Get-ItemProperty -LiteralPath $serviceKey -Name DeleteFlag -ErrorAction SilentlyContinue)
    if ($serviceLeft) {
        Write-Host "Error: the $serviceName service is still registered."
        $ok = $false
    }
    return $ok
}

try {
    $entries = @(Get-GvcEntries)
    if ($entries.Count -eq 0) {
        Write-Host "Global VPN Client is not installed"
        if (-not (Remove-SwvnicDriver)) { Exit 1 }
        Exit 0
    }

    Stop-Process -Name 'SWGVC' -Force -ErrorAction SilentlyContinue

    foreach ($entry in $entries) {
        if ($entry.PSChildName -match '^\{[0-9A-Fa-f-]{36}\}$') {
            Write-Host "Uninstalling Global VPN Client $($entry.DisplayVersion) ($($entry.PSChildName))"
            $exitCode = Invoke-Uninstaller -FilePath 'msiexec.exe' -Arguments "/x $($entry.PSChildName) /qn /norestart"
            if (@(0, 1605, 1614, 1641, 3010) -notcontains $exitCode) {
                Write-Host "Uninstall exit code: $exitCode"
                Exit $exitCode
            }
            continue
        }

        $uninstallCommand = $entry.UninstallString
        if ($uninstallCommand -match '^\s*"([^"]+)"\s*(.*)$') {
            $exePath = $matches[1]
        } elseif ($uninstallCommand -match '(?i)^\s*(.+?\.exe)\s*(.*)$') {
            $exePath = $matches[1]
        } elseif ($uninstallCommand -match '^\s*(\S+)\s*(.*)$') {
            $exePath = $matches[1]
        } else {
            Write-Host "Could not parse uninstall string: $uninstallCommand"
            Exit 1
        }

        if (-not (Test-Path -LiteralPath $exePath)) {
            Write-Host "Uninstaller not found: $exePath"
            Exit 1
        }

        # _?= runs the NSIS uninstaller in place so it can be waited on; it must be the last argument.
        $installDir = Split-Path -Path $exePath -Parent
        Write-Host "Uninstalling Global VPN Client $($entry.DisplayVersion) with $exePath"
        $exitCode = Invoke-Uninstaller -FilePath $exePath -Arguments "/S _?=$installDir"
        Write-Host "Uninstall exit code: $exitCode"
        if ($exitCode -ne 0) {
            Exit $exitCode
        }

        # Keep the uninstaller for a retry if it left its registration behind.
        if (Test-Path -LiteralPath $entry.PSPath) {
            Write-Host "Global VPN Client is still registered after uninstall."
            Exit 1
        }

        # Running in place leaves the uninstaller itself behind.
        Remove-Item -LiteralPath $exePath -Force -ErrorAction SilentlyContinue
        if ((Test-Path -LiteralPath $installDir) -and -not (Get-ChildItem -LiteralPath $installDir -Force -ErrorAction SilentlyContinue)) {
            Remove-Item -LiteralPath $installDir -Force -ErrorAction SilentlyContinue
        }
    }

    $remaining = @(Get-GvcEntries)
    if ($remaining.Count -gt 0) {
        Write-Host "Global VPN Client is still registered after uninstall."
        Exit 1
    }

    if (-not (Remove-SwvnicDriver)) { Exit 1 }
    Exit 0

} catch {
    Write-Host "Error: $_"
    Exit 1
}
