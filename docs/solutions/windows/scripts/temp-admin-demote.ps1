#Requires -Version 5.1
<#
.SYNOPSIS
    Fleet policy automation: removes signed-in users from local Administrators,
    unless that user has an active temporary admin grant.

.DESCRIPTION
    Runs as SYSTEM when the "Windows - End user is standard user" policy fails.
    Backstop for temp-admin-grant.ps1: if a scheduled demote task was removed
    or didn't run, this still takes admin away.

    - Skips the accounts in $Excluded and the built-in Administrator (RID 500).
    - Skips a user whose HKLM\SOFTWARE\TempAdmin\Grants\<their SID> value is in
      the future (and no more than 1260 seconds ahead, so a tampered value
      doesn't count). Other signed-in admins are still demoted.
    - Exits 0 when there's nothing to do.

    The change takes effect at the user's next sign-in.
#>
$ErrorActionPreference = 'Stop'

$AdminsSid   = 'S-1-5-32-544'
# Accounts that are never demoted. Keep in sync with temp-admin-grant.ps1.
$Excluded    = @('_fleetadmin')
$TaskPrefix  = 'Temporary admin - demote'
$GrantSubKey = 'SOFTWARE\TempAdmin\Grants'
$MaxAhead    = 1260   # seconds: grant minutes x 60, plus 60
$Root        = 'C:\ProgramData\TempAdmin'
$LogFile     = Join-Path $Root 'temp-admin.log'

function Write-Log {
    param([string]$Message, [string]$Level = 'INFO')
    $line = "$(Get-Date -Format 'yyyy-MM-dd HH:mm:ss') [DEMOTE-POLICY][$Level] $Message"
    # Only append to a log folder that temp-admin-grant.ps1 created and secured.
    try {
        $item = Get-Item -LiteralPath $Root -Force -ErrorAction Stop
        if (-not ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -and
            (Get-Acl -LiteralPath $Root).GetOwner([Security.Principal.SecurityIdentifier]).Value -in @('S-1-5-18', 'S-1-5-32-544')) {
            Add-Content -LiteralPath $LogFile -Value $line -Encoding UTF8
        }
    } catch { }
    Write-Host $line
}

function Get-AdminsGroupName {
    ([Security.Principal.SecurityIdentifier]$AdminsSid).Translate([Security.Principal.NTAccount]).Value.Split('\')[-1]
}

function Open-GrantKey {
    $base = [Microsoft.Win32.RegistryKey]::OpenBaseKey(
        [Microsoft.Win32.RegistryHive]::LocalMachine, [Microsoft.Win32.RegistryView]::Registry64)
    try { return $base.OpenSubKey($GrantSubKey, $true) } finally { $base.Dispose() }
}

function Get-InteractiveUsers {
    # Same source as the policy (osquery logged_in_users type 'active' = WTSActive
    # sessions), so a session without explorer.exe isn't missed. Throws if
    # sessions can't be listed.
    if (-not ('TempAdminWts' -as [type])) {
        Add-Type -TypeDefinition @'
using System;
using System.Collections.Generic;
using System.Runtime.InteropServices;
public static class TempAdminWts {
    [StructLayout(LayoutKind.Sequential)]
    struct WTS_SESSION_INFO { public int SessionId; [MarshalAs(UnmanagedType.LPWStr)] public string WinStationName; public int State; }
    [DllImport("wtsapi32.dll", SetLastError = true)]
    static extern bool WTSEnumerateSessionsW(IntPtr server, int reserved, int version, out IntPtr info, out int count);
    [DllImport("wtsapi32.dll", SetLastError = true)]
    static extern bool WTSQuerySessionInformationW(IntPtr server, int sessionId, int infoClass, out IntPtr buffer, out int bytes);
    [DllImport("wtsapi32.dll")]
    static extern void WTSFreeMemory(IntPtr memory);
    static string Query(int id, int infoClass) {
        IntPtr b; int n;
        if (!WTSQuerySessionInformationW(IntPtr.Zero, id, infoClass, out b, out n)) throw new System.ComponentModel.Win32Exception();
        try { return Marshal.PtrToStringUni(b); } finally { WTSFreeMemory(b); }
    }
    public static string[] ActiveUsers() {
        IntPtr p; int c;
        if (!WTSEnumerateSessionsW(IntPtr.Zero, 0, 1, out p, out c)) throw new System.ComponentModel.Win32Exception();
        var users = new List<string>();
        try {
            int size = Marshal.SizeOf(typeof(WTS_SESSION_INFO));
            for (int i = 0; i < c; i++) {
                var s = (WTS_SESSION_INFO)Marshal.PtrToStructure(new IntPtr(p.ToInt64() + i * size), typeof(WTS_SESSION_INFO));
                if (s.State != 0) continue;                // WTSActive
                string user = Query(s.SessionId, 5);       // WTSUserName
                if (String.IsNullOrEmpty(user)) continue;  // active session with no user yet
                users.Add(Query(s.SessionId, 7) + "\\" + user);   // WTSDomainName
            }
        } finally { WTSFreeMemory(p); }
        return users.ToArray();
    }
}
'@
    }
    $result = @()
    foreach ($name in [TempAdminWts]::ActiveUsers()) {
        $domain, $user = $name.Split('\', 2)
        if ($Excluded -contains $user) { continue }
        try {
            $sid = ([Security.Principal.NTAccount]::new($domain, $user)).Translate(
                [Security.Principal.SecurityIdentifier]).Value
        } catch { Write-Log "Could not resolve SID for ${name}: $($_.Exception.Message)" 'ERROR'; $script:failed = $true; continue }
        if ($sid -like '*-500') { continue }
        if (@($result | Where-Object Sid -eq $sid).Count -eq 0) {
            $result += [pscustomobject]@{ FullName = $name; Sid = $sid }
        }
    }
    return $result
}

function Test-IsLocalAdminBySid {
    param([string]$Sid)
    $group = [ADSI]"WinNT://$env:COMPUTERNAME/$(Get-AdminsGroupName),group"
    foreach ($m in @($group.Invoke('Members'))) {
        $bytes = $m.GetType().InvokeMember('objectSid', 'GetProperty', $null, $m, $null)
        if ($bytes -and (New-Object Security.Principal.SecurityIdentifier($bytes, 0)).Value -eq $Sid) { return $true }
    }
    return $false
}

function Remove-LocalAdminBySid {
    param([string]$Sid)
    try { Remove-LocalGroupMember -SID $AdminsSid -Member $Sid -ErrorAction Stop; return $true }
    catch { Write-Log "Remove-LocalGroupMember failed ($($_.Exception.Message)), trying ADSI" 'WARN' }
    try { ([ADSI]"WinNT://$env:COMPUTERNAME/$(Get-AdminsGroupName),group").Remove("WinNT://$Sid"); return $true }
    catch { Write-Log "ADSI remove failed: $($_.Exception.Message)" 'ERROR'; return $false }
}

function Enter-SidLock {
    # Per-user lock shared with temp-admin-grant.ps1 and its expiry task, so a
    # grant can't land between this script's removal and its cleanup.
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

# ---------------- Main ----------------
Write-Log '===== demote start ====='

$script:failed = $false
try { $users = @(Get-InteractiveUsers) }
catch { Write-Log "Could not list signed-in sessions: $($_.Exception.Message)" 'ERROR'; exit 1 }
if ($users.Count -eq 0) {
    Write-Log 'No signed-in user to check.'
    if ($script:failed) { exit 1 } else { exit 0 }
}

$grants = Open-GrantKey
$now    = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
$failed = $script:failed
try {
    foreach ($u in $users) {
        $lock = Enter-SidLock -Sid $u.Sid
        if (-not $lock) { Write-Log "Timed out waiting for the lock for $($u.FullName). Removing admin without cleanup." 'WARN'; $failed = $true }
        try {
            # Same rule as the policy query: only this user's own grant exempts them.
            $expires = 0L
            if ($grants) { [void][long]::TryParse([string]$grants.GetValue($u.Sid), [ref]$expires) }
            if ($expires -gt $now -and $expires -le ($now + $MaxAhead)) {
                Write-Log "$($u.FullName) has temporary admin until $([DateTimeOffset]::FromUnixTimeSeconds($expires).LocalDateTime). Skipping."
                continue
            }
            try {
                if (-not (Test-IsLocalAdminBySid -Sid $u.Sid)) { Write-Log "$($u.FullName) is not an admin."; continue }
            } catch {
                Write-Log "Could not read Administrators for $($u.FullName): $($_.Exception.Message)" 'ERROR'; $failed = $true; continue
            }
            if (Remove-LocalAdminBySid -Sid $u.Sid) {
                Write-Log "Removed $($u.FullName) from Administrators. Takes effect at next sign-in."
                # Without the lock, a grant may be in progress, so leave its state alone.
                if ($lock) {
                    Unregister-ScheduledTask -TaskName "$TaskPrefix $($u.Sid)" -Confirm:$false -ErrorAction SilentlyContinue
                    if ($grants) { try { $grants.DeleteValue($u.Sid, $false) } catch { } }
                }
            } else { $failed = $true }
        } finally { Exit-SidLock $lock }
    }
} finally { if ($grants) { $grants.Dispose() } }

Write-Log "===== demote done (failed=$failed) ====="
if ($failed) { exit 1 } else { exit 0 }
