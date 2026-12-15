package mysql

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

// An enrollment is hardware attested only if an ACME order issued its very certificate after a verified attestation: not after an unattested answer, and not for another certificate with the same serial.
func TestStoreEnrollmentHardwareAttested(t *testing.T) {
	testDSN := os.Getenv("NANOMDM_MYSQL_STORAGE_TEST_DSN")
	if testDSN == "" {
		t.Skip("NANOMDM_MYSQL_STORAGE_TEST_DSN not set")
	}
	s, err := New(WithDSN(testDSN))
	require.NoError(t, err)
	ctx := t.Context()

	newCert := func(t *testing.T, serial *big.Int) *x509.Certificate {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "device"}, NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour)}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		require.NoError(t, err)
		cert, err := x509.ParseCertificate(der)
		require.NoError(t, err)
		return cert
	}

	// issue records an ACME order that issued cert, whose challenge recorded attestedKey (nil for an unattested answer). It sets only the columns the lookup joins on, which is all nanomdm's fake ACME tables have.
	var orderIDs []int64
	var serials []int64
	issue := func(t *testing.T, attestedKey []byte, cert *x509.Certificate, revoked bool) {
		serial := cert.SerialNumber.Int64()
		serials = append(serials, serial)
		res, err := s.db.ExecContext(ctx, `INSERT INTO acme_orders (issued_certificate_serial) VALUES (?)`, serial)
		require.NoError(t, err)
		orderID, err := res.LastInsertId()
		require.NoError(t, err)
		orderIDs = append(orderIDs, orderID)
		res, err = s.db.ExecContext(ctx, `INSERT INTO acme_authorizations (acme_order_id) VALUES (?)`, orderID)
		require.NoError(t, err)
		authzID, err := res.LastInsertId()
		require.NoError(t, err)
		_, err = s.db.ExecContext(ctx, `INSERT INTO acme_challenges (acme_authorization_id, status, attested_public_key) VALUES (?, 'valid', ?)`, authzID, attestedKey)
		require.NoError(t, err)
		_, err = s.db.ExecContext(ctx, `INSERT INTO identity_certificates (serial, certificate_pem, revoked) VALUES (?, ?, ?)`,
			serial, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), revoked)
		require.NoError(t, err)
	}
	attestedKey := []byte("attested-public-key")

	attested := func(t *testing.T, id string, cert *x509.Certificate) bool {
		_, err := s.db.ExecContext(ctx, `INSERT INTO nano_devices (id, authenticate, authenticate_at) VALUES (?, '<?xml>', CURRENT_TIMESTAMP)`, id)
		require.NoError(t, err)
		r := &mdm.Request{EnrollID: &mdm.EnrollID{ID: id, Type: mdm.Device}, Context: ctx, Certificate: cert}
		msg := &mdm.TokenUpdate{Topic: "topic", PushMagic: "magic", Token: []byte("token")}
		require.NoError(t, s.storeEnrollment(r, sqlx.NewDb(s.db, "mysql"), msg, id, ""))
		var got bool
		require.NoError(t, s.db.QueryRowContext(ctx, `SELECT hardware_attested FROM nano_enrollments WHERE id = ?`, id).Scan(&got))
		return got
	}

	t.Cleanup(func() {
		bg := context.Background()
		_, _ = s.db.ExecContext(bg, `DELETE FROM nano_devices WHERE id LIKE 'hw-attested-%'`)
		for _, id := range orderIDs {
			_, _ = s.db.ExecContext(bg, `DELETE c FROM acme_challenges c JOIN acme_authorizations az ON az.id = c.acme_authorization_id WHERE az.acme_order_id = ?`, id)
			_, _ = s.db.ExecContext(bg, `DELETE FROM acme_authorizations WHERE acme_order_id = ?`, id)
			_, _ = s.db.ExecContext(bg, `DELETE FROM acme_orders WHERE id = ?`, id)
		}
		for _, serial := range serials {
			_, _ = s.db.ExecContext(bg, `DELETE FROM identity_certificates WHERE serial = ?`, serial)
		}
	})

	t.Run("a certificate issued after a verified attestation", func(t *testing.T) {
		cert := newCert(t, big.NewInt(900000))
		issue(t, attestedKey, cert, false)
		require.True(t, attested(t, "hw-attested-attested", cert))
	})

	t.Run("a certificate issued after an unattested answer", func(t *testing.T) {
		cert := newCert(t, big.NewInt(900001))
		issue(t, nil, cert, false)
		require.False(t, attested(t, "hw-attested-unattested", cert))
	})

	t.Run("another certificate with an attested certificate's serial", func(t *testing.T) {
		issued := newCert(t, big.NewInt(900100))
		issue(t, attestedKey, issued, false)
		require.False(t, attested(t, "hw-attested-collision", newCert(t, big.NewInt(900100))))
	})

	t.Run("a revoked certificate", func(t *testing.T) {
		cert := newCert(t, big.NewInt(900101))
		issue(t, attestedKey, cert, true)
		require.False(t, attested(t, "hw-attested-revoked", cert))
	})

	t.Run("a certificate whose serial isn't an int64", func(t *testing.T) {
		require.False(t, attested(t, "hw-attested-big-serial", newCert(t, new(big.Int).Lsh(big.NewInt(1), 100))))
	})

	t.Run("a certificate no ACME order issued", func(t *testing.T) {
		require.False(t, attested(t, "hw-attested-scep", newCert(t, big.NewInt(999999))))
	})
}
