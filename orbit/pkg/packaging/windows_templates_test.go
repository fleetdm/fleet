package packaging

import (
	"bytes"
	"encoding/xml"
	"strings"
	"testing"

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

func TestWindowsWixTemplateZeroTouch(t *testing.T) {
	render := func(zeroTouch bool) wixNode {
		var buf bytes.Buffer
		require.NoError(t, windowsWixTemplate.Execute(&buf, Options{
			FleetURL: "https://fleet.example.com", OrbitChannel: "stable", OsquerydChannel: "stable", DesktopChannel: "stable",
			NativePlatform: "windows", Architecture: ArchAmd64, WindowsZeroTouch: zeroTouch,
		}))
		var root wixNode
		require.NoError(t, xml.Unmarshal(buf.Bytes(), &root), "rendered .wxs is not well-formed XML")
		return root
	}
	tagFile := func(n wixNode) bool { return n.attr("Name") == "DisableCMDRequest.TAG" }
	tagRef := func(n wixNode) bool { return n.attr("Id") == "C_DISABLE_CMD_REQUEST" }

	t.Run("zero-touch turns off Shift+F10 in Windows setup", func(t *testing.T) {
		root := render(true)
		windowsFolder := root.find("Directory", func(n wixNode) bool { return n.attr("Id") == "WindowsFolder" })
		require.NotNil(t, windowsFolder)
		scripts := windowsFolder.find("Directory", func(n wixNode) bool { return n.attr("Name") == "Scripts" })
		require.NotNil(t, scripts)
		file := scripts.find("File", tagFile)
		require.NotNil(t, file)
		assert.Equal(t, `zero-touch\DisableCMDRequest.TAG`, file.attr("Source"))
		assert.NotNil(t, root.find("ComponentRef", tagRef))
	})

	t.Run("regular packages leave Windows setup alone", func(t *testing.T) {
		root := render(false)
		assert.Nil(t, root.find("File", tagFile))
		assert.Nil(t, root.find("ComponentRef", tagRef))
	})
}

func TestWindowsUninstallRemovesSignInCredentialProvider(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, windowsPSInstallerUtils.Execute(&buf, Options{}))
	script := buf.String()
	_, removeOrbit, found := strings.Cut(script, "function Force-Remove-Orbit")
	require.True(t, found)
	removeOrbit, _, found = strings.Cut(removeOrbit, "function Force-Remove-Osquery")
	require.True(t, found)
	for _, key := range []string{`Credential Provider Filters\$signInCLSID`, `Credential Providers\$signInCLSID`, `Classes\CLSID\$signInCLSID`} {
		assert.Contains(t, removeOrbit, key)
	}
	// Unregistered before Program Files\Orbit, which holds the DLL, is removed.
	assert.Less(t, strings.Index(removeOrbit, "$signInCLSID"), strings.Index(removeOrbit, `$Env:Programfiles + "\\Orbit"`))
	assert.Contains(t, removeOrbit, `"{1432F3C6-8A31-4495-B9CB-18FF99EBC971}"`)
	// The hidden view account goes too, only if fleetd's comment marks it (account_windows.go viewAccountComment).
	assert.Contains(t, removeOrbit, `Get-LocalUser -Name "_fleetsignin"`)
	assert.Contains(t, removeOrbit, `"Fleet: shows the sign-in page at the Windows sign-in screen during setup"`)
}
