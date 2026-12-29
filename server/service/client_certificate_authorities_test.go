package service

import (
	"fmt"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/stretchr/testify/require"
)

func TestLogCertificateAuthorityChanges(t *testing.T) {
	changes := fleet.CertificateAuthorityChanges{
		Added:   []fleet.CertificateAuthorityRef{{Type: "smallstep", Name: "WIFI"}},
		Updated: []fleet.CertificateAuthorityRef{{Type: "hydrant", Name: "VPN"}},
		Deleted: []fleet.CertificateAuthorityRef{{Type: "custom_scep_proxy", Name: "WIFI"}},
	}
	for _, tc := range []struct {
		dryRun bool
		want   string
	}{
		{false, `[-] deleted certificate authority "WIFI" (custom_scep_proxy)
[+] added certificate authority "WIFI" (smallstep)
[+] updated certificate authority "VPN" (hydrant)
`},
		{true, `[-] would've deleted certificate authority "WIFI" (custom_scep_proxy)
[+] would've added certificate authority "WIFI" (smallstep)
[+] would've updated certificate authority "VPN" (hydrant)
`},
	} {
		var out strings.Builder
		logCertificateAuthorityChanges(func(format string, args ...any) { fmt.Fprintf(&out, format, args...) }, changes, tc.dryRun)
		require.Equal(t, tc.want, out.String())
	}
}
