#Requires -Version 5.1
<#
.SYNOPSIS
    Fleet self-service: grants the signed-in user temporary local admin,
    then removes it automatically.

.DESCRIPTION
    Runs as SYSTEM via Fleet (self-service script package).
    - Adds the signed-in user to the local Administrators group (by SID, so it
      works on non-English Windows).
    - Schedules a SYSTEM task that removes them after $AdminMinutes.
    - Writes HKLM\SOFTWARE\TempAdmin\ExpiresAt (Unix seconds). The
      "Security - End user is standard user" policy allows an active session
      while this is in the future.
    - Running it again during an active session resets the timer.

    If you change $AdminMinutes, update the 1260-second window in the policy
    query and in temp-admin-demote.ps1 to match (minutes x 60, plus 60).

    The user may need to sign out and back in, or use "Run as administrator",
    before the new rights take effect.
#>
param([int]$AdminMinutes = 20)
$ErrorActionPreference = 'Stop'

# ---------------- Constants ----------------
$Version    = '1.0.0'
$TaskName   = 'Temporary admin - demote'
$Root       = 'C:\ProgramData\TempAdmin'
$LogFile    = Join-Path $Root 'temp-admin.log'
$DemoteDest = Join-Path $Root 'demote.ps1'
$RegSubKey  = 'SOFTWARE\TempAdmin'
$AdminsSid  = 'S-1-5-32-544'
# Accounts that are never promoted or demoted. Add any IT break-glass accounts here.
$Excluded   = @('_fleetadmin')

# ---------------- Helpers ----------------
function Write-Log {
    param([string]$Message, [string]$Level = 'INFO')
    $line = "$(Get-Date -Format 'yyyy-MM-dd HH:mm:ss') [TEMPADMIN][$Level] $Message"
    try {
        [void][IO.Directory]::CreateDirectory($Root)
        Add-Content -LiteralPath $LogFile -Value $line -Encoding UTF8
    } catch { }
    Write-Host $line
}

function Get-AdminsGroupName {
    ([Security.Principal.SecurityIdentifier]$AdminsSid).Translate([Security.Principal.NTAccount]).Value.Split('\')[-1]
}

function Protect-Directory {
    param([string]$Path)
    [void][IO.Directory]::CreateDirectory($Path)
    # demote.ps1 runs as SYSTEM, so standard users must not be able to change it.
    try {
        $acl = Get-Acl -LiteralPath $Path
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
        Set-Acl -LiteralPath $Path -AclObject $acl
    } catch {
        Write-Log "Could not harden ACL on '$Path' (continuing): $($_.Exception.Message)" 'WARN'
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
        if (@($result | Where-Object Sid -eq $sid).Count -eq 0) {
            $result += [pscustomobject]@{ FullName = "$($o.Domain)\$($o.User)"; Sid = $sid }
        }
    }
    return $result
}

function Test-IsLocalAdminBySid {
    param([string]$Sid)
    try {
        $group = [ADSI]"WinNT://$env:COMPUTERNAME/$(Get-AdminsGroupName),group"
        foreach ($m in @($group.Invoke('Members'))) {
            $bytes = $m.GetType().InvokeMember('objectSid', 'GetProperty', $null, $m, $null)
            if ($bytes -and (New-Object Security.Principal.SecurityIdentifier($bytes, 0)).Value -eq $Sid) { return $true }
        }
    } catch { Write-Log "Admin lookup failed: $($_.Exception.Message)" 'WARN' }
    return $false
}

function Add-LocalAdminBySid {
    param([string]$Sid)
    try { Add-LocalGroupMember -SID $AdminsSid -Member $Sid -ErrorAction Stop; return $true }
    catch { Write-Log "Add-LocalGroupMember failed ($($_.Exception.Message)), trying ADSI" 'WARN' }
    try { ([ADSI]"WinNT://$env:COMPUTERNAME/$(Get-AdminsGroupName),group").Add("WinNT://$Sid"); return $true }
    catch { Write-Log "ADSI add failed: $($_.Exception.Message)" 'ERROR'; return $false }
}

function Register-DemoteTask {
    param([datetime]$RunAt)
    Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false -ErrorAction SilentlyContinue
    $action    = New-ScheduledTaskAction -Execute 'powershell.exe' `
                   -Argument "-NoProfile -NonInteractive -ExecutionPolicy Bypass -File `"$DemoteDest`""
    $trigger   = New-ScheduledTaskTrigger -Once -At $RunAt
    $principal = New-ScheduledTaskPrincipal -UserId 'NT AUTHORITY\SYSTEM' -LogonType ServiceAccount -RunLevel Highest
    $settings  = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable
    Register-ScheduledTask -TaskName $TaskName -Action $action -Trigger $trigger `
        -Principal $principal -Settings $settings -Force | Out-Null
}

function Set-Marker {
    param([string]$User, [string]$Sid, [long]$ExpiresAt)
    $base = [Microsoft.Win32.RegistryKey]::OpenBaseKey(
        [Microsoft.Win32.RegistryHive]::LocalMachine, [Microsoft.Win32.RegistryView]::Registry64)
    try {
        $k = $base.CreateSubKey($RegSubKey, $true)
        try {
            $k.SetValue('Version',     $Version,               'String')
            $k.SetValue('GrantedOn',   (Get-Date -Format 'o'), 'String')
            $k.SetValue('LastUser',    $User,                  'String')
            $k.SetValue('LastUserSid', $Sid,                   'String')
            $k.SetValue('ExpiresAt',   "$ExpiresAt",           'String')
        } finally { $k.Dispose() }
    } finally { $base.Dispose() }
}

# ---------------- Demote task payload (runs at expiry) ----------------
$demoteContent = @'
$ErrorActionPreference = 'Continue'
$LogFile = 'C:\ProgramData\TempAdmin\temp-admin.log'
function Log($m) { Add-Content -LiteralPath $LogFile -Value "$(Get-Date -Format 'yyyy-MM-dd HH:mm:ss') [TEMPADMIN-EXPIRE] $m" -Encoding UTF8 -ErrorAction SilentlyContinue }
$base = [Microsoft.Win32.RegistryKey]::OpenBaseKey([Microsoft.Win32.RegistryHive]::LocalMachine, [Microsoft.Win32.RegistryView]::Registry64)
$key  = $base.OpenSubKey('SOFTWARE\TempAdmin', $true)
if (-not $key) { Log 'No marker, nothing to do.'; exit 0 }
$sid = $key.GetValue('LastUserSid')
$key.SetValue('ExpiresAt', '0', [Microsoft.Win32.RegistryValueKind]::String)
$key.Dispose(); $base.Dispose()
if (-not $sid) { Log 'No LastUserSid, nothing to do.'; exit 0 }
try {
    Remove-LocalGroupMember -SID 'S-1-5-32-544' -Member $sid -ErrorAction Stop
    Log "Removed $sid from Administrators."
} catch {
    try {
        $g = ([Security.Principal.SecurityIdentifier]'S-1-5-32-544').Translate([Security.Principal.NTAccount]).Value.Split('\')[-1]
        ([ADSI]"WinNT://$env:COMPUTERNAME/$g,group").Remove("WinNT://$sid")
        Log "Removed $sid via ADSI."
    } catch { Log "Failed to remove ${sid}: $($_.Exception.Message)" }
}
exit 0
'@

# ---------------- Main ----------------
Write-Log "===== temporary admin v$Version start (as $([Security.Principal.WindowsIdentity]::GetCurrent().Name)) ====="

Protect-Directory -Path $Root
Set-Content -LiteralPath $DemoteDest -Value $demoteContent -Encoding UTF8 -Force
Write-Log "Staged $DemoteDest"

$users = @(Get-InteractiveUsers)
if ($users.Count -eq 0) { Write-Log 'No signed-in user. Nothing to do.' 'WARN'; exit 0 }
if ($users.Count -gt 1) {
    Write-Log "Multiple signed-in users ($($users.FullName -join ', ')). Sign out other users and retry." 'ERROR'; exit 1
}
$user = $users[0]
Write-Log "Signed-in user: $($user.FullName) SID=$($user.Sid)"

if (Test-IsLocalAdminBySid -Sid $user.Sid) {
    Write-Log 'Already admin (active temporary session). Resetting the timer.'
} elseif (-not (Add-LocalAdminBySid -Sid $user.Sid)) {
    Write-Log 'Failed to grant admin. Aborting.' 'ERROR'; exit 1
} else {
    Write-Log "Added $($user.FullName) to Administrators."
}

$runAt     = (Get-Date).AddMinutes($AdminMinutes)
$expiresAt = [DateTimeOffset]::UtcNow.AddMinutes($AdminMinutes).ToUnixTimeSeconds()
try {
    Register-DemoteTask -RunAt $runAt
    Write-Log "Demote task '$TaskName' scheduled for $runAt."
} catch {
    # Never leave someone admin without a removal scheduled.
    Write-Log "Failed to register demote task: $($_.Exception.Message). Rolling back." 'ERROR'
    try { Remove-LocalGroupMember -SID $AdminsSid -Member $user.Sid -ErrorAction Stop } catch { }
    exit 1
}

Set-Marker -User $user.FullName -Sid $user.Sid -ExpiresAt $expiresAt
Write-Log "Marker written. ExpiresAt=$expiresAt"
Write-Log "===== done: $($user.FullName) is admin for $AdminMinutes minutes ====="
exit 0
