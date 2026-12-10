# Learn more about .exe install scripts:
# http://fleetdm.com/learn-more-about/exe-install-scripts
#
# Directory Opus uses an Inno Setup installer, which exits 8 while any file it
# installs is queued for deletion at the next restart. Uninstalling Directory
# Opus can leave its DLLs queued that way, so this script removes those files
# and their queued deletions before installing.

$exeFilePath = "${env:INSTALLER_PATH}"
$installDir = Join-Path $env:ProgramFiles "GPSoftware\Directory Opus"
$vendorDir = Split-Path -Parent $installDir

function Clear-PendingDeletes {
  $sessionManager = [Microsoft.Win32.Registry]::LocalMachine.OpenSubKey(
    "SYSTEM\CurrentControlSet\Control\Session Manager", $true)
  if (-not $sessionManager) { return }
  try {
    foreach ($valueName in @("PendingFileRenameOperations", "PendingFileRenameOperations2")) {
      $ops = [string[]]$sessionManager.GetValue($valueName)
      if (-not $ops) { continue }

      # Entries are source/destination pairs; an empty destination is a delete.
      $kept = New-Object System.Collections.Generic.List[string]
      $changed = $false
      for ($i = 0; $i -lt $ops.Count; $i += 2) {
        if ($i + 1 -ge $ops.Count) { $kept.Add($ops[$i]); break }
        $source = $ops[$i] -replace '^\*[12]', '' -replace '^\\\?\?\\', ''
        $isOwnedDelete = ($ops[$i + 1] -eq "") -and (
          $source.StartsWith("$installDir\", [StringComparison]::OrdinalIgnoreCase) -or
          $source -ieq $installDir -or $source -ieq $vendorDir)
        if (-not $isOwnedDelete) {
          $kept.Add($ops[$i]); $kept.Add($ops[$i + 1])
          continue
        }

        if (Test-Path -LiteralPath $source -PathType Leaf) {
          try {
            Remove-Item -LiteralPath $source -Force -ErrorAction Stop
          } catch {
            # A loaded DLL can't be deleted but can be renamed. The renamed
            # copy is still deleted at the next restart.
            $stale = "$source.$([guid]::NewGuid().ToString('N')).old"
            try {
              [System.IO.File]::Move($source, $stale)
            } catch {
              Write-Host "Couldn't remove '$source': $($_.Exception.Message)"
              $kept.Add($ops[$i]); $kept.Add($ops[$i + 1])
              continue
            }
            $kept.Add("\??\$stale"); $kept.Add("")
          }
        }
        if (-not (Test-Path -LiteralPath $source -PathType Container)) {
          Write-Host "Cleared pending delete left by a previous uninstall: $source"
        }
        $changed = $true
      }

      if (-not $changed) { continue }
      if ($kept.Count -eq 0) {
        $sessionManager.DeleteValue($valueName)
      } else {
        $sessionManager.SetValue($valueName, $kept.ToArray(),
          [Microsoft.Win32.RegistryValueKind]::MultiString)
      }
    }
  } finally {
    $sessionManager.Close()
  }
}

try {

Clear-PendingDeletes

$processOptions = @{
  FilePath = "$exeFilePath"
  ArgumentList = "/VERYSILENT /SUPPRESSMSGBOXES /NORESTART"
  PassThru = $true
  Wait = $true
}

$process = Start-Process @processOptions
$exitCode = $process.ExitCode

if ($exitCode -eq 8) {
  Write-Host "Install exit code: $exitCode (Directory Opus files from a previous install or uninstall are waiting on a restart; restart the host, then install again)"
  Exit $exitCode
}

Write-Host "Install exit code: $exitCode"
Exit $exitCode

} catch {
  Write-Host "Error: $_"
  Exit 1
}
