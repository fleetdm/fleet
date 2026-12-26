//go:build !windows

// Windows is disabled because the TPM simulator requires CGO, which causes lint failures on Windows.

package hostidentity

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/scep/x509util"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestRequestCertificateForHostsSharingUUID(t *testing.T) {
	s := SetUpSuite(t, "integrationtest.RequestCertificateForHostsSharingUUID", false)
	ctx := t.Context()

	var caCalls atomic.Int64
	caSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/simpleenroll" {
			caCalls.Add(1)
			_, _ = io.ReadAll(r.Body)
			_, _ = w.Write([]byte("TEFCLUlTU1VFRA=="))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(caSrv.Close)
	ca, err := s.DS.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
		Name: new("SharedUUIDHydrant"), Type: string(fleet.CATypeHydrant), URL: &caSrv.URL,
		ClientID: new("id"), ClientSecret: new("secret"),
	})
	require.NoError(t, err)

	team, err := s.DS.NewTeam(ctx, &fleet.Team{Name: "shared-uuid-" + uuid.NewString()})
	require.NoError(t, err)
	secret := "shared-uuid-" + uuid.NewString()
	require.NoError(t, s.DS.ApplyEnrollSecrets(ctx, &team.ID, []*fleet.EnrollSecret{{Secret: secret}}))

	// The IdP link as the Orbit setup experience SSO writes it, before fleetd enrolls.
	linkIdP := func(hostUUID, email string) {
		require.NoError(t, s.DS.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{Username: email, Fullname: email, Email: email}))
		acct, err := s.DS.GetMDMIdPAccountByEmail(ctx, email)
		require.NoError(t, err)
		_, err = s.DS.AssociateHostMDMIdPAccountFromSSO(ctx, hostUUID, acct.UUID, false)
		require.NoError(t, err)
	}

	type agent struct {
		key  *ecdsa.PrivateKey
		cert *x509.Certificate
	}
	newAgent := func() agent {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		der, err := x509util.CreateCertificateRequest(rand.Reader, &x509util.CertificateRequest{
			Subject:            pkix.Name{CommonName: "shared-uuid-" + uuid.NewString()},
			SignatureAlgorithm: x509.ECDSAWithSHA256,
			ChallengePassword:  secret,
		}, key)
		require.NoError(t, err)
		csr, err := x509.ParseCertificateRequest(der)
		require.NoError(t, err)
		cert, err := enrollHostIdentityCSR(t, s, csr)
		require.NoError(t, err)
		return agent{key: key, cert: cert}
	}
	signedPost := func(a agent, path string, body any, headers map[string]string) (int, []byte) {
		b, err := json.Marshal(body)
		require.NoError(t, err)
		req, err := http.NewRequest(http.MethodPost, s.Server.URL+path, bytes.NewReader(b))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		require.NoError(t, createHTTPSigner(t, a.key, a.cert).Sign(req))
		resp, err := fleethttp.NewClient().Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		out, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, out
	}
	enroll := func(a agent, hostUUID string) *fleet.Host {
		code, out := signedPost(a, "/api/fleet/orbit/enroll", fleet.EnrollOrbitRequest{
			EnrollSecret: secret, HardwareUUID: hostUUID, HardwareSerial: uuid.NewString(),
			Hostname: "shared-uuid-host", Platform: "ubuntu", OsqueryIdentifier: a.cert.Subject.CommonName,
		}, map[string]string{fleet.CapabilitiesHeader: string(fleet.CapabilityEndUserAuth)})
		require.Equal(t, http.StatusOK, code, string(out))
		var resp fleet.EnrollOrbitResponse
		require.NoError(t, json.Unmarshal(out, &resp))
		h, err := s.DS.LoadHostByOrbitNodeKey(ctx, resp.OrbitNodeKey)
		require.NoError(t, err)
		return h
	}
	requestCertificate := func(a agent, email string) (status int, caCallsMade int64) {
		before := caCalls.Load()
		code, _ := signedPost(a, fmt.Sprintf("/api/latest/fleet/certificate_authorities/%d/request_certificate", ca.ID),
			map[string]any{"csr": csrForEndUser(t, email)}, nil)
		return code, caCalls.Load() - before
	}
	endUser := func(hostID uint) string {
		endUsers, err := fleet.GetEndUsers(ctx, s.DS, hostID)
		require.NoError(t, err)
		if len(endUsers) == 0 {
			return ""
		}
		return endUsers[0].IdpUserName
	}

	t.Run("first host for the uuid gets a certificate, a later host with the same uuid does not", func(t *testing.T) {
		hostUUID, email := uuid.NewString(), "first-"+uuid.NewString()+"@example.com"
		linkIdP(hostUUID, email)
		_, err := s.DS.CreateScimUser(ctx, &fleet.ScimUser{UserName: email})
		require.NoError(t, err)

		original := newAgent()
		originalHost := enroll(original, hostUUID)
		require.Equal(t, email, endUser(originalHost.ID))
		status, calls := requestCertificate(original, email)
		require.Equal(t, http.StatusOK, status)
		require.EqualValues(t, 1, calls)

		duplicate := newAgent()
		duplicateHost := enroll(duplicate, hostUUID)
		require.NotEqual(t, originalHost.ID, duplicateHost.ID)
		require.Empty(t, endUser(duplicateHost.ID))
		status, calls = requestCertificate(duplicate, email)
		require.Equal(t, http.StatusForbidden, status)
		require.Zero(t, calls)
	})

	t.Run("scim user created after a later host with the same uuid enrolled", func(t *testing.T) {
		hostUUID, email := uuid.NewString(), "later-"+uuid.NewString()+"@example.com"
		linkIdP(hostUUID, email)

		original := newAgent()
		originalHost := enroll(original, hostUUID)
		duplicate := newAgent()
		duplicateHost := enroll(duplicate, hostUUID)

		_, err := s.DS.CreateScimUser(ctx, &fleet.ScimUser{UserName: email})
		require.NoError(t, err)
		require.Equal(t, email, endUser(originalHost.ID))
		require.Empty(t, endUser(duplicateHost.ID))

		status, calls := requestCertificate(duplicate, email)
		require.Equal(t, http.StatusForbidden, status)
		require.Zero(t, calls)
	})
}

// csrForEndUser builds a CSR naming the end user in its common name, an email SAN and a UPN otherName.
func csrForEndUser(t *testing.T, email string) string {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	utf8, err := asn1.Marshal(asn1.RawValue{Tag: asn1.TagUTF8String, Bytes: []byte(email)})
	require.NoError(t, err)
	explicit, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: utf8})
	require.NoError(t, err)
	upnOID, err := asn1.Marshal(asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 311, 20, 2, 3})
	require.NoError(t, err)
	otherName, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: append(upnOID, explicit...)})
	require.NoError(t, err)
	rfc822, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 1, Bytes: []byte(email)})
	require.NoError(t, err)
	san, err := asn1.Marshal(asn1.RawValue{Tag: asn1.TagSequence, IsCompound: true, Bytes: append(rfc822, otherName...)})
	require.NoError(t, err)
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:         pkix.Name{CommonName: email},
		ExtraExtensions: []pkix.Extension{{Id: asn1.ObjectIdentifier{2, 5, 29, 17}, Value: san}},
	}, key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))
}
