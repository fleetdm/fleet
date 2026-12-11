# Removes local admin for every temporary admin grant that has expired, then deletes the
# grant and its removal task. Runs as the "Windows - Temporary admin removed on time"
# policy's automation. temp-admin-grant.ps1 runs the same code at expiry.
# Exit 1 keeps the grant, so the policy keeps failing and this script runs again.

$GrantsKey = 'HKLM:\SOFTWARE\TempAdmin\Grants'
$MaxSeconds = 1260
if (-not (Test-Path $GrantsKey)) { Write-Output 'No temporary admin grants.'; exit 0 }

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
