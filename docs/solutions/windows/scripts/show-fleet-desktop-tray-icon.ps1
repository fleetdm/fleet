# Pins the Fleet Desktop icon to the Windows 11 taskbar (IsPromoted=1) for every logged-in user.
# Writes to HKU:\<SID> instead of HKCU:, because HKCU resolves to the SYSTEM profile when Fleet runs the script.
# Matches local/Active Directory (S-1-5-21-...) and Microsoft Entra ID (S-1-12-1-...) user SIDs.

$targetExePattern = '*\Orbit\bin\desktop\windows*\*\fleet-desktop.exe'
$userSidPattern = '^S-1-(5-21|12-1)-\d+-\d+-\d+-\d+$'

$anyTargetFound = $false

try {
    if (-not (Get-PSDrive -Name HKU -ErrorAction SilentlyContinue)) {
        New-PSDrive -PSProvider Registry -Name HKU -Root HKEY_USERS -ErrorAction Stop | Out-Null
    }

    $userSids = Get-ChildItem -LiteralPath 'HKU:\' -ErrorAction SilentlyContinue |
        Where-Object { $_.PSChildName -match $userSidPattern } |
        Select-Object -ExpandProperty PSChildName

    if (-not $userSids) {
        Write-Host "No logged-in users found."
        exit 1
    }

    foreach ($sid in $userSids) {
        $notifyIconKeyPath = "HKU:\$sid\Control Panel\NotifyIconSettings"

        if (-not (Test-Path -LiteralPath $notifyIconKeyPath)) {
            continue
        }

        $targetKey = Get-ChildItem -LiteralPath $notifyIconKeyPath -ErrorAction SilentlyContinue |
            Where-Object { $_.GetValue('ExecutablePath', $null) -like $targetExePattern } |
            Select-Object -First 1

        if (-not $targetKey) {
            continue
        }

        $anyTargetFound = $true

        if ($targetKey.GetValue('IsPromoted', $null) -eq 1) {
            Write-Host "Fleet Desktop icon already shown for $sid."
            continue
        }

        Set-ItemProperty -LiteralPath $targetKey.PSPath -Name 'IsPromoted' -Value 1 -Type DWord -ErrorAction Stop
        Write-Host "Fleet Desktop icon shown for $sid."
    }

    if (-not $anyTargetFound) {
        Write-Host "Fleet Desktop tray entry not found for any logged-in user."
        exit 1
    }

    exit 0
}
catch {
    Write-Host "Error: $($_.Exception.Message)"
    exit 1
}
