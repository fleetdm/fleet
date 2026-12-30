package file

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckPKGSignature(t *testing.T) {
	read := func(name string) []byte {
		b, err := os.ReadFile(name)
		require.NoError(t, err)
		return b
	}
	testCases := []struct {
		in  []byte
		out error
	}{
		{in: []byte{}, out: io.EOF},
		{
			in:  read("./testdata/invalid.tar.gz"),
			out: ErrInvalidType,
		},
		{
			in:  read("./testdata/unsigned.pkg"),
			out: ErrNotSigned,
		},
		{
			in:  read("./testdata/signed.pkg"),
			out: nil,
		},
		{
			out: errors.New("decompressing TOC: unexpected EOF"),
			in:  read("./testdata/wrong-toc.pkg"),
		},
	}

	for _, c := range testCases {
		r := bytes.NewReader(c.in)
		err := CheckPKGSignature(r)
		if c.out != nil {
			require.ErrorContains(t, err, c.out.Error())
		} else {
			require.NoError(t, err)
		}
	}
}

func TestParseRealDistributionFiles(t *testing.T) {
	t.Parallel()
	tests := []struct {
		file               string
		expectedName       string
		expectedVersion    string
		expectedBundleID   string
		expectedPackageIDs []string
	}{
		{
			file:               "distribution-1password.xml",
			expectedName:       "1Password",
			expectedVersion:    "8.10.34",
			expectedBundleID:   "com.1password.1password",
			expectedPackageIDs: []string{"com.1password.1password"},
		},
		{
			file:               "distribution-chrome.xml",
			expectedName:       "Google Chrome",
			expectedVersion:    "126.0.6478.62",
			expectedBundleID:   "com.google.Chrome",
			expectedPackageIDs: []string{"com.google.Chrome"},
		},
		{
			file:               "distribution-edge.xml",
			expectedName:       "Microsoft Edge",
			expectedVersion:    "126.0.2592.56",
			expectedBundleID:   "com.microsoft.edgemac",
			expectedPackageIDs: []string{"com.microsoft.edgemac"},
		},
		{
			file:               "distribution-firefox.xml",
			expectedName:       "Firefox",
			expectedVersion:    "99.0",
			expectedBundleID:   "org.mozilla.firefox",
			expectedPackageIDs: []string{"org.mozilla.firefox"},
		},
		{
			file:               "distribution-fleet.xml",
			expectedName:       "Fleet osquery",
			expectedVersion:    "42.0.0",
			expectedBundleID:   "com.fleetdm.orbit",
			expectedPackageIDs: []string{"com.fleetdm.orbit.base.pkg"},
		},
		{
			file:               "distribution-go.xml",
			expectedName:       "Go",
			expectedVersion:    "go1.22.4",
			expectedBundleID:   "org.golang.go",
			expectedPackageIDs: []string{"org.golang.go"},
		},
		{
			file:               "distribution-globalprotect.xml",
			expectedName:       "GlobalProtect",
			expectedVersion:    "6.2.8-948",
			expectedBundleID:   "com.paloaltonetworks.globalprotect.pkg",
			expectedPackageIDs: []string{"com.paloaltonetworks.globalprotect.pkg"},
		},
		{
			file:             "distribution-microsoft-teams.xml",
			expectedName:     "Microsoft Teams",
			expectedVersion:  "24124.1412.2911.3341",
			expectedBundleID: "com.microsoft.teams2",
			expectedPackageIDs: []string{
				"com.microsoft.MSTeamsAudioDevice", "com.microsoft.package.Microsoft_AutoUpdate.app",
				"com.microsoft.teams2",
			},
		},
		{
			file:               "distribution-zoom.xml",
			expectedName:       "zoom.us",
			expectedVersion:    "6.0.11.35001",
			expectedBundleID:   "us.zoom.xos",
			expectedPackageIDs: []string{"us.zoom.pkg.videomeeting"},
		},
		{
			file:             "distribution-acrobatreader.xml",
			expectedName:     "Adobe Acrobat Reader",
			expectedVersion:  "24.002.20857",
			expectedBundleID: "com.adobe.Reader",
			expectedPackageIDs: []string{
				"com.adobe.acrobat.DC.reader.app.pkg.MUI", "com.adobe.acrobat.DC.reader.appsupport.pkg.MUI",
				"com.adobe.acrobat.reader.DC.reader.app.pkg.MUI", "com.adobe.armdc.app.pkg",
			},
		},
		{
			file:               "distribution-airtame.xml",
			expectedName:       "Airtame",
			expectedVersion:    "4.10.1",
			expectedBundleID:   "com.airtame.airtame-application",
			expectedPackageIDs: []string{"com.airtame.airtame-application"},
		},
		{
			file:             "distribution-boxdrive.xml",
			expectedName:     "Box",
			expectedVersion:  "2.38.173",
			expectedBundleID: "com.box.desktop",
			expectedPackageIDs: []string{
				"com.box.desktop.installer.autoupdater", "com.box.desktop.installer.desktop",
				"com.box.desktop.installer.local.appsupport", "com.box.desktop.installer.osxfuse",
			},
		},
		{
			file:             "distribution-iriunwebcam.xml",
			expectedName:     "IriunWebcam",
			expectedVersion:  "2.8.8",
			expectedBundleID: "com.iriun.macwebcam",
			// Note: "com.iriun.pkg.multicam" is part of the installer package, but it is not actually installed by default.
			// We can't reliably determine which packages are installed by the installer, so we just list all of them.
			expectedPackageIDs: []string{"com.iriun.pkg.multicam", "com.iriun.pkg.webcam.tmp"},
		},
		{
			file:             "distribution-microsoftexcel.xml",
			expectedName:     "Microsoft Excel",
			expectedVersion:  "16.86",
			expectedBundleID: "com.microsoft.Excel",
			expectedPackageIDs: []string{
				"com.microsoft.package.Microsoft_AutoUpdate.app", "com.microsoft.package.Microsoft_Excel.app",
				"com.microsoft.pkg.licensing",
			},
		},
		{
			file:             "distribution-microsoftword.xml",
			expectedName:     "Microsoft Word",
			expectedVersion:  "16.86",
			expectedBundleID: "com.microsoft.Word",
			expectedPackageIDs: []string{
				"com.microsoft.package.Microsoft_AutoUpdate.app", "com.microsoft.package.Microsoft_Word.app",
				"com.microsoft.pkg.licensing",
			},
		},
		{
			file:             "distribution-miscrosoftpowerpoint.xml",
			expectedName:     "Microsoft PowerPoint",
			expectedVersion:  "16.86",
			expectedBundleID: "com.microsoft.Powerpoint",
			expectedPackageIDs: []string{
				"com.microsoft.package.Microsoft_AutoUpdate.app", "com.microsoft.package.Microsoft_PowerPoint.app",
				"com.microsoft.pkg.licensing",
			},
		},
		{
			file:               "distribution-ringcentral.xml",
			expectedName:       "RingCentral",
			expectedVersion:    "24.1.32.9774",
			expectedBundleID:   "com.ringcentral.glip",
			expectedPackageIDs: []string{"com.ringcentral.glip"},
		},
		{
			file:               "distribution-zoom-full.xml",
			expectedName:       "Zoom Workplace",
			expectedVersion:    "6.1.1.36333",
			expectedBundleID:   "us.zoom.xos",
			expectedPackageIDs: []string{"us.zoom.pkg.videomeeting"},
		},
		{
			file:               "test-zero-installkbytes.xml",
			expectedName:       "ZeroInstallSize",
			expectedVersion:    "1.2.3",
			expectedBundleID:   "com.bozo.zeroinstallsize",
			expectedPackageIDs: []string{"com.bozo.zeroinstallsize.app"},
		},
		{
			file:               "distribution-sentinelone.xml",
			expectedName:       "SentinelOne",
			expectedVersion:    "24.3.2.7753",
			expectedBundleID:   "com.sentinelone.SentinelAgent",
			expectedPackageIDs: []string{"com.sentinelone.pkg.sentinel-agent", "com.sentinelone.sentinel-agent"},
		},
		{
			file:             "distribution-cold-turkey.xml",
			expectedName:     "Cold Turkey Blocker",
			expectedVersion:  "4.5",
			expectedBundleID: "com.getcoldturkey.coldturkeyblocker",
			expectedPackageIDs: []string{
				"com.getcoldturkey.blocker-chrome-ext", "com.getcoldturkey.blocker-edge-ext",
				"com.getcoldturkey.blocker-firefox-ext", "com.getcoldturkey.coldturkeyblocker",
			},
		},
		{
			file:               "distribution-privileges.xml",
			expectedName:       "Privileges",
			expectedVersion:    "2.4.0",
			expectedBundleID:   "corp.sap.privileges",
			expectedPackageIDs: []string{"corp.sap.privileges.pkg"},
		},
		{
			file:               "distribution-cisco-secure-client.xml",
			expectedName:       "Cisco Secure Client",
			expectedVersion:    "5.1.3.62",
			expectedBundleID:   "com.cisco.secureclient.gui",
			expectedPackageIDs: []string{"com.cisco.pkg.anyconnect.vpn"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			rawXML, err := os.ReadFile(filepath.Join("testdata", "distribution", tt.file))
			require.NoError(t, err)
			metadata, err := parseDistributionFile(rawXML)
			require.NoError(t, err)
			assert.Equal(t, tt.expectedPackageIDs, metadata.PackageIDs)
			require.Equal(t, tt.expectedName, metadata.Name)
			require.Equal(t, tt.expectedVersion, metadata.Version)
			require.Equal(t, tt.expectedBundleID, metadata.BundleIdentifier)
		})
	}
}

func TestParsePackageInfoFiles(t *testing.T) {
	t.Parallel()
	tests := []struct {
		file               string
		expectedName       string
		expectedVersion    string
		expectedBundleID   string
		expectedPackageIDs []string
	}{
		{
			file:               "packageInfo-oktaVerify.xml",
			expectedName:       "Okta Verify",
			expectedVersion:    "9.27.0",
			expectedBundleID:   "com.okta.mobile",
			expectedPackageIDs: []string{"com.okta.mobile"},
		},
		{
			file:             "packageInfo-iriunWebcam.xml",
			expectedName:     "IriunWebcam",
			expectedVersion:  "2.8.10",
			expectedBundleID: "com.iriun.macwebcam",
			expectedPackageIDs: []string{
				"com.iriun.macwebcam", "com.iriun.macwebcam.extension",
				"com.iriun.macwebcam.extension4", "com.iriun.mic",
				"com.iriun.pkg.webcam.tmp", // the identifier of the package itself
			},
		},
		{
			file:               "packageinfo-subEthaEdit-modded.xml",
			expectedName:       "SubEthaEdit",
			expectedVersion:    "5.2.4",
			expectedBundleID:   "de.codingmonkeys.SubEthaEdit.MacFULL",
			expectedPackageIDs: []string{"de.codingmonkeys.SubEthaEdit.MacFULL"},
		},
		{
			file:               "packageInfo-scriptOnly.xml",
			expectedName:       "HelloWorld",
			expectedVersion:    "1.2.3",
			expectedBundleID:   "com.mygreatcompany.pkg.HelloWorld",
			expectedPackageIDs: []string{"com.mygreatcompany.pkg.HelloWorld"},
		},
		{
			file:               "packageInfo-empty.xml",
			expectedName:       "",
			expectedVersion:    "",
			expectedBundleID:   "",
			expectedPackageIDs: []string(nil),
		},
		{
			file:               "packageInfo-versionOnly.xml",
			expectedName:       "",
			expectedVersion:    "test-version",
			expectedBundleID:   "",
			expectedPackageIDs: []string(nil),
		},
	}

	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			rawXML, err := os.ReadFile(filepath.Join("testdata", "packageInfo", tt.file))
			require.NoError(t, err)
			metadata, err := parsePackageInfoFile(rawXML)
			require.NoError(t, err)
			assert.Equal(t, tt.expectedPackageIDs, metadata.PackageIDs)
			assert.Equal(t, tt.expectedName, metadata.Name)
			assert.Equal(t, tt.expectedVersion, metadata.Version)
			assert.Equal(t, tt.expectedBundleID, metadata.BundleIdentifier)
		})
	}
}

func TestGetPackageInfoPackageIdentifier(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		pkg                packageInfoXML
		expectedPackageIDs []string
	}{
		{
			name: "app package identifier differs from bundle identifier",
			pkg: packageInfoXML{
				Identifier:      "org.example.proof.differs.pkg",
				InstallLocation: "/",
				Bundles: []distributionBundle{
					{Path: "./Applications/Differs.app", ID: "org.example.proof.differs"},
				},
			},
			expectedPackageIDs: []string{"org.example.proof.differs", "org.example.proof.differs.pkg"},
		},
		{
			name: "package identifier kept for an app path with a trailing slash",
			pkg: packageInfoXML{
				Identifier: "org.example.proof.trailing.pkg",
				Bundles: []distributionBundle{
					{Path: "./Applications/Trailing.app/", ID: "org.example.proof.trailing"},
				},
			},
			expectedPackageIDs: []string{"org.example.proof.trailing", "org.example.proof.trailing.pkg"},
		},
		{
			name: "package identifier matches bundle identifier",
			pkg: packageInfoXML{
				Identifier:      "org.example.proof.same",
				InstallLocation: "/",
				Bundles: []distributionBundle{
					{Path: "./Applications/Same.app", ID: "org.example.proof.same"},
				},
			},
			expectedPackageIDs: []string{"org.example.proof.same"},
		},
		{
			name: "package with several apps",
			pkg: packageInfoXML{
				Identifier:      "org.example.proof.suite.pkg",
				InstallLocation: "/",
				Bundles: []distributionBundle{
					{Path: "./Applications/One.app", ID: "org.example.proof.one"},
					{Path: "./Applications/Two.app", ID: "org.example.proof.two"},
				},
			},
			expectedPackageIDs: []string{"org.example.proof.one", "org.example.proof.suite.pkg", "org.example.proof.two"},
		},
		{
			name: "package writes inside its own app",
			pkg: packageInfoXML{
				Identifier:      "org.example.proof.container.pkg",
				InstallLocation: "/",
				Bundles: []distributionBundle{
					{Path: "./Applications/Container.app", ID: "org.example.proof.container"},
					{Path: "./Applications/Container.app/Contents/PlugIns/Addon.plugin", ID: "org.example.proof.container.addon"},
				},
			},
			expectedPackageIDs: []string{"org.example.proof.container", "org.example.proof.container.addon", "org.example.proof.container.pkg"},
		},
		{
			name: "package writes inside its own app through a dot segment",
			pkg: packageInfoXML{
				Identifier: "org.example.proof.dotsegment.pkg",
				Bundles: []distributionBundle{
					{Path: "./Applications/DotSegment.app", ID: "org.example.proof.dotsegment"},
					{Path: "./Applications/./DotSegment.app/Contents/PlugIns/Addon.plugin", ID: "org.example.proof.dotsegment.addon"},
				},
			},
			expectedPackageIDs: []string{"org.example.proof.dotsegment", "org.example.proof.dotsegment.addon", "org.example.proof.dotsegment.pkg"},
		},
		{
			name: "package without bundles",
			pkg: packageInfoXML{
				Identifier:      "org.example.proof.script",
				InstallLocation: "/",
			},
			expectedPackageIDs: []string{"org.example.proof.script"},
		},
		{
			name: "add-on package writes inside another app",
			pkg: packageInfoXML{
				Identifier:      "org.example.proof.addon.pkg",
				InstallLocation: "/",
				Bundles: []distributionBundle{
					{Path: "./Applications/Host.app/Contents/PlugIns/Addon.plugin", ID: "org.example.proof.addon"},
				},
			},
			expectedPackageIDs: []string{"org.example.proof.addon"},
		},
		{
			name: "add-on package without bundle IDs keeps the existing fallback",
			pkg: packageInfoXML{
				Identifier:      "org.example.proof.unsignedaddon.pkg",
				InstallLocation: "/",
				Bundles: []distributionBundle{
					{Path: "./Applications/Host.app/Contents/PlugIns/Addon.plugin"},
				},
			},
			expectedPackageIDs: []string{"org.example.proof.unsignedaddon.pkg"},
		},
		{
			name: "package identifier with shell metacharacters is not added",
			pkg: packageInfoXML{
				Identifier:      "org.example.proof.bad$id",
				InstallLocation: "/",
				Bundles: []distributionBundle{
					{Path: "./Applications/Valid.app", ID: "org.example.proof.valid"},
				},
			},
			expectedPackageIDs: []string{"org.example.proof.valid"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, _, packageIDs := getPackageInfo(&tt.pkg)
			assert.Equal(t, tt.expectedPackageIDs, packageIDs)
		})
	}
}

func TestIsValidAppFilePath(t *testing.T) {
	tests := []struct {
		input    string
		expected bool
	}{
		{"baz.app", true},
		{"foo/bar/baz.app", false},
		{"Applications/baz.app", true},
		{"Applications/foo/baz.app", true},
		{"foo/baz.app", false},
		{"baz.txt", true},
		{"Applications/baz.txt", false},
		{"Applications/Cisco/Cisco Secure Client.app", true},
		{"Applications/Foo with spaces.app", true},
		{"Applications/foo", false},
		{"foo", true},
		{"Applications/foo.app/bar.app", false},
		{"Applications/foo.app/Helpers/bar.app", false},
	}

	for _, test := range tests {
		_, ok := isValidAppFilePath(test.input)
		require.Equal(t, test.expected, ok, test.input)
	}
}

// buildXAR returns a XAR whose TOC holds a single file element with the given
// name. A nil heap produces an element with no <data> child.
func buildXAR(t *testing.T, name string, heap []byte) []byte {
	t.Helper()
	data := ""
	if heap != nil {
		data = fmt.Sprintf(`<data><length>%d</length><offset>0</offset><size>%d</size><encoding style="application/octet-stream"/></data>`, len(heap), len(heap))
	}
	toc := `<?xml version="1.0" encoding="UTF-8"?><xar><toc><file id="1"><name>` + name + `</name>` + data + `</file></toc></xar>`

	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	_, err := zw.Write([]byte(toc))
	require.NoError(t, err)
	require.NoError(t, zw.Close())

	var out bytes.Buffer
	for _, v := range []any{uint32(0x78617221), uint16(xarHeaderSize), uint16(1), int64(z.Len()), int64(len(toc)), uint32(0)} {
		require.NoError(t, binary.Write(&out, binary.BigEndian, v))
	}
	out.Write(z.Bytes())
	out.Write(heap)
	return out.Bytes()
}

func TestExtractXARMetadataFileWithoutData(t *testing.T) {
	extract := func(t *testing.T, pkg []byte) (*InstallerMetadata, error) {
		tfr, err := fleet.NewTempFileReader(bytes.NewReader(pkg), t.TempDir)
		require.NoError(t, err)
		t.Cleanup(func() { tfr.Close() })
		return ExtractInstallerMetadata(tfr)
	}

	for _, name := range []string{"Distribution", "PackageInfo"} {
		t.Run(name+" without data", func(t *testing.T) {
			_, err := extract(t, buildXAR(t, name, nil))
			require.ErrorIs(t, err, ErrInvalidInstaller)
		})
	}

	t.Run("PackageInfo with data", func(t *testing.T) {
		meta, err := extract(t, buildXAR(t, "PackageInfo", []byte(`<pkg-info identifier="com.example.app" version="1.2.3"></pkg-info>`)))
		require.NoError(t, err)
		require.Equal(t, "1.2.3", meta.Version)
		require.Equal(t, []string{"com.example.app"}, meta.PackageIDs)
	})
}
