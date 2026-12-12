# Self-service: gives the signed-in user local admin for $AdminMinutes, records the grant in
# HKLM\SOFTWARE\TempAdmin\Grants (SID = expiry in Unix seconds), and schedules a SYSTEM task
# that removes it. Running it again during a grant resets the timer.
# The "Windows - Temporary admin removed on time" policy removes grants the task missed.
# To raise $AdminMinutes above 20, set the window to $AdminMinutes x 60, plus 60 seconds, in
# three places: the policy query, $MaxSeconds below, and $MaxSeconds in temp-admin-demote.ps1.

param([int]$AdminMinutes = 20)
$ErrorActionPreference = 'Stop'
$GrantsKey = 'HKLM:\SOFTWARE\TempAdmin\Grants'

# explorer.exe runs once per interactive session, console or RDP. GetOwnerSid works for
# local, Active Directory and Entra ID accounts.
$sids = @(Get-CimInstance Win32_Process -Filter "Name='explorer.exe'" |
    ForEach-Object { (Invoke-CimMethod -InputObject $_ -MethodName GetOwnerSid).Sid } |
    Where-Object { $_ } | Sort-Object -Unique)
if ($sids.Count -eq 0) { Write-Output 'No signed-in user. Sign in, then try again.'; exit 1 }
if ($sids.Count -gt 1) { Write-Output 'More than one user is signed in. Sign out the other users, then try again.'; exit 1 }
$sid = $sids[0]
if ($sid -like '*-500') { Write-Output 'The built-in Administrator account is already an admin.'; exit 1 }
$name = try { ([Security.Principal.SecurityIdentifier]$sid).Translate([Security.Principal.NTAccount]).Value } catch { $sid }

# The removal task and temp-admin-demote.ps1 take the same lock, so a removal can't delete
# this grant's record after this script adds the user.
$lock = New-Object Threading.Mutex($false, 'Global\TempAdmin')
try { if (-not $lock.WaitOne(120000)) { Write-Output 'Busy. Try again in a minute.'; exit 1 } }
catch [Threading.AbandonedMutexException] { }
try {
    # ADSI, not Get-LocalGroupMember: that cmdlet fails on groups with Entra ID members.
    $adminsName = ([Security.Principal.SecurityIdentifier]'S-1-5-32-544').Translate([Security.Principal.NTAccount]).Value.Split('\')[-1]
    $admins = [ADSI]"WinNT://./$adminsName,group"
    $isAdmin = @($admins.Invoke('Members') | ForEach-Object {
        $bytes = $_.GetType().InvokeMember('objectSid', 'GetProperty', $null, $_, $null)
        (New-Object Security.Principal.SecurityIdentifier($bytes, 0)).Value
    }) -contains $sid

    # Any record, even an expired one, means the admin rights came from this script.
    $hasGrant = (Test-Path $GrantsKey) -and ((Get-Item $GrantsKey).Property -contains $sid)
    if ($isAdmin -and -not $hasGrant) {
        # Without this, the expiry would remove an admin who never asked to be temporary.
        Write-Output "$name is already a permanent admin. Nothing to do."
        exit 0
    }

    # The removal task runs the same code as temp-admin-demote.ps1, inline, so no file a user
    # could change runs as SYSTEM.
    $demote = @'
$ErrorActionPreference = 'Stop'
$GrantsKey = 'HKLM:\SOFTWARE\TempAdmin\Grants'
$MaxSeconds = 1260
if (-not (Test-Path $GrantsKey)) { exit 0 }
$lock = New-Object Threading.Mutex($false, 'Global\TempAdmin')
try { if (-not $lock.WaitOne(120000)) { exit 1 } } catch [Threading.AbandonedMutexException] { }
try {
    $adminsName = ([Security.Principal.SecurityIdentifier]'S-1-5-32-544').Translate([Security.Principal.NTAccount]).Value.Split('\')[-1]
    $admins = [ADSI]"WinNT://./$adminsName,group"
    $memberSids = @($admins.Invoke('Members') | ForEach-Object {
        $bytes = $_.GetType().InvokeMember('objectSid', 'GetProperty', $null, $_, $null)
        (New-Object Security.Principal.SecurityIdentifier($bytes, 0)).Value
    })
    $now = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
    foreach ($sid in (Get-Item $GrantsKey).Property) {
        $expires = 0L
        [void][long]::TryParse([string](Get-ItemPropertyValue $GrantsKey $sid), [ref]$expires)
        if ($expires -gt $now -and $expires -le $now + $MaxSeconds) { continue }
        if ($sid -notmatch '^S-1-[0-9-]+$') { continue }
        if ($memberSids -contains $sid) { try { $admins.Remove("WinNT://$sid") } catch { continue } }
        Remove-ItemProperty $GrantsKey $sid
        Unregister-ScheduledTask -TaskName "TempAdmin $sid" -Confirm:$false -ErrorAction SilentlyContinue
    }
} finally { $lock.ReleaseMutex() }
'@

    $expires = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds() + $AdminMinutes * 60
    $added = $false
    try {
        # Record the grant before adding the user, so the policy never sees an admin without one.
        # New-Item -Force would empty an existing key and drop other users' grants.
        if (-not (Test-Path $GrantsKey)) { New-Item $GrantsKey -Force | Out-Null }
        New-ItemProperty $GrantsKey -Name $sid -Value ([string]$expires) -PropertyType String -Force | Out-Null
        if (-not $isAdmin) { $admins.Add("WinNT://$sid"); $added = $true }

        $encoded = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($demote))
        # Start a little after the expiry, so the task never sees the grant as still active.
        Register-ScheduledTask -TaskName "TempAdmin $sid" -Force `
            -Action (New-ScheduledTaskAction -Execute 'powershell.exe' -Argument "-NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand $encoded") `
            -Trigger (New-ScheduledTaskTrigger -Once -At (Get-Date).AddSeconds($AdminMinutes * 60 + 15)) `
            -Principal (New-ScheduledTaskPrincipal -UserId 'NT AUTHORITY\SYSTEM' -LogonType ServiceAccount -RunLevel Highest) `
            -Settings (New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable) | Out-Null
    } catch {
        Write-Output "Setup failed: $($_.Exception.Message)"
        # Expire the grant rather than delete it: if removal fails, the policy still finds it.
        New-ItemProperty $GrantsKey -Name $sid -Value '0' -PropertyType String -Force -ErrorAction SilentlyContinue | Out-Null
        if ($added -or $isAdmin) {
            try { $admins.Remove("WinNT://$sid"); Remove-ItemProperty $GrantsKey $sid -ErrorAction SilentlyContinue }
            catch { Write-Output 'Could not remove admin. The policy will remove it.' }
        }
        exit 1
    }
} finally {
    $lock.ReleaseMutex()
}

$verb = if ($isAdmin) { 'Extended' } else { 'Granted' }
Write-Output "$verb admin for $name ($sid) until $([DateTimeOffset]::FromUnixTimeSeconds($expires).LocalDateTime). Sign out and back in, or use Run as administrator."
