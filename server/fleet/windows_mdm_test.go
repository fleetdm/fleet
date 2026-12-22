package fleet

import (
	"fmt"
	"testing"

	"github.com/fleetdm/fleet/v4/server/mdm"
	"github.com/stretchr/testify/require"
)

func TestValidateUserProvided(t *testing.T) {
	tests := []struct {
		name      string
		profile   MDMWindowsConfigProfile
		isPremium bool
		wantErr   string
	}{
		{
			name: "Valid XML with Replace",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>Custom/URI</LocURI></Target>
  </Item>
</Replace>
`),
			},
			wantErr: "",
		},
		{
			name: "Invalid Platform",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<SyncML xmlns="SYNCML:SYNCML1.2">
  <Replace>
    <Item>
      <Target><LocURI>Custom/URI</LocURI></Target>
    </Item>
  </Replace>
</SyncML>
`),
			},
			wantErr: "Windows configuration profiles can only have <Replace> or <Add> top level elements.",
		},
		{
			name: "Add top level element",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Add>
  <Item>
    <Target><LocURI>Custom/URI</LocURI></Target>
  </Item>
</Add>
`),
			},
			wantErr: "",
		},
		{
			name: "Reserved LocURI",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>./Device/Vendor/MSFT/BitLocker/Foo</LocURI></Target>
  </Item>
</Replace>
`),
			},
			wantErr: ErrMissingLicense.Error(),
		},
		{
			name: "Reserved LocURI with implicit ./Device prefix",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>./Vendor/MSFT/BitLocker/Foo</LocURI></Target>
  </Item>
</Replace>
`),
			},
			wantErr: ErrMissingLicense.Error(),
		},
		{
			name: "Reserved LocURI with scope-less prefix",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>Vendor/MSFT/BitLocker/RequireDeviceEncryption</LocURI></Target>
  </Item>
</Replace>
`),
			},
			wantErr: ErrMissingLicense.Error(),
		},
		{
			name: "XML with Multiple Replace Elements",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>Custom/URI1</LocURI></Target>
  </Item>
</Replace>
<Replace>
  <Item>
    <Target><LocURI>Custom/URI2</LocURI></Target>
  </Item>
</Replace>
`),
			},
			wantErr: "",
		},
		{
			name: "Empty XML",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(``),
			},
			wantErr: "The file should include valid XML",
		},
		{
			name: "XML with Multiple Replace Elements, One with Reserved LocURI",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>Custom/URI</LocURI></Target>
  </Item>
</Replace>
<Replace>
  <Item>
    <Target><LocURI>./Device/Vendor/MSFT/BitLocker/Bar</LocURI></Target>
  </Item>
</Replace>
`),
			},
			wantErr: ErrMissingLicense.Error(),
		},
		{
			name: "XML with Mixed Replace and Add",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>Custom/URI</LocURI></Target>
  </Item>
</Replace>
<Add>
  <Item>
    <Target><LocURI>Another/URI</LocURI></Target>
  </Item>
</Add>
`),
			},
			wantErr: "",
		},
		{
			name: "XML with Replace and Alert",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
 <Item>
   <Target><LocURI>Replace/URI</LocURI></Target>
 </Item>
</Replace>
<Alert>
 <Item>
   <Target><LocURI>Alert/URI</LocURI></Target>
 </Item>
</Alert>
`),
			},
			wantErr: "Windows configuration profiles can only have <Replace> or <Add> top level elements.",
		},
		{
			name: "XML with Replace and Atomic",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>Replace/URI</LocURI></Target>
  </Item>
</Replace>
<Atomic>
  <Item>
    <Target><LocURI>Atomic/URI</LocURI></Target>
  </Item>
</Atomic>
`),
			},
			wantErr: "Windows configuration profiles can only have <Replace> or <Add> top level elements.",
		},
		{
			name: "XML with Replace and Delete",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>Replace/URI</LocURI></Target>
  </Item>
</Replace>
<Delete>
  <Item>
    <Target><LocURI>Delete/URI</LocURI></Target>
  </Item>
</Delete>
`),
			},
			wantErr: "Windows configuration profiles can only have <Replace> or <Add> top level elements.",
		},
		{
			name: "XML with Replace and Exec",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>Replace/URI</LocURI></Target>
  </Item>
</Replace>
<Exec>
  <Item>
    <Target><LocURI>Exec/URI</LocURI></Target>
  </Item>
</Exec>
`),
			},
			wantErr: "Only SCEP profiles can include <Exec> elements.",
		},
		{
			name: "XML with Replace and Get",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>Replace/URI</LocURI></Target>
  </Item>
</Replace>
<Get>
  <Item>
    <Target><LocURI>Get/URI</LocURI></Target>
  </Item>
</Get>
`),
			},
			wantErr: "Windows configuration profiles can only have <Replace> or <Add> top level elements.",
		},
		{
			name: "XML with Replace and Results",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>Replace/URI</LocURI></Target>
  </Item>
</Replace>
<Results>
  <Item>
    <Target><LocURI>Results/URI</LocURI></Target>
  </Item>
</Results>
`),
			},
			wantErr: "Windows configuration profiles can only have <Replace> or <Add> top level elements.",
		},
		{
			name: "XML with Replace and Status",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>Replace/URI</LocURI></Target>
  </Item>
</Replace>
<Status>
  <Item>
    <Target><LocURI>Status/URI</LocURI></Target>
  </Item>
</Status>
`),
			},
			wantErr: "Windows configuration profiles can only have <Replace> or <Add> top level elements.",
		},
		{
			name: "XML with elements not defined in the protocol",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>Custom/URI</LocURI></Target>
  </Item>
</Replace>
<Foo>
  <Item>
    <Target><LocURI>Another/URI</LocURI></Target>
  </Item>
</Foo>
`),
			},
			wantErr: "Windows configuration profiles can only have <Replace> or <Add> top level elements.",
		},
		{
			name: "invalid XML with mismatched tags",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>Custom/URI</LocURI></Target>
  </Item>
</Add>
`),
			},
			wantErr: "The file should include valid XML",
		},
		{
			name: "invalid XML with unclosed root tag",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>Custom/URI</LocURI></Target>
  </Item>
`),
			},
			wantErr: "The file should include valid XML",
		},
		{
			name: "invalid XML with unclosed nested tag",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>Custom/URI</LocURI></Target>
</Replace>
`),
			},
			wantErr: "The file should include valid XML",
		},
		{
			name: "invalid XML with overlapping elements",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>Custom/URI</Target></LocURI>
  </Item>
</Replace>
`),
			},
			wantErr: "The file should include valid XML",
		},
		{
			name: "invalid XML with duplicate attributes",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>Custom/URI</Target></LocURI>
    <Data attr="1" attr="2"></Data>
  </Item>
</Replace>
`),
			},
			wantErr: "The file should include valid XML",
		},
		{
			name: "invalid XML with special chars",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>Custom/URI</Target></LocURI>
    <Data>Invalid & Data</Data>
  </Item>
</Replace>
`),
			},
			wantErr: "The file should include valid XML",
		},
		{
			name: "empty LocURI is rejected (#42224)",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI></LocURI></Target>
  </Item>
</Replace>
`),
			},
			wantErr: `<LocURI> can't be empty.`,
		},
		{
			name: "whitespace-only LocURI is rejected",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`<Replace><Target><LocURI>   </LocURI></Target></Replace>`),
			},
			wantErr: `<LocURI> can't be empty.`,
		},
		{
			name: "item without target",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
  </Item>
</Replace>
`),
			},
			wantErr: "",
		},
		{
			name: "no items in Replace",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
</Replace>
`),
			},
			wantErr: "",
		},
		{
			name: "XML with top level comment",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				  <!-- this is a comment -->
				  <!-- this is another comment -->
				  <Replace>
				  <!-- this is a comment inside replace -->
				    <Target>
				      <LocURI>Custom/URI</LocURI>
				    </Target>
				  </Replace>
				`),
			},
			wantErr: "",
		},
		{
			name: "XML with nested root element in data",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				  <Replace>
				    <Item>
				    <Target>
				      <LocURI>Custom/URI</LocURI>
				      <Data>
				        <?xml version="1.0"?>
					<Foo></Foo>
				      </Data>
				    </Target>
				    </Item>
				  </Replace>
				`),
			},
			wantErr: "The file should include valid XML",
		},
		{
			name: "XML with nested root element under Replace",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				  <Replace>
				    <?xml version="1.0"?>
				    <Item>
				    <Target>
				      <LocURI>Custom/URI</LocURI>
				      <Data>
					<Foo></Foo>
				      </Data>
				    </Target>
				    </Item>
				  </Replace>
				`),
			},
			wantErr: "The file should include valid XML",
		},
		{
			name: "XML with root element above Replace",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				  <?xml version="1.0"?>
				  <Replace>
				  <Item>
				    <Target>
				      <LocURI>Custom/URI</LocURI>
				      <Data>
					<Foo></Foo>
				      </Data>
				    </Target>
				    </Item>
				  </Replace>
				`),
			},
			wantErr: "The file should include valid XML",
		},
		{
			name: "XML with root element inside Target",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				  <Replace>
				    <Target>
				      <?xml version="1.0"?>
				      <LocURI>Custom/URI</LocURI>
				      <Data>
					<Foo></Foo>
				      </Data>
				    </Target>
				  </Replace>
				`),
			},
			wantErr: "The file should include valid XML",
		},
		{
			name: "XML with CDATA used to embed xml",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				  <Replace>
				    <Target>
				      <LocURI>Custom/URI</LocURI>
				      <Data>
				      <![CDATA[
				        <?xml version="1.0"?>
					<Foo></Foo>
				      ]]>
				      </Data>
				    </Target>
				  </Replace>
				`),
			},
			wantErr: "",
		},
		{
			name: "XML escaped with nested root element",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				  <Replace>
				    <Target>
				      <LocURI>Custom/URI</LocURI>
				      <Data>
				        &lt;?xml version=&quot;1.0&quot;?&gt;
                                        &lt;name&gt;Wireless Network&lt;/name&gt;
				      </Data>
				    </Target>
				  </Replace>
				`),
			},
			wantErr: "",
		},
		{
			name: "SCEP profile with other LocURIs",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				  <Replace>
				    <Target>
				      <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID</LocURI>
				    </Target>
				  </Replace>
				  <Replace>
				    <Target>
				      <LocURI>Custom/URI</LocURI>
				    </Target>
				  </Replace>
				  <Exec>
				    <Item>
				      <Target>
				        <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/Enroll</LocURI>
				      </Target>
				    </Item>
				  </Exec>
				`),
			},
			wantErr: "Only options that have <LocURI> starting with \"ClientCertificateInstall/SCEP/\" can be added to SCEP profile.",
		},
		{
			// Regression test for #46982: a non-SCEP LocURI before the SCEP LocURIs used to panic with
			// index out of range instead of returning a validation error.
			name: "SCEP profile with other LocURIs, non-SCEP LocURI first",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				  <Replace>
				    <Target>
				      <LocURI>Custom/URI</LocURI>
				    </Target>
				  </Replace>
				  <Replace>
				    <Target>
				      <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID</LocURI>
				    </Target>
				  </Replace>
				  <Exec>
				    <Item>
				      <Target>
				        <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/Enroll</LocURI>
				      </Target>
				    </Item>
				  </Exec>
				`),
			},
			wantErr: "Only options that have <LocURI> starting with \"ClientCertificateInstall/SCEP/\" can be added to SCEP profile.",
		},
		{
			// Regression test for #46982: same non-SCEP-first ordering without an Exec block (e.g. a root CA
			// cert install combined with SCEP nodes) also used to panic.
			name: "SCEP profile with non-SCEP LocURI first and no Exec block",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				  <Replace>
				    <Target>
				      <LocURI>./Device/Vendor/MSFT/RootCATrustedCertificates/CA/ABCDEF/EncodedCertificate</LocURI>
				    </Target>
				  </Replace>
				  <Replace>
				    <Target>
				      <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/ServerURL</LocURI>
				    </Target>
				  </Replace>
				`),
			},
			wantErr: "\"ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/Enroll\" must be included within <Exec>. Please add and try again.",
		},
		{
			name: "SCEP profile without Exec block",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				  <Replace>
				    <Target>
				      <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID</LocURI>
				    </Target>
				  </Replace>
				`),
			},
			wantErr: "\"ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/Enroll\" must be included within <Exec>. Please add and try again.",
		},
		{
			name: "SCEP profile with Exec block, but wrong LocURI ",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				<Replace>
					<Target>
						<LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID</LocURI>
					</Target>
				</Replace>
				<Exec>
					<Item>
						<Target>
							<LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Random/Scep/LocURI</LocURI>
						</Target>
					</Item>
				</Exec>
				`),
			},
			wantErr: "\"ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/Enroll\" must be included within <Exec>. Please add and try again.",
		},
		{
			name: "SCEP profile with multiple Exec blocks, but one has wrong loc URI",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				<Replace>
					<Target>
						<LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID</LocURI>
					</Target>
				</Replace>
				<Exec>
					<Item>
						<Target>
							<LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/Enroll</LocURI>
						</Target>
					</Item>
				</Exec>
				<Exec>
					<Item>
						<Target>
							<LocURI>./Device/Test</LocURI>
						</Target>
					</Item>
				</Exec>
				`),
			},
			wantErr: "SCEP profiles must include exactly one <Exec> element.",
		},
		{
			name: fmt.Sprintf("SCEP profile with missing $FLEET_VAR_%s after SCEP LocURI", FleetVarSCEPWindowsCertificateID),
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				<Add>
					<CmdID>12</CmdID>
					<Item>
						<Target>
							<LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/bogus-id-that-is-not-fleet-var/Install/CAThumbprint</LocURI>
						</Target>
						<Meta>
							<Format xmlns="syncml:metinf">chr</Format>
						</Meta>
						<Data>0DE4135C02E5E3C040FE1353E204D8B6F331F47A</Data>
					</Item>
				</Add>
				`),
			},
			wantErr: fmt.Sprintf("You must use \"$FLEET_VAR_%s\" after \"ClientCertificateInstall/SCEP/\".", FleetVarSCEPWindowsCertificateID),
		},
		{
			name: fmt.Sprintf("scope-less SCEP LocURI is treated as Device SCEP (missing $FLEET_VAR_%s rejected)", FleetVarSCEPWindowsCertificateID),
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				<Add>
					<Item>
						<Target>
							<LocURI>Vendor/MSFT/ClientCertificateInstall/SCEP/bogus-id-that-is-not-fleet-var/Install/CAThumbprint</LocURI>
						</Target>
					</Item>
				</Add>
				`),
			},
			wantErr: fmt.Sprintf("You must use \"$FLEET_VAR_%s\" after \"ClientCertificateInstall/SCEP/\".", FleetVarSCEPWindowsCertificateID),
		},
		{
			name: "SCEP Profile with missing required LocURI",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				<Add>
					<Item>
						<Target>
							<LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID</LocURI>
						</Target>
					</Item>
				</Add>
				<Exec>
					<Item>
						<Target>
							<LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/Enroll</LocURI>
						</Target>
					</Item>
				</Exec>
				`),
			},
			wantErr: fmt.Sprintf("\"ClientCertificateInstall/SCEP/$FLEET_VAR_%s/Install/CAThumbprint\" is missing. Please add and try again.", FleetVarSCEPWindowsCertificateID),
		},
		{
			name: "Only SCEP profiles can have Exec elements",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				<Exec>
					<Item>
						<Target>
							<LocURI>./Device/Vendor/CustomExecTargetLocURI</LocURI>
						</Target>
					</Item>
				</Exec>
				`),
			},
			wantErr: "Only SCEP profiles can include <Exec> elements.",
		},
		{
			name: "Either device or user SCEP profiles, not both",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				<Replace>
					<Item>
						<Target>
							<LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID</LocURI>
						</Target>
					</Item>
				</Replace>
				<Exec>
					<Item>
						<Target>
							<LocURI>./User/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/Enroll</LocURI>
						</Target>
					</Item>
				</Exec>
				`),
			},
			wantErr: "All <LocURI> elements in the SCEP profile must start either with \"./Device\" or \"./User\".",
		},
		{
			name: fmt.Sprintf("SCEP profile with ${FLEET_VAR_%s} after SCEP LocURI", FleetVarSCEPWindowsCertificateID),
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				<Add>
					<CmdID>12</CmdID>
					<Item>
						<Target>
							<LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/${FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID}/Install/CAThumbprint</LocURI>
						</Target>
						<Meta>
							<Format xmlns="syncml:metinf">chr</Format>
						</Meta>
						<Data>0DE4135C02E5E3C040FE1353E204D8B6F331F47A</Data>
					</Item>
				</Add>
				`),
			},
			wantErr: fmt.Sprintf("\"ClientCertificateInstall/SCEP/%s/Install/Enroll\" must be included within <Exec>. Please add and try again.", FleetVarSCEPWindowsCertificateID.WithPrefix()),
		},
		{
			name: "Atomic profile with other top-level elements",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				<Atomic>
				</Atomic>
				<Add>
				</Add>
				`),
			},
			wantErr: "<Atomic> element must wrap all the elements in a Windows configuration profile.",
		},
		{
			name: "non Atomic profile with other <Atomic> top-level elements",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				<Add>
				</Add>
				<Atomic>
				</Atomic>
				`),
			},
			wantErr: "Windows configuration profiles can only have <Replace> or <Add> top level elements.",
		},
		{
			name: "disallow top-level Delete element",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				<Delete>
				</Delete>
				`),
			},
			wantErr: "Windows configuration profiles can only have <Replace> or <Add> top level elements.",
		},
		{
			name: "disallow top-level Get element",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				<Get>
				</Get>
				`),
			},
			wantErr: "Windows configuration profiles can only have <Replace> or <Add> top level elements.",
		},
		{
			name: "disallow Delete element inside Atomic profile",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				<Atomic>
					<Delete>
					</Delete>
				</Atomic>
				`),
			},
			wantErr: "Windows configuration profiles can only include <Replace> or <Add> within the <Atomic> element.",
		},
		{
			name: "disallow top-level Get element inside Atomic profile",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				<Atomic>
					<Get>
					</Get>
				</Atomic>
				`),
			},
			wantErr: "Windows configuration profiles can only include <Replace> or <Add> within the <Atomic> element.",
		},
		{
			name: "valid Atomic profile",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
				<Atomic>
					<Add>
						<LocURI>Custom/URI</LocURI>
					</Add>
					<Replace>
						<LocURI>Another/URI</LocURI>
					</Replace>
				</Atomic>
				`),
			},
			wantErr: "",
		},
		{
			name: "plain text non-XML content is rejected (#42219)",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte("this is not xml"),
			},
			wantErr: "The file should include valid SyncML XML with at least one supported element.",
		},
		{
			name: "XML with only comments is rejected",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`<!-- just a comment --><!-- another -->`),
			},
			wantErr: "The file should include valid SyncML XML with at least one supported element.",
		},
		{
			name: "LocURI without ./ prefix is allowed (empirical: device accepts)",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`<Replace><Target><LocURI>Device/Vendor/MSFT/Policy/Config/DeviceLock/MaxInactivityTimeDeviceLock</LocURI></Target></Replace>`),
			},
			wantErr: "",
		},
		{
			name: "LocURI with leading single slash is rejected (#42224)",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`<Replace><Target><LocURI>/Foo/Bar</LocURI></Target></Replace>`),
			},
			wantErr: `<LocURI> can't start with "/".`,
		},
		{
			name: "LocURI with ../ path traversal is rejected (#42224)",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <CmdID>1</CmdID>
  <Item>
    <Target><LocURI>./Device/Vendor/../../etc/passwd</LocURI></Target>
    <Data>test</Data>
  </Item>
</Replace>
`),
			},
			wantErr: `<LocURI> can't contain ".." path traversal segments.`,
		},
		{
			name: "LocURI with trailing .. segment is rejected",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`<Replace><Target><LocURI>./Device/Vendor/..</LocURI></Target></Replace>`),
			},
			wantErr: `<LocURI> can't contain ".." path traversal segments.`,
		},
		{
			name: "LocURI with surrounding whitespace is allowed",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`<Replace><Target><LocURI>  ./Custom/URI  </LocURI></Target></Replace>`),
			},
			wantErr: "",
		},
		{
			name: "bare FLEET_SECRET reference bypasses top-level element check",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`${FLEET_SECRET_PROFILE}`),
			},
			wantErr: "",
		},
		{
			name: "BitLocker LocURI split across CDATA boundary is rejected",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>./Device/Vendor/MSFT/Bit<![CDATA[Locker]]>/RequireDeviceEncryption</LocURI></Target>
  </Item>
</Replace>
`),
			},
			wantErr: ErrMissingLicense.Error(),
		},
		{
			name: "BitLocker LocURI split across XML comment boundary is rejected",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>./Device/Vendor/MSFT/Bit<!--x-->Locker/RequireDeviceEncryption</LocURI></Target>
  </Item>
</Replace>
`),
			},
			wantErr: ErrMissingLicense.Error(),
		},
		{
			name: "BitLocker LocURI allowed on Fleet Premium",
			profile: MDMWindowsConfigProfile{
				SyncML: []byte(`
<Replace>
  <Item>
    <Target><LocURI>./Device/Vendor/MSFT/BitLocker/Foo</LocURI></Target>
  </Item>
</Replace>
`),
			},
			isPremium: true,
			wantErr:   "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prof := tt.profile
			// These cases exercise SyncML validation, so any non-empty name will do.
			// Naming rules are covered by TestValidateUserProvidedProfileName.
			prof.Name = "Test profile"
			err := prof.ValidateUserProvided(tt.isPremium)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestValidateUserProvidedProfileName(t *testing.T) {
	syncML := []byte(`<Replace><Target><LocURI>Custom/URI</LocURI></Target></Replace>`)

	tests := []struct {
		name        string
		profileName string
		wantErr     string
	}{
		{
			name:        "empty name is rejected (#52125)",
			profileName: "",
			wantErr:     "Profile name can't be empty.",
		},
		{
			name:        "whitespace-only name is rejected (#52125)",
			profileName: "   ",
			wantErr:     "Profile name can't be empty.",
		},
		{
			name:        "tab and newline name is rejected (#52125)",
			profileName: "\t\n",
			wantErr:     "Profile name can't be empty.",
		},
		{
			name:        "reserved name is rejected",
			profileName: mdm.FleetWindowsOSUpdatesProfileName,
			wantErr:     `Profile name "Windows OS Updates" is not allowed.`,
		},
		{
			name:        "name with surrounding whitespace is allowed",
			profileName: "  Firewall  ",
		},
		{
			name:        "name is allowed",
			profileName: "Firewall",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prof := MDMWindowsConfigProfile{Name: tt.profileName, SyncML: syncML}
			err := prof.ValidateUserProvided(false)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestSyncMLTargetsBitLockerCSP(t *testing.T) {
	item := func(locURI string) string {
		return `<Item><Target><LocURI>` + locURI + `</LocURI></Target><Data>1</Data></Item>`
	}
	const camera = "./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera"
	const bitLocker = "./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption"
	cases := []struct {
		name   string
		syncML string
		want   bool
	}{
		{"single item", `<Replace>` + item(bitLocker) + `</Replace>`, true},
		{"scope-less form", `<Replace>` + item("./Vendor/MSFT/BitLocker/RequireDeviceEncryption") + `</Replace>`, true},
		{"allowlisted setting still targets the CSP", `<Add>` + item("./Device/Vendor/MSFT/BitLocker/FixedDrivesRequireEncryption") + `</Add>`, true},
		{"second item of a command", `<Replace>` + item(camera) + item(bitLocker) + `</Replace>`, true},
		{"second item inside Atomic", `<Atomic><Replace>` + item(camera) + item(bitLocker) + `</Replace></Atomic>`, true},
		{"second command", `<Replace>` + item(camera) + `</Replace><Add>` + item(bitLocker) + `</Add>`, true},
		{"split with CDATA", `<Replace>` + item("./Device/Vendor/MSFT/Bit<![CDATA[Locker]]>/RequireDeviceEncryption") + `</Replace>`, true},
		{"split with a comment", `<Replace>` + item("./Device/Vendor/MSFT/Bit<!-- x -->Locker/RequireDeviceEncryption") + `</Replace>`, true},
		{"Exec", `<Exec>` + item(bitLocker) + `</Exec>`, true},
		{"unrelated", `<Replace>` + item(camera) + `</Replace>`, false},
		{"lookalike node", `<Replace>` + item("./Device/Vendor/MSFT/BitLockerFoo/Bar") + `</Replace>`, false},
		{"BitLocker LocURI in Data", `<Replace><Item><Target><LocURI>` + camera + `</LocURI></Target><Data><LocURI>./Device/Vendor/MSFT/BitLocker/X</LocURI></Data></Item></Replace>`, false},
		{"BitLocker Target nested in Data", `<Replace><Item><Target><LocURI>` + camera + `</LocURI></Target><Data><Target><LocURI>./Device/Vendor/MSFT/BitLocker/X</LocURI></Target></Data></Item></Replace>`, false},
		{"BitLocker LocURI in Source", `<Replace><Item><Source><LocURI>./Device/Vendor/MSFT/BitLocker/X</LocURI></Source><Target><LocURI>` + camera + `</LocURI></Target></Item></Replace>`, false},
		{"BitLocker only in Data", `<Replace><Item><Target><LocURI>` + camera + `</LocURI></Target><Data>./Device/Vendor/MSFT/BitLocker/X</Data></Item></Replace>`, false},
		{"malformed after the target", `<Replace>` + item(bitLocker) + `</Replace><Replace>`, true},
		{"empty", ``, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.want, SyncMLTargetsBitLockerCSP([]byte(c.syncML)))
		})
	}
}

func TestSyncMLConflictsWithDiskEncryption(t *testing.T) {
	item := func(locURI string) string {
		return `<Item><Target><LocURI>` + locURI + `</LocURI></Target><Data>1</Data></Item>`
	}
	replace := func(locURIs ...string) string {
		var items string
		for _, u := range locURIs {
			items += item(u)
		}
		return `<Replace>` + items + `</Replace>`
	}
	const camera = "./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera"
	const fixed = "./Device/Vendor/MSFT/BitLocker/FixedDrivesRequireEncryption"
	const osDrive = "./Device/Vendor/MSFT/BitLocker/SystemDrivesRequireStartupAuthentication"
	enforced := DiskEncryptionConfig{WindowsEnabled: true}

	type testCase struct {
		name   string
		syncML string
		want   bool
	}
	cases := []testCase{
		{"OS drive setting", replace(osDrive), true},
		{"RequireDeviceEncryption", replace("./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption"), true},
		{"allowed and other mixed in one command", replace(fixed, osDrive), true},
		{"allowed and other in separate commands", replace(fixed) + `<Add>` + item(osDrive) + `</Add>`, true},
		{"other inside Atomic", `<Atomic>` + replace(fixed, osDrive) + `</Atomic>`, true},
		{"Exec on the CSP", `<Exec>` + item("./Device/Vendor/MSFT/BitLocker/RotateRecoveryPasswords") + `</Exec>`, true},
		{"sub-node of an allowed setting", replace(fixed + "/Extra"), true},
		{"CSP root", replace("./Device/Vendor/MSFT/BitLocker"), true},
		{"user scope", replace("./User/Vendor/MSFT/BitLocker/FixedDrivesRequireEncryption"), true},
		{"case differs", replace("./Device/Vendor/MSFT/BitLocker/fixeddrivesrequireencryption"), true},
		{"other split with CDATA", replace("./Device/Vendor/MSFT/Bit<![CDATA[Locker]]>/SystemDrivesRequireStartupAuthentication"), true},
		{"allowed split with a comment", replace("./Device/Vendor/MSFT/BitLocker/Fixed<!-- x -->DrivesRequireEncryption"), false},
		{"allowed split with CDATA", replace("./Device/Vendor/MSFT/BitLocker/<![CDATA[FixedDrivesEncryptionType]]>"), false},
		{"allowed with an entity", replace("./Device/Vendor/MSFT/BitLocker&#47;FixedDrivesEncryptionType"), false},
		{"allowed with surrounding whitespace", replace("\n  " + fixed + "  \n"), false},
		{"allowed with unrelated settings", replace(camera, fixed), false},
		{"other BitLocker LocURI only in Data", `<Replace><Item><Target><LocURI>` + fixed + `</LocURI></Target><Data><Target><LocURI>` + osDrive + `</LocURI></Target></Data></Item></Replace>`, false},
		{"lookalike node", replace("./Device/Vendor/MSFT/BitLockerFoo/Bar"), false},
		{"unrelated", replace(camera), false},
	}
	for setting := range bitLockerAllowedSettings {
		cases = append(cases,
			testCase{"allowed " + setting, replace("./Device/Vendor/MSFT/BitLocker/" + setting), false},
			testCase{"allowed scope-less " + setting, `<Add>` + item("./Vendor/MSFT/BitLocker/"+setting) + `</Add>`, false},
		)
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.want, SyncMLConflictsWithDiskEncryption([]byte(c.syncML), enforced))
			require.Equal(t, c.want, SyncMLConflictsWithDiskEncryption([]byte(c.syncML), DiskEncryptionConfig{WindowsEnabled: true, BitLockerPINRequired: true}))
			require.False(t, SyncMLConflictsWithDiskEncryption([]byte(c.syncML), DiskEncryptionConfig{MacOSEnabled: true, MacOSEscrowEnabled: true, LinuxEscrowEnabled: true}))
		})
	}
	require.Len(t, bitLockerAllowedSettings, 7)
}

func TestMDMWindowsConfigProfileValidateUserProvidedSetsBitLockerFlag(t *testing.T) {
	for locURI, want := range map[string]bool{
		"./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption":      true,
		"./Device/Vendor/MSFT/BitLocker/FixedDrivesRequireEncryption": true, // allowlisted settings still target the CSP
		"./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera":       false,
	} {
		t.Run(locURI, func(t *testing.T) {
			cp := MDMWindowsConfigProfile{
				Name:   "P",
				SyncML: []byte(`<Replace><Item><Target><LocURI>` + locURI + `</LocURI></Target><Data>1</Data></Item></Replace>`),
			}
			require.NoError(t, cp.ValidateUserProvided(true))
			require.Equal(t, want, cp.TargetsBitLockerCSP)
		})
	}
}
