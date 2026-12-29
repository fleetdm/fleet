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

// TestWebViewInstallWhileOneRuns checks what keeps two bootstrappers from running at once across fleetd restarts: the folder
// of one that still runs can't be removed, so a new attempt fails and leaves it alone.
func TestWebViewInstallWhileOneRuns(t *testing.T) {
	if os.Getenv("ZEROTOUCH_TEST_BOOTSTRAPPER") != "" {
		time.Sleep(time.Minute)
		return
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("the install refuses a folder that Administrators don't own, as one made without elevation")
	}
	root := t.TempDir()
	dir := filepath.Join(root, dirName, webViewDir)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	self, err := os.Executable()
	require.NoError(t, err)
	data, err := os.ReadFile(self)
	require.NoError(t, err)
	exe := filepath.Join(dir, webViewBootstrapper)
	require.NoError(t, os.WriteFile(exe, data, 0o600))
	cmd := exec.Command(exe, "-test.run=^TestWebViewInstallWhileOneRuns$")
	cmd.Env = append(os.Environ(), "ZEROTOUCH_TEST_BOOTSTRAPPER=1")
	require.NoError(t, cmd.Start())
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-exited })

	s := &WindowsSystem{RootDir: root}
	_, err = s.StartWebViewInstall()
	require.ErrorIs(t, err, windows.ERROR_ACCESS_DENIED)
	removeWebViewDir(filepath.Join(root, dirName))
	require.FileExists(t, exe)
	select {
	case <-exited:
		t.Fatal("the running bootstrapper was stopped")
	default:
	}

	require.NoError(t, cmd.Process.Kill())
	<-exited
	removeWebViewDir(filepath.Join(root, dirName))
	require.NoDirExists(t, dir, "a later fleetd start removes it")
}

// TestMicrosoftChainOtherRoot checks the root pin alone: a Microsoft Corporation leaf under any other root fails.
func TestMicrosoftChainOtherRoot(t *testing.T) {
	// A root this machine trusts, as one added for TLS inspection would be, with a "Microsoft Corporation" signer under it: the
	// chain is valid, and only the pin to Microsoft's root refuses it.
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	rootTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test Root"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
	require.NoError(t, err)
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: microsoftCorporation, Organization: []string{microsoftCorporation}},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, rootTmpl, &leafKey.PublicKey, rootKey)
	require.NoError(t, err)

	certContext := func(der []byte) *windows.CertContext {
		c, err := windows.CertCreateCertificateContext(windows.X509_ASN_ENCODING|windows.PKCS_7_ASN_ENCODING, &der[0],
			uint32(len(der))) //nolint:gosec // G115: a test certificate's size
		require.NoError(t, err)
		t.Cleanup(func() { windows.CertFreeCertificateContext(c) }) //nolint:errcheck
		return c
	}
	root, leaf := certContext(rootDER), certContext(leafDER)
	roots, err := windows.CertOpenStore(windows.CERT_STORE_PROV_MEMORY, 0, 0, 0, 0)
	require.NoError(t, err)
	t.Cleanup(func() { windows.CertCloseStore(roots, 0) }) //nolint:errcheck
	require.NoError(t, windows.CertAddCertificateContextToStore(roots, root, windows.CERT_STORE_ADD_ALWAYS, nil))

	// A chain engine that trusts only that root, so the test doesn't change the machine's trusted roots.
	config := certChainEngineConfig{ExclusiveRoot: roots}
	config.Size = uint32(unsafe.Sizeof(config))
	var engine windows.Handle
	ok, _, err := procCertCreateCertificateChainEngine.Call(
		uintptr(unsafe.Pointer(&config)), uintptr(unsafe.Pointer(&engine))) //nolint:gosec // G103: a Windows API call
	require.NotZero(t, ok, "create the chain engine: %v", err)
	t.Cleanup(func() { procCertFreeCertificateChainEngine.Call(uintptr(engine)) }) //nolint:errcheck
	para := windows.CertChainPara{Size: uint32(unsafe.Sizeof(windows.CertChainPara{}))}
	var chain *windows.CertChainContext
	require.NoError(t, windows.CertGetCertificateChain(engine, leaf, nil, roots, &para, 0, 0, &chain))
	t.Cleanup(func() { windows.CertFreeCertificateChain(chain) })

	status := windows.CertChainPolicyStatus{Size: uint32(unsafe.Sizeof(windows.CertChainPolicyStatus{}))}
	policy := windows.CertChainPolicyPara{Size: uint32(unsafe.Sizeof(windows.CertChainPolicyPara{}))}
	require.NoError(t, windows.CertVerifyCertificateChainPolicy(windows.CERT_CHAIN_POLICY_BASE, chain, &policy, &status))
	require.Zero(t, status.Error, "the test root is trusted")
	require.Len(t, chainElements(chain), 2)

	require.ErrorContains(t, microsoftChain(chain), `ends at "CN=Test Root", not Microsoft's root`)
}

var (
	modcrypt32                           = windows.NewLazySystemDLL("crypt32.dll")
	procCertCreateCertificateChainEngine = modcrypt32.NewProc("CertCreateCertificateChainEngine")
	procCertFreeCertificateChainEngine   = modcrypt32.NewProc("CertFreeCertificateChainEngine")
)

// certChainEngineConfig is CERT_CHAIN_ENGINE_CONFIG, which golang.org/x/sys/windows doesn't have.
type certChainEngineConfig struct {
	Size                      uint32
	RestrictedRoot            windows.Handle
	RestrictedTrust           windows.Handle
	RestrictedOther           windows.Handle
	AdditionalStoreCount      uint32
	AdditionalStores          *windows.Handle
	Flags                     uint32
	URLRetrievalTimeout       uint32
	MaximumCachedCertificates uint32
	CycleDetectionModulus     uint32
	ExclusiveRoot             windows.Handle
	ExclusiveTrustedPeople    windows.Handle
	ExclusiveFlags            uint32
}
