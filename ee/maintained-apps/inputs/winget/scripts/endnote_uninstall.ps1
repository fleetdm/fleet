# Removes EndNote, then the ResearchSoft Direct Export Helper that EndNote's
# installer adds, unless another EndNote release still needs it.

$upgradeCode = '{6E1EBAA8-659E-4630-BABB-727E486DF669}'
$helperName = 'ResearchSoft Direct Export Helper'
$timeoutSeconds = 300
$helperTimeoutSeconds = 120
$successCodes = @(0, 3010, 1641)

$uninstallKeys = @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*',
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'
)

function Get-UninstallEntries {
    @(Get-ItemProperty -Path $uninstallKeys -ErrorAction SilentlyContinue)
}

try {

$installer = New-Object -ComObject "WindowsInstaller.Installer"
foreach ($productCode in @($installer.RelatedProducts($upgradeCode))) {
    $process = Start-Process msiexec.exe -ArgumentList @("/quiet", "/x", $productCode, "/norestart") -PassThru
    if (-not $process.WaitForExit($timeoutSeconds * 1000)) {
        Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
        Write-Host "Uninstall of $productCode timed out"
        Exit 1603
    }
    Write-Host "Uninstall of $productCode exit code: $($process.ExitCode)"
    if ($successCodes -notcontains $process.ExitCode) {
        Exit $process.ExitCode
    }
}

$otherEndNote = @(Get-UninstallEntries | Where-Object { $_.DisplayName -like 'EndNote*' })
if ($otherEndNote.Count -gt 0) {
    Write-Host "Keeping $helperName for: $(($otherEndNote | ForEach-Object { $_.DisplayName }) -join ', ')"
    Exit 0
}

$helper = Get-UninstallEntries |
    Where-Object { $_.PSChildName -eq $helperName -and ($_.QuietUninstallString -or $_.UninstallString) } |
    Select-Object -First 1
if (-not $helper) {
    Exit 0
}

$command = if ($helper.QuietUninstallString) { $helper.QuietUninstallString } else { $helper.UninstallString }
$argList = ""
if ($command -match '^\s*"([^"]+)"\s*(.*)$') {
    $exe = $Matches[1]; $argList = $Matches[2]
} elseif ($command -match '(?i)^\s*(.+?\.exe)\s*(.*)$') {
    $exe = $Matches[1]; $argList = $Matches[2]
} else {
    $exe = $command.Trim()
}
if ($argList -notmatch '(?i)(^|\s)/S(\s|$)') { $argList = "$argList /S".Trim() }

if (-not (Test-Path -LiteralPath $exe)) {
    Write-Host "$helperName uninstaller not found at '$exe'; removing its registration."
    Remove-Item -LiteralPath $helper.PSPath -Recurse -Force -ErrorAction Stop
    Exit 0
}

Write-Host "Removing ${helperName}: $exe $argList"
$stopwatch = [Diagnostics.Stopwatch]::StartNew()
$process = Start-Process -FilePath $exe -ArgumentList $argList -PassThru -NoNewWindow
if (-not $process.WaitForExit($helperTimeoutSeconds * 1000)) {
    Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
}

# The uninstaller copies itself to a temp folder and returns before it's done,
# so wait for its registration to go away.
while ((Test-Path -LiteralPath $helper.PSPath) -and ($stopwatch.Elapsed.TotalSeconds -lt $helperTimeoutSeconds)) {
    Start-Sleep -Seconds 2
}
if (Test-Path -LiteralPath $helper.PSPath) {
    Write-Host "$helperName is still registered after ${helperTimeoutSeconds}s."
    Exit 1
}

Exit 0

} catch {
    Write-Host "Error: $_"
    Exit 1
}
