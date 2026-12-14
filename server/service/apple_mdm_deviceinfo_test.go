package service

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/docker/go-units"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/smallstep/pkcs7"
	"github.com/stretchr/testify/require"
)

// sharedBplist builds levels of binary plist arrays, each referencing the one
// below refs times, over leaf: a small input that expands to refs^levels
// copies of leaf when decoded.
func sharedBplist(leaf []byte, refs, levels int) []byte {
	var b bytes.Buffer
	b.WriteString("bplist00")
	offs := []uint16{uint16(b.Len())} //nolint:gosec // test sizes are small
	b.Write(leaf)
	for i := 1; i <= levels; i++ {
		offs = append(offs, uint16(b.Len()))             //nolint:gosec // test sizes are small
		b.Write([]byte{0xaf, 0x10, byte(refs)})          //nolint:gosec // test sizes are small
		b.Write(bytes.Repeat([]byte{byte(i - 1)}, refs)) //nolint:gosec // test sizes are small
	}
	table := b.Len()
	for _, o := range offs {
		_ = binary.Write(&b, binary.BigEndian, o)
	}
	b.Write([]byte{0, 0, 0, 0, 0, 0, 2, 1}) // 2-byte offsets, 1-byte refs
	_ = binary.Write(&b, binary.BigEndian, uint64(len(offs)))
	_ = binary.Write(&b, binary.BigEndian, uint64(levels)) //nolint:gosec // test sizes are small
	_ = binary.Write(&b, binary.BigEndian, uint64(table))  //nolint:gosec // test sizes are small
	return b.Bytes()
}

func selfSignedPKCS7(t *testing.T, content []byte) []byte {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "x"}, NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	sd, err := pkcs7.NewSignedData(content)
	require.NoError(t, err)
	require.NoError(t, sd.AddSigner(cert, key, pkcs7.SignerInfoConfig{}))
	blob, err := sd.Finish()
	require.NoError(t, err)
	return blob
}

// Device info is decoded before its signature is checked, so an unsigned
// expanding plist must be rejected cheaply at every enrollment entry point.
func TestEnrollmentDeviceInfoPlistLimits(t *testing.T) {
	payloads := map[string][]byte{
		"depth": sharedBplist([]byte{0x09}, 2, 40),
		"nodes": sharedBplist([]byte{0x09}, 2, 16),
		"bytes": sharedBplist(append([]byte{0x5f, 0x11, 0x1f, 0x40}, strings.Repeat("A", 8000)...), 4, 7),
	}
	decoders := map[string]func(blob []byte) (any, error){
		"account driven": func(blob []byte) (any, error) {
			r := httptest.NewRequest(http.MethodPost, "/api/mdm/apple/account_driven_enroll", bytes.NewReader(blob))
			return mdmAppleAccountEnrollRequest{}.DecodeRequest(t.Context(), r)
		},
		"ota": func(blob []byte) (any, error) {
			r := httptest.NewRequest(http.MethodPost, "/api/v1/fleet/ota_enrollment?enroll_secret=s", bytes.NewReader(blob))
			return mdmAppleOTARequest{}.DecodeRequest(t.Context(), r)
		},
		"enroll header": func(blob []byte) (any, error) {
			r := httptest.NewRequest(http.MethodGet, "/api/mdm/apple/enroll?token=t", nil)
			r.Header.Set("x-apple-aspen-deviceinfo", base64.StdEncoding.EncodeToString(blob))
			return mdmAppleEnrollRequest{}.DecodeRequest(t.Context(), r)
		},
		"enroll body": func(blob []byte) (any, error) {
			r := httptest.NewRequest(http.MethodPost, "/api/mdm/apple/enroll?token=t", bytes.NewReader(blob))
			r.Header.Set("Content-Type", "application/pkcs7-signature")
			return mdmAppleEnrollRequest{}.DecodeRequest(t.Context(), r)
		},
	}
	for pname, payload := range payloads {
		blob := selfSignedPKCS7(t, payload)
		require.Less(t, len(blob), int(limit10KiB), pname)
		for dname, decode := range decoders {
			var m0, m1 runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&m0)
			_, err := decode(blob)
			runtime.ReadMemStats(&m1)

			var bre *fleet.BadRequestError
			if !errors.As(err, &bre) {
				t.Fatalf("%s/%s: want BadRequestError, got %v", pname, dname, err)
			}
			require.ErrorContains(t, bre.InternalErr, "plist: ", "%s/%s", pname, dname)
			require.Less(t, m1.TotalAlloc-m0.TotalAlloc, uint64(5*units.MiB), "%s/%s", pname, dname)
		}
	}
}
