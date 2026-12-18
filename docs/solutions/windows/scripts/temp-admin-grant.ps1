# Self-service: gives the signed-in user local admin for $AdminMinutes, records the grant in
# HKLM\SOFTWARE\TempAdmin\Grants (SID = expiry in Unix seconds), and schedules a SYSTEM task
# that removes it. Running it again during a grant resets the timer.
# The "Windows - Temporary admin removed on time" policy removes grants the task missed.
# This cleans up on a cooperative host. A temporary admin can delete the task or record, so
# it doesn't enforce expiry against someone who wants to keep admin rights.

param([int]$AdminMinutes = 20)
$ErrorActionPreference = 'Stop'
$GrantsKey = 'HKLM:\SOFTWARE\TempAdmin\Grants'

# explorer.exe runs once per interactive session, console or RDP. GetOwnerSid works for
# local, Active Directory and Entra ID accounts.
$sids = @(Get-CimInstance Win32_Process -Filter "Name='explorer.exe'" |
    ForEach-Object { (Invoke-CimMethod -InputObject $_ -MethodName GetOwnerSid).Sid } |
    Where-Object { $_ } | Sort-Object -Unique)
if ($sids.Count -ne 1) { Write-Output 'Exactly one user must be signed in. Sign out the other users, then try again.'; exit 1 }
$sid = $sids[0]
if ($sid -like '*-500') { Write-Output 'The built-in Administrator account is already an admin.'; exit 1 }
$name = try { ([Security.Principal.SecurityIdentifier]$sid).Translate([Security.Principal.NTAccount]).Value } catch { $sid }

# ADSI, not Get-LocalGroupMember: that cmdlet fails on groups with Entra ID members.
$adminsName = ([Security.Principal.SecurityIdentifier]'S-1-5-32-544').Translate([Security.Principal.NTAccount]).Value.Split('\')[-1]
$admins = [ADSI]"WinNT://./$adminsName,group"
$isAdmin = @($admins.Invoke('Members') | ForEach-Object {
    (New-Object Security.Principal.SecurityIdentifier($_.GetType().InvokeMember('objectSid', 'GetProperty', $null, $_, $null), 0)).Value
}) -contains $sid

# Any record, even an expired one, means the admin rights came from this script.
# Without this check, the expiry would remove an admin who never asked to be temporary.
$hasGrant = (Test-Path $GrantsKey) -and ((Get-Item $GrantsKey).Property -contains $sid)
if ($isAdmin -and -not $hasGrant) { Write-Output "$name is already a permanent admin. Nothing to do."; exit 0 }

# The task removes only this user. It stops before deleting the record if the removal fails,
# so the policy still finds the grant. It exits if a new grant moved the expiry while it ran,
# so it never deletes the new grant's record or task. It's inline, so no file a user could
# change runs as SYSTEM.
$demote = "`$ErrorActionPreference = 'Stop'; `$k = '$GrantsKey'; " +
    "function Renewed { [long](Get-ItemProperty `$k).'$sid' -gt [DateTimeOffset]::UtcNow.ToUnixTimeSeconds() }; " +
    "if (Renewed) { exit }; ([ADSI]'WinNT://./$adminsName,group').Remove('WinNT://$sid'); " +
    "if (Renewed) { exit }; Remove-ItemProperty `$k '$sid'; Unregister-ScheduledTask -TaskName 'TempAdmin $sid' -Confirm:`$false"
$expires = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds() + $AdminMinutes * 60
try {
    # Record the grant and schedule the removal before adding the user, so a failed or
    # interrupted run never leaves an admin that nothing will remove.
    # New-Item -Force would empty an existing key and drop other users' grants.
    if (-not (Test-Path $GrantsKey)) { New-Item $GrantsKey -Force | Out-Null }
    New-ItemProperty $GrantsKey -Name $sid -Value ([string]$expires) -PropertyType String -Force | Out-Null
    # -Force replaces the task on renewal, so it always runs at the latest expiry.
    Register-ScheduledTask -TaskName "TempAdmin $sid" -Force `
        -Action (New-ScheduledTaskAction -Execute 'powershell.exe' -Argument "-NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand $([Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($demote)))") `
        -Trigger (New-ScheduledTaskTrigger -Once -At (Get-Date).AddMinutes($AdminMinutes)) `
        -Principal (New-ScheduledTaskPrincipal -UserId 'NT AUTHORITY\SYSTEM' -LogonType ServiceAccount -RunLevel Highest) `
        -Settings (New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable) | Out-Null
    if (-not $isAdmin) { $admins.Add("WinNT://$sid") }
} catch {
    # Expire the grant, so the policy removes whatever this run left behind.
    New-ItemProperty $GrantsKey -Name $sid -Value '0' -PropertyType String -Force -ErrorAction SilentlyContinue | Out-Null
    Write-Output "Setup failed: $($_.Exception.Message). The policy will remove any admin rights this run added."
    exit 1
}

$verb = if ($isAdmin) { 'Extended' } else { 'Granted' }
Write-Output "$verb admin for $name ($sid) until $([DateTimeOffset]::FromUnixTimeSeconds($expires).LocalDateTime). Sign out and back in, or use Run as administrator."
