# Removes local admin for every temporary admin grant that has expired, then deletes the
# grant and its removal task. Runs as the "Windows - Temporary admin removed on time"
# policy's automation. temp-admin-grant.ps1 runs the same code at expiry.
# Exit 1 keeps the grant, so the policy keeps failing and this script runs again.

# Stop on any error, so a failed membership lookup never leads to a grant being deleted.
$ErrorActionPreference = 'Stop'
$GrantsKey = 'HKLM:\SOFTWARE\TempAdmin\Grants'
# Keep in sync with the policy and temp-admin-grant.ps1: $AdminMinutes x 60, plus 60.
$MaxSeconds = 1260
if (-not (Test-Path $GrantsKey)) { Write-Output 'No temporary admin grants.'; exit 0 }

# The grant script and its removal task take the same lock, so a new grant can't land
# between a removal and the deletion of its record.
$lock = New-Object Threading.Mutex($false, 'Global\TempAdmin')
try { if (-not $lock.WaitOne(120000)) { Write-Output 'Timed out waiting for the TempAdmin lock.'; exit 1 } }
catch [Threading.AbandonedMutexException] { }
try {
    # ADSI, not Get-LocalGroupMember: that cmdlet fails on groups with Entra ID members.
    $adminsName = ([Security.Principal.SecurityIdentifier]'S-1-5-32-544').Translate([Security.Principal.NTAccount]).Value.Split('\')[-1]
    $admins = [ADSI]"WinNT://./$adminsName,group"
    $memberSids = @($admins.Invoke('Members') | ForEach-Object {
        $bytes = $_.GetType().InvokeMember('objectSid', 'GetProperty', $null, $_, $null)
        (New-Object Security.Principal.SecurityIdentifier($bytes, 0)).Value
    })

    $now = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
    $failed = $false
    foreach ($sid in (Get-Item $GrantsKey).Property) {
        $expires = 0L
        [void][long]::TryParse([string](Get-ItemPropertyValue $GrantsKey $sid), [ref]$expires)
        if ($expires -gt $now -and $expires -le $now + $MaxSeconds) { continue }
        if ($sid -notmatch '^S-1-[0-9-]+$') { Write-Output "Skipping invalid grant name '$sid'."; $failed = $true; continue }

        if ($memberSids -contains $sid) {
            try { $admins.Remove("WinNT://$sid"); Write-Output "Removed $sid from Administrators." }
            catch { Write-Output "Failed to remove ${sid}: $($_.Exception.InnerException.Message)"; $failed = $true; continue }
        } else {
            Write-Output "$sid is no longer in Administrators."
        }
        Remove-ItemProperty $GrantsKey $sid
        Unregister-ScheduledTask -TaskName "TempAdmin $sid" -Confirm:$false -ErrorAction SilentlyContinue
    }
    if ($failed) { exit 1 }
} finally {
    $lock.ReleaseMutex()
}
