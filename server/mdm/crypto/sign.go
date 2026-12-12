package mdmcrypto

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/asn1"
	"fmt"
	"sync/atomic"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/assets"
	"github.com/micromdm/micromdm/pkg/crypto/profileutil"
	"github.com/smallstep/pkcs7"
)

// profileSigningCA, when set, signs configuration profiles instead of the Apple MDM CA stored in the database. It's set once at server startup via SetProfileSigningCA, from the mdm.apple_profile_signer configuration (or mdm.apple_ca_signer when that's unset).
var profileSigningCA atomic.Pointer[StaticCA]

// SetProfileSigningCA configures the CA that signs configuration profiles. A nil CA signs profiles with the Apple MDM CA stored in the database, which is the default. Called once at server startup.
func SetProfileSigningCA(ca *StaticCA) {
	profileSigningCA.Store(ca)
}

// tbCleanup is the subset of testing.TB that SetProfileSigningCAForTest needs, kept as a local interface so the testing package stays out of this file's production import graph.
type tbCleanup interface {
	Cleanup(func())
}

// SetProfileSigningCAForTest sets the profile signing CA for the duration of a test, restoring the previous value on cleanup.
func SetProfileSigningCAForTest(t tbCleanup, ca *StaticCA) {
	prev := profileSigningCA.Swap(ca)
	t.Cleanup(func() {
		profileSigningCA.Store(prev)
	})
}

// Sign signs an enrollment profile using a certificate from the datastore, or with the profile signing CA if one is configured (see SetProfileSigningCA).
func Sign(ctx context.Context, profile []byte, ds fleet.MDMAssetRetriever) ([]byte, error) {
	if ca := profileSigningCA.Load(); ca != nil {
		signed, err := SignWithSigner(profile, ca.cert, ca.signer)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "signing profile with the configured profile signer")
		}
		return signed, nil
	}

	cert, err := assets.CAKeyPair(ctx, ds)
	if err != nil {
		return nil, err
	}
	signed, err := profileutil.Sign(cert.PrivateKey, cert.Leaf, profile)
	if err != nil {
		return nil, fmt.Errorf("signing profile with the specified key: %w", err)
	}

	return signed, nil
}

// SignWithSigner returns profile as CMS signed data, signed with signer, whose certificate is cert. Unlike the SHA-1 digest used for the CA stored in the database, the digest is picked to suit the key (SHA-256 for RSA and P-256, SHA-384 for P-384, SHA-512 for P-521), because KMS only signs with SHA-2 and only pairs each curve with its own hash.
func SignWithSigner(profile []byte, cert *x509.Certificate, signer crypto.Signer) ([]byte, error) {
	sd, err := pkcs7.NewSignedData(profile)
	if err != nil {
		return nil, fmt.Errorf("create signed data for profile: %w", err)
	}
	sd.SetDigestAlgorithm(profileDigestAlgorithm(signer.Public()))
	if err := sd.AddSigner(cert, signer, pkcs7.SignerInfoConfig{}); err != nil {
		return nil, fmt.Errorf("add signer to profile signed data: %w", err)
	}
	signed, err := sd.Finish()
	if err != nil {
		return nil, fmt.Errorf("complete profile signing: %w", err)
	}
	return signed, nil
}

func profileDigestAlgorithm(pub crypto.PublicKey) asn1.ObjectIdentifier {
	if k, ok := pub.(*ecdsa.PublicKey); ok {
		switch k.Curve {
		case elliptic.P384():
			return pkcs7.OIDDigestAlgorithmSHA384
		case elliptic.P521():
			return pkcs7.OIDDigestAlgorithmSHA512
		}
	}
	return pkcs7.OIDDigestAlgorithmSHA256
}
