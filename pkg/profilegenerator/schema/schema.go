// Package schema holds the reference data the configuration profile generator gives the model: Apple's payload
// manifests and declarations, Microsoft's Windows CSP nodes and the third-party ADMX templates the generator
// installs, and Android's management policy.  It also holds those ADMX templates themselves, which a generated profile
// carries to install them.
//
// The files are copied from website/profile-generator/schema, where fleetdm.com's generator reads them, and the two
// copies must stay the same until fleetdm.com uses this package.  Regenerate them with the website's
// regenerate-*.js scripts and copy them here.
//
// The accessors return the embedded bytes themselves, so callers must not modify them.
//
// They are about 6 MB.  Only generation code may reference them, so that fleetctl, which imports the Fleet server's
// packages, doesn't carry them (see TestFleetctlLeavesOutSchemas).
package schema

import (
	"embed"
	"io/fs"
)

//go:embed apple-payload-manifests.json
var appleMobileconfigPayloads []byte

//go:embed apple-ddm-declarations.json
var appleDeclarations []byte

//go:embed windows-csp-nodes.json
var windowsCSPNodes []byte

//go:embed windows-admx-templates.json
var windowsADMXTemplates []byte

//go:embed android-policy-schema.json
var androidPolicy []byte

//go:embed admx-templates
var admxTemplates embed.FS

// AppleMobileconfigPayloads is Apple's .mobileconfig payload manifests, with the keys the generator offers.
func AppleMobileconfigPayloads() []byte { return appleMobileconfigPayloads }

// AppleDeclarations is Apple's declarative device management configurations.
func AppleDeclarations() []byte { return appleDeclarations }

// WindowsCSPNodes is the Windows CSP nodes from Microsoft's reference.
func WindowsCSPNodes() []byte { return windowsCSPNodes }

// WindowsADMXTemplates is the policies of the third-party ADMX templates the generator installs, with each template.
func WindowsADMXTemplates() []byte { return windowsADMXTemplates }

// AndroidPolicy is Android Management API's policy schema.
func AndroidPolicy() []byte { return androidPolicy }

// ADMXTemplate is an ADMX template's file, by its path in WindowsADMXTemplates.
func ADMXTemplate(path string) ([]byte, error) { return fs.ReadFile(admxTemplates, path) }
