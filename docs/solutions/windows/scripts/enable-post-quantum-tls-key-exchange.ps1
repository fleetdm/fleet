# enable-post-quantum-tls-key-exchange.ps1
# Turns on hybrid post-quantum key exchange (ML-KEM) for TLS 1.3 in Windows. Adds X25519_MLKEM768 to the front of
# the host's TLS group list and keeps the groups already on the list after it, so connections to servers without
# ML-KEM work as before.
# Needs Windows 11 24H2 or 25H2 on build 26100.8524 or 26200.8524 or later, or 26H1 on build 28000.2340 or later.
# Idempotent. Built for Fleet "Run script" (runs as SYSTEM). Apps use the new list the next time they start.
# Rollback: run Disable-TlsEccCurve -Name <group> for each group this script added.
# Exit: 0 = turned on or nothing to do, 1 = error or needs a look (read output).

$ErrorActionPreference = 'Stop'

# Groups to turn on, in order of preference. Windows also supports SecP256r1_MLKEM768 and SecP384r1_MLKEM1024.
# Windows sends a key share for every group on its list, so each group added here makes the first message of every
# TLS 1.3 connection larger.
# Windows accepts a name it doesn't know without an error and then never offers it, so these have to match
# Microsoft's spelling. The IANA and OpenSSL spelling (X25519MLKEM768) doesn't work.
$HybridGroups = @('X25519_MLKEM768')

$PolicyKey = 'HKLM:\SOFTWARE\Policies\Microsoft\Cryptography\Configuration\SSL\00010002'

function Stop-WithError([string]$Message) {
    Write-Output "ERROR: $Message"
    exit 1
}

# Callers wrap the result in @() because PowerShell returns a one-item list as a bare string.
function Get-MissingGroups([string[]]$Enabled) {
    # -notcontains ignores case, and so does Windows when it reads the list.
    $HybridGroups | Where-Object { $Enabled -notcontains $_ }
}

$os = Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion'
$build = [int]$os.CurrentBuildNumber
$revision = [int]$os.UBR

# First builds with ML-KEM in TLS, from Microsoft's "Windows, TLS 1.3 and Post Quantum Crypto FAQ". Windows Server
# 2025 shares build 26100 with Windows 11 24H2 but numbers its revisions separately.
if ($os.InstallationType -eq 'Client') {
    $firstRevision = @{ 26100 = 8524; 26200 = 8524; 28000 = 2340 }
} else {
    $firstRevision = @{ 26100 = 33158 }
}
if ($build -lt 26100 -or ($firstRevision.ContainsKey($build) -and $revision -lt $firstRevision[$build])) {
    Stop-WithError "Windows build $build.$revision doesn't support ML-KEM key exchange in TLS. Update Windows."
}

if (-not (Get-Command Enable-TlsEccCurve -ErrorAction SilentlyContinue)) {
    Stop-WithError "The TLS PowerShell module isn't available on this host."
}

# A list set by policy replaces the local list, so adding groups to the local list would change nothing.
$policyGroups = @((Get-ItemProperty -Path $PolicyKey -Name EccCurves -ErrorAction SilentlyContinue).EccCurves | Where-Object { $_ })
if ($policyGroups.Count -gt 0) {
    if (@(Get-MissingGroups $policyGroups).Count -eq 0) {
        Write-Output "A Group Policy or MDM policy already turns on post-quantum key exchange: $($policyGroups -join ', ')"
        exit 0
    }
    Stop-WithError ("The ECC Curve Order policy (Group Policy or MDM) sets this host's TLS group list and overrides this script. " +
        "Add $($HybridGroups -join ', ') to the front of the policy's list. It's now: $($policyGroups -join ', ')")
}

# Get-TlsEccCurve returns one list object, not one string per group.
$before = [string[]](Get-TlsEccCurve)
$missing = @(Get-MissingGroups $before)
if ($missing.Count -eq 0) {
    Write-Output "Post-quantum key exchange is already on: $($before -join ', ')"
    exit 0
}

# Each group goes in at the front, so add them last to first to end up in the order above.
for ($i = $missing.Count - 1; $i -ge 0; $i--) {
    Enable-TlsEccCurve -Name $missing[$i] -Position 0
}

$after = [string[]](Get-TlsEccCurve)
$stillMissing = @(Get-MissingGroups $after)
if ($stillMissing.Count -gt 0) {
    Stop-WithError "Couldn't add $($stillMissing -join ', ') to the TLS group list. It's now: $($after -join ', ')"
}

Write-Output "Turned on post-quantum key exchange: $($after -join ', ')"
Write-Output "Apps use the new list the next time they start. Restart the host to apply it to everything."
