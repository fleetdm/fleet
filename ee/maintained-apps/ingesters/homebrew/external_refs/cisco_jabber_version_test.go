package externalrefs

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCiscoJabberPackageVersion(t *testing.T) {
	t.Run("real-shaped Distribution file", func(t *testing.T) {
		// Mirrors jabberclientmac/20260917083054: com.cisco.Jabber appears first as
		// an unversioned reference, and plugin pkg-refs carry their own versions
		// and bundles.
		const distributionXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<installer-gui-script minSpecVersion="2">
    <pkg-ref id="com.cisco.Jabber"/>
    <pkg-ref id="com.PlantronicsPlugin.CiscoJabberPlugin">
        <bundle-version>
            <bundle CFBundleShortVersionString="3.0.0.0" CFBundleVersion="3.0.0.0" id="Plantronics-Inc..Spokes3GSDKLite" path="Spokes3GSDKLite.framework"/>
        </bundle-version>
    </pkg-ref>
    <choice id="com.cisco.Jabber" visible="false">
        <pkg-ref id="com.cisco.Jabber"/>
    </choice>
    <pkg-ref id="com.cisco.Jabber" onConclusion="none" version="15.3.1.311358">#CiscoJabberInstaller.pkg</pkg-ref>
    <pkg-ref id="com.logitech.LogiUCPlugin" onConclusion="none" version="0.1.50" installKBytes="5053" updateKBytes="0">#LogiUCPluginCisco.pkg</pkg-ref>
</installer-gui-script>`

		url := serveRangedPkg(t, buildFlatPkgWithDistribution(t, distributionXML))

		got, err := CiscoJabberPackageVersion(t.Context(), url)
		require.NoError(t, err)
		require.Equal(t, "15.3.1", got)
	})

	t.Run("unexpected version shape", func(t *testing.T) {
		const distributionXML = `<installer-gui-script>
    <pkg-ref id="com.cisco.Jabber" version="20260917083054.x">#CiscoJabberInstaller.pkg</pkg-ref>
</installer-gui-script>`

		url := serveRangedPkg(t, buildFlatPkgWithDistribution(t, distributionXML))

		_, err := CiscoJabberPackageVersion(t.Context(), url)
		require.ErrorContains(t, err, "unexpected")
	})

	t.Run("no versioned Jabber pkg-ref", func(t *testing.T) {
		const distributionXML = `<installer-gui-script>
    <pkg-ref id="com.cisco.Jabber"/>
    <pkg-ref id="com.logitech.LogiUCPlugin" version="0.1.50">#LogiUCPluginCisco.pkg</pkg-ref>
</installer-gui-script>`

		url := serveRangedPkg(t, buildFlatPkgWithDistribution(t, distributionXML))

		_, err := CiscoJabberPackageVersion(t.Context(), url)
		require.ErrorContains(t, err, ciscoJabberPackageID)
	})
}
