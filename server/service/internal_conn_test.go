package service

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClientOverInternalConn(t *testing.T) {
	var gotPath, gotAuth string
	root := http.NewServeMux()
	root.HandleFunc("/fleet/api/latest/fleet/config", func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"org_info": {"org_name": "Acme"}}`))
	})
	conn := NewInternalConn()
	conn.Start(t.Context(), root)
	t.Cleanup(func() { _ = conn.Shutdown(context.Background()) })

	client, err := NewClient(InternalBaseURL+"/fleet", true, "", "", WithDialContext(conn.DialContext))
	require.NoError(t, err)
	client.SetToken("token")

	appConfig, err := client.GetAppConfig()
	require.NoError(t, err)
	assert.Equal(t, "Acme", appConfig.OrgInfo.OrgName)
	assert.Equal(t, "/fleet/api/latest/fleet/config", gotPath)
	assert.Equal(t, "Bearer token", gotAuth)

	// Fleet is talking to itself here, so a proxy set in the environment must not apply. Checked on the transport because Go reads
	// the proxy variables only once per process, so setting them in this test might have no effect.
	transport, ok := client.HTTP.(*http.Client).Transport.(*http.Transport)
	require.True(t, ok)
	assert.Nil(t, transport.Proxy)
}
