package tests

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"net/http"
	"testing"

	"github.com/fleetdm/fleet/v4/server/mdm/acme/internal/types"
	"github.com/stretchr/testify/require"
)

// An account-driven User Enrollment's attestation carries no serial, so its enrollment is for a one-time client identifier, and it certifies the attested key bound to the IdP account the enrollment was made for.
func testADUEEnrollment(t *testing.T, s *integrationTestSuite) {
	const clientIdentifier = "fleet-0123456789abcdef0123456789abcdef"

	t.Run("a User Enrollment attestation without a serial gets a certificate bound to the IdP account", func(t *testing.T) {
		enroll := s.newPurposeEnrollment(t, "acme_adue", clientIdentifier, new("idp-account-uuid"), false)
		privateKey, accountURL, orderResp, deviceKey, challenge, nonce := s.orderWithAnswer(t, enroll, "", false)
		require.Nil(t, challenge.err)
		require.Equal(t, types.ChallengeStatusValid, challenge.resp.Status)

		acmeErr, resp := s.finalizeCSR(t, enroll, privateKey, accountURL, orderResp.ID, nonce, deviceKey)
		require.Nil(t, acmeErr)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Equal(t, map[string]any{"v": 1.0, "purpose": "adue", "idp_account_uuid": "idp-account-uuid"}, s.issuedBinding(t))
	})

	t.Run("the key must still be the attested one", func(t *testing.T) {
		enroll := s.newPurposeEnrollment(t, "acme_adue", clientIdentifier, new("idp-account-uuid"), false)
		privateKey, accountURL, orderResp, _, challenge, nonce := s.orderWithAnswer(t, enroll, "", false)
		require.Nil(t, challenge.err)

		otherKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
		require.NoError(t, err)
		acmeErr, resp := s.finalizeCSR(t, enroll, privateKey, accountURL, orderResp.ID, nonce, otherKey)
		require.NotNil(t, acmeErr)
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	})
}
