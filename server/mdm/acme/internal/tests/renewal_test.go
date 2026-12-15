package tests

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

// Every enrolled host renews with acme_renewal, bound to its enrollment like a scep_renewal certificate, plus the serial for a Device enrollment. Apple Business isn't required, and an empty device-attest-01 answer is accepted only when the cron made the enrollment for a host that can't attest.
func testRenewalEnrollment(t *testing.T, s *integrationTestSuite) {
	// Not "valid-serial", the only one the mock providers report as assigned in Apple Business.
	const serial, udid = "not-in-apple-business", "5E6B1F4A-2C3D-4E5F-8A9B-0C1D2E3F4A5B"
	// An account-driven User Enrollment's host is known by its enrollment ID, which Fleet also records as its serial.
	const userEnrollmentID = "C2A9E5A0-5B5F-4E1B-9E0A-6A7B8C9D0E1F"

	renew := func(t *testing.T, hostIdentifier, enrollmentID, attestedSerial string, unattested, allowUnattested bool) (challengeResult, map[string]any) {
		enroll := s.newPurposeEnrollment(t, "acme_renewal", hostIdentifier, new(enrollmentID), allowUnattested)
		privateKey, accountURL, orderResp, deviceKey, challenge, nonce := s.orderWithAnswer(t, enroll, attestedSerial, unattested)
		if challenge.err != nil {
			return challenge, nil
		}
		acmeErr, resp := s.finalizeCSR(t, enroll, privateKey, accountURL, orderResp.ID, nonce, deviceKey)
		require.Nil(t, acmeErr)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		return challenge, s.issuedBinding(t)
	}

	t.Run("a Device enrollment outside Apple Business renews attested, bound to its enrollment and serial", func(t *testing.T) {
		challenge, binding := renew(t, serial, udid, serial, false, false)
		require.Nil(t, challenge.err)
		require.Equal(t, map[string]any{"v": 1.0, "purpose": "acme_renewal", "serial": serial, "enrollment_id": udid}, binding)
	})

	t.Run("its attestation must carry the serial", func(t *testing.T) {
		challenge, _ := renew(t, serial, udid, "another-serial", false, false)
		require.NotNil(t, challenge.err)
		require.Contains(t, challenge.err.Detail, "Serial number")
	})

	t.Run("a host that can attest must attest", func(t *testing.T) {
		challenge, _ := renew(t, serial, udid, "", true, false)
		require.NotNil(t, challenge.err)
	})

	t.Run("a host that can't attest answers with an empty object", func(t *testing.T) {
		challenge, binding := renew(t, serial, udid, "", true, true)
		require.Nil(t, challenge.err)
		require.Equal(t, map[string]any{"v": 1.0, "purpose": "acme_renewal", "serial": serial, "enrollment_id": udid}, binding)

		// and only certifies a strong key
		enroll := s.newPurposeEnrollment(t, "acme_renewal", serial, new(udid), true)
		privateKey, accountURL, orderResp, _, challenge, nonce := s.orderWithAnswer(t, enroll, "", true)
		require.Nil(t, challenge.err)
		weakKey, err := ecdsa.GenerateKey(elliptic.P224(), rand.Reader)
		require.NoError(t, err)
		acmeErr, resp := s.finalizeCSR(t, enroll, privateKey, accountURL, orderResp.ID, nonce, weakKey)
		require.NotNil(t, acmeErr)
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	})

	t.Run("a User Enrollment renews attested without a serial, bound to its enrollment", func(t *testing.T) {
		challenge, binding := renew(t, userEnrollmentID, userEnrollmentID, "", false, false)
		require.Nil(t, challenge.err)
		require.Equal(t, map[string]any{"v": 1.0, "purpose": "acme_renewal", "enrollment_id": userEnrollmentID}, binding)
	})
}
