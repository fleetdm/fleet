package codesign

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseCodesignOutput(t *testing.T) {
	cases := []struct {
		name           string
		output         string
		teamIdentifier string
		cdHash         string
		authority      string
	}{
		{
			name: "mac app store",
			output: `
Executable=/Applications/Xcode.app/Contents/MacOS/Xcode
Identifier=com.apple.dt.Xcode
Format=app bundle with Mach-O universal (x86_64 arm64)
CodeDirectory v=20400 size=790 flags=0x2000(library-validation) hashes=14+7 location=embedded
Hash type=sha256 size=32
CandidateCDHash sha1=21bbfcedb1ba1ed7078187432cf79234d65e290b
CandidateCDHashFull sha1=21bbfcedb1ba1ed7078187432cf79234d65e290b
CandidateCDHash sha256=cd1f004f0b0cd90c27d72375c7b9546b4c6df361
CandidateCDHashFull sha256=cd1f004f0b0cd90c27d72375c7b9546b4c6df3610868f18ae49ca50c8dfce2d9
Hash choices=sha1,sha256
CMSDigest=e4d43bc2286f60ee818e829f2f72b909c86b2235ec91a44290ec51fdc2f11897
CMSDigestType=2
CDHash=cd1f004f0b0cd90c27d72375c7b9546b4c6df361
Signature size=4797
Authority=Apple Mac OS Application Signing
Authority=Apple Worldwide Developer Relations Certification Authority
Authority=Apple Root CA
Info.plist entries=43
TeamIdentifier=59GAB85EFG
Sealed Resources version=2 rules=13 files=108583
Internal requirements count=1 size=220
`,
			teamIdentifier: "59GAB85EFG",
			cdHash:         "cd1f004f0b0cd90c27d72375c7b9546b4c6df361",
			authority:      "Apple Mac OS Application Signing",
		},
		{
			name: "developer id",
			output: `
Executable=/Applications/Google Chrome.app/Contents/MacOS/Google Chrome
Identifier=com.google.Chrome
Format=app bundle with Mach-O universal (x86_64 arm64)
CodeDirectory v=20500 size=1593 flags=0x12a00(kill,restrict,library-validation,runtime) hashes=39+7 location=embedded
Hash type=sha256 size=32
CDHash=8f4c9a1e2b3d4c5f6a7b8c9d0e1f2a3b4c5d6e7f
Signature size=9000
Authority=Developer ID Application: Google LLC (EQHXZ8M8AV)
Authority=Developer ID Certification Authority
Authority=Apple Root CA
Timestamp=Dec 1, 2026 at 10:00:00 AM
Info.plist entries=40
TeamIdentifier=EQHXZ8M8AV
Runtime Version=14.0.0
Sealed Resources version=2 rules=13 files=60
Internal requirements count=1 size=164
`,
			teamIdentifier: "EQHXZ8M8AV",
			cdHash:         "8f4c9a1e2b3d4c5f6a7b8c9d0e1f2a3b4c5d6e7f",
			authority:      "Developer ID Application: Google LLC (EQHXZ8M8AV)",
		},
		{
			name: "built into macos",
			output: `
Executable=/Applications/Safari.app/Contents/MacOS/Safari
Identifier=com.apple.Safari
Format=app bundle with Mach-O universal (x86_64 arm64e)
CodeDirectory v=20400 size=519 flags=0x2000(library-validation) hashes=5+7 location=embedded
Platform identifier=16
Hash type=sha256 size=32
CDHash=0a1b2c3d4e5f60718293a4b5c6d7e8f901234567
Signature size=4442
Authority=Software Signing
Authority=Apple Code Signing Certification Authority
Authority=Apple Root CA
Info.plist entries=38
TeamIdentifier=not set
Sealed Resources version=2 rules=2 files=0
Internal requirements count=1 size=64
`,
			teamIdentifier: "",
			cdHash:         "0a1b2c3d4e5f60718293a4b5c6d7e8f901234567",
			authority:      "Software Signing",
		},
		{
			name: "built into macos 26 and later",
			output: `
Executable=/System/Applications/Calculator.app/Contents/MacOS/Calculator
Identifier=com.apple.calculator
CDHash=2222222222222222222222222222222222222222
Authority=macOS Software Signing
Authority=Apple Code Signing Certification Authority
Authority=Apple Root CA
TeamIdentifier=not set
`,
			teamIdentifier: "",
			cdHash:         "2222222222222222222222222222222222222222",
			authority:      "macOS Software Signing",
		},
		{
			name: "ad hoc",
			output: `
Executable=/Applications/MyTool.app/Contents/MacOS/MyTool
Identifier=MyTool
Format=app bundle with Mach-O thin (arm64)
CodeDirectory v=20400 size=430 flags=0x20002(adhoc,linker-signed) hashes=10+0 location=embedded
Hash type=sha256 size=32
CDHash=1111111111111111111111111111111111111111
Signature=adhoc
Info.plist=not bound
TeamIdentifier=not set
Sealed Resources=none
Internal requirements count=0 size=12
`,
			teamIdentifier: "",
			cdHash:         "1111111111111111111111111111111111111111",
			authority:      "",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			info := parseCodesignOutput([]byte(c.output))
			require.Equal(t, c.teamIdentifier, info.teamIdentifier)
			require.Equal(t, c.cdHash, info.cdHash)
			require.Equal(t, c.authority, info.authority)
		})
	}
}
