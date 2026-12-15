package tests

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"errors"
	"net/http"
	"sync"
	"testing"

	"github.com/fleetdm/fleet/v4/server/mdm/acme/internal/types"
	"github.com/fleetdm/fleet/v4/server/mdm/acme/testhelpers"
	"github.com/stretchr/testify/require"
)

/*
Every ACME enrollment Fleet hands out is for one device and issues one certificate. Once an order of the enrollment is finalized, no other order of it can be, whichever account it's on, so a profile copied to another device (or a concurrent finalize) gets nothing. The device that got the certificate can still fetch it.
*/
func testEnrollmentIssuesOneCertificate(t *testing.T, s *integrationTestSuite) {
	type device struct {
		privateKey *ecdsa.PrivateKey // ACME account key
		accountURL string
		deviceKey  *ecdsa.PrivateKey // the key the certificate is for
		nonce      string
	}

	cases := []struct {
		purpose        string
		hostIdentifier string
		enrollmentID   *string
		attestedSerial string // empty for a User Enrollment attestation
		unattested     bool
	}{
		// "valid-serial" is the serial the mock providers report as assigned in Apple Business.
		{purpose: "acme", hostIdentifier: "valid-serial", attestedSerial: "valid-serial"},
		{purpose: "acme_renewal", hostIdentifier: "valid-serial", enrollmentID: new("device-channel-id"), attestedSerial: "valid-serial"},
		{purpose: "acme_adue", hostIdentifier: "fleet-0123456789abcdef0123456789abcdef", enrollmentID: new("idp-account-uuid")},
		{purpose: "acme_ota", hostIdentifier: "not-in-apple-business", enrollmentID: new("5E6B1F4A-2C3D-4E5F-8A9B-0C1D2E3F4A5B"), attestedSerial: "not-in-apple-business"},
		{purpose: "acme_ota", hostIdentifier: "not-in-apple-business", enrollmentID: new("5E6B1F4A-2C3D-4E5F-8A9B-0C1D2E3F4A5B"), unattested: true},
		{purpose: "acme_ota_phase1", hostIdentifier: "not-in-apple-business", enrollmentID: new("5E6B1F4A-2C3D-4E5F-8A9B-0C1D2E3F4A5B"), unattested: true},
		{purpose: "acme", hostIdentifier: "unattested-serial", unattested: true},
		{purpose: "acme_renewal", hostIdentifier: "unattested-serial", enrollmentID: new("device-channel-id"), unattested: true},
	}

	for _, c := range cases {
		newEnrollment := func(t *testing.T) *types.Enrollment {
			return s.newPurposeEnrollment(t, c.purpose, c.hostIdentifier, c.enrollmentID, c.unattested)
		}

		// readyOrder makes an order on the device's account (a new account for a new device) and answers its
		// challenge as the device would, leaving the order ready to finalize.
		readyOrder := func(t *testing.T, enroll *types.Enrollment, d *device) uint {
			var orderResp *types.OrderResponse
			var challengeURL, challengeToken string
			if d.accountURL == "" {
				d.privateKey, d.accountURL, orderResp, challengeURL, challengeToken, d.nonce = s.createOrderAndChallenge(t, enroll)
				var err error
				d.deviceKey, err = ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
				require.NoError(t, err)
			} else {
				payload := map[string]any{"identifiers": []map[string]string{{"type": "permanent-identifier", "value": enroll.HostIdentifier}}}
				var resp *http.Response
				orderResp, _, resp = s.createOrder(t, enroll.PathIdentifier, buildJWS(t, d.privateKey, d.nonce, d.accountURL, s.newOrderURL(enroll.PathIdentifier), payload))
				require.Equal(t, http.StatusCreated, resp.StatusCode)
				authURL := orderResp.Authorizations[0]
				authResp, _, resp := s.getAuthorization(t, authURL, buildJWS(t, d.privateKey, resp.Header.Get("Replay-Nonce"), d.accountURL, authURL, nil))
				require.Equal(t, http.StatusOK, resp.StatusCode)
				challengeURL, challengeToken, d.nonce = authResp.Challenges[0].URL, authResp.Challenges[0].Token, resp.Header.Get("Replay-Nonce")
			}

			var payload any = map[string]any{}
			if !c.unattested {
				leaf, err := testhelpers.BuildAttestationLeafCertForKey(s.attestCA, s.attestCAKey, &d.deviceKey.PublicKey, c.attestedSerial, challengeToken)
				require.NoError(t, err)
				p, err := testhelpers.BuildAppleDeviceAttestationPayload(leaf, s.attestCA)
				require.NoError(t, err)
				payload = p
			}
			challengeResp, acmeErr, resp := s.doChallenge(t, challengeURL, buildJWS(t, d.privateKey, d.nonce, d.accountURL, challengeURL, payload))
			require.Nil(t, acmeErr)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			require.Equal(t, types.ChallengeStatusValid, challengeResp.Status)
			d.nonce = resp.Header.Get("Replay-Nonce")
			return orderResp.ID
		}

		finalize := func(t *testing.T, enroll *types.Enrollment, d *device, orderID uint, nonce string) (*types.ACMEError, *http.Response) {
			return s.finalizeCSR(t, enroll, d.privateKey, d.accountURL, orderID, nonce, d.deviceKey)
		}

		requireRefused := func(t *testing.T, acmeErr *types.ACMEError, resp *http.Response) {
			require.NotNil(t, acmeErr)
			require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
			require.Contains(t, acmeErr.Detail, "already issued a certificate")
		}

		name := c.purpose
		if c.unattested {
			name = "an unattested " + c.purpose
		}
		t.Run(name+" issues one certificate", func(t *testing.T) {
			enroll := newEnrollment(t)

			first := &device{}
			orderID := readyOrder(t, enroll, first)
			acmeErr, resp := finalize(t, enroll, first, orderID, first.nonce)
			require.Nil(t, acmeErr)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			require.NotNil(t, s.signedTemplate)
			first.nonce = resp.Header.Get("Replay-Nonce")

			// The device that got the certificate can still poll the order and fetch it.
			orderURL := s.getOrderURL(enroll.PathIdentifier, orderID)
			orderResp, acmeErr, resp := s.getOrder(t, enroll.PathIdentifier, orderID, buildJWS(t, first.privateKey, first.nonce, first.accountURL, orderURL, nil))
			require.Nil(t, acmeErr)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			require.Equal(t, types.OrderStatusValid, orderResp.Status)
			certURL := s.getCertificateURL(enroll.PathIdentifier, orderID)
			certPEM, acmeErr, resp := s.getCertificate(t, enroll.PathIdentifier, orderID, buildJWS(t, first.privateKey, resp.Header.Get("Replay-Nonce"), first.accountURL, certURL, nil))
			require.Nil(t, acmeErr)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			require.Contains(t, certPEM, "BEGIN CERTIFICATE")
			first.nonce = resp.Header.Get("Replay-Nonce")

			// The same profile on another device: a new account, a valid attestation for that device's own key.
			copied := &device{}
			orderID = readyOrder(t, enroll, copied)
			acmeErr, resp = finalize(t, enroll, copied, orderID, copied.nonce)
			requireRefused(t, acmeErr, resp)
			require.Nil(t, s.signedTemplate)

			// A second order on the first device's account is refused too.
			orderID = readyOrder(t, enroll, first)
			acmeErr, resp = finalize(t, enroll, first, orderID, first.nonce)
			requireRefused(t, acmeErr, resp)
			require.Nil(t, s.signedTemplate)

			var issued int
			require.NoError(t, s.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM acme_orders o JOIN acme_accounts a ON a.id = o.acme_account_id WHERE a.acme_enrollment_id = ? AND o.issued_certificate_serial IS NOT NULL`, enroll.ID).Scan(&issued))
			require.Equal(t, 1, issued)
		})

		t.Run(name+" can be finalized again after a signing failure", func(t *testing.T) {
			enroll := newEnrollment(t)

			first := &device{}
			orderID := readyOrder(t, enroll, first)
			s.signErr = errors.New("signing failed")
			acmeErr, resp := finalize(t, enroll, first, orderID, first.nonce)
			require.NotNil(t, acmeErr)
			require.Equal(t, http.StatusInternalServerError, resp.StatusCode)
			require.NoError(t, s.signErr, "the signer was asked to sign")
			require.Nil(t, s.signedTemplate)

			// nothing was signed, so the order is ready again and the device can finalize it
			acmeErr, resp = finalize(t, enroll, first, orderID, s.getNonce(t, enroll.PathIdentifier))
			require.Nil(t, acmeErr)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			require.NotNil(t, s.signedTemplate)

			// and the enrollment is used up as usual
			copied := &device{}
			orderID = readyOrder(t, enroll, copied)
			acmeErr, resp = finalize(t, enroll, copied, orderID, copied.nonce)
			requireRefused(t, acmeErr, resp)
		})
	}

	t.Run("concurrent finalizes of one enrollment issue one certificate", func(t *testing.T) {
		// acme_adue: nothing in its attestation ties it to one device
		c := cases[0]
		for _, cc := range cases {
			if cc.purpose == "acme_adue" {
				c = cc
			}
		}
		enroll := s.newPurposeEnrollment(t, c.purpose, c.hostIdentifier, c.enrollmentID, c.unattested)

		devices := make([]*device, 3)
		orders := make([]uint, len(devices))
		for i := range devices {
			privateKey, accountURL, orderResp, deviceKey, challenge, nonce := s.orderWithAnswer(t, enroll, c.attestedSerial, c.unattested)
			require.Nil(t, challenge.err)
			devices[i] = &device{privateKey: privateKey, accountURL: accountURL, deviceKey: deviceKey, nonce: nonce}
			orders[i] = orderResp.ID
		}

		statuses := make([]int, len(devices))
		var wg sync.WaitGroup
		for i, d := range devices {
			csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: enroll.HostIdentifier}}, d.deviceKey)
			require.NoError(t, err)
			finalizeURL := s.finalizeOrderURL(enroll.PathIdentifier, orders[i])
			body := buildJWS(t, d.privateKey, d.nonce, d.accountURL, finalizeURL, map[string]any{"csr": base64.RawURLEncoding.EncodeToString(csrDER)})
			wg.Go(func() {
				resp, err := http.Post(finalizeURL, "application/jose+json", bytes.NewReader(body)) //nolint:gosec,noctx // test server URL
				if err != nil {
					return
				}
				drainAndCloseBody(resp)
				statuses[i] = resp.StatusCode
			})
		}
		wg.Wait()

		var ok, refused int
		for _, st := range statuses {
			switch st {
			case http.StatusOK:
				ok++
			case http.StatusUnauthorized:
				refused++
			}
		}
		require.Equal(t, 1, ok, "statuses: %v", statuses)
		require.Equal(t, len(devices)-1, refused, "statuses: %v", statuses)
	})
}
