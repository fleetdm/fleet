// Package envelope decrypts the pkiEnvelope of SCEP requests.
package envelope

import (
	"crypto"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"errors"
	"fmt"
	"io"

	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/cryptoutil"
	"github.com/smallstep/pkcs7"
	"github.com/smallstep/scep"
)

var (
	errMalformed             = errors.New("malformed PKI envelope")
	errUnsupportedCipher     = errors.New("unsupported content cipher in PKI envelope")
	errNotCertificateRequest = errors.New("PKI message is not a certificate request")
)

// Decrypt decrypts the pkiEnvelope of msg with key, like msg.DecryptPKIEnvelope, except that when key can't unwrap the
// envelope's content key, the content is decrypted with a stand-in key of the length its cipher needs. It returns an
// error unless the envelope holds a certificate request, or if that request has an RSA key larger than
// cryptoutil.MaxRSAKeyBits.
func Decrypt(msg *scep.PKIMessage, cert *x509.Certificate, key *rsa.PrivateKey) (err error) {
	defer func() {
		if recover() != nil {
			err = errMalformed
		}
	}()

	switch msg.MessageType {
	case scep.PKCSReq, scep.UpdateReq, scep.RenewalReq:
	default:
		return errNotCertificateRequest
	}

	// PKIMessage doesn't export the envelope, so it is read again the way msg.DecryptPKIEnvelope reads it.
	signed, err := pkcs7.Parse(msg.Raw)
	if err != nil {
		return err
	}
	if err := cryptoutil.ValidateBERDepth(signed.Content, cryptoutil.MaxBERDepth); err != nil {
		return err
	}
	keyLen, err := contentKeyLen(signed.Content)
	if err != nil {
		return err
	}
	decrypter := contentKeyDecrypter{key: key, keyLen: keyLen}
	// msg.DecryptPKIEnvelope verifies the CSR's signature, so its key size is checked first.
	if err := checkCSRKeySize(signed.Content, cert, decrypter); err != nil {
		return err
	}
	if err := msg.DecryptPKIEnvelope(cert, decrypter); err != nil {
		var envelopeErr *scep.PKIEnvelopeError
		if errors.As(err, &envelopeErr) {
			// Its text is the same for every cause.
			return fmt.Errorf("%w: %w", err, envelopeErr.Unwrap())
		}
		return err
	}
	if msg.CSRReqMessage == nil {
		return errors.New("PKI envelope holds no certificate request")
	}
	return nil
}

func checkCSRKeySize(envelope []byte, cert *x509.Certificate, decrypter crypto.Decrypter) error {
	p7, err := pkcs7.Parse(envelope)
	if err != nil {
		return err
	}
	der, err := p7.Decrypt(cert, decrypter)
	if err != nil {
		return err
	}
	csr, err := x509.ParseCertificateRequest(der)
	if err != nil {
		return err
	}
	if k, ok := csr.PublicKey.(*rsa.PublicKey); ok && k.N.BitLen() > cryptoutil.MaxRSAKeyBits {
		return fmt.Errorf("CSR RSA public key size is larger than supported: %d", k.N.BitLen())
	}
	return nil
}

type contentKeyDecrypter struct {
	key    *rsa.PrivateKey
	keyLen int
}

func (d contentKeyDecrypter) Public() crypto.PublicKey { return d.key.Public() }

func (d contentKeyDecrypter) Decrypt(rand io.Reader, ciphertext []byte, opts crypto.DecrypterOpts) ([]byte, error) {
	contentKey := d.fallbackKey(ciphertext)
	if _, ok := opts.(*rsa.OAEPOptions); ok {
		if unwrapped, err := d.key.Decrypt(rand, ciphertext, opts); err == nil && len(unwrapped) == d.keyLen {
			return unwrapped, nil
		}
		return contentKey, nil
	}
	// contentKey is left as it is unless ciphertext unwraps to a key of the same length.
	if err := rsa.DecryptPKCS1v15SessionKey(rand, d.key, ciphertext, contentKey); err != nil { //nolint:staticcheck // SCEP clients wrap content keys with PKCS #1 v1.5.
		return nil, err
	}
	return contentKey, nil
}

// fallbackKey returns the content key to use when ciphertext doesn't unwrap. It is derived from the private key, so
// it is the same for every request with the same ciphertext, on every server.
func (d contentKeyDecrypter) fallbackKey(ciphertext []byte) []byte {
	secret := sha256.Sum256(d.key.D.FillBytes(make([]byte, d.key.Size())))
	mac := hmac.New(sha256.New, secret[:])
	fmt.Fprintf(mac, "%d:", d.keyLen)
	mac.Write(ciphertext)
	return mac.Sum(nil)[:d.keyLen]
}

// contentCiphers are the content-encryption algorithms that github.com/smallstep/pkcs7 decrypts, with their key
// lengths.
var contentCiphers = []struct {
	oid    asn1.ObjectIdentifier
	keyLen int
}{
	{pkcs7.OIDEncryptionAlgorithmDESCBC, 8},
	{pkcs7.OIDEncryptionAlgorithmDESEDE3CBC, 24},
	{pkcs7.OIDEncryptionAlgorithmAES128CBC, 16},
	{pkcs7.OIDEncryptionAlgorithmAES128GCM, 16},
	{pkcs7.OIDEncryptionAlgorithmAES256CBC, 32},
	{pkcs7.OIDEncryptionAlgorithmAES256GCM, 32},
}

// contentKeyLen returns the key length of the content cipher of envelope, a CMS ContentInfo holding EnvelopedData.
func contentKeyLen(envelope []byte) (int, error) {
	oid, err := contentCipher(envelope)
	if err != nil {
		return 0, err
	}
	for _, c := range contentCiphers {
		if oid.Equal(c.oid) {
			return c.keyLen, nil
		}
	}
	return 0, errUnsupportedCipher
}

// BER identifier octets.
const (
	berInteger   = 0x02
	berOID       = 0x06
	berSequence  = 0x30
	berSet       = 0x31
	berExplicit0 = 0xa0
)

// contentCipher returns the contentEncryptionAlgorithm of envelope. It reads BER, as pkcs7.Parse does, because devices
// may send indefinite and long-form lengths, which encoding/asn1 rejects.
func contentCipher(envelope []byte) (asn1.ObjectIdentifier, error) {
	b := envelope
	for _, step := range []struct {
		id    byte
		enter bool
	}{
		{berSequence, true},  // ContentInfo
		{berOID, false},      // contentType
		{berExplicit0, true}, // content
		{berSequence, true},  // EnvelopedData
		{berInteger, false},  // version
		{berSet, false},      // recipientInfos
		{berSequence, true},  // encryptedContentInfo
		{berOID, false},      // contentType
		{berSequence, true},  // contentEncryptionAlgorithm
	} {
		contents, rest, err := berElement(b, step.id)
		if err != nil {
			return nil, err
		}
		b = rest
		if step.enter {
			b = contents
		}
	}

	contents, _, err := berElement(b, berOID)
	if err != nil {
		return nil, err
	}
	der, err := asn1.Marshal(asn1.RawValue{Tag: asn1.TagOID, Bytes: contents})
	if err != nil {
		return nil, errMalformed
	}
	var oid asn1.ObjectIdentifier
	if _, err := asn1.Unmarshal(der, &oid); err != nil {
		return nil, errMalformed
	}
	return oid, nil
}

// berElement splits the element at the start of b, which must have identifier octet id, into its contents and the
// bytes that follow it.
func berElement(b []byte, id byte) (contents, rest []byte, err error) {
	if len(b) == 0 || b[0] != id {
		return nil, nil, errMalformed
	}
	n, body, err := berHeader(b)
	if err != nil {
		return nil, nil, err
	}
	if n >= 0 {
		return body[:n], body[n:], nil
	}

	// Indefinite-length contents run to the end-of-contents octets that close them, past those of nested elements.
	rest = body
	for depth := 1; depth > 0; {
		if len(rest) >= 2 && rest[0] == 0 && rest[1] == 0 {
			rest, depth = rest[2:], depth-1
			continue
		}
		m, inner, err := berHeader(rest)
		if err != nil {
			return nil, nil, err
		}
		if m < 0 {
			rest, depth = inner, depth+1
		} else {
			rest = inner[m:]
		}
	}
	return body[:len(body)-len(rest)-2], rest, nil
}

// berHeader reads the identifier and length octets at the start of b. It returns the length of the contents, or -1
// for an indefinite length, and the bytes that follow the octets.
func berHeader(b []byte) (int, []byte, error) {
	if len(b) < 2 {
		return 0, nil, errMalformed
	}
	constructed := b[0]&0x20 != 0
	if b[0]&0x1f == 0x1f {
		// A high tag number follows in base-128 digits, all but the last with the top bit set.
		b = b[1:]
		for len(b) > 0 && b[0]&0x80 != 0 {
			b = b[1:]
		}
	}
	if len(b) < 2 {
		return 0, nil, errMalformed
	}
	lengthOctet := b[1]
	b = b[2:]

	n := int(lengthOctet)
	switch {
	case lengthOctet == 0x80:
		if !constructed {
			return 0, nil, errMalformed
		}
		return -1, b, nil
	case lengthOctet > 0x80:
		k := int(lengthOctet & 0x7f)
		if k > 4 || k > len(b) {
			return 0, nil, errMalformed
		}
		n = 0
		for _, c := range b[:k] {
			n = n<<8 | int(c)
		}
		b = b[k:]
	}
	if n < 0 || n > len(b) {
		return 0, nil, errMalformed
	}
	return n, b, nil
}
