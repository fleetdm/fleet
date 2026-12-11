package outboundauthtest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/credentials/endpointcreds"
	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
)

// The AWS configuration AWSConfig returns.
const (
	// AWSAccessKeyID is the access key of AWSConfig's credentials. Their secret is a dummy.
	AWSAccessKeyID = "AKIDEXAMPLE"
	// AWSRegion is AWSConfig's region.
	AWSRegion = "us-east-1"
)

// AWSConfig is an AWS SDK configuration with static, fake temporary credentials (AWSAccessKeyID with a session token) in AWSRegion, as an aws_caller_identity credential source signs Google's requests with. It makes no request to AWS.
func AWSConfig() *aws.Config {
	return &aws.Config{
		Region:      AWSRegion,
		Credentials: credentials.NewStaticCredentialsProvider(AWSAccessKeyID, "fake", "fake-session"),
	}
}

// AWSEndpointConfig is an AWS SDK configuration in AWSRegion whose credentials come from a container credentials endpoint, as the SDK's default chain sets them up for EKS Pod Identity: its endpoint provider, standard retryer (without waiting between attempts) and cache. Each request gives up after timeout.
func AWSEndpointConfig(endpoint string, timeout time.Duration) *aws.Config {
	provider := endpointcreds.New(endpoint, func(o *endpointcreds.Options) {
		o.HTTPClient = fleethttp.NewClient(fleethttp.WithTimeout(timeout))
		o.Retryer = retry.NewStandard(func(o *retry.StandardOptions) {
			o.Backoff = retry.BackoffDelayerFunc(func(int, error) (time.Duration, error) { return 0, nil })
		})
	})
	return &aws.Config{Region: AWSRegion, Credentials: aws.NewCredentialsCache(provider)}
}

// PodIdentityAgent fakes the EKS Pod Identity agent, a container credentials endpoint: it serves fake temporary credentials for AWSAccessKeyID, or the refusal or delay Fail and Delay set.
type PodIdentityAgent struct {
	*httptest.Server

	mu      sync.Mutex
	status  int
	message string
	delay   time.Duration
}

// NewPodIdentityAgent starts a Pod Identity agent fake and stops it when the test ends.
func NewPodIdentityAgent(t testing.TB) *PodIdentityAgent {
	t.Helper()
	a := &PodIdentityAgent{}
	a.Server = httptest.NewServer(a)
	t.Cleanup(a.Close)
	return a
}

// Fail makes the agent answer with status and an error message, as it refuses a pod with no association. Zero clears it.
func (a *PodIdentityAgent) Fail(status int, message string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.status, a.message = status, message
}

// Delay makes the agent wait d, or until the request ends, before answering.
func (a *PodIdentityAgent) Delay(d time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.delay = d
}

func (a *PodIdentityAgent) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	status, message, delay := a.status, a.message, a.delay
	a.mu.Unlock()
	if delay > 0 {
		ctx, cancel := context.WithTimeout(r.Context(), delay)
		<-ctx.Done()
		cancel()
	}
	if status != 0 {
		writeJSON(w, status, map[string]string{"code": "AccessDeniedException", "message": message})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"AccessKeyId": AWSAccessKeyID, "SecretAccessKey": "fake", "Token": "fake-session",
		"Expiration": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	})
}
