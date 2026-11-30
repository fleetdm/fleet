package tests

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"net/http"
	"testing"

	"github.com/fleetdm/fleet/v4/server/mdm/acme/internal/types"
	"github.com/fleetdm/fleet/v4/server/mdm/acme/testhelpers"
	"github.com/stretchr/testify/require"
)

// Devices that can't attest answer device-attest-01 with an empty object. Only an enrollment that allows it accepts that, and it certifies a single key, bound like an attested certificate.
func testUnattestedEnrollment(t *testing.T, s *integrationTestSuite) {
	newEnrollment := func(t *testing.T, purpose string, enrollmentID *string, allowUnattested bool) *types.Enrollment {
		return s.newPurposeEnrollment(t, purpose, "unattested-serial", enrollmentID, allowUnattested)
	}
	answerEmpty := func(t *testing.T, enroll *types.Enrollment) (*ecdsa.PrivateKey, string, *types.OrderResponse, challengeResult, string) {
		privateKey, accountURL, orderResp, _, challenge, nonce := s.orderWithAnswer(t, enroll, "", true)
		return privateKey, accountURL, orderResp, challenge, nonce
	}
	finalize := s.finalizeCSR

	t.Run("an attested enrollment refuses an empty answer", func(t *testing.T) {
		enroll := newEnrollment(t, "acme", nil, false)
		_, _, _, challenge, _ := answerEmpty(t, enroll)
		require.NotNil(t, challenge.err)
		require.NotEqual(t, http.StatusOK, challenge.status)
	})

	t.Run("an attested renewal refuses an empty answer", func(t *testing.T) {
		enroll := newEnrollment(t, "acme_renewal", new("device-channel-id"), false)
		_, _, _, challenge, _ := answerEmpty(t, enroll)
		require.NotNil(t, challenge.err)
		require.NotEqual(t, http.StatusOK, challenge.status)
	})

	for _, c := range []struct {
		purpose      string
		enrollmentID *string
		want         map[string]any
	}{
		{"acme", nil, map[string]any{"v": 1.0, "purpose": "acme", "serial": "unattested-serial"}},
		{"acme_renewal", new("device-channel-id"), map[string]any{"v": 1.0, "purpose": "acme_renewal", "serial": "unattested-serial", "enrollment_id": "device-channel-id"}},
	} {
		t.Run("an unattested "+c.purpose+" enrollment issues one certificate, bound like an attested one", func(t *testing.T) {
			enroll := newEnrollment(t, c.purpose, c.enrollmentID, true)
			privateKey, accountURL, orderResp, challenge, nonce := answerEmpty(t, enroll)
			require.Nil(t, challenge.err)
			require.Equal(t, http.StatusOK, challenge.status)
			require.Equal(t, types.ChallengeStatusValid, challenge.resp.Status)

			var attestedKey []byte
			require.NoError(t, s.DB.QueryRowContext(t.Context(), `SELECT attested_public_key FROM acme_challenges WHERE acme_authorization_id IN (SELECT id FROM acme_authorizations WHERE acme_order_id = ?)`, orderResp.ID).Scan(&attestedKey))
			require.Empty(t, attestedKey)

			deviceKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
			require.NoError(t, err)
			acmeErr, resp := finalize(t, enroll, privateKey, accountURL, orderResp.ID, nonce, deviceKey)
			require.Nil(t, acmeErr)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			require.NotNil(t, s.signedTemplate)
			require.Equal(t, c.want, s.issuedBinding(t))

			// The enrollment is used up: another order can't be finalized (testEnrollmentIssuesOneCertificate covers
			// every purpose, and fetching the certificate).
			otherKey, accountURL2, orderResp2, challenge2, nonce2 := answerEmpty(t, enroll)
			require.Nil(t, challenge2.err)
			acmeErr, resp = finalize(t, enroll, otherKey, accountURL2, orderResp2.ID, nonce2, deviceKey)
			require.NotNil(t, acmeErr)
			require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
			require.Nil(t, s.signedTemplate)
		})
	}

	t.Run("an unattested enrollment only certifies a P-256 or P-384 key", func(t *testing.T) {
		enroll := newEnrollment(t, "acme", nil, true)
		privateKey, accountURL, orderResp, challenge, nonce := answerEmpty(t, enroll)
		require.Nil(t, challenge.err)

		weakKey, err := ecdsa.GenerateKey(elliptic.P224(), rand.Reader)
		require.NoError(t, err)
		acmeErr, resp := finalize(t, enroll, privateKey, accountURL, orderResp.ID, nonce, weakKey)
		require.NotNil(t, acmeErr)
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
		require.Contains(t, acmeErr.Detail, "P-256 or P-384")

		var claimed int
		require.NoError(t, s.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM acme_orders WHERE id = ? AND status = 'ready' AND finalized = 0`, orderResp.ID).Scan(&claimed))
		require.Equal(t, 1, claimed, "a refused CSR doesn't use up the enrollment")
	})

	t.Run("a revoked unattested enrollment can't certify", func(t *testing.T) {
		enroll := newEnrollment(t, "acme", nil, true)
		privateKey, accountURL, orderResp, challenge, nonce := answerEmpty(t, enroll)
		require.Nil(t, challenge.err)
		_, err := s.DB.ExecContext(t.Context(), `UPDATE acme_enrollments SET revoked = 1 WHERE id = ?`, enroll.ID)
		require.NoError(t, err)

		deviceKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		acmeErr, resp := finalize(t, enroll, privateKey, accountURL, orderResp.ID, nonce, deviceKey)
		require.NotNil(t, acmeErr)
		require.NotEqual(t, http.StatusOK, resp.StatusCode)
		require.Nil(t, s.signedTemplate)
	})

	t.Run("a device that attests under an unattested enrollment is validated as usual", func(t *testing.T) {
		enroll := newEnrollment(t, "acme", nil, true)
		privateKey, accountURL, _, challengeURL, challengeToken, nonce := s.createOrderAndChallenge(t, enroll)
		leafCert, err := testhelpers.BuildAttestationLeafCert(s.attestCA, s.attestCAKey, "another-serial", challengeToken)
		require.NoError(t, err)
		payload, err := testhelpers.BuildAppleDeviceAttestationPayload(leafCert, s.attestCA)
		require.NoError(t, err)
		_, acmeErr, resp := s.doChallenge(t, challengeURL, buildJWS(t, privateKey, nonce, accountURL, challengeURL, payload))
		require.NotNil(t, acmeErr)
		require.NotEqual(t, http.StatusOK, resp.StatusCode)
		require.Contains(t, acmeErr.Detail, "Serial number")
	})
}
