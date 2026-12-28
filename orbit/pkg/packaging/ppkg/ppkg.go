// Package ppkg writes Windows provisioning packages (.ppkg) without Windows Configuration Designer. A .ppkg is a WIM image of
// the XML files Windows Configuration Designer writes, plus the files its settings use.
package ppkg

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	// packageName is the name Windows shows in its list of provisioning packages.
	packageName = "Fleet zero-touch"
	// msiName is the installer's name in the package. The command line names it, so it doesn't follow the MSI's file name.
	msiName = "fleetd.msi"
	// msiCommandLine runs in the installer's folder, as SYSTEM, when Windows applies the package.
	msiCommandLine = "msiexec.exe /i " + msiName + " /qn /norestart"
)

// WriteMSIInstaller writes a provisioning package to w that installs msi, silently and without a restart, when Windows
// applies it. Each package gets a new ID.
func WriteMSIInstaller(w io.Writer, msi []byte) error {
	id, err := uuid.NewRandom()
	if err != nil {
		return fmt.Errorf("generate package ID: %w", err)
	}
	var guid [16]byte
	if _, err := rand.Read(guid[:]); err != nil {
		return fmt.Errorf("generate WIM GUID: %w", err)
	}
	if err := write(w, msi, id.String(), time.Now(), guid); err != nil {
		return fmt.Errorf("write provisioning package: %w", err)
	}
	return nil
}

func write(w io.Writer, msi []byte, packageID string, now time.Time, guid [16]byte) error {
	notes := "VERSION=10.0.26100.9457;Source=CLI;;TargetSkus=Invalid;EncryptPackage=False;SignPackage=False;PackageID=" +
		packageID + ";"
	// Windows Configuration Designer's image properties, in its order.
	props := []property{
		{"NAME", packageName},
		{"DESCRIPTION", ""},
		{"NOTES", notes},
		{"AUTHOR", ""},
		{"VERSION", "1.0"},
		{"ALTITUDE", "5000"},
		{"RESETCLEAR", "0"},
		{"PACKAGEID", "{" + packageID + "}"},
	}
	return writeWIM(w, msiTree(msi, packageID), props, now, guid)
}

// settingsGroups are the IDs Windows Configuration Designer gives the settings of a package's first command. They don't
// depend on the package or the command.
var settingsGroups = []struct{ setting, id string }{
	{"CommandFile", "1348d3d6-134b-5eb8-8f89-96c44bf9aa0b"},
	{"CommandLine", "56ccb8ff-b5f2-5806-a504-ab9091876608"},
	{"ContinueInstall", "290f8b72-c400-5dc4-8e56-b98df699071a"},
	{"RestartRequired", "0a0302fe-0203-5635-8005-2878eac632cd"},
	{"ReturnCodeRestart", "0c1ffbe1-4777-5325-afb2-61bfeee42220"},
	{"ReturnCodeSuccess", "370d2f73-b454-5319-b1b1-ad5dcb6c1e42"},
}

// msiTree returns the files Windows Configuration Designer writes for a package with one provisioning command that runs the
// MSI.
func msiTree(msi []byte, packageID string) []wimFile {
	sum := sha256.Sum256(msi)
	// Windows Configuration Designer names the command's folder after its file's hash, with "/" swapped for ".".
	asset := "0_" + strings.ReplaceAll(base64.StdEncoding.EncodeToString(sum[:]), "/", ".")
	r := strings.NewReplacer("{{id}}", packageID, "{{asset}}", asset, "{{msi}}", msiName, "{{cmdline}}", msiCommandLine)
	text := func(path, s string, bom bool) wimFile {
		s = strings.ReplaceAll(r.Replace(s), "\n", "\r\n")
		if bom {
			s = "\ufeff" + s
		}
		return wimFile{path: path, data: []byte(s)}
	}

	// customizations.xml nests the command one level deeper and names it.
	customization := indent(commandXML(` Name="fleetd"`))
	files := []wimFile{
		text("DataAsset/DataAsset.xml", dataAssetXML, false),
		{path: "DataAsset/2/" + asset + "/" + msiName, data: msi},
		text("Multivariant/Multivariant.xml", multivariantXML, false),
		text("CommonSettings/CommonSettings.xml", commonSettingsXML, false),
		text("CommonSettings/1/AnswerFile.xml", strings.Replace(answerFileXML, "{{command}}", commandXML(""), 1), true),
		text("Multivariant/0/customizations.xml", strings.Replace(customizationsXML, "{{command}}", customization, 1), true),
		text("Multivariant/0/MasterDatastore.xml", masterDatastoreXML, true),
	}
	var sets strings.Builder
	for i, g := range settingsGroups {
		fmt.Fprintf(&sets, "\n  <ConfigurationSet Type=\"provxml\" SettingsGroup=\"%s\" Data=\"$(_prov)\\RunTime\\%s\" />", g.id,
			provxmlName(i, g.setting))
	}
	files = append(files, text("Multivariant/0/Prov/RunTime.xml", strings.Replace(runTimeXML, "{{sets}}", sets.String(), 1), true))

	files = append(files, text("Multivariant/0/Prov/RunTime/"+provxmlName(0, "CommandFile"), provxml(commandFileProvxml), true))
	for i, s := range []struct{ setting, value, datatype string }{
		{"CommandLine", msiCommandLine, "string"},
		{"ContinueInstall", "true", "boolean"},
		{"RestartRequired", "false", "boolean"},
		{"ReturnCodeRestart", "3010", "integer"},
		{"ReturnCodeSuccess", "0", "integer"},
	} {
		inner := fmt.Sprintf(settingProvxml, s.setting, s.value, s.datatype)
		files = append(files, text("Multivariant/0/Prov/RunTime/"+provxmlName(i+1, s.setting), provxml(inner), true))
	}
	return files
}

func provxmlName(i int, setting string) string {
	return fmt.Sprintf("%d__ProvisioningCommands_PrimaryContext_Command_0_%s.provxml", i, setting)
}

func provxml(inner string) string {
	return "<?xml version=\"1.0\" encoding=\"utf-8\" standalone=\"yes\"?>\n<wap-provisioningdoc>\n" + inner + "\n</wap-provisioningdoc>"
}

func commandXML(attr string) string {
	return strings.Replace(commandTemplate, "{{attr}}", attr, 1)
}

func indent(s string) string {
	return "  " + strings.ReplaceAll(s, "\n", "\n  ")
}

const commandTemplate = `          <Command>
            <CommandConfig{{attr}}>
              <CommandFile>{{msi}}</CommandFile>
              <CommandLine>{{cmdline}}</CommandLine>
              <ContinueInstall>True</ContinueInstall>
              <RestartRequired>False</RestartRequired>
              <ReturnCodeRestart>3010</ReturnCodeRestart>
              <ReturnCodeSuccess>0</ReturnCodeSuccess>
            </CommandConfig>
          </Command>`

const dataAssetXML = `<?xml version="1.0" encoding="UTF-8"?>
<Elements Type="DataAsset">
  <Element Index="2">
    <Metadata Key="Name" Value="CommandFile" />
    <Metadata Key="{{asset}}\{{msi}}" Value="/ProvisioningCommands/PrimaryContext/Command/0/CommandFile" />
  </Element>
</Elements>`

const multivariantXML = `<?xml version="1.0" encoding="UTF-8"?>
<Elements Type="Multivariant">
  <Element Index="0">
  </Element>
</Elements>`

const commonSettingsXML = `<?xml version="1.0" encoding="UTF-8"?>
<Elements Type="CommonSettings">
  <Element Index="1">
  </Element>
</Elements>`

const answerFileXML = `<?xml version="1.0" encoding="utf-8"?>
<Settings xmlns="urn:schemas-microsoft-com:windows-provisioning">
  <Customizations>
    <Common>
      <ProvisioningCommands>
        <PrimaryContext>
{{command}}
        </PrimaryContext>
      </ProvisioningCommands>
    </Common>
  </Customizations>
</Settings>`

const customizationsXML = `<?xml version="1.0" encoding="utf-8"?>
<WindowsCustomizations>
  <PackageConfig xmlns="urn:schemas-Microsoft-com:Windows-ICD-Package-Config.v1.0">
    <ID>{{{id}}}</ID>
    <Name>` + packageName + `</Name>
    <Version>1.0</Version>
    <OwnerType>ITAdmin</OwnerType>
    <Rank>0</Rank>
    <Notes></Notes>
  </PackageConfig>
  <Settings xmlns="urn:schemas-microsoft-com:windows-provisioning">
    <Customizations>
      <Common>
        <ProvisioningCommands>
          <PrimaryContext>
{{command}}
          </PrimaryContext>
        </ProvisioningCommands>
      </Common>
    </Customizations>
  </Settings>
</WindowsCustomizations>`

const masterDatastoreXML = `<?xml version="1.0" encoding="utf-8"?>
<ConfigurationSourceList Version="1.0">
  <ConfigurationSource Name="RunTime" Path="$(_prov)\RunTime.xml">
    <EventList>
      <Event Name="RunTime" />
    </EventList>
  </ConfigurationSource>
</ConfigurationSourceList>`

const runTimeXML = `<?xml version="1.0" encoding="utf-8"?>
<ConfigurationSource Version="1.0">{{sets}}
</ConfigurationSource>`

const commandFileProvxml = `  <characteristic type="Provisioning">
    <characteristic type="Assets">
      <characteristic type="{{{id}}}">
        <characteristic type="/ProvisioningCommands/PrimaryContext/Command/0/CommandFile">
          <parm name="{{asset}}\{{msi}}" value="{{msi}}" datatype="string" />
        </characteristic>
      </characteristic>
    </characteristic>
  </characteristic>`

const settingProvxml = `  <characteristic type="ProvisioningCommands">
    <characteristic type="PrimaryContext">
      <characteristic type="$(__PackageID)">
        <characteristic type="0">
          <parm name="%s" value="%s" datatype="%s" />
        </characteristic>
      </characteristic>
    </characteristic>
  </characteristic>`
