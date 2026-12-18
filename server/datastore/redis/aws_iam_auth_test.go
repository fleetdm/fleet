package redis

import (
	"context"
	"net/url"
	"testing"

	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAWSIAMAuthTokenQuery(t *testing.T) {
	for _, tc := range []struct {
		name             string
		serverless       bool
		wantResourceType string
	}{
		{name: "node-based cache", serverless: false, wantResourceType: ""},
		{name: "serverless cache", serverless: true, wantResourceType: "ServerlessCache"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &awsIAMAuthTokenGenerator{
				credentials: credentials.NewStaticCredentialsProvider("AKIDEXAMPLE", "secret", ""),
				signer:      v4.NewSigner(),
				region:      "us-east-1",
				clusterName: "my-cache",
				userName:    "fleet",
				serverless:  tc.serverless,
			}

			token, err := g.generateNewToken(context.Background())
			require.NoError(t, err)

			u, err := url.Parse("https://" + token)
			require.NoError(t, err)
			assert.Equal(t, "my-cache", u.Host)

			q := u.Query()
			assert.Equal(t, "connect", q.Get("Action"))
			assert.Equal(t, "fleet", q.Get("User"))
			assert.Equal(t, "900", q.Get("X-Amz-Expires"))
			assert.NotEmpty(t, q.Get("X-Amz-Signature"))
			assert.Contains(t, q.Get("X-Amz-Credential"), "/us-east-1/elasticache/aws4_request")
			if tc.wantResourceType == "" {
				assert.NotContains(t, q, "ResourceType")
			} else {
				assert.Equal(t, tc.wantResourceType, q.Get("ResourceType"))
			}
		})
	}
}

func TestIsElastiCacheServerlessEndpoint(t *testing.T) {
	for _, tc := range []struct {
		addr string
		want bool
	}{
		{addr: "my-cache-abc123.serverless.use1.cache.amazonaws.com:6379", want: true},
		{addr: "my-cache-abc123.serverless.use1.cache.amazonaws.com", want: true},
		{addr: "MY-CACHE-ABC123.SERVERLESS.USE1.CACHE.AMAZONAWS.COM:6379", want: true},
		{addr: "my-cache-abc123.serverless.cnn1.cache.amazonaws.com.cn:6379", want: true},
		{addr: "my-cache.abc123.ng.0001.use1.cache.amazonaws.com:6379", want: false},
		{addr: "clustercfg.my-cache.abc123.use1.cache.amazonaws.com:6379", want: false},
		{addr: "redis.serverless.example.com:6379", want: false},
		{addr: "localhost:6379", want: false},
		{addr: "", want: false},
	} {
		t.Run(tc.addr, func(t *testing.T) {
			assert.Equal(t, tc.want, isElastiCacheServerlessEndpoint(tc.addr))
		})
	}
}
