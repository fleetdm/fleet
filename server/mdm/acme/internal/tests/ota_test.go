package tests

import (
	"crypto/x509"
	"fmt"
	"math/big"
	"net/http"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/acme/internal/types"
	"github.com/fleetdm/fleet/v4/server/mdm/acme/testhelpers"
	"github.com/stretchr/testify/require"
)

// An OTA enrollment is for the serial and UDID of the device's Apple-signed phase 1 request, so it certifies a key of a device with that serial whether or not it's in Apple Business, bound like the SCEP OTA identity it replaces.
func testOTAEnrollment(t *testing.T, s *integrationTestSuite) {
	// Not "valid-serial", the only one the mock providers report as assigned in Apple Business.
	const serial = "not-in-apple-business"
	const udid = "5E6B1F4A-2C3D-4E5F-8A9B-0C1D2E3F4A5B"
	newEnrollment := func(t *testing.T, purpose string) *types.Enrollment {
		return s.newPurposeEnrollment(t, purpose, serial, new(udid), purpose == "acme_ota_phase1")
	}
	// issue answers and finalizes an order of enroll as a device would, and returns the certificate as the suite's signer issues it.
	issue := func(t *testing.T, enroll *types.Enrollment, unattested bool) *x509.Certificate {
		privateKey, accountURL, orderResp, deviceKey, challenge, nonce := s.orderWithAnswer(t, enroll, serial, unattested)
		require.Nil(t, challenge.err)
		require.Equal(t, types.ChallengeStatusValid, challenge.resp.Status)
		acmeErr, resp := s.finalizeCSR(t, enroll, privateKey, accountURL, orderResp.ID, nonce, deviceKey)
		require.Nil(t, acmeErr)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var certSerial int64
		require.NoError(t, s.DB.QueryRowContext(t.Context(), `SELECT issued_certificate_serial FROM acme_orders WHERE id = ?`, orderResp.ID).Scan(&certSerial))
		return &x509.Certificate{SerialNumber: big.NewInt(certSerial), Raw: fmt.Appendf(nil, "mock-cert-%d", certSerial)}
	}

	t.Run("an attested device outside Apple Business gets a certificate bound like ota_phase2", func(t *testing.T) {
		issue(t, newEnrollment(t, "acme_ota"), false)
		require.Equal(t, map[string]any{"v": 1.0, "purpose": "ota_phase2", "serial": serial, "udid": udid}, s.issuedBinding(t))
	})

	t.Run("a device that can't attest gets an unattested certificate bound like ota_phase2", func(t *testing.T) {
		issue(t, s.newPurposeEnrollment(t, "acme_ota", serial, new(udid), true), true)
		require.Equal(t, map[string]any{"v": 1.0, "purpose": "ota_phase2", "serial": serial, "udid": udid}, s.issuedBinding(t))
	})

	t.Run("the final identity must attest", func(t *testing.T) {
		_, _, _, _, challenge, _ := s.orderWithAnswer(t, newEnrollment(t, "acme_ota"), "", true)
		require.NotNil(t, challenge.err)
	})

	t.Run("an attestation for another serial is refused", func(t *testing.T) {
		_, _, _, _, challenge, _ := s.orderWithAnswer(t, newEnrollment(t, "acme_ota"), "another-serial", false)
		require.NotNil(t, challenge.err)
		require.Contains(t, challenge.err.Detail, "Serial number")
	})

	t.Run("an acme enrollment for the same device still needs Apple Business", func(t *testing.T) {
		enroll := s.newPurposeEnrollment(t, "acme", serial, nil, false)
		_, _, _, _, challenge, _ := s.orderWithAnswer(t, enroll, serial, false)
		require.NotNil(t, challenge.err)
		require.Contains(t, challenge.err.Detail, "No DEP assignments")
	})

	// The phase 1 identity, a software key the device doesn't attest, only signs phase 2: check-in refuses ota_phase1 certificates.
	t.Run("an unattested phase 1 identity is bound like ota_phase1 and lasts as long as the signer makes it", func(t *testing.T) {
		enroll := newEnrollment(t, "acme_ota_phase1")
		cert := issue(t, enroll, true)
		require.Equal(t, map[string]any{"v": 1.0, "purpose": "ota_phase1", "serial": serial, "udid": udid}, s.issuedBinding(t))
		require.True(t, s.signedTemplate.NotAfter.IsZero())

		purpose, err := s.svc.GetIssuedCertificatePurpose(t.Context(), cert)
		require.NoError(t, err)
		require.Equal(t, fleet.AppleMDMCertPurposeACMEOTAPhaseOne, purpose)
	})

	t.Run("an expired enrollment is refused", func(t *testing.T) {
		ident, err := s.svc.NewACMEEnrollment(t.Context(), serial, fleet.AppleMDMCertPurposeACMEOTA, new(udid), false)
		require.NoError(t, err)
		_, err = s.DB.ExecContext(t.Context(), `UPDATE acme_enrollments SET not_valid_after = DATE_SUB(NOW(), INTERVAL 1 MINUTE) WHERE path_identifier = ?`, ident)
		require.NoError(t, err)

		_, resp := s.getDirectory(t, http.MethodGet, ident)
		require.Equal(t, http.StatusNotFound, resp.StatusCode)
		privateKey, err := testhelpers.GenerateTestKey()
		require.NoError(t, err)
		_, acmeErr, resp := s.createAccount(t, ident, buildJWS(t, privateKey, "nonce", "", s.newAccountURL(ident), nil))
		require.NotNil(t, acmeErr)
		require.Equal(t, http.StatusNotFound, resp.StatusCode)
	})

	t.Run("only the issued certificate itself has an issuing enrollment", func(t *testing.T) {
		cert := issue(t, newEnrollment(t, "acme_ota_phase1"), true)
		for name, other := range map[string]*x509.Certificate{
			"another certificate with its serial":   {SerialNumber: cert.SerialNumber, Raw: []byte("another certificate")},
			"a certificate no ACME order issued":    {SerialNumber: big.NewInt(987654321), Raw: []byte("unknown")},
			"a serial that doesn't fit in an int64": {SerialNumber: new(big.Int).Lsh(big.NewInt(1), 100), Raw: cert.Raw},
		} {
			purpose, err := s.svc.GetIssuedCertificatePurpose(t.Context(), other)
			require.NoError(t, err, name)
			require.Empty(t, purpose, name)
		}

		_, err := s.DB.ExecContext(t.Context(), `UPDATE identity_certificates SET revoked = 1 WHERE serial = ?`, cert.SerialNumber.Int64())
		require.NoError(t, err)
		purpose, err := s.svc.GetIssuedCertificatePurpose(t.Context(), cert)
		require.NoError(t, err)
		require.Empty(t, purpose, "a revoked certificate")
	})
}
