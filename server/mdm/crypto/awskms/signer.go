// Package awskms implements a crypto.Signer backed by an AWS KMS asymmetric signing key, so a certificate authority's private key can stay in KMS while Fleet signs with it.
package awskms

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	aws_config "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/kms/types"
	"github.com/fleetdm/fleet/v4/server/aws_common"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
)

// signTimeout bounds a single kms:Sign call. crypto.Signer has no context, so without it a stalled KMS request would block the certificate or profile signing that needs it.
const signTimeout = 30 * time.Second

// Client is the subset of the AWS KMS API used by Signer.
type Client interface {
	GetPublicKey(ctx context.Context, params *kms.GetPublicKeyInput, optFns ...func(*kms.Options)) (*kms.GetPublicKeyOutput, error)
	Sign(ctx context.Context, params *kms.SignInput, optFns ...func(*kms.Options)) (*kms.SignOutput, error)
}

// Signer is a crypto.Signer whose private key is an AWS KMS asymmetric key with key usage SIGN_VERIFY. It signs digests with kms:Sign and never has access to the private key itself.
type Signer struct {
	client  Client
	keyID   string
	keySpec types.KeySpec
	public  crypto.PublicKey
}

var _ crypto.Signer = (*Signer)(nil)

// New returns a Signer for the KMS key keyID (a key ARN, key ID or alias). The key must have key usage SIGN_VERIFY and one of the RSA_2048, RSA_3072, RSA_4096, ECC_NIST_P256, ECC_NIST_P384 or ECC_NIST_P521 key specs. The public key is fetched once with kms:GetPublicKey, and an alias is resolved once, at the same time: the Signer keeps signing with that key even if the alias is later moved to another key.
func New(ctx context.Context, client Client, keyID string) (*Signer, error) {
	if keyID == "" {
		return nil, ctxerr.New(ctx, "aws kms: key ID is required")
	}

	out, err := client.GetPublicKey(ctx, &kms.GetPublicKeyInput{KeyId: aws.String(keyID)})
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "aws kms: getting public key of %s", keyID)
	}
	if out.KeyUsage != types.KeyUsageTypeSignVerify {
		return nil, ctxerr.Errorf(ctx, "aws kms: key %s has key usage %s, SIGN_VERIFY is required", keyID, out.KeyUsage)
	}

	pub, err := x509.ParsePKIXPublicKey(out.PublicKey)
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "aws kms: parsing public key of %s", keyID)
	}
	if err := checkKeySpec(out.KeySpec, pub); err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "aws kms: key %s", keyID)
	}

	// Sign with the key the alias resolved to, so a moved alias can't make Sign use a different key than Public.
	resolvedKeyID := aws.ToString(out.KeyId)
	if resolvedKeyID == "" {
		resolvedKeyID = keyID
	}
	return &Signer{
		client:  client,
		keyID:   resolvedKeyID,
		keySpec: out.KeySpec,
		public:  pub,
	}, nil
}

// NewFromARN returns a Signer for the KMS key with the given ARN, using the default AWS credentials chain in the key's region. If stsAssumeRoleARN is set, that role is assumed (with stsExternalID, if set) to call KMS. Additional AWS config options can be passed in opts, for example to point at a local KMS endpoint in tests.
func NewFromARN(ctx context.Context, keyARN, stsAssumeRoleARN, stsExternalID string, opts ...func(*aws_config.LoadOptions) error) (*Signer, error) {
	parsed, err := ParseKeyARN(keyARN)
	if err != nil {
		return nil, err
	}

	configOpts := []func(*aws_config.LoadOptions) error{aws_config.WithRegion(parsed.Region)}
	configOpts = append(configOpts, opts...)
	cfg, err := aws_config.LoadDefaultConfig(ctx, configOpts...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "aws kms: loading AWS config")
	}
	if stsAssumeRoleARN != "" {
		cfg, err = aws_common.ConfigureAssumeRoleProvider(cfg, configOpts, stsAssumeRoleARN, stsExternalID)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "aws kms: configuring assume role")
		}
	}

	return New(ctx, kms.NewFromConfig(cfg), keyARN)
}

// ParseKeyARN parses and validates the ARN of a KMS key. The key's region is taken from the ARN, so a deployment with one Fleet instance per region can give each instance its own regional key.
func ParseKeyARN(keyARN string) (arn.ARN, error) {
	parsed, err := arn.Parse(keyARN)
	if err != nil {
		return arn.ARN{}, fmt.Errorf("aws kms: invalid key ARN %q: %w", keyARN, err)
	}
	if parsed.Service != "kms" || parsed.Region == "" {
		return arn.ARN{}, fmt.Errorf("aws kms: %q is not the ARN of a KMS key in a region", keyARN)
	}
	return parsed, nil
}

// Public returns the public key of the KMS key.
func (s *Signer) Public() crypto.PublicKey {
	return s.public
}

// Sign signs digest with kms:Sign. opts selects the hash and, for RSA keys, PKCS #1 v1.5 or PSS (*rsa.PSSOptions, with a salt length equal to the hash length, which is the only one KMS supports). ECDSA signatures are returned ASN.1 DER-encoded, as KMS returns them and as crypto.Signer requires. rand is ignored, KMS provides its own randomness.
func (s *Signer) Sign(_ io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	if opts == nil {
		return nil, errors.New("aws kms: signer options are required")
	}
	if size := opts.HashFunc().Size(); len(digest) != size {
		return nil, fmt.Errorf("aws kms: digest is %d bytes, expected %d for %s", len(digest), size, opts.HashFunc())
	}
	alg, err := s.signingAlgorithm(opts)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), signTimeout)
	defer cancel()
	out, err := s.client.Sign(ctx, &kms.SignInput{
		KeyId:            aws.String(s.keyID),
		Message:          digest,
		MessageType:      types.MessageTypeDigest,
		SigningAlgorithm: alg,
	})
	if err != nil {
		return nil, fmt.Errorf("aws kms: signing with %s: %w", s.keyID, err)
	}
	return out.Signature, nil
}

// signingAlgorithm returns the KMS signing algorithm for the key spec and the requested hash and padding. KMS only pairs each NIST curve with its own hash (P-256 with SHA-256 and so on), which is also what crypto/x509 picks for those keys.
func (s *Signer) signingAlgorithm(opts crypto.SignerOpts) (types.SigningAlgorithmSpec, error) {
	hash := opts.HashFunc()
	switch s.keySpec {
	case types.KeySpecRsa2048, types.KeySpecRsa3072, types.KeySpecRsa4096:
		if pss, ok := opts.(*rsa.PSSOptions); ok {
			if pss.SaltLength != rsa.PSSSaltLengthEqualsHash && pss.SaltLength != hash.Size() {
				return "", fmt.Errorf("aws kms: unsupported RSA-PSS salt length %d, only a salt length equal to the hash length is supported", pss.SaltLength)
			}
			switch hash {
			case crypto.SHA256:
				return types.SigningAlgorithmSpecRsassaPssSha256, nil
			case crypto.SHA384:
				return types.SigningAlgorithmSpecRsassaPssSha384, nil
			case crypto.SHA512:
				return types.SigningAlgorithmSpecRsassaPssSha512, nil
			}
		} else {
			switch hash {
			case crypto.SHA256:
				return types.SigningAlgorithmSpecRsassaPkcs1V15Sha256, nil
			case crypto.SHA384:
				return types.SigningAlgorithmSpecRsassaPkcs1V15Sha384, nil
			case crypto.SHA512:
				return types.SigningAlgorithmSpecRsassaPkcs1V15Sha512, nil
			}
		}
	case types.KeySpecEccNistP256:
		if hash == crypto.SHA256 {
			return types.SigningAlgorithmSpecEcdsaSha256, nil
		}
	case types.KeySpecEccNistP384:
		if hash == crypto.SHA384 {
			return types.SigningAlgorithmSpecEcdsaSha384, nil
		}
	case types.KeySpecEccNistP521:
		if hash == crypto.SHA512 {
			return types.SigningAlgorithmSpecEcdsaSha512, nil
		}
	}
	return "", fmt.Errorf("aws kms: hash %s is not supported with key spec %s", hash, s.keySpec)
}

var nistCurves = map[types.KeySpec]elliptic.Curve{
	types.KeySpecEccNistP256: elliptic.P256(),
	types.KeySpecEccNistP384: elliptic.P384(),
	types.KeySpecEccNistP521: elliptic.P521(),
}

// checkKeySpec makes sure the key spec is one Signer supports and that it matches the parsed public key.
func checkKeySpec(spec types.KeySpec, pub crypto.PublicKey) error {
	switch spec {
	case types.KeySpecRsa2048, types.KeySpecRsa3072, types.KeySpecRsa4096:
		if _, ok := pub.(*rsa.PublicKey); ok {
			return nil
		}
	case types.KeySpecEccNistP256, types.KeySpecEccNistP384, types.KeySpecEccNistP521:
		if k, ok := pub.(*ecdsa.PublicKey); ok && k.Curve == nistCurves[spec] {
			return nil
		}
	default:
		return fmt.Errorf("unsupported key spec %s, use one of RSA_2048, RSA_3072, RSA_4096, ECC_NIST_P256, ECC_NIST_P384 or ECC_NIST_P521", spec)
	}
	return fmt.Errorf("public key of type %T does not match key spec %s", pub, spec)
}
