package envelope_test

import (
	"bytes"
	"crypto"
	"crypto/cipher"
	"crypto/des"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"math/big"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/mdm/mdmtest"
	"github.com/fleetdm/fleet/v4/server/mdm/scep/depot"
	"github.com/fleetdm/fleet/v4/server/mdm/scep/enrollment"
	"github.com/fleetdm/fleet/v4/server/mdm/scep/envelope"
	"github.com/smallstep/pkcs7"
	"github.com/smallstep/scep"
	"github.com/stretchr/testify/require"
)

func TestDecrypt(t *testing.T) {
	caCert, caKey, err := depot.NewSCEPCACertKey()
	require.NoError(t, err)
	r := newRequester(t)

	for name, alg := range map[string]int{
		"DES-CBC":     pkcs7.EncryptionAlgorithmDESCBC,
		"AES-128-CBC": pkcs7.EncryptionAlgorithmAES128CBC,
		"AES-256-CBC": pkcs7.EncryptionAlgorithmAES256CBC,
		"AES-128-GCM": pkcs7.EncryptionAlgorithmAES128GCM,
		"AES-256-GCM": pkcs7.EncryptionAlgorithmAES256GCM,
	} {
		t.Run(name, func(t *testing.T) {
			setPKCS7Algorithms(t, alg, pkcs7.OIDEncryptionAlgorithmRSA)
			msg := r.pkcsReq(t, caCert, nil)
			require.NoError(t, envelope.Decrypt(msg, caCert, caKey))
			require.Equal(t, r.csr.Raw, msg.CSRReqMessage.CSR.Raw)
		})
	}

	t.Run("DES-EDE3-CBC", func(t *testing.T) {
		setPKCS7Algorithms(t, pkcs7.EncryptionAlgorithmDESCBC, pkcs7.OIDEncryptionAlgorithmRSA)
		msg := r.pkcsReq(t, caCert, func(ed *envelopedData) {
			key, iv := randomBytes(t, 24), randomBytes(t, des.BlockSize)
			block, err := des.NewTripleDESCipher(key)
			require.NoError(t, err)
			content := padDES(r.csr.Raw)
			cipher.NewCBCEncrypter(block, iv).CryptBlocks(content, content)

			ed.EncryptedContentInfo.ContentEncryptionAlgorithm = pkix.AlgorithmIdentifier{
				Algorithm:  asn1.ObjectIdentifier{1, 2, 840, 113549, 3, 7},
				Parameters: asn1.RawValue{Tag: asn1.TagOctetString, Bytes: iv},
			}
			ed.EncryptedContentInfo.EncryptedContent = asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, Bytes: content}
			ed.RecipientInfos[0].EncryptedKey = wrapPKCS1v15(t, caCert, key)
		})
		require.NoError(t, envelope.Decrypt(msg, caCert, caKey))
		require.Equal(t, r.csr.Raw, msg.CSRReqMessage.CSR.Raw)
	})

	t.Run("RSAES-OAEP", func(t *testing.T) {
		setPKCS7Algorithms(t, pkcs7.EncryptionAlgorithmAES128CBC, pkcs7.OIDEncryptionAlgorithmRSAESOAEP)
		msg := r.pkcsReq(t, caCert, nil)
		require.NoError(t, envelope.Decrypt(msg, caCert, caKey))
		require.Equal(t, r.csr.Raw, msg.CSRReqMessage.CSR.Raw)
	})
}

func TestDecryptUndecryptable(t *testing.T) {
	caCert, caKey, err := depot.NewSCEPCACertKey()
	require.NoError(t, err)
	req, err := mdmtest.NewPKCSReqUndecryptableBy(caCert)
	require.NoError(t, err)
	msg, err := scep.ParsePKIMessage(req.Raw)
	require.NoError(t, err)

	require.ErrorIs(t, msg.DecryptPKIEnvelope(caCert, caKey), rsa.ErrDecryption)
	err = envelope.Decrypt(msg, caCert, caKey)
	require.Error(t, err)
	require.NotErrorIs(t, err, rsa.ErrDecryption)
}

func TestDecryptWrongContentKey(t *testing.T) {
	caCert, caKey, err := depot.NewSCEPCACertKey()
	require.NoError(t, err)
	r := newRequester(t)
	pub := caCert.PublicKey.(*rsa.PublicKey)

	for _, tc := range []struct {
		name string
		alg  asn1.ObjectIdentifier
		wrap func(t *testing.T, key []byte) []byte
	}{
		{"PKCS #1 v1.5", pkcs7.OIDEncryptionAlgorithmRSA, func(t *testing.T, key []byte) []byte { return wrapPKCS1v15(t, caCert, key) }},
		{"RSAES-OAEP", pkcs7.OIDEncryptionAlgorithmRSAESOAEP, func(t *testing.T, key []byte) []byte {
			wrapped, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, pub, key, nil)
			require.NoError(t, err)
			return wrapped
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// GCM fails the same way for any wrong key, so the errors can be compared.
			setPKCS7Algorithms(t, pkcs7.EncryptionAlgorithmAES128GCM, tc.alg)
			var errs []string
			for _, wrapped := range [][]byte{
				tc.wrap(t, randomBytes(t, 16)),
				tc.wrap(t, randomBytes(t, 24)),
				randomBelow(t, pub.N),
			} {
				msg := r.pkcsReq(t, caCert, func(ed *envelopedData) { ed.RecipientInfos[0].EncryptedKey = wrapped })
				err := envelope.Decrypt(msg, caCert, caKey)
				require.Error(t, err)
				require.NotErrorIs(t, err, rsa.ErrDecryption)
				errs = append(errs, err.Error())
			}
			require.Equal(t, []string{errs[0], errs[0], errs[0]}, errs)
		})
	}
}

func TestDecryptPartialBlock(t *testing.T) {
	caCert, caKey, err := depot.NewSCEPCACertKey()
	require.NoError(t, err)
	r := newRequester(t)
	setPKCS7Algorithms(t, pkcs7.EncryptionAlgorithmAES128CBC, pkcs7.OIDEncryptionAlgorithmRSA)

	wraps := [][]byte{
		nil,
		wrapPKCS1v15(t, caCert, randomBytes(t, 16)),
		randomBelow(t, caCert.PublicKey.(*rsa.PublicKey).N),
	}
	errs := make([]string, 0, len(wraps))
	for _, wrapped := range wraps {
		msg := r.pkcsReq(t, caCert, func(ed *envelopedData) {
			content := ed.EncryptedContentInfo.EncryptedContent.Bytes
			ed.EncryptedContentInfo.EncryptedContent = asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, Bytes: content[:len(content)-1]}
			if wrapped != nil {
				ed.RecipientInfos[0].EncryptedKey = wrapped
			}
		})
		var err error
		require.NotPanics(t, func() { err = envelope.Decrypt(msg, caCert, caKey) })
		require.Error(t, err)
		errs = append(errs, err.Error())
	}
	require.Equal(t, []string{errs[0], errs[0], errs[0]}, errs)
}

func TestDecryptUnsupportedCipher(t *testing.T) {
	caCert, caKey, err := depot.NewSCEPCACertKey()
	require.NoError(t, err)
	r := newRequester(t)
	setPKCS7Algorithms(t, pkcs7.EncryptionAlgorithmAES128CBC, pkcs7.OIDEncryptionAlgorithmRSA)

	msg := r.pkcsReq(t, caCert, func(ed *envelopedData) {
		ed.EncryptedContentInfo.ContentEncryptionAlgorithm.Algorithm = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 22} // AES-192-CBC
	})
	require.ErrorContains(t, envelope.Decrypt(msg, caCert, caKey), "unsupported content cipher")
}

type issuerAndSerial struct {
	IssuerName   asn1.RawValue
	SerialNumber *big.Int
}

type recipientInfo struct {
	Version                int
	IssuerAndSerialNumber  issuerAndSerial
	KeyEncryptionAlgorithm pkix.AlgorithmIdentifier
	EncryptedKey           []byte
}

type encryptedContentInfo struct {
	ContentType                asn1.ObjectIdentifier
	ContentEncryptionAlgorithm pkix.AlgorithmIdentifier
	EncryptedContent           asn1.RawValue `asn1:"tag:0,optional"`
}

type envelopedData struct {
	Version              int
	RecipientInfos       []recipientInfo `asn1:"set"`
	EncryptedContentInfo encryptedContentInfo
}

type contentInfo struct {
	ContentType asn1.ObjectIdentifier
	Content     asn1.RawValue `asn1:"explicit,optional,tag:0"`
}

type requester struct {
	key  *rsa.PrivateKey
	cert *x509.Certificate
	csr  *x509.CertificateRequest
}

func newRequester(t *testing.T) requester {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	subject := pkix.Name{CommonName: "device"}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: subject}, key)
	require.NoError(t, err)
	csr, err := x509.ParseCertificateRequest(der)
	require.NoError(t, err)
	cert, err := enrollment.NewSignerCert(key, subject)
	require.NoError(t, err)
	return requester{key: key, cert: cert, csr: csr}
}

// pkcsReq encrypts the requester's CSR for caCert with the current pkcs7 algorithms, applies edit to the envelope,
// and signs the result as a PKCSReq.
func (r requester) pkcsReq(t *testing.T, caCert *x509.Certificate, edit func(*envelopedData)) *scep.PKIMessage {
	t.Helper()
	der, err := pkcs7.Encrypt(r.csr.Raw, []*x509.Certificate{caCert})
	require.NoError(t, err)
	if edit != nil {
		var ci contentInfo
		_, err = asn1.Unmarshal(der, &ci)
		require.NoError(t, err)
		var ed envelopedData
		_, err = asn1.Unmarshal(ci.Content.Bytes, &ed)
		require.NoError(t, err)
		edit(&ed)
		inner, err := asn1.Marshal(ed)
		require.NoError(t, err)
		ci.Content = asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: inner}
		der, err = asn1.Marshal(ci)
		require.NoError(t, err)
	}

	sd, err := pkcs7.NewSignedData(der)
	require.NoError(t, err)
	scepOID := func(n int) asn1.ObjectIdentifier { return asn1.ObjectIdentifier{2, 16, 840, 1, 113733, 1, 9, n} }
	require.NoError(t, sd.AddSigner(r.cert, r.key, pkcs7.SignerInfoConfig{ExtraSignedAttributes: []pkcs7.Attribute{
		{Type: scepOID(7), Value: "transaction"},
		{Type: scepOID(2), Value: scep.PKCSReq},
		{Type: scepOID(5), Value: randomBytes(t, 16)},
	}}))
	raw, err := sd.Finish()
	require.NoError(t, err)
	msg, err := scep.ParsePKIMessage(raw)
	require.NoError(t, err)
	return msg
}

func setPKCS7Algorithms(t *testing.T, content int, keyTransport asn1.ObjectIdentifier) {
	t.Helper()
	prevContent, prevKeyTransport, prevHash := pkcs7.ContentEncryptionAlgorithm, pkcs7.KeyEncryptionAlgorithm, pkcs7.KeyEncryptionHash
	t.Cleanup(func() {
		pkcs7.ContentEncryptionAlgorithm, pkcs7.KeyEncryptionAlgorithm, pkcs7.KeyEncryptionHash = prevContent, prevKeyTransport, prevHash
	})
	pkcs7.ContentEncryptionAlgorithm, pkcs7.KeyEncryptionAlgorithm, pkcs7.KeyEncryptionHash = content, keyTransport, crypto.SHA256
}

func wrapPKCS1v15(t *testing.T, recipient *x509.Certificate, key []byte) []byte {
	t.Helper()
	wrapped, err := rsa.EncryptPKCS1v15(rand.Reader, recipient.PublicKey.(*rsa.PublicKey), key) //nolint:staticcheck // SCEP clients wrap content keys with PKCS #1 v1.5.
	require.NoError(t, err)
	return wrapped
}

func randomBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	_, err := rand.Read(b)
	require.NoError(t, err)
	return b
}

func randomBelow(t *testing.T, n *big.Int) []byte {
	t.Helper()
	v, err := rand.Int(rand.Reader, n)
	require.NoError(t, err)
	return v.FillBytes(make([]byte, (n.BitLen()+7)/8))
}

func padDES(b []byte) []byte {
	n := des.BlockSize - len(b)%des.BlockSize
	return append(bytes.Clone(b), bytes.Repeat([]byte{byte(n)}, n)...) //nolint:gosec // n is between 1 and des.BlockSize.
}
