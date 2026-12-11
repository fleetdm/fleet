package apple_mdm

import (
	"strings"
	"testing"

	"github.com/micromdm/plist"
	"github.com/stretchr/testify/require"
)

func TestGenerateAccountDrivenACMEEnrollmentProfileMobileconfig(t *testing.T) {
	clientID, err := NewACMEClientIdentifier()
	require.NoError(t, err)
	require.Regexp(t, `^fleet-[0-9a-f]{32}$`, clientID)
	other, err := NewACMEClientIdentifier()
	require.NoError(t, err)
	require.NotEqual(t, clientID, other)

	for _, newEnrollment := range []bool{true, false} {
		b, err := GenerateAccountDrivenACMEEnrollmentProfileMobileconfig("Foo & Co", "https://fleet.example.com", "path-ident", clientID, "com.apple.mgmt.topic", "user@example.com", newEnrollment)
		require.NoError(t, err)

		var profile struct {
			PayloadScope   string
			PayloadContent []map[string]any
		}
		err = plist.Unmarshal(b, &profile)
		require.NoError(t, err)
		require.Equal(t, "User", profile.PayloadScope)
		require.Len(t, profile.PayloadContent, 2)

		acme, mdmPayload := profile.PayloadContent[0], profile.PayloadContent[1]
		require.Equal(t, "com.apple.security.acme", acme["PayloadType"])
		require.Equal(t, clientID, acme["ClientIdentifier"])
		require.Equal(t, "https://fleet.example.com/api/mdm/acme/path-ident/directory", acme["DirectoryURL"])
		require.Equal(t, true, acme["Attest"])
		require.Equal(t, true, acme["HardwareBound"])
		require.Equal(t, "com.apple.mdm", mdmPayload["PayloadType"])
		require.Equal(t, acme["PayloadUUID"], mdmPayload["IdentityCertificateUUID"])
		require.Equal(t, "BYOD", mdmPayload["EnrollmentMode"])
		require.Equal(t, "user@example.com", mdmPayload["AssignedManagedAppleID"])
		require.Equal(t, newEnrollment, strings.Contains(string(b), FleetEnrollmentSubjectOU))
	}
}
