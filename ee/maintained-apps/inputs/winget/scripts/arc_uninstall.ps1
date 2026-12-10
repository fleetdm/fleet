$timeoutSeconds = 300  # 5 minute timeout

$packageFamilyName = 'TheBrowserCompany.Arc_ttt1ap7aakyb4'
# Get-AppxProvisionedPackage objects have no PackageFamilyName. Their PackageName is
# <Name>_<Version>_<Arch>_<ResourceId>_<PublisherId>, and a package name can't contain "_".
$provisionedNameLike = $packageFamilyName -replace '_', '_*_'

try {

  $start = Get-Date

  # Best-effort: close app if running (name may vary)
  Stop-Process -Name "Arc" -Force -ErrorAction SilentlyContinue

  $provisioned = Get-AppxProvisionedPackage -Online -ErrorAction Stop | Where-Object {
    $_.PackageName -like $provisionedNameLike
  }

  foreach ($pkg in $provisioned) {
    Write-Host "Removing provisioned package: $($pkg.PackageName)"
    Remove-AppxProvisionedPackage -Online -PackageName $pkg.PackageName -AllUsers -ErrorAction Stop | Out-String | Write-Host
    $elapsed = (New-TimeSpan -Start $start).TotalSeconds
    if ($elapsed -gt $timeoutSeconds) { Exit 1603 }
  }

  $installed = Get-AppxPackage -AllUsers -PackageTypeFilter Main -ErrorAction SilentlyContinue | Where-Object {
    $_.PackageFamilyName -eq $packageFamilyName
  }

  foreach ($app in $installed) {
    Write-Host "Removing installed package: $($app.PackageFullName)"
    Remove-AppxPackage -Package $app.PackageFullName -AllUsers -ErrorAction Stop | Out-String | Write-Host
    $elapsed = (New-TimeSpan -Start $start).TotalSeconds
    if ($elapsed -gt $timeoutSeconds) { Exit 1603 }
  }

  Exit 0

} catch {
  Write-Host "Error: $_"
  Exit 1603
}
