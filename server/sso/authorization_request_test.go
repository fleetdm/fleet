package sso

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/base64"
	"encoding/xml"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/crewjam/saml"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateAuthorizationRequest(t *testing.T) {
	store := &mockStore{}

	metadata, err := xml.Marshal(&saml.EntityDescriptor{
		EntityID: "test",
		IDPSSODescriptors: []saml.IDPSSODescriptor{
			{
				SingleSignOnServices: []saml.Endpoint{
					{Binding: saml.HTTPRedirectBinding, Location: "http://example.com"},
				},
			},
		},
	})
	require.NoError(t, err)

	samlProvider, err := SAMLProviderFromConfiguredMetadata(context.Background(),
		"issuer",
		"http://localhost:8001/api/v1/fleet/sso/callback",
		&fleet.SSOProviderSettings{
			IDPName:  "Fleet",
			Metadata: string(metadata),
		},
	)
	require.NoError(t, err)

	sessionID, idpURL, err := CreateAuthorizationRequest(context.Background(),
		samlProvider,
		store,
		"/redir",
		0,
		fleet.SSORelayStateNone,
		SSORequestData{
			HostUUID:  "host-uuid-123",
			Initiator: "test_initiator",
		},
	)
	require.NoError(t, err)
	assert.Equal(t, 300*time.Second, store.sessionLifetime) // check default is used
	require.NotEmpty(t, sessionID)

	parsed, err := url.Parse(idpURL)
	require.NoError(t, err)
	assert.Equal(t, "example.com", parsed.Host)
	q := parsed.Query()
	encoded := q.Get("SAMLRequest")
	assert.NotEmpty(t, encoded)
	authReq := inflate(t, encoded)
	assert.Equal(t, "issuer", authReq.Issuer.Value)
	assert.Equal(t, "Fleet", authReq.ProviderName)
	assert.Equal(t, string(saml.EmailAddressNameIDFormat), authReq.NameIDPolicy.Element().Attr[0].Value)
	assert.True(t, strings.HasPrefix(authReq.ID, requestIDPrefix), authReq.ID)
	assert.Equal(t, authReq.ID, store.session.RequestID)

	ssn := store.session
	require.NotNil(t, ssn)
	assert.Equal(t, "/redir", ssn.OriginalURL)
	assert.Equal(t, "host-uuid-123", ssn.RequestData.HostUUID)
	assert.Equal(t, "test_initiator", ssn.RequestData.Initiator)
	assert.Equal(t, 5*time.Minute, store.sessionLifetime)

	var meta saml.EntityDescriptor
	require.NoError(t, xml.Unmarshal([]byte(ssn.Metadata), &meta))
	assert.Equal(t, "test", meta.EntityID)

	sessionTTL := uint(3600) // seconds
	sessionID2, _, err := CreateAuthorizationRequest(context.Background(),
		samlProvider,
		store,
		"/redir",
		sessionTTL,
		fleet.SSORelayStateNone,
		SSORequestData{},
	)
	require.NoError(t, err)
	assert.Equal(t, 1*time.Hour, store.sessionLifetime)
	require.NotEmpty(t, sessionID2)
	require.NotEqual(t, sessionID, sessionID2)
}

func inflate(t *testing.T, s string) *saml.AuthnRequest {
	t.Helper()

	decoded, err := base64.StdEncoding.DecodeString(s)
	require.NoError(t, err)

	r := flate.NewReader(bytes.NewReader(decoded))
	defer r.Close()

	var req saml.AuthnRequest
	require.NoError(t, xml.NewDecoder(r).Decode(&req))
	return &req
}

type mockStore struct {
	SessionStore
	session         *Session
	sessionLifetime time.Duration
}

func (s *mockStore) create(sessionID, requestID, originalURL, metadata string, lifetimeSecs uint, requestData SSORequestData) error {
	s.session = &Session{
		RequestID:   requestID,
		OriginalURL: originalURL,
		Metadata:    metadata,
		RequestData: requestData,
	}
	s.sessionLifetime = time.Duration(lifetimeSecs) * time.Second // nolint:gosec // dismiss G115
	return nil
}

func (s *mockStore) get(sessionID string) (*Session, error) {
	if s.session == nil {
		return nil, fleet.NewAuthRequiredError("session not found")
	}
	return s.session, nil
}

func (s *mockStore) Get(sessionID string) (*Session, error) { return s.get(sessionID) }

func (s *mockStore) expire(sessionID string) error {
	s.session = nil
	return nil
}

func (s *mockStore) ConsumeAssertion(string, time.Time) error { return nil }

func (s *mockStore) Fullfill(sessionID string) (*Session, error) {
	return s.session, nil
}

func TestCreateAuthorizationRequestRelayState(t *testing.T) {
	metadata, err := xml.Marshal(&saml.EntityDescriptor{
		EntityID: "test",
		IDPSSODescriptors: []saml.IDPSSODescriptor{
			{
				SingleSignOnServices: []saml.Endpoint{
					{Binding: saml.HTTPRedirectBinding, Location: "http://example.com"},
				},
			},
		},
	})
	require.NoError(t, err)

	samlProvider, err := SAMLProviderFromConfiguredMetadata(context.Background(),
		"issuer",
		"http://localhost:8001/api/v1/fleet/sso/callback",
		&fleet.SSOProviderSettings{
			IDPName:  "Fleet",
			Metadata: string(metadata),
		},
	)
	require.NoError(t, err)

	create := func(t *testing.T, relayState fleet.SSORelayState, requestData SSORequestData) (sessionID, gotRelayState string) {
		t.Helper()
		sessionID, idpURL, err := CreateAuthorizationRequest(t.Context(),
			samlProvider,
			&mockStore{},
			"/redir",
			0,
			relayState,
			requestData,
		)
		require.NoError(t, err)
		parsed, err := url.Parse(idpURL)
		require.NoError(t, err)
		return sessionID, parsed.Query().Get("RelayState")
	}

	_, relayState := create(t, fleet.SSORelayStateNone, SSORequestData{})
	require.Empty(t, relayState)
	_, relayState = create(t, fleet.SSOInitiatorFleetDesktop, SSORequestData{})
	require.Equal(t, fleet.SSOInitiatorFleetDesktop, relayState)

	// A native callback has no handshake cookie to find the session with, so
	// RelayState has to lead back to it.
	sessionID, relayState := create(t, fleet.SSOInitiatorFleetDesktop, SSORequestData{NativeCallback: true})
	gotSessionID, ok := fleet.ParseSSONativeRelayState(relayState)
	require.True(t, ok)
	require.Equal(t, sessionID, gotSessionID)
}
