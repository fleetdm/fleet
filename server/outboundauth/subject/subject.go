/*
Package subject holds the outbound identity credential sources that aren't Google's own: each gives a provider what proves this Fleet server's identity, fresh for every exchange.

- File reads a token from a file on every call, such as a projected Kubernetes ServiceAccount token that the kubelet rotates in place.

- AWSCallerIdentity returns the AWS credentials Fleet already has from the AWS SDK's default chain (EKS Pod Identity, for example), for a provider that signs an AWS STS GetCallerIdentity request with them and has the target replay it to AWS (a Google workload identity pool AWS provider). It makes no request itself.
*/
package subject

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
)

const maxTokenBytes = 64 << 10

// File reads the subject token from a file on every call.
type File struct {
	Path string
}

// SubjectToken returns the file's contents, without surrounding whitespace.
func (f File) SubjectToken(context.Context) (string, error) {
	fh, err := os.Open(f.Path)
	if err != nil {
		return "", fmt.Errorf("read the subject token file: %w", err)
	}
	defer fh.Close()
	b, err := io.ReadAll(io.LimitReader(fh, maxTokenBytes+1))
	if err != nil {
		return "", fmt.Errorf("read the subject token file: %w", err)
	}
	if len(b) > maxTokenBytes {
		return "", fmt.Errorf("the subject token file %s is larger than %d bytes", f.Path, maxTokenBytes)
	}
	token := strings.TrimSpace(string(b))
	if token == "" {
		return "", fmt.Errorf("the subject token file %s is empty", f.Path)
	}
	return token, nil
}

var awsRegionRegexp = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]+$`)

// IsAWSRegion reports whether region is shaped like an AWS region name, such as us-east-1, so it's safe in an STS endpoint's host name.
func IsAWSRegion(region string) bool {
	return awsRegionRegexp.MatchString(region)
}

// AWSCallerIdentity gives a provider the AWS credentials of the IAM principal Fleet runs as, for a target that verifies a request signed with them by replaying it to AWS STS GetCallerIdentity in Region.
type AWSCallerIdentity struct {
	// Region is the region of the STS endpoint the signed request names.
	Region string
	// Credentials are the AWS credentials to sign with, usually the AWS SDK's cached default chain.
	Credentials aws.CredentialsProvider
}

// NewAWSCallerIdentity returns an AWSCallerIdentity with cfg's region and credentials. It retrieves no credentials.
func NewAWSCallerIdentity(cfg aws.Config) (*AWSCallerIdentity, error) {
	switch {
	case cfg.Region == "":
		return nil, errors.New("AWS STS GetCallerIdentity, which the target calls to verify Fleet's AWS credentials, needs a regional endpoint: set aws_caller_identity.region or AWS_REGION")
	case !IsAWSRegion(cfg.Region):
		return nil, fmt.Errorf("the AWS region %q isn't an AWS region name, such as us-east-1", cfg.Region)
	case cfg.Credentials == nil:
		return nil, errors.New("the AWS configuration has no credentials")
	}
	return &AWSCallerIdentity{Region: cfg.Region, Credentials: cfg.Credentials}, nil
}

// AWSRegion is the region of the STS endpoint the signed request names.
func (a *AWSCallerIdentity) AWSRegion() string {
	return a.Region
}

// AWSCredentials retrieves the AWS credentials, from the provider's cache if it has one. The error never includes them.
func (a *AWSCallerIdentity) AWSCredentials(ctx context.Context) (aws.Credentials, error) {
	creds, err := a.Credentials.Retrieve(ctx)
	if err != nil {
		return aws.Credentials{}, fmt.Errorf("load the AWS credentials: %w", err)
	}
	if creds.AccessKeyID == "" || creds.SecretAccessKey == "" {
		return aws.Credentials{}, errors.New("load the AWS credentials: the AWS SDK returned no access key")
	}
	return creds, nil
}
