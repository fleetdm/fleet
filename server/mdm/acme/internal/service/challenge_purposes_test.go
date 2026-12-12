package service

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"log/slog"
	"math/big"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/acme"
	"github.com/fleetdm/fleet/v4/server/mdm/acme/internal/types"
	"github.com/fxamacker/cbor/v2"
	"github.com/stretchr/testify/require"
)

// depProviders answers IsDEPEnrolled from a fixed set of serials and records every lookup.
type depProviders struct {
	acme.DataProviders
	assigned map[string]bool
	lookups  []string
}

func (p *depProviders) IsDEPEnrolled(_ context.Context, serial string) (bool, error) {
	p.lookups = append(p.lookups, serial)
	return p.assigned[serial], nil
}

// oidAppleUDID is the attestation's UDID. On a Mac it's the provisioning UDID, not the MDM UDID, so it's never compared.
var oidAppleUDID = asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 8, 9, 2}

// attestationPayload returns a device-attest-01 answer for serial and token from a leaf issued by ca, shaped like a
// real Mac's (nanoca's verifiers/apple fixture): serial, UDID and freshness nonce extensions, or only the nonce for an
// empty serial, as in a User Enrollment.
func attestationPayload(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey, serial, token string) string {
	t.Helper()
	deviceKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	nonce := sha256.Sum256([]byte(token))
	tmpl := &x509.Certificate{
		SerialNumber:    big.NewInt(2),
		Subject:         pkix.Name{CommonName: "attestation leaf"},
		NotBefore:       time.Now().Add(-time.Hour),
		NotAfter:        time.Now().Add(time.Hour),
		ExtraExtensions: []pkix.Extension{{Id: OIDAppleNonce, Value: nonce[:]}},
	}
	// A User Enrollment attestation has neither a serial nor a UDID.
	if serial != "" {
		tmpl.ExtraExtensions = append(tmpl.ExtraExtensions,
			pkix.Extension{Id: OIDAppleSerialNumber, Value: []byte(serial)},
			pkix.Extension{Id: oidAppleUDID, Value: []byte("00006030-000651690A84001C")})
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &deviceKey.PublicKey, caKey)
	require.NoError(t, err)

	stmt, err := cbor.Marshal(types.AppleDeviceAttestationStatement{X5C: [][]byte{der}})
	require.NoError(t, err)
	obj, err := cbor.Marshal(types.AttestationObject{Format: "apple", AttestationStatement: stmt})
	require.NoError(t, err)
	return base64.RawURLEncoding.EncodeToString(obj)
}

func newAttestationCA(t *testing.T) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test Enterprise Attestation Root"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return cert, key
}

// An account-driven User Enrollment's attestation carries no serial, so its enrollment, made for a one-time client
// identifier after the user signed in, is validated by the attestation chain and freshness alone.
func TestDeviceAttestationADUEEnrollment(t *testing.T) {
	const token = "challenge-token"
	ca, caKey := newAttestationCA(t)
	roots := x509.NewCertPool()
	roots.AddCert(ca)

	validate := func(t *testing.T, purpose fleet.AppleMDMCertPurpose, attestedSerial, nonceToken string) (*types.Challenge, *depProviders, error) {
		providers := &depProviders{assigned: map[string]bool{}}
		svc := &Service{providers: providers, logger: slog.New(slog.DiscardHandler), TestAppleRootCAs: roots}
		enrollment := &types.Enrollment{HostIdentifier: "fleet-0123456789abcdef0123456789abcdef", Purpose: string(purpose), EnrollmentID: new("idp-account")}
		challenge := &types.Challenge{Token: token, Status: types.ChallengeStatusPending}
		_, err := svc.validateDeviceAttestationChallenge(t.Context(), enrollment, challenge, attestationPayload(t, ca, caKey, attestedSerial, nonceToken))
		return challenge, providers, err
	}

	t.Run("an attestation without a serial validates", func(t *testing.T) {
		challenge, providers, err := validate(t, fleet.AppleMDMCertPurposeACMEADUE, "", token)
		require.NoError(t, err)
		require.Equal(t, types.ChallengeStatusValid, challenge.Status)
		require.NotEmpty(t, challenge.AttestedPublicKey)
		require.Empty(t, providers.lookups)
	})

	t.Run("a stale attestation is still refused", func(t *testing.T) {
		challenge, _, err := validate(t, fleet.AppleMDMCertPurposeACMEADUE, "", "another-token")
		require.ErrorContains(t, err, "nonce")
		require.Equal(t, types.ChallengeStatusInvalid, challenge.Status)
	})

	t.Run("an acme enrollment for the same identifier still needs the serial", func(t *testing.T) {
		challenge, _, err := validate(t, fleet.AppleMDMCertPurposeACME, "", token)
		require.ErrorContains(t, err, "Serial number")
		require.Equal(t, types.ChallengeStatusInvalid, challenge.Status)
	})

	t.Run("an ADUE enrollment needs the IdP account", func(t *testing.T) {
		svc := &Service{logger: slog.New(slog.DiscardHandler)}
		_, err := svc.NewACMEEnrollment(t.Context(), "fleet-0123", fleet.AppleMDMCertPurposeACMEADUE, nil, false)
		require.ErrorContains(t, err, "IdP account")
		_, err = svc.NewACMEEnrollment(t.Context(), "fleet-0123", fleet.AppleMDMCertPurposeACMEADUE, new(""), false)
		require.ErrorContains(t, err, "IdP account")
	})
}

// OTA enrollments are authorized by the Apple-signed phase 1 request, not Apple Business, and only one that allows it, such as the phase 1 identity's, accepts an answer without an attestation.
func TestDeviceAttestationOTAEnrollment(t *testing.T) {
	const token = "challenge-token"
	ca, caKey := newAttestationCA(t)
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	for purpose, emptyAnswer := range map[fleet.AppleMDMCertPurpose]bool{fleet.AppleMDMCertPurposeACMEOTA: false, fleet.AppleMDMCertPurposeACMEOTAPhaseOne: true} {
		t.Run(string(purpose), func(t *testing.T) {
			providers := &depProviders{assigned: map[string]bool{}}
			svc := &Service{providers: providers, logger: slog.New(slog.DiscardHandler), TestAppleRootCAs: roots}
			enrollment := &types.Enrollment{HostIdentifier: "NOTINAB01", Purpose: string(purpose), EnrollmentID: new("5E6B1F4A-2C3D-4E5F-8A9B-0C1D2E3F4A5B"), AllowUnattested: emptyAnswer}

			challenge := &types.Challenge{Token: token, Status: types.ChallengeStatusPending}
			got, err := svc.validateDeviceAttestationChallenge(t.Context(), enrollment, challenge, "")
			if emptyAnswer {
				require.NoError(t, err)
				require.Equal(t, types.ChallengeStatusValid, got.Status)
				require.Nil(t, got.AttestedPublicKey)
			} else {
				require.Error(t, err)
				require.NotEqual(t, types.ChallengeStatusValid, challenge.Status)
			}

			challenge = &types.Challenge{Token: token, Status: types.ChallengeStatusPending}
			got, err = svc.validateDeviceAttestationChallenge(t.Context(), enrollment, challenge, attestationPayload(t, ca, caKey, "NOTINAB01", token))
			require.NoError(t, err)
			require.NotEmpty(t, got.AttestedPublicKey)

			challenge = &types.Challenge{Token: token, Status: types.ChallengeStatusPending}
			_, err = svc.validateDeviceAttestationChallenge(t.Context(), enrollment, challenge, attestationPayload(t, ca, caKey, "OTHERMAC1", token))
			require.ErrorContains(t, err, "does not match")
			require.Empty(t, providers.lookups)
		})
	}
}
