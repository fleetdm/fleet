package packaging

import (
	"bytes"
	"encoding/xml"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
	"github.com/fleetdm/fleet/v4/orbit/pkg/zerotouch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// wixNode is a generic XML node used to walk the rendered .wxs without modeling the whole WiX schema.
type wixNode struct {
	XMLName xml.Name
	Attrs   []xml.Attr `xml:",any,attr"`
	Content string     `xml:",chardata"`
	Nodes   []wixNode  `xml:",any"`
}

func (n wixNode) attr(name string) string {
	for _, a := range n.Attrs {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func (n wixNode) find(local string, pred func(wixNode) bool) *wixNode {
	if n.XMLName.Local == local && pred(n) {
		return &n
	}
	for _, c := range n.Nodes {
		if found := c.find(local, pred); found != nil {
			return found
		}
	}
	return nil
}

// windowsServiceEnvironment renders the MSI template and returns the NAME=value entries of the "Fleet osquery"
// service's per-service Environment registry value, failing if the output isn't well-formed XML.
func windowsServiceEnvironment(t *testing.T, opt Options) []string {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, windowsWixTemplate.Execute(&buf, opt))
	output := buf.String()
	assert.NotContains(t, output, "Arguments=", "orbit must be configured via environment, not ServiceInstall Arguments")

	var root wixNode
	require.NoError(t, xml.Unmarshal(buf.Bytes(), &root), "rendered .wxs is not well-formed XML")

	env := root.find("RegistryValue", func(n wixNode) bool {
		return n.attr("Name") == "Environment" && strings.HasSuffix(n.attr("Key"), `\Services\Fleet osquery`)
	})
	require.NotNil(t, env, "service Environment RegistryValue not found")
	assert.Equal(t, "multiString", env.attr("Type"))

	var entries []string
	for _, c := range env.Nodes {
		require.Equal(t, "MultiStringValue", c.XMLName.Local)
		entries = append(entries, c.Content)
	}
	return entries
}

func TestWindowsWixTemplateServiceEnvironment(t *testing.T) {
	baseOpt := Options{
		FleetURL:            "https://fleet.example.com",
		EnrollSecret:        "secret",
		OrbitChannel:        "stable",
		OsquerydChannel:     "stable",
		DesktopChannel:      "stable",
		OrbitUpdateInterval: 900000000000,
		NativePlatform:      "windows",
		Architecture:        ArchAmd64,
	}

	t.Run("minimal options", func(t *testing.T) {
		entries := windowsServiceEnvironment(t, baseOpt)
		assert.Equal(t, []string{
			"ORBIT_ROOT_DIR=[ORBITROOT].",
			`ORBIT_LOG_FILE=[System64Folder]config\systemprofile\AppData\Local\FleetDM\Orbit\Logs\orbit-osquery.log`,
			"ORBIT_FLEET_URL=[FLEET_URL]",
			"ORBIT_ENROLL_SECRET_PATH=[ORBITROOT]secret.txt",
			"ORBIT_UPDATE_INTERVAL=15m0s",
			"ORBIT_FLEET_DESKTOP=[FLEET_DESKTOP]",
			"ORBIT_DESKTOP_CHANNEL=stable",
			"ORBIT_ORBIT_CHANNEL=stable",
			"ORBIT_OSQUERYD_CHANNEL=stable",
			"ORBIT_ENABLE_SCRIPTS=[ENABLE_SCRIPTS]",
			"ORBIT_BYPASS_END_USER_AUTH=[BYPASS_END_USER_AUTH]",
		}, entries)
	})

	t.Run("all options", func(t *testing.T) {
		opt := baseOpt
		opt.FleetCertificate = "fleet.pem"
		opt.Insecure = true
		opt.Debug = true
		opt.UpdateURL = "https://tuf.example.com"
		opt.UpdateTLSServerCertificate = "update.pem"
		opt.DisableUpdates = true
		opt.DisableKeystore = true
		opt.FleetDesktopAlternativeBrowserHost = "localhost:8080"
		opt.HostIdentifier = "instance"
		opt.EnableEndUserEmailProperty = true
		opt.EnableEUATokenProperty = true
		opt.OsqueryDB = `C:\osquery.db`
		opt.DisableSetupExperience = true
		opt.BypassEndUserAuth = true
		opt.WindowsZeroTouch = true

		entries := windowsServiceEnvironment(t, opt)
		for _, want := range []string{
			"ORBIT_FLEET_CERTIFICATE=[ORBITROOT]fleet.pem",
			"ORBIT_INSECURE=true",
			"ORBIT_DEBUG=true",
			"ORBIT_UPDATE_URL=https://tuf.example.com",
			"ORBIT_UPDATE_TLS_CERTIFICATE=[ORBITROOT]update.pem",
			"ORBIT_DISABLE_UPDATES=true",
			"ORBIT_DISABLE_KEYSTORE=true",
			"ORBIT_FLEET_DESKTOP_ALTERNATIVE_BROWSER_HOST=localhost:8080",
			"ORBIT_HOST_IDENTIFIER=instance",
			"ORBIT_END_USER_EMAIL=[END_USER_EMAIL]",
			"ORBIT_EUA_TOKEN=[EUA_TOKEN]",
			`ORBIT_OSQUERY_DB=C:\osquery.db`,
			"ORBIT_DISABLE_SETUP_EXPERIENCE=true",
			"ORBIT_BYPASS_END_USER_AUTH=[BYPASS_END_USER_AUTH]",
			"ORBIT_WINDOWS_ZERO_TOUCH=true",
		} {
			assert.Contains(t, entries, want)
		}
		for _, e := range entries {
			assert.Regexp(t, `^ORBIT_[A-Z_]+=`, e)
		}
	})

	t.Run("uuid host identifier is orbit's default and omitted", func(t *testing.T) {
		opt := baseOpt
		opt.HostIdentifier = "uuid"
		for _, e := range windowsServiceEnvironment(t, opt) {
			assert.NotContains(t, e, "ORBIT_HOST_IDENTIFIER")
		}
	})

	t.Run("literal end user email without the MSI property", func(t *testing.T) {
		opt := baseOpt
		opt.EndUserEmail = "user@example.com"
		assert.Contains(t, windowsServiceEnvironment(t, opt), "ORBIT_END_USER_EMAIL=user@example.com")
	})
}

func TestWindowsWixTemplateZeroTouchShiftF10File(t *testing.T) {
	render := func(opt Options) (string, wixNode) {
		var buf bytes.Buffer
		require.NoError(t, windowsWixTemplate.Execute(&buf, opt))
		var root wixNode
		require.NoError(t, xml.Unmarshal(buf.Bytes(), &root), "rendered .wxs is not well-formed XML")
		return buf.String(), root
	}
	opt := Options{OrbitUpdateInterval: 900000000000, Architecture: ArchAmd64}

	output, _ := render(opt)
	assert.NotContains(t, output, "DisableCMDRequest", "a regular MSI leaves Shift+F10 alone")
	assert.NotContains(t, output, "C_DISABLE_CMD_REQUEST")

	opt.WindowsZeroTouch = true
	_, root := render(opt)
	byID := func(id string) func(wixNode) bool { return func(n wixNode) bool { return n.attr("Id") == id } }
	byName := func(name string) func(wixNode) bool { return func(n wixNode) bool { return n.attr("Name") == name } }
	windowsDir := root.find("Directory", byID("WindowsFolder"))
	require.NotNil(t, windowsDir)
	setupDir := windowsDir.find("Directory", byName("Setup"))
	require.NotNil(t, setupDir)
	scriptsDir := setupDir.find("Directory", byName("Scripts"))
	require.NotNil(t, scriptsDir, `installed in Setup\Scripts under the Windows folder, where Windows setup looks for it`)
	file := scriptsDir.find("File", byName("DisableCMDRequest.TAG"))
	require.NotNil(t, file)
	assert.Equal(t, `zero-touch\DisableCMDRequest.TAG`, file.attr("Source"))
	assert.NotNil(t, root.find("ComponentRef", byID("C_DISABLE_CMD_REQUEST")), "the component is in the feature")
}

func TestWindowsInstallerUtilsSecretFileACL(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, windowsPSInstallerUtils.Execute(&buf, Options{}))
	script := buf.String()

	start := strings.Index(script, "function Update-OrbitSecret {")
	require.NotEqual(t, -1, start)
	end := strings.Index(script[start:], "\n}\n")
	require.NotEqual(t, -1, end)
	fn := script[start : start+end]

	restrict := strings.Index(fn, "[System.IO.File]::SetAccessControl($targetSecretFile, $secretFileSecurity)")
	write := strings.Index(fn, "Set-Content -NoNewline -Path $targetSecretFile -Value $updateSecret")
	require.NotEqual(t, -1, restrict)
	require.NotEqual(t, -1, write)
	assert.Less(t, restrict, write, "DACL is set before writing")
	assert.Contains(t, fn, `"D:PAI(A;;FA;;;SY)(A;;FA;;;BA)"`, "same DACL as a bundled secret.txt")
	assert.Equal(t, 1, strings.Count(fn, "Set-Content"))
	assert.Contains(t, fn, "[System.IO.File]::Create($targetSecretFile, 4096, [System.IO.FileOptions]::None, $secretFileSecurity)")
	assert.NotContains(t, fn, "catch", "a failure to set the DACL must stop the install, not be swallowed")
	assert.Contains(t, fn, "[System.IO.File]::Open($targetSecretFile, [System.IO.FileMode]::Open, [System.IO.FileAccess]::Read, [System.IO.FileShare]::None)", "an existing file is restricted while held exclusively, without truncating it")
}

func TestWindowsInstallerUtilsUninstallUnregistersSignInComponents(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, windowsPSInstallerUtils.Execute(&buf, Options{}))
	script := buf.String()

	start := strings.Index(script, "function Force-Remove-Orbit {")
	require.NotEqual(t, -1, start)
	end := strings.Index(script[start:], "\n}\n")
	require.NotEqual(t, -1, end)
	fn := script[start : start+end]

	stop := strings.Index(fn, "Stop-Orbit")
	removeFiles := strings.Index(fn, "Remove-Item -LiteralPath $targetPath")
	require.NotEqual(t, -1, stop)
	require.NotEqual(t, -1, removeFiles)
	for _, key := range []string{
		`"HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Authentication\" + $key + "\` + constant.WindowsCredentialProviderCLSID + `"`,
		`"HKLM:\SOFTWARE\Classes\CLSID\` + constant.WindowsCredentialProviderCLSID + `"`,
	} {
		i := strings.Index(fn, key)
		require.NotEqual(t, -1, i, key)
		assert.Less(t, stop, i, "unregistered once fleetd stopped")
		assert.Less(t, i, removeFiles, "unregistered before anything else can fail")
	}
	assert.Contains(t, fn, `foreach ($key in @("Credential Providers", "Credential Provider Filters"))`)

	stopStart := strings.Index(script, "function Stop-Orbit {")
	require.NotEqual(t, -1, stopStart)
	stopEnd := strings.Index(script[stopStart:], "\n}\n")
	require.NotEqual(t, -1, stopEnd)
	stopOrbit := script[stopStart : stopStart+stopEnd]
	assert.Contains(t, stopOrbit, `Get-Process -Name "fleet-sign-in-view"`, "the view runs as its own account")

	unregister := strings.Index(fn, `"HKLM:\SOFTWARE\Classes\CLSID\`+constant.WindowsCredentialProviderCLSID+`"`)
	guard := strings.Index(fn, `if (Get-Command Get-LocalUser -ErrorAction "SilentlyContinue") {`)
	require.NotEqual(t, -1, guard, "Get-LocalUser isn't on every supported Windows version")
	assert.Less(t, unregister, guard, "the sign-in screen is unlocked first")
	assert.Less(t, guard, removeFiles)
	block := fn[guard:removeFiles]
	assert.Contains(t, block, "try {")
	assert.Contains(t, block, "catch {")
	assert.NotContains(t, block, "return", "a failure here mustn't fail the uninstall")
	name, comment := constant.WindowsSignInViewAccountName, constant.WindowsSignInViewAccountComment
	assert.NotContains(t, name+comment, "'", "single-quoted in the script")
	assert.Contains(t, block, `Get-LocalUser -Name '`+name+`'`)

	// Everything it removes is inside the branch for fleetd's own account.
	ownAccount := `if ($viewAccount -and $viewAccount.Description -ceq '` + comment + `') {`
	i := strings.Index(block, ownAccount)
	require.NotEqual(t, -1, i, "only fleetd's own account")
	branch, depth := "", 0
	for j := i + len(ownAccount) - 1; j < len(block); j++ {
		switch block[j] {
		case '{':
			depth++
		case '}':
			depth--
		}
		if depth == 0 {
			branch = block[i : j+1]
			break
		}
	}
	require.NotEmpty(t, branch, "the branch is closed")
	for _, removal := range []string{
		`Remove-LocalUser -SID $viewAccount.SID -ErrorAction "Stop"`,
		"Remove-CimInstance",
		`Remove-ItemProperty -LiteralPath "HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon\SpecialAccounts\UserList" -Name '` + name + `'`,
	} {
		assert.Contains(t, branch, removal)
		assert.Equal(t, 1, strings.Count(fn, removal), removal)
	}

	// Only the hiding entry of fleetd's own setup account goes. Before the view account, whose failed removal
	// skips the rest.
	assert.Equal(t, zerotouch.SetupAccountName, zeroTouchSetupAccountName)
	assert.Equal(t, zerotouch.SetupAccountDescription, zeroTouchSetupAccountDescription)
	unhide := `Remove-ItemProperty -LiteralPath "HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon\SpecialAccounts\UserList" -Name '` +
		zerotouch.SetupAccountName + `'`
	assert.Contains(t, block, `if ($setupAccount -and $setupAccount.Description -ceq '`+zerotouch.SetupAccountDescription+"') {\n          "+unhide)
	assert.Equal(t, 1, strings.Count(fn, unhide))
	assert.Equal(t, 1, strings.Count(fn, "Remove-LocalUser"))
	assert.Less(t, strings.Index(block, "$setupAccount = "), strings.Index(block, "$viewAccount = "))

	// The reset files: the answer file only if it's fleetd's, and it goes before the MSI it installs.
	assert.NotContains(t, constant.WindowsZeroTouchResetMarker, "'", "single-quoted in the script")
	// As exact as fleetd's own check, case-sensitive: an answer file of IT's may mention the phrase.
	answer := strings.Index(fn, `.Contains('<!-- `+constant.WindowsZeroTouchResetMarker+` -->')`)
	msi := strings.Index(fn, `"zt-fleetd.msi"`)
	require.NotEqual(t, -1, answer)
	require.NotEqual(t, -1, msi)
	assert.Less(t, answer, msi)
	assert.Less(t, msi, removeFiles)
	assert.Contains(t, fn, `$removeResetFiles = -not (Test-Path -LiteralPath $resetAnswer)`,
		"the MSI stays while fleetd's answer file is there")
	catch := strings.Index(fn[answer:], "} catch {")
	require.NotEqual(t, -1, catch)
	catchBody, _, found := strings.Cut(fn[answer+catch:], "\n      }")
	require.True(t, found)
	assert.NotContains(t, catchBody, "$removeResetFiles", "an answer file that can't be read keeps the MSI")
	_, afterElse, found := strings.Cut(fn[msi:], "} else {")
	require.True(t, found, "keeping the files is logged")
	kept, _, found := strings.Cut(afterElse, "\n    }")
	require.True(t, found)
	assert.Contains(t, kept, `Write-Host "Kept fleetd's reset files`)
	service := strings.Index(fn, "sc.exe delete "+constant.WindowsZeroTouchResetService)
	require.NotEqual(t, -1, service, "the service would install fleetd again at the next boot")
	assert.Less(t, service, answer, "whatever happens to the answer file")
}
