# Uninstalls a Microsoft Store app for all users on the host.

$packageFamilyName = $PACKAGE_ID
$packageName = $packageFamilyName.Split('_')[0]
$publisherId = $packageFamilyName.Split('_')[1]

# Only this package family counts: a same-named package from another publisher is a different app.
function Get-Provisioned {
    Get-AppxProvisionedPackage -Online -ErrorAction Stop | Where-Object { $_.DisplayName -eq $packageName -and $_.PublisherId -eq $publisherId }
}
function Get-Installed {
    Get-AppxPackage -AllUsers -Name $packageName -ErrorAction Stop | Where-Object PackageFamilyName -eq $packageFamilyName
}

# True if the app is still set up for new users or still registered for a user.
# A Staged entry isn't registered for anyone, and a "pending removal" entry for a signed-out
# user is removed at their next sign-in, so neither counts. The queries stop on errors, so a
# failed query isn't read as "not installed".
function Test-AppRemains {
    if (@(Get-Provisioned).Count -gt 0) {
        return $true
    }
    foreach ($package in @(Get-Installed)) {
        foreach ($user in @($package.PackageUserInformation)) {
            $state = [string]$user.InstallState
            if ($state -like 'Staged*') { continue }
            if ($state -notlike '*(pending removal)' -or
                (Test-Path "Registry::HKEY_USERS\$($user.UserSecurityId.Sid)")) {
                return $true
            }
        }
    }
    return $false
}

try {
    $provisioned = @(Get-Provisioned)
    $installed = @(Get-Installed)
} catch {
    Write-Output "Couldn't check whether the app is installed: $($_.Exception.Message)"
    exit 1
}
if (-not $provisioned -and -not $installed) {
    Write-Output "App is not installed."
    exit 0
}

# Close the app and its background processes, so nothing keeps running from removed files.
# This runs before the all-users setup is removed, which can clear InstallLocation. An empty
# location would match every process.
foreach ($p in $installed) {
    if (-not $p.InstallLocation) { continue }
    $root = $p.InstallLocation.TrimEnd('\') + '\'
    $open = @(Get-Process | Where-Object { $_.Path -and $_.Path.StartsWith($root, [System.StringComparison]::OrdinalIgnoreCase) })
    if ($open) {
        $open | Stop-Process -Force -ErrorAction SilentlyContinue
        Write-Output "Closed the open app."
    }
}
# Remove the all-users setup first, so new users don't get the app.
foreach ($p in $provisioned) {
    Remove-AppxProvisionedPackage -Online -PackageName $p.PackageName -AllUsers | Out-Null
}
# Then remove it for every user.
foreach ($p in $installed) {
    Remove-AppxPackage -Package $p.PackageFullName -AllUsers
}

try {
    $remains = Test-AppRemains
} catch {
    Write-Output "Couldn't verify the uninstall: $($_.Exception.Message)"
    exit 1
}
if ($remains) {
    Write-Output "The app is still installed for some users."
    exit 1
}
Write-Output "Uninstalled for all users."
exit 0
