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
    $result = @()
    foreach ($p in @(Get-CimInstance Win32_Process -Filter "Name='explorer.exe'" -ErrorAction SilentlyContinue)) {
        try { $o = Invoke-CimMethod -InputObject $p -MethodName GetOwner -ErrorAction Stop } catch { continue }
        if (-not $o.User -or $Excluded -contains $o.User) { continue }
        try {
            $sid = ([Security.Principal.NTAccount]::new($o.Domain, $o.User)).Translate(
                [Security.Principal.SecurityIdentifier]).Value
        } catch { continue }
        if ($sid -like '*-500') { continue }
        if (@($result | Where-Object Sid -eq $sid).Count -eq 0) {
            $result += [pscustomobject]@{ FullName = "$($o.Domain)\$($o.User)"; Sid = $sid }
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

# ---------------- Main ----------------
Write-Log '===== demote start ====='

$users = @(Get-InteractiveUsers)
if ($users.Count -eq 0) { Write-Log 'No signed-in user. Nothing to do.'; exit 0 }

$grants = Open-GrantKey
$now    = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
$failed = $false
try {
    foreach ($u in $users) {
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
            # Clean up this user's leftover temporary admin state.
            Unregister-ScheduledTask -TaskName "$TaskPrefix $($u.Sid)" -Confirm:$false -ErrorAction SilentlyContinue
            if ($grants) { try { $grants.DeleteValue($u.Sid, $false) } catch { } }
        } else { $failed = $true }
    }
} finally { if ($grants) { $grants.Dispose() } }

Write-Log "===== demote done (failed=$failed) ====="
if ($failed) { exit 1 } else { exit 0 }
