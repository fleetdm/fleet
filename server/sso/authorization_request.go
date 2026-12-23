package sso

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/url"

	"github.com/crewjam/saml"
	"github.com/fleetdm/fleet/v4/server"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
)

const cacheLifetimeSeconds = uint(300) // in seconds (5 minutes)

// The IdP signs the request ID back as InResponseTo, so the prefix reliably
// identifies responses to Fleet-started logins.
const requestIDPrefix = "fleet-"

// DestinationURL returns the IdP endpoint that the sign-in sends the user to: the first one with the HTTP-Redirect binding.
func DestinationURL(idpMetadata *saml.EntityDescriptor) (string, error) {
	for _, ssoDescriptor := range idpMetadata.IDPSSODescriptors {
		for _, ssos := range ssoDescriptor.SingleSignOnServices {
			if ssos.Binding == saml.HTTPRedirectBinding {
				return ssos.Location, nil
			}
		}
	}
	return "", errors.New("IDP does not support redirect binding")
}

// SignInDestinationURL is DestinationURL for a sign-in that must reach the IdP: the metadata parser checks only the endpoint's
// scheme, so it also requires a host.
func SignInDestinationURL(idpMetadata *saml.EntityDescriptor) (string, error) {
	signIn, err := DestinationURL(idpMetadata)
	if err != nil {
		return "", err
	}
	if u, err := url.Parse(signIn); err != nil || u.Hostname() == "" {
		return "", fmt.Errorf("sign-in endpoint %q has no host", signIn)
	}
	return signIn, nil
}

// CreateAuthorizationRequest creates a new SAML AuthnRequest and creates a new session in sessionStore.
// It will generate and return the session identifier.
// (the IdP will send it again to Fleet in the callback, and that's how Fleet will authenticate the session).
// If sessionTTLSeconds is 0 then a default of 5 minutes of TTL is used.
func CreateAuthorizationRequest(
	ctx context.Context,
	samlProvider *saml.ServiceProvider,
	sessionStore SessionStore,
	originalURL string,
	sessionTTLSeconds uint,
	relayState fleet.SSORelayState,
	requestData SSORequestData,
) (sessionID string, idpURL string, err error) {
	idpURL, err = DestinationURL(samlProvider.IDPMetadata)
	if err != nil {
		return "", "", fmt.Errorf("get idp url: %w", err)
	}
	samlAuthRequest, err := samlProvider.MakeAuthenticationRequest(
		idpURL,
		saml.HTTPRedirectBinding,
		saml.HTTPPostBinding,
	)
	if err != nil {
		return "", "", ctxerr.Wrap(ctx, err, "make auth request")
	}
	// We can modify the samlAuthRequest because it's not signed
	// (not a requirement when using "HTTPRedirectBinding" binding for the request)
	samlAuthRequest.ProviderName = "Fleet"
	samlAuthRequest.ID = requestIDPrefix + samlAuthRequest.ID

	var metadataWriter bytes.Buffer
	err = xml.NewEncoder(&metadataWriter).Encode(samlProvider.IDPMetadata)
	if err != nil {
		return "", "", fmt.Errorf("encoding metadata creating auth request: %w", err)
	}

	sessionID, err = generateSessionID()
	if err != nil {
		return "", "", ctxerr.Wrap(ctx, err, "generate session ID")
	}

	sessionLifetimeSeconds := cacheLifetimeSeconds
	if sessionTTLSeconds > 0 {
		sessionLifetimeSeconds = sessionTTLSeconds
	}

	// Store the session with the generated ID.
	// We cache the metadata so we can check the signatures on the response we get from the IdP.
	err = sessionStore.create(
		sessionID,
		samlAuthRequest.ID,
		originalURL,
		metadataWriter.String(),
		sessionLifetimeSeconds,
		requestData,
	)
	if err != nil {
		return "", "", fmt.Errorf("caching SSO session while creating auth request: %w", err)
	}

	if requestData.NativeCallback {
		relayState, err = fleet.NewSSONativeRelayState(sessionID)
		if err != nil {
			return "", "", ctxerr.Wrap(ctx, err, "building native relay state")
		}
	}

	idpRedirectURL, err := samlAuthRequest.Redirect(string(relayState), samlProvider)
	if err != nil {
		return "", "", ctxerr.Wrap(ctx, err, "generating redirect")
	}
	return sessionID, idpRedirectURL.String(), nil
}

func generateSessionID() (string, error) {
	// sessionIDRawLen is shared with sessionKey, which rejects any ID that is
	// not the canonical encoding of exactly this many random bytes.
	sessionID, err := server.GenerateRandomText(sessionIDRawLen)
	if err != nil {
		return "", fmt.Errorf("create random session ID: %w", err)
	}
	return sessionID, nil
}
