// Package envelope decrypts the pkiEnvelope of SCEP requests.
package envelope

import (
	"bytes"
	"crypto"
	"crypto/rsa"
	"crypto/x509"
	"errors"
	"io"

	"github.com/smallstep/scep"
)

// Decrypt decrypts the pkiEnvelope of msg with key, like msg.DecryptPKIEnvelope, except that when key can't unwrap the
// envelope's content key, the content is decrypted with a random key of the length its cipher needs.
func Decrypt(msg *scep.PKIMessage, cert *x509.Certificate, key *rsa.PrivateKey) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("malformed PKI envelope")
		}
	}()

	keyLen, err := contentKeyLen(msg.Raw)
	if err != nil {
		return err
	}
	return msg.DecryptPKIEnvelope(cert, contentKeyDecrypter{key: key, keyLen: keyLen})
}

type contentKeyDecrypter struct {
	key    *rsa.PrivateKey
	keyLen int
}

func (d contentKeyDecrypter) Public() crypto.PublicKey { return d.key.Public() }

func (d contentKeyDecrypter) Decrypt(rand io.Reader, ciphertext []byte, opts crypto.DecrypterOpts) ([]byte, error) {
	if pkcs1v15, ok := opts.(*rsa.PKCS1v15DecryptOptions); ok { //nolint:staticcheck // SCEP clients wrap content keys with PKCS #1 v1.5.
		withKeyLen := *pkcs1v15
		withKeyLen.SessionKeyLen = d.keyLen
		return d.key.Decrypt(rand, ciphertext, &withKeyLen)
	}

	contentKey := make([]byte, d.keyLen)
	if _, err := io.ReadFull(rand, contentKey); err != nil {
		return nil, err
	}
	if unwrapped, err := d.key.Decrypt(rand, ciphertext, opts); err == nil && len(unwrapped) == d.keyLen {
		return unwrapped, nil
	}
	return contentKey, nil
}

// contentCiphers are the content-encryption algorithms that github.com/smallstep/pkcs7 decrypts, as DER-encoded
// object identifiers, with their key lengths.
var contentCiphers = []struct {
	oid    []byte
	keyLen int
}{
	{[]byte{0x06, 0x05, 0x2b, 0x0e, 0x03, 0x02, 0x07}, 8},                          // DES-CBC
	{[]byte{0x06, 0x08, 0x2a, 0x86, 0x48, 0x86, 0xf7, 0x0d, 0x03, 0x07}, 24},       // DES-EDE3-CBC
	{[]byte{0x06, 0x09, 0x60, 0x86, 0x48, 0x01, 0x65, 0x03, 0x04, 0x01, 0x02}, 16}, // AES-128-CBC
	{[]byte{0x06, 0x09, 0x60, 0x86, 0x48, 0x01, 0x65, 0x03, 0x04, 0x01, 0x06}, 16}, // AES-128-GCM
	{[]byte{0x06, 0x09, 0x60, 0x86, 0x48, 0x01, 0x65, 0x03, 0x04, 0x01, 0x2a}, 32}, // AES-256-CBC
	{[]byte{0x06, 0x09, 0x60, 0x86, 0x48, 0x01, 0x65, 0x03, 0x04, 0x01, 0x2e}, 32}, // AES-256-GCM
}

// contentKeyLen returns the key length of the first content cipher that message names. It searches the raw bytes
// because devices may send BER with indefinite lengths, which encoding/asn1 can't parse.
func contentKeyLen(message []byte) (int, error) {
	first, keyLen := len(message), 0
	for _, c := range contentCiphers {
		if i := bytes.Index(message[:first], c.oid); i >= 0 {
			first, keyLen = i, c.keyLen
		}
	}
	if keyLen == 0 {
		return 0, errors.New("unsupported content cipher in PKI envelope")
	}
	return keyLen, nil
}
