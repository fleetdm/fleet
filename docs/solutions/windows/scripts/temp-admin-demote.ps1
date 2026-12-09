#Requires -Version 5.1
<#
.SYNOPSIS
    Fleet policy automation: removes signed-in users from local Administrators,
    unless a temporary admin session is active.

.DESCRIPTION
    Runs as SYSTEM when the "Security - End user is standard user" policy fails.
    Backstop for temp-admin-grant.ps1: if the scheduled demote task was removed
    or didn't run, this still takes admin away.

    - Skips the accounts in $Excluded and the built-in Administrator (RID 500).
    - Makes no changes while HKLM\SOFTWARE\TempAdmin\ExpiresAt is in the future
      (and no more than 1260 seconds ahead, so a tampered value doesn't count).
    - Exits 0 when there's nothing to do.

    The change takes effect at the user's next sign-in.
#>
$ErrorActionPreference = 'Stop'

$AdminsSid = 'S-1-5-32-544'
# Accounts that are never demoted. Keep in sync with temp-admin-grant.ps1.
$Excluded  = @('_fleetadmin')
$TaskName  = 'Temporary admin - demote'
$RegSubKey = 'SOFTWARE\TempAdmin'
$MaxAhead  = 1260   # seconds: grant minutes x 60, plus 60
$Root      = 'C:\ProgramData\TempAdmin'
$LogFile   = Join-Path $Root 'temp-admin.log'

function Write-Log {
    param([string]$Message, [string]$Level = 'INFO')
    $line = "$(Get-Date -Format 'yyyy-MM-dd HH:mm:ss') [DEMOTE-POLICY][$Level] $Message"
    try { [void][IO.Directory]::CreateDirectory($Root); Add-Content -LiteralPath $LogFile -Value $line -Encoding UTF8 } catch { }
    Write-Host $line
}

function Get-AdminsGroupName {
    ([Security.Principal.SecurityIdentifier]$AdminsSid).Translate([Security.Principal.NTAccount]).Value.Split('\')[-1]
}

function Get-Marker {
    $base = [Microsoft.Win32.RegistryKey]::OpenBaseKey(
        [Microsoft.Win32.RegistryHive]::LocalMachine, [Microsoft.Win32.RegistryView]::Registry64)
    return $base.OpenSubKey($RegSubKey, $true)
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

# 1. Respect an active temporary admin session (same rule as the policy query).
$key = Get-Marker
if ($key) {
    $expires = 0L
    [void][long]::TryParse([string]$key.GetValue('ExpiresAt'), [ref]$expires)
    $now = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
    if ($expires -gt $now -and $expires -le ($now + $MaxAhead)) {
        Write-Log "Temporary admin active until $([DateTimeOffset]::FromUnixTimeSeconds($expires).LocalDateTime). No changes."
        $key.Dispose(); exit 0
    }
}

# 2. Demote every signed-in user who is an admin.
$users = @(Get-InteractiveUsers)
if ($users.Count -eq 0) {
    Write-Log 'No signed-in user. Nothing to do.'
    if ($key) { $key.Dispose() }
    exit 0
}

$failed = $false
foreach ($u in $users) {
    try {
        if (-not (Test-IsLocalAdminBySid -Sid $u.Sid)) { Write-Log "$($u.FullName) is not an admin."; continue }
    } catch {
        Write-Log "Could not read Administrators for $($u.FullName): $($_.Exception.Message)" 'ERROR'; $failed = $true; continue
    }
    if (Remove-LocalAdminBySid -Sid $u.Sid) {
        Write-Log "Removed $($u.FullName) from Administrators. Takes effect at next sign-in."
    } else { $failed = $true }
}

# 3. Clean up any leftover temporary admin state.
Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false -ErrorAction SilentlyContinue
if ($key) {
    try { $key.SetValue('ExpiresAt', '0', [Microsoft.Win32.RegistryValueKind]::String) } catch { }
    $key.Dispose()
}

Write-Log "===== demote done (failed=$failed) ====="
if ($failed) { exit 1 } else { exit 0 }
