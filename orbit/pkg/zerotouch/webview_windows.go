//go:build windows

//nolint:gosec // G103: unsafe required for Windows API calls.
package zerotouch

import (
	"bytes"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"unsafe"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"golang.org/x/sys/windows"
)

// webViewBootstrapperName is the original file name in the bootstrapper's version information, which the signature covers.
const webViewBootstrapperName = "MicrosoftEdgeUpdateSetup.exe"

// webViewBootstrapperURL is Microsoft's link to the WebView2 Runtime bootstrapper, which Microsoft documents for downloading
// it at install time.
const webViewBootstrapperURL = "https://go.microsoft.com/fwlink/?linkid=2124703"

// microsoftApplicationRootFlag makes CERT_CHAIN_POLICY_MICROSOFT_ROOT check for Microsoft Root Certificate Authority 2011,
// which Microsoft's code signing chains end at, instead of Microsoft's other roots.
const microsoftApplicationRootFlag = 0x00020000 // MICROSOFT_ROOT_CERT_CHAIN_POLICY_CHECK_APPLICATION_ROOT_FLAG

var (
	modwintrust                        = windows.NewLazySystemDLL("wintrust.dll")
	procWTHelperProvDataFromStateData  = modwintrust.NewProc("WTHelperProvDataFromStateData")
	procWTHelperGetProvSignerFromChain = modwintrust.NewProc("WTHelperGetProvSignerFromChain")
)

// cryptProviderSgnr is wintrust.h's CRYPT_PROVIDER_SGNR.
type cryptProviderSgnr struct {
	Size              uint32
	VerifyAsOf        windows.Filetime
	CertChainLen      uint32
	CertChain         uintptr
	SignerType        uint32
	Signer            uintptr
	Error             uint32
	CounterSignersLen uint32
	CounterSigners    uintptr
	ChainContext      *windows.CertChainContext
}

// webViewHTTPClient follows redirects only to HTTPS addresses. The download's context bounds it. It uses the system's roots,
// not the ones fleetd may be given for Fleet, and the proxy from the environment like fleetd's other requests.
func webViewHTTPClient() *http.Client {
	client := fleethttp.NewClient(fleethttp.WithNoTimeout(), fleethttp.WithoutOTEL())
	client.CheckRedirect = httpsRedirectsOnly
	return client
}

// openVerifiedWebViewBootstrapper opens path so nobody can change it, and checks that Windows trusts its Authenticode
// signature, then that the signer is Microsoft Corporation and its chain ends at Microsoft's root, so a root added to this
// machine can't pass. Both checks read the signer chain WinVerifyTrust verified. Last, the original file name keeps other
// Microsoft programs out. The caller keeps the file open until the bootstrapper started. No revocation check: the file comes
// from Microsoft over HTTPS, and egress filters may block the revocation servers.
func openVerifiedWebViewBootstrapper(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	if err := verifyWebViewBootstrapper(h, p); err != nil {
		f.Close()
		return nil, err
	}
	name, err := originalFilename(path)
	if err == nil && !strings.EqualFold(name, webViewBootstrapperName) {
		err = fmt.Errorf("original file name %q, not %s", name, webViewBootstrapperName)
	}
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("version information: %w", err)
	}
	return f, nil
}

func originalFilename(path string) (string, error) {
	size, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil {
		return "", err
	}
	buf := make([]byte, size)
	block := unsafe.Pointer(&buf[0])
	if err := windows.GetFileVersionInfo(path, 0, size, block); err != nil {
		return "", err
	}
	var translations unsafe.Pointer
	var n uint32
	if err := windows.VerQueryValue(block, `\VarFileInfo\Translation`, unsafe.Pointer(&translations), &n); err != nil {
		return "", err
	}
	for _, t := range unsafe.Slice((*[2]uint16)(translations), n/4) {
		var value *uint16
		var length uint32
		sub := fmt.Sprintf(`\StringFileInfo\%04x%04x\OriginalFilename`, t[0], t[1])
		if windows.VerQueryValue(block, sub, unsafe.Pointer(&value), &length) == nil && value != nil {
			return windows.UTF16PtrToString(value), nil
		}
	}
	return "", errors.New("no original file name")
}

func verifyWebViewBootstrapper(file windows.Handle, path *uint16) error {
	data := &windows.WinTrustData{
		Size:             uint32(unsafe.Sizeof(windows.WinTrustData{})),
		UIChoice:         windows.WTD_UI_NONE,
		RevocationChecks: windows.WTD_REVOKE_NONE,
		UnionChoice:      windows.WTD_CHOICE_FILE,
		StateAction:      windows.WTD_STATEACTION_VERIFY,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&windows.WinTrustFileInfo{
			Size:     uint32(unsafe.Sizeof(windows.WinTrustFileInfo{})),
			FilePath: path,
			File:     file,
		}),
	}
	verifyErr := windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, data)
	// The signer chain belongs to the state data, so it's checked before the state is closed.
	defer func() {
		data.StateAction = windows.WTD_STATEACTION_CLOSE
		windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, data) //nolint:errcheck
	}()
	if verifyErr != nil {
		return fmt.Errorf("signature: %w", verifyErr)
	}
	chain, err := verifiedSignerChain(data.StateData)
	if err != nil {
		return err
	}
	return microsoftChain(chain)
}

func verifiedSignerChain(state windows.Handle) (*windows.CertChainContext, error) {
	// Call panics on a missing function.
	for _, p := range []*windows.LazyProc{procWTHelperProvDataFromStateData, procWTHelperGetProvSignerFromChain} {
		if err := p.Find(); err != nil {
			return nil, err
		}
	}
	provData, _, _ := procWTHelperProvDataFromStateData.Call(uintptr(state))
	if provData == 0 {
		return nil, errors.New("WinVerifyTrust returned no provider data")
	}
	signer, _, _ := procWTHelperGetProvSignerFromChain.Call(provData, 0, 0, 0)
	if signer == 0 {
		return nil, errors.New("WinVerifyTrust returned no signer")
	}
	// wintrust.dll's memory, which Go's garbage collector doesn't move; read through the variable so vet sees no uintptr cast.
	s := *(**cryptProviderSgnr)(unsafe.Pointer(&signer))
	if uintptr(s.Size) < unsafe.Offsetof(s.ChainContext)+unsafe.Sizeof(s.ChainContext) || s.ChainContext == nil {
		return nil, errors.New("WinVerifyTrust returned no signer chain")
	}
	return s.ChainContext, nil
}

// microsoftChain checks that chain's leaf is Microsoft Corporation and that the chain ends at Microsoft Root Certificate
// Authority 2011.
func microsoftChain(chain *windows.CertChainContext) error {
	elements := chainElements(chain)
	if len(elements) == 0 {
		return errors.New("empty signer chain")
	}
	leaf, err := parseCertContext(elements[0])
	if err != nil {
		return fmt.Errorf("parse the signer's certificate: %w", err)
	}
	if !microsoftSigner(leaf) {
		return fmt.Errorf("signed by %q, not %s", leaf.Subject, microsoftCorporation)
	}
	policy := windows.CertChainPolicyPara{
		Size:  uint32(unsafe.Sizeof(windows.CertChainPolicyPara{})),
		Flags: microsoftApplicationRootFlag,
	}
	status := windows.CertChainPolicyStatus{Size: uint32(unsafe.Sizeof(windows.CertChainPolicyStatus{}))}
	err = windows.CertVerifyCertificateChainPolicy(windows.CERT_CHAIN_POLICY_MICROSOFT_ROOT, chain, &policy, &status)
	if err == nil && status.Error != 0 {
		err = windows.Errno(status.Error)
	}
	if err != nil {
		var root string
		if c, perr := parseCertContext(elements[len(elements)-1]); perr == nil {
			root = c.Subject.String()
		}
		return fmt.Errorf("the signer's chain ends at %q, not Microsoft's root: %w", root, err)
	}
	return nil
}

// chainElements returns the first simple chain's certificates, leaf first.
func chainElements(chain *windows.CertChainContext) []*windows.CertContext {
	if chain == nil || chain.ChainCount == 0 || chain.Chains == nil {
		return nil
	}
	simple := unsafe.Slice(chain.Chains, chain.ChainCount)[0]
	if simple == nil || simple.NumElements == 0 || simple.Elements == nil {
		return nil
	}
	var certs []*windows.CertContext
	for _, e := range unsafe.Slice(simple.Elements, simple.NumElements) {
		if e == nil || e.CertContext == nil {
			return nil
		}
		certs = append(certs, e.CertContext)
	}
	return certs
}

func parseCertContext(c *windows.CertContext) (*x509.Certificate, error) {
	return x509.ParseCertificate(bytes.Clone(unsafe.Slice(c.EncodedCert, c.Length)))
}
