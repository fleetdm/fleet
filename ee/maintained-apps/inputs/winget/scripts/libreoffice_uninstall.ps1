# Removes LibreOffice, then its maintenance service, which the MSI uninstall
# leaves registered.

$upgradeCode = '{4B17E523-5D91-4E69-BD96-7FD81CFA81BB}'
$serviceName = 'LibreOfficeMaintenance'
$timeoutSeconds = 300
$successCodes = @(0, 3010, 1641)

$uninstallKeys = @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*',
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'
)

try {

$installer = New-Object -ComObject "WindowsInstaller.Installer"
foreach ($productCode in @($installer.RelatedProducts($upgradeCode))) {
    $process = Start-Process msiexec.exe -ArgumentList @("/quiet", "/x", $productCode, "/norestart") -PassThru
    if (-not $process.WaitForExit($timeoutSeconds * 1000)) {
        Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
        Write-Host "Uninstall of $productCode timed out"
        Exit 1603
    }
    Write-Host "Uninstall of $productCode exit code: $($process.ExitCode)"
    if ($successCodes -notcontains $process.ExitCode) {
        Exit $process.ExitCode
    }
}

$remaining = @(Get-ItemProperty -Path $uninstallKeys -ErrorAction SilentlyContinue |
    Where-Object { $_.DisplayName -like 'LibreOffice *' -and $_.Publisher -eq 'The Document Foundation' })
if ($remaining.Count -gt 0) {
    Write-Host "Keeping $serviceName for: $(($remaining | ForEach-Object { $_.DisplayName }) -join ', ')"
    Exit 0
}

$service = Get-CimInstance -ClassName Win32_Service -Filter "Name='$serviceName'" -ErrorAction SilentlyContinue
if ($service) {
    Write-Host "Removing the $serviceName service ($($service.PathName))"
    Stop-Service -Name $serviceName -Force -ErrorAction SilentlyContinue
    & sc.exe delete $serviceName | Out-Null
    # 1072: already marked for deletion.
    if ($LASTEXITCODE -ne 0 -and $LASTEXITCODE -ne 1072) {
        Write-Host "sc.exe delete $serviceName exit code: $LASTEXITCODE"
        Exit 1
    }

    $exePath = $null
    if ($service.PathName -match '^\s*"([^"]+)"') {
        $exePath = $Matches[1]
    } elseif ($service.PathName -match '(?i)^\s*(.+?\.exe)') {
        $exePath = $Matches[1]
    }
    if ($exePath -and (Split-Path -Leaf $exePath) -eq 'update_service.exe') {
        $programDir = Split-Path -Parent $exePath
        $logsDir = Join-Path $programDir 'logs'
        if (Test-Path -LiteralPath $logsDir) {
            Get-ChildItem -LiteralPath $logsDir -Filter 'maintenanceservice*.log' -File -ErrorAction SilentlyContinue |
                Remove-Item -Force -ErrorAction SilentlyContinue
        }
        # Remove the folders the service's logs kept, only once they're empty.
        foreach ($dir in @($logsDir, $programDir, (Split-Path -Parent $programDir))) {
            if ((Test-Path -LiteralPath $dir) -and -not (Get-ChildItem -LiteralPath $dir -Force -ErrorAction SilentlyContinue)) {
                Remove-Item -LiteralPath $dir -Force -ErrorAction SilentlyContinue
            }
        }
    }
}

Remove-Item -Path 'HKLM:\SOFTWARE\LibreOffice\MaintenanceService' -Recurse -Force -ErrorAction SilentlyContinue

Exit 0

} catch {
    Write-Host "Error: $_"
    Exit 1
}
