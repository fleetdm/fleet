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
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/scep/x509util"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// A host that enrolls with another host's UUID inherits that host's end user, which is linked by UUID. It must not be able to
// request a certificate in that end user's name.
func TestRequestCertificateDuplicateHostUUID(t *testing.T) {
	s := SetUpSuite(t, "integrationtest.RequestCertificateDuplicateHostUUID", false)
	defer mysqltest.TruncateTables(t, s.BaseSuite.DS, []string{
		"host_identity_scep_serials", "host_identity_scep_certificates",
	}...)
	ctx := t.Context()

	var caCalls atomic.Int64
	caSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/simpleenroll" {
			caCalls.Add(1)
			_, _ = w.Write([]byte("TEFCLUlTU1VFRA=="))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer caSrv.Close()
	ca, err := s.DS.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
		Name: new("DuplicateUUIDHydrant"), Type: string(fleet.CATypeHydrant), URL: &caSrv.URL,
		ClientID: new("id"), ClientSecret: new("secret"),
	})
	require.NoError(t, err)

	enrollSecret := "dup-uuid-" + uuid.NewString()
	require.NoError(t, s.DS.ApplyEnrollSecrets(ctx, nil, []*fleet.EnrollSecret{{Secret: enrollSecret}}))

	// linkEndUser records the end user for a host UUID the way the Orbit setup experience SSO and SCIM do.
	linkEndUser := func(hostID uint, hostUUID, email string) {
		require.NoError(t, s.DS.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{Username: email, Fullname: email, Email: email}))
		acct, err := s.DS.GetMDMIdPAccountByEmail(ctx, email)
		require.NoError(t, err)
		_, err = s.DS.AssociateHostMDMIdPAccount(ctx, hostUUID, acct.UUID)
		require.NoError(t, err)
		_, err = s.DS.CreateScimUser(ctx, &fleet.ScimUser{UserName: email})
		require.NoError(t, err)
		require.NoError(t, s.DS.MaybeAssociateHostWithScimUser(ctx, hostID))
	}
	endUser := func(hostID uint) string {
		endUsers, err := fleet.GetEndUsers(ctx, s.DS, hostID)
		require.NoError(t, err)
		if len(endUsers) == 0 {
			return ""
		}
		return endUsers[0].IdpUserName
	}

	type identity struct {
		key  *ecdsa.PrivateKey
		cert *x509.Certificate
	}
	signedPost := func(id identity, path string, body any) (int, string) {
		b, err := json.Marshal(body)
		require.NoError(t, err)
		req, err := http.NewRequest(http.MethodPost, s.Server.URL+path, bytes.NewReader(b))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		require.NoError(t, createHTTPSigner(t, id.key, id.cert).Sign(req))
		resp, err := fleethttp.NewClient().Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		out, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(out)
	}
	// enroll gets a host identity certificate with a software key, enrolls orbit with the given hardware UUID and returns the host ID.
	enroll := func(hardwareUUID string) (identity, uint) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		der, err := x509util.CreateCertificateRequest(rand.Reader, &x509util.CertificateRequest{
			Subject:            pkix.Name{CommonName: "dup-uuid-" + uuid.NewString()},
			SignatureAlgorithm: x509.ECDSAWithSHA256,
			ChallengePassword:  enrollSecret,
		}, key)
		require.NoError(t, err)
		csr, err := x509.ParseCertificateRequest(der)
		require.NoError(t, err)
		cert, err := enrollHostIdentityCSR(t, s, csr)
		require.NoError(t, err)
		id := identity{key, cert}

		code, out := signedPost(id, "/api/fleet/orbit/enroll", fleet.EnrollOrbitRequest{
			EnrollSecret: enrollSecret, HardwareUUID: hardwareUUID, HardwareSerial: uuid.NewString()[:8],
			Hostname: cert.Subject.CommonName, Platform: "ubuntu", OsqueryIdentifier: cert.Subject.CommonName,
		})
		require.Equal(t, http.StatusOK, code, out)
		var resp fleet.EnrollOrbitResponse
		require.NoError(t, json.Unmarshal([]byte(out), &resp))
		host, err := s.DS.LoadHostByOrbitNodeKey(ctx, resp.OrbitNodeKey)
		require.NoError(t, err)
		require.NotNil(t, host)
		return id, host.ID
	}
	requestCertificate := func(id identity, email string) (int, string) {
		return signedPost(id, fmt.Sprintf("/api/latest/fleet/certificate_authorities/%d/request_certificate", ca.ID),
			map[string]any{"csr": emailAndUPNCSR(t, email)})
	}

	const victimEmail = "dup-uuid-victim@example.com"
	victimUUID := uuid.NewString()
	victimID, victimHostID := enroll(victimUUID)
	linkEndUser(victimHostID, victimUUID, victimEmail)
	require.Equal(t, victimEmail, endUser(victimHostID))

	code, out := requestCertificate(victimID, victimEmail)
	require.Equal(t, http.StatusOK, code, out)
	require.EqualValues(t, 1, caCalls.Load())

	attackerID, duplicateHostID := enroll(victimUUID)
	require.NotEqual(t, victimHostID, duplicateHostID)
	// The duplicate still inherits the end user: the certificate request is what refuses it.
	require.Equal(t, victimEmail, endUser(duplicateHostID))

	code, out = requestCertificate(attackerID, victimEmail)
	require.Equal(t, http.StatusForbidden, code, out)
	require.EqualValues(t, 1, caCalls.Load())

	// Fleet can't tell which of the two rows is the real host, so the original is refused as well.
	code, out = requestCertificate(victimID, victimEmail)
	require.Equal(t, http.StatusForbidden, code, out)
	require.EqualValues(t, 1, caCalls.Load())

	require.NoError(t, s.DS.DeleteHost(ctx, duplicateHostID))
	code, out = requestCertificate(victimID, victimEmail)
	require.Equal(t, http.StatusOK, code, out)
	require.EqualValues(t, 2, caCalls.Load())
}

// emailAndUPNCSR builds a CSR with one email SAN and a UPN otherName equal to the email.
func emailAndUPNCSR(t *testing.T, email string) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	utf8, err := asn1.Marshal(asn1.RawValue{Tag: asn1.TagUTF8String, Bytes: []byte(email)})
	require.NoError(t, err)
	explicit, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: utf8})
	require.NoError(t, err)
	oid, err := asn1.Marshal(asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 311, 20, 2, 3})
	require.NoError(t, err)
	otherName, err := asn1.Marshal(asn1.RawValue{
		Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: append(oid, explicit...),
	})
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
