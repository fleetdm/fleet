# Restores AI coding agents on Windows that stop-ai-agents.ps1 disabled.

$Suffix = ".fleet-disabled"
$Profiles = Get-ChildItem -Path "C:\Users" -Directory -ErrorAction SilentlyContinue

$Dirs = foreach ($p in $Profiles) {
    Join-Path $p.FullName ".local\bin"
    Join-Path $p.FullName "AppData\Roaming\npm"
    Join-Path $p.FullName "AppData\Local\Programs"
}

$Restored = 0
$Failed = 0
foreach ($dir in $Dirs) {
    if (-not (Test-Path -LiteralPath $dir)) { continue }
    # Newest first: timestamped copies sort after the plain suffix.
    $items = Get-ChildItem -LiteralPath $dir -Force -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -like "*$Suffix" -or $_.Name -like "*$Suffix-*" } |
        Sort-Object Name -Descending
    foreach ($item in $items) {
        $original = $item.FullName.Substring(0, $item.FullName.LastIndexOf($Suffix))
        if (Test-Path -LiteralPath $original) {
            Write-Output "Skipped, $original already exists: $($item.FullName)"
            continue
        }
        try {
            Rename-Item -LiteralPath $item.FullName -NewName (Split-Path $original -Leaf) -ErrorAction Stop
            Write-Output "Restored: $original"
            $Restored++
        } catch {
            Write-Output "Failed to restore: $($item.FullName) ($($_.Exception.Message))"
            $Failed++
        }
    }
}

Write-Output "Restored $Restored AI agent install(s)."
if ($Failed -gt 0) {
    Write-Output "Failed to restore $Failed install(s)."
    exit 1
}
exit 0
