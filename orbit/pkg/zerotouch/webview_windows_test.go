//go:build windows

package zerotouch

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"github.com/fleetdm/fleet/v4/pkg/nettest"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestVerifyWebViewBootstrapper(t *testing.T) {
	// Edge's own executables have an embedded Microsoft signature like the bootstrapper's, so they pass the signature checks
	// and fail only at the file name, the last check. GitHub's Windows runners have Edge but not Edge Update.
	var checked int
	for _, path := range []string{
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "EdgeUpdate", "MicrosoftEdgeUpdate.exe"),
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Microsoft", "Edge", "Application", "msedge.exe"),
	} {
		if _, err := os.Stat(path); err != nil {
			continue
		}
		_, err := openVerifiedWebViewBootstrapper(path)
		require.ErrorContains(t, err, fmt.Sprintf("original file name %q", filepath.Base(path)), path)
		checked++
	}
	if checked == 0 {
		require.Empty(t, os.Getenv("CI"), "no Edge executable to check: CI must run the signature checks")
		t.Log("no Edge executable to check")
	}
	// The test binary isn't signed.
	self, err := os.Executable()
	require.NoError(t, err)
	_, err = openVerifiedWebViewBootstrapper(self)
	require.Error(t, err)

	nettest.Run(t)
	dir := t.TempDir()
	path, err := downloadWebViewBootstrapper(t.Context(), webViewHTTPClient(), webViewBootstrapperURL, dir)
	require.NoError(t, err)
	f, err := openVerifiedWebViewBootstrapper(path)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	file, err := os.ReadFile(path)
	require.NoError(t, err)
	file[len(file)/2]++
	changed := filepath.Join(dir, "changed.exe")
	require.NoError(t, os.WriteFile(changed, file, 0o600))
	_, err = openVerifiedWebViewBootstrapper(changed)
	require.ErrorIs(t, err, windows.Errno(windows.TRUST_E_BAD_DIGEST))
}

// TestHeldFileStillStarts checks that the handle held from the check until the start doesn't keep Windows from starting it.
func TestHeldFileStillStarts(t *testing.T) {
	self, err := os.Executable()
	require.NoError(t, err)
	exe := filepath.Join(t.TempDir(), "copy.exe")
	data, err := os.ReadFile(self)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(exe, data, 0o600))

	p, err := windows.UTF16PtrFromString(exe)
	require.NoError(t, err)
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL, 0)
	require.NoError(t, err)
	defer windows.CloseHandle(h) //nolint:errcheck

	require.NoError(t, exec.Command(exe, "-test.run=^$").Run())
	require.Error(t, os.WriteFile(exe, []byte("MZ"), 0o600), "nobody can change it while it's held")
}

// TestMicrosoftChainOtherRoot checks the root pin alone: a Microsoft Corporation leaf under any other root fails.
func TestMicrosoftChainOtherRoot(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	name := pkix.Name{CommonName: microsoftCorporation, Organization: []string{microsoftCorporation}}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      name,
		Issuer:       name,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)

	cert, err := windows.CertCreateCertificateContext(windows.X509_ASN_ENCODING|windows.PKCS_7_ASN_ENCODING, &der[0],
		uint32(len(der))) //nolint:gosec // G115: a test certificate's size
	require.NoError(t, err)
	defer windows.CertFreeCertificateContext(cert) //nolint:errcheck
	para := windows.CertChainPara{Size: uint32(unsafe.Sizeof(windows.CertChainPara{}))}
	var chain *windows.CertChainContext
	require.NoError(t, windows.CertGetCertificateChain(0, cert, nil, 0, &para, 0, 0, &chain))
	defer windows.CertFreeCertificateChain(chain)

	require.ErrorContains(t, microsoftChain(chain), "not Microsoft's root")
}
