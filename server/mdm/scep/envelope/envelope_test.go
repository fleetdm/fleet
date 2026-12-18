package envelope_test

import (
	"bytes"
	"crypto"
	"crypto/cipher"
	"crypto/des" //nolint:gosec // SCEP clients may encrypt with DES-EDE3-CBC.
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"math/big"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/mdm/mdmtest"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/cryptoutil"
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
			block, err := des.NewTripleDESCipher(key) //nolint:gosec // SCEP clients may encrypt with DES-EDE3-CBC.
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

	require.ErrorAs(t, msg.DecryptPKIEnvelope(caCert, caKey), new(*scep.PKIEnvelopeError))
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

func TestDecryptRepeatedRequest(t *testing.T) {
	caCert, caKey, err := depot.NewSCEPCACertKey()
	require.NoError(t, err)
	r := newRequester(t)
	pub := caCert.PublicKey.(*rsa.PublicKey)
	wrapOAEP := func(key []byte) []byte {
		wrapped, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, pub, key, nil)
		require.NoError(t, err)
		return wrapped
	}

	for _, tc := range []struct {
		name         string
		keyTransport asn1.ObjectIdentifier
		wrapped      []byte
	}{
		{"PKCS #1 v1.5, not a wrapped key", pkcs7.OIDEncryptionAlgorithmRSA, randomBelow(t, pub.N)},
		{"PKCS #1 v1.5, key of another length", pkcs7.OIDEncryptionAlgorithmRSA, wrapPKCS1v15(t, caCert, randomBytes(t, 16))},
		{"RSAES-OAEP, not a wrapped key", pkcs7.OIDEncryptionAlgorithmRSAESOAEP, randomBelow(t, pub.N)},
		{"RSAES-OAEP, key of another length", pkcs7.OIDEncryptionAlgorithmRSAESOAEP, wrapOAEP(randomBytes(t, 16))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setPKCS7Algorithms(t, pkcs7.EncryptionAlgorithmDESCBC, tc.keyTransport)
			// Two blocks of DES-CBC content fail in several ways, depending on the key that decrypts them.
			raw := r.sign(t, r.envelope(t, caCert, func(ed *envelopedData) {
				ed.EncryptedContentInfo.EncryptedContent = asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, Bytes: randomBytes(t, 16)}
				ed.RecipientInfos[0].EncryptedKey = tc.wrapped
			}))
			first := envelope.Decrypt(parsePKIMessage(t, raw), caCert, caKey)
			require.Error(t, first)
			for range 100 {
				require.EqualError(t, envelope.Decrypt(parsePKIMessage(t, raw), caCert, caKey), first.Error())
			}
		})
	}
}

func TestDecryptCertRep(t *testing.T) {
	caCert, caKey, err := depot.NewSCEPCACertKey()
	require.NoError(t, err)
	r := newRequester(t)
	setPKCS7Algorithms(t, pkcs7.EncryptionAlgorithmAES128CBC, pkcs7.OIDEncryptionAlgorithmRSA)

	certs, err := pkcs7.DegenerateCertificate(r.cert.Raw)
	require.NoError(t, err)
	env, err := pkcs7.Encrypt(certs, []*x509.Certificate{caCert})
	require.NoError(t, err)
	raw := r.signAs(t, env, scep.CertRep,
		pkcs7.Attribute{Type: scepOID(3), Value: scep.SUCCESS},
		pkcs7.Attribute{Type: scepOID(6), Value: randomBytes(t, 16)},
	)

	require.NoError(t, parsePKIMessage(t, raw).DecryptPKIEnvelope(caCert, caKey))
	require.EqualError(t, envelope.Decrypt(parsePKIMessage(t, raw), caCert, caKey), "PKI message is not a certificate request")
}

func TestDecryptBER(t *testing.T) {
	caCert, caKey, err := depot.NewSCEPCACertKey()
	require.NoError(t, err)
	r := newRequester(t)
	setPKCS7Algorithms(t, pkcs7.EncryptionAlgorithmAES128CBC, pkcs7.OIDEncryptionAlgorithmRSA)
	cipherOID, err := asn1.Marshal(pkcs7.OIDEncryptionAlgorithmAES128CBC)
	require.NoError(t, err)

	env := r.envelope(t, caCert, nil)
	for name, raw := range map[string][]byte{
		"BER envelope":                    r.sign(t, toBER(t, env, nil)),
		"content split inside the cipher": toBER(t, r.sign(t, env), cipherOID),
	} {
		t.Run(name, func(t *testing.T) {
			require.False(t, bytes.Contains(raw, cipherOID))
			msg := parsePKIMessage(t, raw)
			require.NoError(t, envelope.Decrypt(msg, caCert, caKey))
			require.Equal(t, r.csr.Raw, msg.CSRReqMessage.CSR.Raw)
		})
	}
}

func TestDecryptEnvelopeStructure(t *testing.T) {
	caCert, caKey, err := depot.NewSCEPCACertKey()
	require.NoError(t, err)
	r := newRequester(t)
	setPKCS7Algorithms(t, pkcs7.EncryptionAlgorithmAES128CBC, pkcs7.OIDEncryptionAlgorithmRSA)
	env := r.envelope(t, caCert, nil)

	nested := append(bytes.Repeat([]byte{0x30, 0x80}, cryptoutil.MaxBERDepth+1), 0x02, 0x01, 0x01)
	nested = append(nested, bytes.Repeat([]byte{0x00, 0x00}, cryptoutil.MaxBERDepth+1)...)
	repeated := append([]byte{0x30, 0x80}, bytes.Repeat([]byte{0x02, 0x01, 0x00}, 1000)...)
	repeated = append(repeated, 0x00, 0x00)

	msg := parsePKIMessage(t, r.sign(t, appendToSequence(t, env, nil)))
	require.NoError(t, envelope.Decrypt(msg, caCert, caKey))
	require.Equal(t, r.csr.Raw, msg.CSRReqMessage.CSR.Raw)

	msg = parsePKIMessage(t, r.sign(t, appendToSequence(t, env, nested)))
	require.ErrorIs(t, envelope.Decrypt(msg, caCert, caKey), cryptoutil.ErrBERTooDeep)

	msg = parsePKIMessage(t, r.sign(t, appendToSequence(t, env, repeated)))
	require.ErrorIs(t, envelope.Decrypt(msg, caCert, caKey), cryptoutil.ErrBERTooWide)
}

func TestDecryptCASerialNumber(t *testing.T) {
	caCert, caKey, err := depot.NewSCEPCACertKey()
	require.NoError(t, err)
	template := *caCert
	// The serial number's encoding contains an encoded DES-CBC object identifier.
	template.SerialNumber = new(big.Int).SetBytes([]byte{0x01, 0x06, 0x05, 0x2b, 0x0e, 0x03, 0x02, 0x07})
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, caKey.Public(), caKey)
	require.NoError(t, err)
	caCert, err = x509.ParseCertificate(der)
	require.NoError(t, err)
	r := newRequester(t)

	for name, keyTransport := range map[string]asn1.ObjectIdentifier{
		"PKCS #1 v1.5": pkcs7.OIDEncryptionAlgorithmRSA,
		"RSAES-OAEP":   pkcs7.OIDEncryptionAlgorithmRSAESOAEP,
	} {
		t.Run(name, func(t *testing.T) {
			setPKCS7Algorithms(t, pkcs7.EncryptionAlgorithmAES128CBC, keyTransport)
			msg := r.pkcsReq(t, caCert, nil)
			require.NoError(t, envelope.Decrypt(msg, caCert, caKey))
			require.Equal(t, r.csr.Raw, msg.CSRReqMessage.CSR.Raw)
		})
	}
}

func TestDecryptLargeCSRKey(t *testing.T) {
	caCert, caKey, err := depot.NewSCEPCACertKey()
	require.NoError(t, err)
	r := newRequester(t)
	n := new(big.Int).Lsh(big.NewInt(1), cryptoutil.MaxRSAKeyBits)
	r.csr = withPublicKey(t, r.csr, &rsa.PublicKey{N: n.Add(n, big.NewInt(1)), E: 65537})
	msg := r.pkcsReq(t, caCert, nil)

	err = envelope.Decrypt(msg, caCert, caKey)
	require.ErrorContains(t, err, "larger than supported")
	require.NotErrorAs(t, err, new(*scep.PKIEnvelopeError))
	require.Nil(t, msg.CSRReqMessage)
}

func TestDecryptInvalidCSRSignature(t *testing.T) {
	caCert, caKey, err := depot.NewSCEPCACertKey()
	require.NoError(t, err)
	r := newRequester(t)
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	r.csr = withPublicKey(t, r.csr, otherKey.Public())

	err = envelope.Decrypt(r.pkcsReq(t, caCert, nil), caCert, caKey)
	require.ErrorAs(t, err, new(*scep.PKIEnvelopeError))
	require.ErrorContains(t, err, "invalid CSR signature")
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
	return parsePKIMessage(t, r.sign(t, r.envelope(t, caCert, edit)))
}

func (r requester) envelope(t *testing.T, caCert *x509.Certificate, edit func(*envelopedData)) []byte {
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
	return der
}

func (r requester) sign(t *testing.T, envelope []byte) []byte {
	t.Helper()
	return r.signAs(t, envelope, scep.PKCSReq)
}

func (r requester) signAs(t *testing.T, envelope []byte, messageType scep.MessageType, attributes ...pkcs7.Attribute) []byte {
	t.Helper()
	sd, err := pkcs7.NewSignedData(envelope)
	require.NoError(t, err)
	require.NoError(t, sd.AddSigner(r.cert, r.key, pkcs7.SignerInfoConfig{ExtraSignedAttributes: append([]pkcs7.Attribute{
		{Type: scepOID(7), Value: "transaction"},
		{Type: scepOID(2), Value: messageType},
		{Type: scepOID(5), Value: randomBytes(t, 16)},
	}, attributes...)}))
	raw, err := sd.Finish()
	require.NoError(t, err)
	return raw
}

// withPublicKey returns csr with its public key replaced by pub and its signature left as it is.
func withPublicKey(t *testing.T, csr *x509.CertificateRequest, pub crypto.PublicKey) *x509.CertificateRequest {
	t.Helper()
	var req struct {
		Info struct {
			Version    int
			Subject    asn1.RawValue
			PublicKey  asn1.RawValue
			Attributes asn1.RawValue
		}
		SignatureAlgorithm asn1.RawValue
		Signature          asn1.RawValue
	}
	_, err := asn1.Unmarshal(csr.Raw, &req)
	require.NoError(t, err)
	spki, err := x509.MarshalPKIXPublicKey(pub)
	require.NoError(t, err)
	req.Info.PublicKey = asn1.RawValue{FullBytes: spki}
	der, err := asn1.Marshal(req)
	require.NoError(t, err)
	modified, err := x509.ParseCertificateRequest(der)
	require.NoError(t, err)
	return modified
}

// scepOID returns the object identifier of a SCEP attribute: 2 messageType, 3 pkiStatus, 5 senderNonce,
// 6 recipientNonce, 7 transactionID.
func scepOID(n int) asn1.ObjectIdentifier {
	return asn1.ObjectIdentifier{2, 16, 840, 1, 113733, 1, 9, n}
}

func parsePKIMessage(t *testing.T, raw []byte) *scep.PKIMessage {
	t.Helper()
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

// appendToSequence re-encodes the DER SEQUENCE seq with an indefinite length and element appended to its contents.
func appendToSequence(t *testing.T, seq, element []byte) []byte {
	t.Helper()
	var raw asn1.RawValue
	rest, err := asn1.Unmarshal(seq, &raw)
	require.NoError(t, err)
	require.Empty(t, rest)
	out := append([]byte{0x30, 0x80}, raw.Bytes...)
	out = append(out, element...)
	return append(out, 0x00, 0x00)
}

// toBER re-encodes a DER element with indefinite lengths for constructed elements and long-form lengths for object
// identifiers. An OCTET STRING that contains split is encoded as two segments, divided inside split.
func toBER(t *testing.T, der, split []byte) []byte {
	t.Helper()
	var v asn1.RawValue
	rest, err := asn1.Unmarshal(der, &v)
	require.NoError(t, err)
	require.Empty(t, rest)

	universal := v.Class == asn1.ClassUniversal
	switch {
	case v.IsCompound:
		out := []byte{v.FullBytes[0], 0x80}
		for children := v.Bytes; len(children) > 0; {
			var child asn1.RawValue
			children, err = asn1.Unmarshal(children, &child)
			require.NoError(t, err)
			out = append(out, toBER(t, child.FullBytes, split)...)
		}
		return append(out, 0, 0)
	case universal && v.Tag == asn1.TagOID:
		require.Less(t, len(v.Bytes), 0x80)
		return append([]byte{v.FullBytes[0], 0x81}, v.FullBytes[1:]...)
	case universal && v.Tag == asn1.TagOctetString && split != nil && bytes.Contains(v.Bytes, split):
		i := bytes.Index(v.Bytes, split) + len(split)/2
		out := []byte{0x24, 0x80}
		for _, segment := range [][]byte{v.Bytes[:i], v.Bytes[i:]} {
			der, err := asn1.Marshal(segment)
			require.NoError(t, err)
			out = append(out, der...)
		}
		return append(out, 0, 0)
	}
	return v.FullBytes
}
