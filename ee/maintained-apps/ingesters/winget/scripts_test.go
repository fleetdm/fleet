package winget

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	maintained_apps "github.com/fleetdm/fleet/v4/ee/maintained-apps"
	"github.com/stretchr/testify/require"
)

// repoRootFromWingetTest is the path from the ingesters/winget package
// directory to the repository root.
var repoRootFromWingetTest = filepath.Join("..", "..", "..", "..")

func readRepoFile(t *testing.T, relPath string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRootFromWingetTest, relPath))
	require.NoError(t, err, "reading %s", relPath)
	return string(data)
}

type wingetManifestForTest struct {
	Slug                string `json:"slug"`
	InstallScriptPath   string `json:"install_script_path"`
	UninstallScriptPath string `json:"uninstall_script_path"`
}

func readInputManifest(t *testing.T, name string) wingetManifestForTest {
	t.Helper()
	var manifest wingetManifestForTest
	raw := readRepoFile(t, filepath.Join("ee", "maintained-apps", "inputs", "winget", name+".json"))
	require.NoError(t, json.Unmarshal([]byte(raw), &manifest))
	return manifest
}

// TestGlobalVPNClientUninstallRemovesDriverService pins the cleanup for the
// SWVNIC virtual adapter driver service. The 5.x NSIS uninstaller and the 4.x
// MSI both leave the service registered, so the uninstall script has to stop
// and delete it after the app is gone.
func TestGlobalVPNClientUninstallRemovesDriverService(t *testing.T) {
	const appName = "sonicwall-global-vpn-client"

	manifest := readInputManifest(t, appName)
	require.Equal(t, appName+"/windows", manifest.Slug)
	require.NotEmpty(t, manifest.UninstallScriptPath, "the uninstall must stay on the custom script")
	script := readRepoFile(t, filepath.FromSlash(manifest.UninstallScriptPath))

	// The service cleanup is defined once and gated on the service's ImagePath,
	// so a service another product registered under the same name is left alone.
	const fnSignature = "function Remove-GvcDriverService {"
	require.Contains(t, script, fnSignature)
	bodyStart := strings.Index(script, fnSignature)
	bodyEnd := strings.Index(script[bodyStart:], "\n}\n")
	require.Greater(t, bodyEnd, 0, "could not find the end of Remove-GvcDriverService")
	fnBody := script[bodyStart : bodyStart+bodyEnd]

	require.Contains(t, fnBody, `$serviceName = 'SWVNIC'`, "the cleanup must target the SWVNIC service")
	require.Contains(t, fnBody, `CurrentControlSet\Services\$serviceName`, "the cleanup must read the service from the services registry key")
	require.Contains(t, fnBody, `$service.ImagePath`, "the cleanup must check what the service points at before deleting it")
	require.Contains(t, fnBody, `(?i)\\drivers\\SWVNIC\.sys$`, "the cleanup must only match the Global VPN Client's own driver")

	stopIdx := strings.Index(fnBody, "& sc.exe stop $serviceName")
	deleteIdx := strings.Index(fnBody, "& sc.exe delete $serviceName")
	require.Greater(t, stopIdx, 0, "the cleanup must stop the driver service")
	require.Greater(t, deleteIdx, stopIdx, "the cleanup must delete the service after stopping it")
	// The gate has to be checked before the service is touched.
	require.Less(t, strings.Index(fnBody, "-notmatch"), stopIdx, "the ImagePath gate must run before the service is stopped")

	// The cleanup has to run after the vendor uninstallers, and on the path where
	// the app is already gone but the service was left behind.
	var callSites []int
	offset := 0
	for _, line := range strings.SplitAfter(script, "\n") {
		if strings.TrimSpace(line) == "Remove-GvcDriverService" {
			callSites = append(callSites, offset)
		}
		offset += len(line)
	}
	require.Len(t, callSites, 2, "Remove-GvcDriverService must be called after the uninstaller and on the not-installed path")

	notInstalledIdx := strings.Index(script, "Global VPN Client is not installed")
	firstUninstallerIdx := strings.Index(script, "Invoke-Uninstaller -FilePath")
	lastUninstallerIdx := strings.LastIndex(script, "Invoke-Uninstaller -FilePath")
	stillRegisteredIdx := strings.Index(script, "$remaining = @(Get-GvcEntries)")
	lastExitZeroIdx := strings.LastIndex(script, "Exit 0")

	require.Greater(t, callSites[0], notInstalledIdx, "the not-installed path must clean up the service before exiting")
	require.Less(t, callSites[0], firstUninstallerIdx, "the not-installed cleanup must run before the uninstallers")

	require.Greater(t, callSites[1], lastUninstallerIdx, "the service must be removed after the vendor uninstaller runs")
	require.Greater(t, callSites[1], stillRegisteredIdx, "the service must only be removed once the app registration is gone")
	require.Less(t, callSites[1], lastExitZeroIdx, "the cleanup must run before the script reports success")

	// The existing uninstall steps must stay in place.
	require.Contains(t, script, "Stop-Process -Name 'SWGVC' -Force", "the script must still stop the app")
	require.Contains(t, script, `-Arguments "/S _?=$installDir"`, "the script must still run the 5.x uninstaller in place")
	require.Contains(t, script, `-Arguments "/x $($entry.PSChildName) /qn /norestart"`, "the script must still remove the 4.x MSI")
	require.Contains(t, script, "Global VPN Client is still registered after uninstall.")
}

// TestGlobalVPNClientOutputShipsUninstallScript makes sure the generated output
// carries the script in inputs/, so hosts pick up the new uninstall.
func TestGlobalVPNClientOutputShipsUninstallScript(t *testing.T) {
	const appName = "sonicwall-global-vpn-client"

	manifest := readInputManifest(t, appName)
	raw := readRepoFile(t, filepath.Join("ee", "maintained-apps", "outputs", appName, "windows.json"))

	var output maintained_apps.FMAManifestFile
	require.NoError(t, json.Unmarshal([]byte(raw), &output))
	require.Len(t, output.Versions, 1)
	version := output.Versions[0]

	uninstallScript := readRepoFile(t, filepath.FromSlash(manifest.UninstallScriptPath))
	installScript := readRepoFile(t, filepath.FromSlash(manifest.InstallScriptPath))

	require.Equal(t, maintained_apps.GetScriptRef(uninstallScript), version.UninstallScriptRef,
		"outputs/%s/windows.json is stale, run go run cmd/maintained-apps/main.go --slug=%s", appName, manifest.Slug)
	require.Equal(t, maintained_apps.GetScriptRef(installScript), version.InstallScriptRef)
	require.Equal(t, uninstallScript, output.Refs[version.UninstallScriptRef])
	require.Contains(t, output.Refs[version.UninstallScriptRef], "Remove-GvcDriverService")
}
