// Package awskmstest provides a fake AWS KMS client, backed by a local private key, for testing code that signs with an awskms.Signer.
package awskmstest

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"errors"
	"fmt"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/kms/types"
)

// Client is a fake AWS KMS client that implements kms:GetPublicKey and kms:Sign for a single key with a local private key. It checks requests the way KMS does: only digests, and only the signing algorithms KMS allows for the key spec.
type Client struct {
	KeyID string
	Key   crypto.Signer
	// Aliases are other key IDs, such as alias ARNs, that GetPublicKey and Sign accept for the key. GetPublicKey returns KeyID for them, as KMS returns the key ARN.
	Aliases []string
	// KeyUsage overrides the key usage reported by GetPublicKey, to test keys that can't sign.
	KeyUsage types.KeyUsageType
	// SignCalls counts the calls to Sign.
	SignCalls int
	// SignKeyIDs records the key ID of each call to Sign.
	SignKeyIDs []string
}

// NewClient returns a fake client for keyID backed by key, which must be an *rsa.PrivateKey or an *ecdsa.PrivateKey on a NIST curve.
func NewClient(keyID string, key crypto.Signer) *Client {
	return &Client{KeyID: keyID, Key: key, KeyUsage: types.KeyUsageTypeSignVerify}
}

// knows reports whether keyID names the key: its KeyID or one of its Aliases.
func (c *Client) knows(keyID string) bool {
	return keyID == c.KeyID || slices.Contains(c.Aliases, keyID)
}

func (c *Client) GetPublicKey(_ context.Context, params *kms.GetPublicKeyInput, _ ...func(*kms.Options)) (*kms.GetPublicKeyOutput, error) {
	if !c.knows(aws.ToString(params.KeyId)) {
		return nil, &types.NotFoundException{Message: aws.String("key not found")}
	}
	spec, err := keySpec(c.Key.Public())
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKIXPublicKey(c.Key.Public())
	if err != nil {
		return nil, err
	}
	return &kms.GetPublicKeyOutput{
		KeyId:     aws.String(c.KeyID),
		KeySpec:   spec,
		KeyUsage:  c.KeyUsage,
		PublicKey: der,
	}, nil
}

func (c *Client) Sign(_ context.Context, params *kms.SignInput, _ ...func(*kms.Options)) (*kms.SignOutput, error) {
	c.SignCalls++
	c.SignKeyIDs = append(c.SignKeyIDs, aws.ToString(params.KeyId))
	if !c.knows(aws.ToString(params.KeyId)) {
		return nil, &types.NotFoundException{Message: aws.String("key not found")}
	}
	if params.MessageType != types.MessageTypeDigest {
		return nil, errors.New("fake kms: only DIGEST messages are supported")
	}

	var opts crypto.SignerOpts
	switch params.SigningAlgorithm {
	case types.SigningAlgorithmSpecRsassaPkcs1V15Sha256, types.SigningAlgorithmSpecEcdsaSha256:
		opts = crypto.SHA256
	case types.SigningAlgorithmSpecRsassaPkcs1V15Sha384, types.SigningAlgorithmSpecEcdsaSha384:
		opts = crypto.SHA384
	case types.SigningAlgorithmSpecRsassaPkcs1V15Sha512, types.SigningAlgorithmSpecEcdsaSha512:
		opts = crypto.SHA512
	case types.SigningAlgorithmSpecRsassaPssSha256:
		opts = &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA256}
	case types.SigningAlgorithmSpecRsassaPssSha384:
		opts = &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA384}
	case types.SigningAlgorithmSpecRsassaPssSha512:
		opts = &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA512}
	default:
		return nil, fmt.Errorf("fake kms: unsupported signing algorithm %s", params.SigningAlgorithm)
	}
	if err := checkAlgorithm(c.Key.Public(), params.SigningAlgorithm); err != nil {
		return nil, err
	}
	if len(params.Message) != opts.HashFunc().Size() {
		return nil, errors.New("fake kms: digest length does not match the signing algorithm")
	}

	sig, err := c.Key.Sign(rand.Reader, params.Message, opts)
	if err != nil {
		return nil, err
	}
	return &kms.SignOutput{
		KeyId:            aws.String(c.KeyID),
		Signature:        sig,
		SigningAlgorithm: params.SigningAlgorithm,
	}, nil
}

func keySpec(pub crypto.PublicKey) (types.KeySpec, error) {
	switch k := pub.(type) {
	case *rsa.PublicKey:
		switch k.Size() * 8 {
		case 2048:
			return types.KeySpecRsa2048, nil
		case 3072:
			return types.KeySpecRsa3072, nil
		case 4096:
			return types.KeySpecRsa4096, nil
		}
	case *ecdsa.PublicKey:
		switch k.Curve {
		case elliptic.P256():
			return types.KeySpecEccNistP256, nil
		case elliptic.P384():
			return types.KeySpecEccNistP384, nil
		case elliptic.P521():
			return types.KeySpecEccNistP521, nil
		}
	}
	return "", fmt.Errorf("fake kms: unsupported key %T", pub)
}

// checkAlgorithm rejects the algorithm and key combinations that KMS rejects, such as ECDSA_SHA_256 with an ECC_NIST_P384 key.
func checkAlgorithm(pub crypto.PublicKey, alg types.SigningAlgorithmSpec) error {
	spec, err := keySpec(pub)
	if err != nil {
		return err
	}
	allowed := map[types.KeySpec][]types.SigningAlgorithmSpec{
		types.KeySpecEccNistP256: {types.SigningAlgorithmSpecEcdsaSha256},
		types.KeySpecEccNistP384: {types.SigningAlgorithmSpecEcdsaSha384},
		types.KeySpecEccNistP521: {types.SigningAlgorithmSpecEcdsaSha512},
	}
	rsaAlgs := []types.SigningAlgorithmSpec{
		types.SigningAlgorithmSpecRsassaPkcs1V15Sha256, types.SigningAlgorithmSpecRsassaPkcs1V15Sha384, types.SigningAlgorithmSpecRsassaPkcs1V15Sha512,
		types.SigningAlgorithmSpecRsassaPssSha256, types.SigningAlgorithmSpecRsassaPssSha384, types.SigningAlgorithmSpecRsassaPssSha512,
	}
	allowed[types.KeySpecRsa2048] = rsaAlgs
	allowed[types.KeySpecRsa3072] = rsaAlgs
	allowed[types.KeySpecRsa4096] = rsaAlgs
	if slices.Contains(allowed[spec], alg) {
		return nil
	}
	return fmt.Errorf("fake kms: %s is not valid for key spec %s", alg, spec)
}
