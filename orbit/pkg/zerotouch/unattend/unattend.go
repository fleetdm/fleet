// Package unattend builds the Windows answer files zero-touch uses: the one fleetctl writes for a device's first boot and the one
// fleetd writes before a reset. Both create the same setup account, so fleetd finds and retires it either way.
package unattend

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// SetupAccountName and SetupAccountDescription identify the local account that the zero-touch unattend.xml creates, because
// Windows setup skips its account page only when the answer file creates one. fleetd retires it: it changes its password
// during Windows setup and deletes it once Windows setup ends. An account with the name and another description is IT's own,
// and fleetd leaves it alone. Windows' own tools allow at most 48 characters in a description.
const (
	SetupAccountName        = "_fleetsetup"
	SetupAccountDescription = "Temporary account for Fleet zero-touch setup"
)

var passwordCharacters = regexp.MustCompile(`^[A-Za-z0-9_!-]+$`)

// NewPassword returns a random password that meets Windows' complexity rules whatever the random part holds.
func NewPassword() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b) + "aA1!", nil
}

// File is an answer file that skips Windows setup's pages and creates the setup account.
type File struct {
	// Arch is the device's architecture, amd64 or arm64: Windows skips a component whose architecture doesn't match.
	Arch string
	// Password is the setup account's. It goes in unescaped, so it may hold only letters, digits, -, _ and !.
	Password string
	// Group is the setup account's local group.
	Group string
	// Comment is a line after the XML declaration.
	Comment string
	// Specialize holds settings for passes before oobeSystem.
	Specialize string
}

// Bytes returns the answer file. Its placeholders are replaced everywhere, Comment and Specialize included.
func (f File) Bytes() ([]byte, error) {
	if f.Arch != "amd64" && f.Arch != "arm64" {
		return nil, fmt.Errorf("no answer file for architecture %q", f.Arch)
	}
	if !passwordCharacters.MatchString(f.Password) {
		return nil, errors.New("the setup account's password may hold only letters, digits, -, _ and !")
	}
	if f.Group == "" || strings.ContainsAny(f.Group, `<>&"'`) {
		return nil, fmt.Errorf("invalid setup account group %q", f.Group)
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n")
	if f.Comment != "" {
		b.WriteString(f.Comment + "\n")
	}
	b.WriteString(`<unattend xmlns="urn:schemas-microsoft-com:unattend" xmlns:wcm="http://schemas.microsoft.com/WMIConfig/2002/State">` + "\n")
	b.WriteString(f.Specialize)
	b.WriteString(oobeSystem)
	b.WriteString("</unattend>\n")
	return []byte(strings.NewReplacer("{{arch}}", f.Arch, "{{group}}", f.Group, "{{password}}", f.Password).Replace(b.String())), nil
}

// oobeSystem is the zero-touch guide's answer file, apart from the setup account's group and password.
const oobeSystem = `  <settings pass="oobeSystem">
    <component name="Microsoft-Windows-Shell-Setup" processorArchitecture="{{arch}}" publicKeyToken="31bf3856ad364e35" language="neutral" versionScope="nonSxS">
      <OOBE>
        <HideEULAPage>true</HideEULAPage>
        <HideOEMRegistrationScreen>true</HideOEMRegistrationScreen>
        <HideOnlineAccountScreens>true</HideOnlineAccountScreens>
        <HideLocalAccountScreen>true</HideLocalAccountScreen>
        <ProtectYourPC>3</ProtectYourPC>
      </OOBE>
      <UserAccounts>
        <LocalAccounts>
          <LocalAccount wcm:action="add"><Name>` + SetupAccountName + `</Name><Description>` + SetupAccountDescription + `</Description><Group>{{group}}</Group><Password><Value>{{password}}</Value><PlainText>true</PlainText></Password></LocalAccount>
        </LocalAccounts>
      </UserAccounts>
    </component>
  </settings>
`
