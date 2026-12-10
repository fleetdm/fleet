#Requires -Version 5.1
<#
.SYNOPSIS
    Fleet self-service: grants the signed-in user temporary local admin,
    then removes it automatically.

.DESCRIPTION
    Runs as SYSTEM via Fleet (self-service script package).
    - Adds the signed-in user to the local Administrators group (by SID, so it
      works on non-English Windows).
    - Records the grant in HKLM\SOFTWARE\TempAdmin\Grants as a value named
      after the user's SID, holding the expiry time (Unix seconds). The
      "Windows - End user is standard user" policy allows that user, and only
      that user, to be admin while this is in the future.
    - Schedules a SYSTEM task for that SID that removes them after
      $AdminMinutes. The removal code is passed inline to the task, so there's
      no script file on disk for anyone to change.
    - Running it again during an active session resets the timer.

    If you change $AdminMinutes, update the 1260-second window in the policy
    query and in temp-admin-demote.ps1 to match (minutes x 60, plus 60).

    The user may need to sign out and back in, or use "Run as administrator",
    before the new rights take effect.
#>
param([int]$AdminMinutes = 20)
$ErrorActionPreference = 'Stop'

# ---------------- Constants ----------------
$Version     = '1.1.0'
$TaskPrefix  = 'Temporary admin - demote'
$Root        = 'C:\ProgramData\TempAdmin'
$LogFile     = Join-Path $Root 'temp-admin.log'
$RegSubKey   = 'SOFTWARE\TempAdmin'
$GrantSubKey = 'SOFTWARE\TempAdmin\Grants'
$AdminsSid   = 'S-1-5-32-544'
$TrustedSids = @('S-1-5-18', 'S-1-5-32-544')   # SYSTEM, Administrators
# Accounts that are never promoted or demoted. Keep in sync with temp-admin-demote.ps1.
# Add any IT break-glass accounts here. The built-in Administrator (RID 500) is always skipped.
$Excluded    = @('_fleetadmin')

$script:LogReady = $false

# ---------------- Helpers ----------------
function Write-Log {
    param([string]$Message, [string]$Level = 'INFO')
    $line = "$(Get-Date -Format 'yyyy-MM-dd HH:mm:ss') [TEMPADMIN][$Level] $Message"
    if ($script:LogReady) {
        try { Add-Content -LiteralPath $LogFile -Value $line -Encoding UTF8 } catch { }
    }
    Write-Host $line
}

function Get-AdminsGroupName {
    ([Security.Principal.SecurityIdentifier]$AdminsSid).Translate([Security.Principal.NTAccount]).Value.Split('\')[-1]
}

function Initialize-LogDirectory {
    # Only logs live here. Standard users can create folders in ProgramData, so a
    # folder we didn't create (wrong owner, or a junction) is moved aside, not trusted.
    try {
        $item = Get-Item -LiteralPath $Root -Force -ErrorAction SilentlyContinue
        if ($item) {
            $isLink = [bool]($item.Attributes -band [IO.FileAttributes]::ReparsePoint)
            $owner  = if ($isLink) { $null } else {
                (Get-Acl -LiteralPath $Root).GetOwner([Security.Principal.SecurityIdentifier]).Value }
            if ($isLink -or $TrustedSids -notcontains $owner) {
                if ($isLink) { [IO.Directory]::Delete($Root, $false) }   # removes the link only
                else { Rename-Item -LiteralPath $Root -NewName "TempAdmin.untrusted-$(Get-Date -Format 'yyyyMMddHHmmss')" }
                Write-Host "Moved aside an untrusted '$Root' (owner: $owner, link: $isLink)."
            }
        }
        [void][IO.Directory]::CreateDirectory($Root)
        $acl = New-Object Security.AccessControl.DirectorySecurity
        $acl.SetOwner([Security.Principal.SecurityIdentifier]'S-1-5-32-544')
        $acl.SetAccessRuleProtection($true, $false)
        $inherit = [Security.AccessControl.InheritanceFlags]'ContainerInherit,ObjectInherit'
        $none    = [Security.AccessControl.PropagationFlags]::None
        foreach ($r in @(
            @('S-1-5-18',     'FullControl'),     # SYSTEM
            @('S-1-5-32-544', 'FullControl'),     # Administrators
            @('S-1-5-32-545', 'ReadAndExecute')   # Users
        )) {
            $acl.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new(
                [Security.Principal.SecurityIdentifier]$r[0],
                [Security.AccessControl.FileSystemRights]$r[1], $inherit, $none, 'Allow'))
        }
        Set-Acl -LiteralPath $Root -AclObject $acl
        $script:LogReady = $true
    } catch {
        Write-Host "Could not prepare '$Root' for logging (continuing without a log file): $($_.Exception.Message)"
    }
}

function Get-InteractiveUsers {
    # explorer.exe runs once per interactive session (console or RDP).
    $result = @()
    foreach ($p in @(Get-CimInstance Win32_Process -Filter "Name='explorer.exe'" -ErrorAction SilentlyContinue)) {
        try { $o = Invoke-CimMethod -InputObject $p -MethodName GetOwner -ErrorAction Stop } catch { continue }
        if (-not $o.User -or $Excluded -contains $o.User) { continue }
        try {
            $sid = ([Security.Principal.NTAccount]::new($o.Domain, $o.User)).Translate(
                [Security.Principal.SecurityIdentifier]).Value
        } catch { continue }
        if ($sid -like '*-500') { continue }   # built-in Administrator
        if (@($result | Where-Object Sid -eq $sid).Count -eq 0) {
            $result += [pscustomobject]@{ FullName = "$($o.Domain)\$($o.User)"; Sid = $sid }
        }
    }
    return $result
}

function Test-IsLocalAdminBySid {
    # Throws if membership can't be read, so callers don't mistake an error for "not admin".
    param([string]$Sid)
    $group = [ADSI]"WinNT://$env:COMPUTERNAME/$(Get-AdminsGroupName),group"
    foreach ($m in @($group.Invoke('Members'))) {
        $bytes = $m.GetType().InvokeMember('objectSid', 'GetProperty', $null, $m, $null)
        if ($bytes -and (New-Object Security.Principal.SecurityIdentifier($bytes, 0)).Value -eq $Sid) { return $true }
    }
    return $false
}

function Add-LocalAdminBySid {
    param([string]$Sid)
    try { Add-LocalGroupMember -SID $AdminsSid -Member $Sid -ErrorAction Stop; return $true }
    catch { Write-Log "Add-LocalGroupMember failed ($($_.Exception.Message)), trying ADSI" 'WARN' }
    try { ([ADSI]"WinNT://$env:COMPUTERNAME/$(Get-AdminsGroupName),group").Add("WinNT://$Sid"); return $true }
    catch { Write-Log "ADSI add failed: $($_.Exception.Message)" 'ERROR'; return $false }
}

function Remove-LocalAdminBySid {
    param([string]$Sid)
    try { Remove-LocalGroupMember -SID $AdminsSid -Member $Sid -ErrorAction Stop; return $true }
    catch { Write-Log "Remove-LocalGroupMember failed ($($_.Exception.Message)), trying ADSI" 'WARN' }
    try { ([ADSI]"WinNT://$env:COMPUTERNAME/$(Get-AdminsGroupName),group").Remove("WinNT://$Sid"); return $true }
    catch { Write-Log "ADSI remove failed: $($_.Exception.Message)" 'ERROR'; return $false }
}

function Open-HklmKey {
    param([string]$SubKey, [switch]$Create)
    $base = [Microsoft.Win32.RegistryKey]::OpenBaseKey(
        [Microsoft.Win32.RegistryHive]::LocalMachine, [Microsoft.Win32.RegistryView]::Registry64)
    try {
        if ($Create) { return $base.CreateSubKey($SubKey, $true) }
        return $base.OpenSubKey($SubKey, $true)
    } finally { $base.Dispose() }
}

function Get-GrantExpiry {
    param([string]$Sid)
    $k = Open-HklmKey -SubKey $GrantSubKey
    if (-not $k) { return 0L }
    try {
        $v = 0L
        [void][long]::TryParse([string]$k.GetValue($Sid), [ref]$v)
        return $v
    } finally { $k.Dispose() }
}

function Set-GrantExpiry {
    # $ExpiresAt 0 removes the grant.
    param([string]$Sid, [long]$ExpiresAt)
    $k = Open-HklmKey -SubKey $GrantSubKey -Create
    try {
        if ($ExpiresAt -gt 0) { $k.SetValue($Sid, "$ExpiresAt", [Microsoft.Win32.RegistryValueKind]::String) }
        else { $k.DeleteValue($Sid, $false) }
    } finally { $k.Dispose() }
}

function Set-GrantInfo {
    # Informational only. Nothing reads these to make decisions.
    param([string]$User, [string]$Sid)
    $k = Open-HklmKey -SubKey $RegSubKey -Create
    try {
        $k.SetValue('Version',     $Version,               'String')
        $k.SetValue('GrantedOn',   (Get-Date -Format 'o'), 'String')
        $k.SetValue('LastUser',    $User,                  'String')
        $k.SetValue('LastUserSid', $Sid,                   'String')
    } finally { $k.Dispose() }
}

function Enter-SidLock {
    # Per-user lock shared with temp-admin-demote.ps1 and the expiry task, so a
    # removal and its cleanup can't interleave with this grant.
    # Returns $null on timeout (a standard user could create the mutex first).
    param([string]$Sid)
    $m = [Threading.Mutex]::new($false, "Global\TempAdmin-$Sid")
    try { if ($m.WaitOne([TimeSpan]::FromSeconds(60))) { return $m } }
    catch [Threading.AbandonedMutexException] { return $m }   # previous holder died; we own it now
    $m.Dispose(); return $null
}

function Exit-SidLock {
    param($Lock)
    if ($Lock) { try { $Lock.ReleaseMutex() } catch { }; $Lock.Dispose() }
}

function Get-DemotePayload {
    # Runs as SYSTEM at expiry. The SID is fixed in the payload, so it never
    # depends on registry state about who was granted.
    param([string]$Sid, [string]$TaskName)
    $payload = @'
$ErrorActionPreference = 'Continue'
$Sid = '__SID__'
$TaskName = '__TASK__'
function Log($m) { Add-Content -LiteralPath 'C:\ProgramData\TempAdmin\temp-admin.log' -Value "$(Get-Date -Format 'yyyy-MM-dd HH:mm:ss') [TEMPADMIN-EXPIRE] $m" -Encoding UTF8 -ErrorAction SilentlyContinue }
$lock = [Threading.Mutex]::new($false, "Global\TempAdmin-$Sid"); $locked = $false
try { $locked = $lock.WaitOne([TimeSpan]::FromSeconds(60)) } catch [Threading.AbandonedMutexException] { $locked = $true }
$base = [Microsoft.Win32.RegistryKey]::OpenBaseKey([Microsoft.Win32.RegistryHive]::LocalMachine, [Microsoft.Win32.RegistryView]::Registry64)
$key = $base.OpenSubKey('SOFTWARE\TempAdmin\Grants', $true)
function Finish($code) { if ($key) { $key.Dispose() }; $base.Dispose(); if ($locked) { $lock.ReleaseMutex() }; $lock.Dispose(); exit $code }
$expires = 0L
if ($key) { [void][long]::TryParse([string]$key.GetValue($Sid), [ref]$expires) }
if ($expires -gt [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()) {
    Log "Grant for $Sid was renewed until $expires. No changes."
    Finish 0
}
$removed = $false
try { Remove-LocalGroupMember -SID 'S-1-5-32-544' -Member $Sid -ErrorAction Stop; $removed = $true }
catch {
    if ($_.FullyQualifiedErrorId -like 'MemberNotFound*') { $removed = $true }
    else {
        try {
            $g = ([Security.Principal.SecurityIdentifier]'S-1-5-32-544').Translate([Security.Principal.NTAccount]).Value.Split('\')[-1]
            ([ADSI]"WinNT://$env:COMPUTERNAME/$g,group").Remove("WinNT://$Sid"); $removed = $true
        } catch { Log "Failed to remove ${Sid}: $($_.Exception.Message)" }
    }
}
if (-not $removed -or -not $locked) {
    # This task is the only removal for a signed-out user (the policy only sees
    # signed-in ones), so keep it and retry rather than cleaning up. Without the
    # lock, a grant may be in progress, so its state is left alone too.
    if (-not $locked) { Log "Timed out waiting for the lock for $Sid (removed: $removed)." }
    try {
        Set-ScheduledTask -TaskName $TaskName -Trigger (New-ScheduledTaskTrigger -Once -At (Get-Date).AddMinutes(15)) -ErrorAction Stop | Out-Null
        Log "Will retry removing $Sid in 15 minutes."
    } catch { Log "Could not reschedule ${TaskName}: $($_.Exception.Message)" }
    Finish 1
}
Log "Removed $Sid from Administrators."
if ($key) { $key.DeleteValue($Sid, $false) }
Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false -ErrorAction SilentlyContinue
Finish 0
'@
    return $payload.Replace('__SID__', $Sid).Replace('__TASK__', $TaskName)
}

function Register-DemoteTask {
    param([string]$Sid, [datetime]$RunAt)
    $taskName = "$TaskPrefix $Sid"
    $encoded  = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes((Get-DemotePayload -Sid $Sid -TaskName $taskName)))
    $action    = New-ScheduledTaskAction -Execute 'powershell.exe' `
                   -Argument "-NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand $encoded"
    $trigger   = New-ScheduledTaskTrigger -Once -At $RunAt
    $principal = New-ScheduledTaskPrincipal -UserId 'NT AUTHORITY\SYSTEM' -LogonType ServiceAccount -RunLevel Highest
    $settings  = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable
    # -Force replaces an existing task for this SID (renewal). If this fails, the old task stays.
    Register-ScheduledTask -TaskName $taskName -Action $action -Trigger $trigger `
        -Principal $principal -Settings $settings -Force | Out-Null
    return $taskName
}

# ---------------- Main ----------------
Initialize-LogDirectory
Write-Log "===== temporary admin v$Version start (as $([Security.Principal.WindowsIdentity]::GetCurrent().Name)) ====="

$users = @(Get-InteractiveUsers)
if ($users.Count -eq 0) { Write-Log 'No signed-in user. Nothing to do.' 'WARN'; exit 0 }
if ($users.Count -gt 1) {
    Write-Log "Multiple signed-in users ($($users.FullName -join ', ')). Sign out other users and retry." 'ERROR'; exit 1
}
$user = $users[0]
if ($user.Sid -notmatch '^S-1-[0-9-]+$') { Write-Log "Unexpected SID format '$($user.Sid)'. Aborting." 'ERROR'; exit 1 }
Write-Log "Signed-in user: $($user.FullName) SID=$($user.Sid)"

$lock = Enter-SidLock -Sid $user.Sid
if (-not $lock) { Write-Log 'Another temporary admin change is running for this user. Try again in a minute.' 'ERROR'; exit 1 }
try {
    try { $wasAdmin = Test-IsLocalAdminBySid -Sid $user.Sid }
    catch { Write-Log "Could not read Administrators membership: $($_.Exception.Message). Aborting." 'ERROR'; exit 1 }

    $now           = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
    $previousGrant = Get-GrantExpiry -Sid $user.Sid
    if ($wasAdmin -and $previousGrant -gt $now) {
        Write-Log 'Active temporary session. Resetting the timer.'
    } elseif ($wasAdmin) {
        Write-Log 'Already an admin without an active temporary grant. Admin will be removed when this grant expires.' 'WARN'
    }

    $expiresAt = $now + ($AdminMinutes * 60)
    $runAt     = (Get-Date).AddMinutes($AdminMinutes)
    $added     = $false
    try {
        # Record the grant first, so the policy and an old demote task already see
        # the new expiry by the time the user is admin.
        Set-GrantExpiry -Sid $user.Sid -ExpiresAt $expiresAt
        if (-not $wasAdmin) {
            if (-not (Add-LocalAdminBySid -Sid $user.Sid)) { throw 'Failed to add the user to Administrators.' }
            $added = $true
            Write-Log "Added $($user.FullName) to Administrators."
        }
        $taskName = Register-DemoteTask -Sid $user.Sid -RunAt $runAt
        Write-Log "Demote task '$taskName' scheduled for $runAt."
    } catch {
        # Fail closed: remove admin now. On a renewal the old one-time task may
        # already have run and skipped (it saw the new expiry), so nothing else
        # would remove it.
        Write-Log "Setup failed: $($_.Exception.Message). Removing admin." 'ERROR'
        $removed = -not ($added -or $wasAdmin) -or (Remove-LocalAdminBySid -Sid $user.Sid)
        if (-not $removed) {
            Write-Log "Rollback could not remove $($user.FullName) from Administrators. The policy will remove it." 'ERROR'
        }
        try { Set-GrantExpiry -Sid $user.Sid -ExpiresAt 0 }
        catch { Write-Log "Could not clear the grant record: $($_.Exception.Message)" 'ERROR' }
        # Keep any existing task if removal failed: it still retries the removal.
        if ($removed) { Unregister-ScheduledTask -TaskName "$TaskPrefix $($user.Sid)" -Confirm:$false -ErrorAction SilentlyContinue }
        exit 1
    }

    try { Set-GrantInfo -User $user.FullName -Sid $user.Sid } catch { Write-Log "Could not write grant info: $($_.Exception.Message)" 'WARN' }
    Write-Log "===== done: $($user.FullName) is admin for $AdminMinutes minutes (ExpiresAt=$expiresAt) ====="
    exit 0
} finally { Exit-SidLock $lock }

