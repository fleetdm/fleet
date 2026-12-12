package service

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/acme/internal/types"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"go.step.sm/crypto/jose"
)

func (s *Service) CreateAccount(ctx context.Context, pathIdentifier string, enrollmentID uint, jwk jose.JSONWebKey, onlyReturnExisting bool) (*types.AccountResponse, error) {
	// authorization is checked in the endpoint implementation for JWS-protected endpoints

	account := &types.Account{
		ACMEEnrollmentID: enrollmentID,
		JSONWebKey:       jwk,
	}
	account, didCreate, err := s.store.CreateAccount(ctx, account, onlyReturnExisting)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "creating account in datastore")
	}

	baseURL, err := s.getACMEBaseURL(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting base URL")
	}

	ordersURL, err := s.getACMEURLWithBaseURL(ctx, baseURL, pathIdentifier, "accounts", fmt.Sprint(account.ID), "orders")
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "constructing orders URL for account")
	}
	acctURL, err := s.getACMEURLWithBaseURL(ctx, baseURL, pathIdentifier, "accounts", fmt.Sprint(account.ID))
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "constructing account URL for account")
	}

	return &types.AccountResponse{
		CreatedAccount: account,
		DidCreate:      didCreate,
		Status:         "valid", // for now, in our implementation, always valid
		Orders:         ordersURL,
		Location:       acctURL,
	}, nil
}

func (s *Service) CreateOrder(ctx context.Context, enrollment *types.Enrollment, account *types.Account, partialOrder *types.Order) (*types.OrderResponse, error) {
	ctx, span := tracer.Start(ctx, "acme.service.CreateOrder")
	defer span.End()

	// authorization is checked in the endpoint implementation for JWS-protected endpoints

	if err := partialOrder.ValidateOrderCreation(enrollment); err != nil {
		return nil, err
	}

	identifiers := []types.Identifier{
		{Type: partialOrder.Identifiers[0].Type, Value: partialOrder.Identifiers[0].Value},
	}
	order := &types.Order{
		ACMEAccountID: account.ID,
		Finalized:     false,
		Identifiers:   identifiers,
		Status:        types.OrderStatusPending, // always pending at creation
	}
	authz := &types.Authorization{
		Identifier: identifiers[0],
		Status:     types.AuthorizationStatusPending, // always pending at creation
	}
	challenge := &types.Challenge{
		ChallengeType: types.DeviceAttestationChallengeType, // only supported challenge for now
		Token:         types.CreateNonceEncodedForHeader(),
		Status:        types.ChallengeStatusPending, // always pending at creation
	}
	order, err := s.store.CreateOrder(ctx, order, authz, challenge)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "creating order in datastore")
	}
	return s.createOrderResponse(ctx, enrollment, order, []*types.Authorization{authz})
}

func (s *Service) createOrderResponse(
	ctx context.Context,
	enrollment *types.Enrollment,
	order *types.Order,
	authorizations []*types.Authorization,
) (*types.OrderResponse, error) {
	baseURL, err := s.getACMEBaseURL(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting base URL")
	}

	orderURL, err := s.getACMEURLWithBaseURL(ctx, baseURL, enrollment.PathIdentifier, "orders", fmt.Sprint(order.ID))
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "constructing order URL for account")
	}

	finalizeURL, err := s.getACMEURLWithBaseURL(ctx, baseURL, enrollment.PathIdentifier, "orders", fmt.Sprint(order.ID), "finalize")
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "constructing finalize URL for account")
	}

	var authzURL string
	if len(authorizations) == 1 {
		authzURL, err = s.getACMEURLWithBaseURL(ctx, baseURL, enrollment.PathIdentifier, "authorizations", fmt.Sprint(authorizations[0].ID))
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "constructing authorization URL for account")
		}
	}

	var certURL string
	if err := order.IsCertificateReady(); err == nil {
		certURL, err = s.getACMEURLWithBaseURL(ctx, baseURL, enrollment.PathIdentifier, "orders", fmt.Sprint(order.ID), "certificate")
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "constructing certificate URL for account")
		}
	}

	return &types.OrderResponse{
		ID:             order.ID,
		Status:         order.Status,
		Expires:        enrollment.NotValidAfter,
		Identifiers:    order.Identifiers,
		Authorizations: []string{authzURL},
		Finalize:       finalizeURL,
		Certificate:    certURL,
		Location:       orderURL,
	}, nil
}

func (s *Service) FinalizeOrder(ctx context.Context, enrollment *types.Enrollment, account *types.Account, orderID uint, csr string) (*types.OrderResponse, error) {
	ctx, span := tracer.Start(ctx, "acme.service.FinalizeOrder")
	defer span.End()

	order, authorizations, err := s.store.GetOrderByID(ctx, account.ID, orderID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting order from datastore")
	}

	if err := order.IsReadyToFinalize(); err != nil {
		return nil, err
	}

	baseURL, err := s.getACMEBaseURL(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting base URL")
	}

	// Orders have a single authorization today; with more, each one's attested key would need checking.
	var attestedPublicKey []byte
	for _, authz := range authorizations {
		authzURL, err := s.getACMEURLWithBaseURL(ctx, baseURL, enrollment.PathIdentifier, "authorizations", fmt.Sprint(authz.ID))
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "constructing authorization URL for account")
		}

		if authz.Status != types.AuthorizationStatusValid {
			return nil, types.OrderNotReadyError(fmt.Sprintf("Order has correct status but authorization %s has status %s.", authzURL, authz.Status))
		}
		challenges, err := s.store.GetChallengesByAuthorizationID(ctx, authz.ID)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "getting challenges for authorization from datastore")
		}
		hasAValidChallenge := false
		for _, chlg := range challenges {
			if chlg.Status == types.ChallengeStatusValid {
				hasAValidChallenge = true
				attestedPublicKey = chlg.AttestedPublicKey
				break
			}
		}
		if !hasAValidChallenge {
			return nil, types.OrderNotReadyError(fmt.Sprintf("Order has correct status but no valid challenges for authorization %s.", authzURL))
		}
	}

	// The RFC 7.4 calls out that for the CSR it sends a base64url-encoded DER (so not a full PEM block)
	parsedCSR, err := parseDERCSR(csr)
	if err != nil {
		return nil, types.BadCSRError(fmt.Sprintf("Error parsing DER CSR: %s", err))
	}
	if parsedCSR.Subject.CommonName != order.Identifiers[0].Value {
		return nil, types.BadCSRError("CSR common name does not match identifier value")
	}
	// We only support ecdsa CSRs for now since that's what the Apple MDM protocol supports, so if it's not an ECDSA CSR we
	// return a bad CSR error. We can always add support for more types later if needed. This mirrors the logic we use with
	// the JWK
	if parsedCSR.PublicKeyAlgorithm != x509.ECDSA {
		return nil, types.BadCSRError("Public key is not an Elliptic Curve key as expected")
	}
	err = parsedCSR.CheckSignature()
	if err != nil {
		return nil, types.BadCSRError("CSR signature is invalid")
	}
	switch {
	case len(attestedPublicKey) > 0:
		// Only the attested key may be certified, otherwise one attestation could certify any key.
		// Compared as keys, not DER bytes, so an encoding difference can't reject a genuine device.
		attestedKey, err := x509.ParsePKIXPublicKey(attestedPublicKey)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "parsing attested public key")
		}
		if k, ok := attestedKey.(interface{ Equal(crypto.PublicKey) bool }); !ok || !k.Equal(parsedCSR.PublicKey) {
			return nil, types.BadCSRError("CSR public key does not match the attested device key")
		}
	case enrollment.AllowUnattested:
		// Nothing vouches for the key, so require a strong one.
		if k, ok := parsedCSR.PublicKey.(*ecdsa.PublicKey); !ok || (k.Curve != elliptic.P256() && k.Curve != elliptic.P384()) {
			return nil, types.BadCSRError("CSR public key must be an ECDSA P-256 or P-384 key")
		}
	default:
		// Fails closed when no key is on record (challenge validated before keys were recorded).
		return nil, types.BadCSRError("CSR public key does not match the attested device key")
	}

	// Normalize the common name and OU to match Fleet-issued SCEP certs. Preserve Fleet's
	// new-enrollment marker OU when the device presents it: it rides the enrollment profile's ACME
	// Subject and lets the MDM checkin handler tell a fresh enrollment from a SCEP renewal (see
	// apple_mdm.CertIsFromNewEnrollment).
	newEnrollment := slices.Contains(parsedCSR.Subject.OrganizationalUnit, apple_mdm.FleetEnrollmentSubjectOU)

	signer, err := s.providers.CSRSigner(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting CSR signer")
	}

	extension := apple_mdm.AppleMDMCertificateBindingExtension{Purpose: fleet.AppleMDMCertPurpose(enrollment.Purpose)}
	switch fleet.AppleMDMCertPurpose(enrollment.Purpose) {
	case fleet.AppleMDMCertPurposeACME:
		extension.Serial = &enrollment.HostIdentifier
	case fleet.AppleMDMCertPurposeACMEOTAPhaseOne, fleet.AppleMDMCertPurposeACMEOTA:
		if enrollment.EnrollmentID == nil || *enrollment.EnrollmentID == "" {
			return nil, ctxerr.New(ctx, fmt.Sprintf("%s enrollment has no UDID", enrollment.Purpose))
		}
		// bound like the SCEP OTA identities they replace, so check-in treats them the same
		extension.Purpose = fleet.AppleMDMCertPurposeOTAPhaseOne
		if enrollment.Purpose == string(fleet.AppleMDMCertPurposeACMEOTA) {
			extension.Purpose = fleet.AppleMDMCertPurposeOTAPhaseTwo
		}
		extension.Serial = &enrollment.HostIdentifier
		extension.UDID = enrollment.EnrollmentID
	case fleet.AppleMDMCertPurposeACMERenewal:
		// Authenticate would reject the certificate anyway; fail here so the error points at the enrollment
		if enrollment.EnrollmentID == nil || *enrollment.EnrollmentID == "" {
			return nil, ctxerr.New(ctx, "acme_renewal enrollment has no enrollment ID")
		}
		extension.EnrollmentID = enrollment.EnrollmentID
		// a User Enrollment has no serial: its host identifier is the enrollment ID
		if *enrollment.EnrollmentID != enrollment.HostIdentifier {
			extension.Serial = &enrollment.HostIdentifier
		}
	case fleet.AppleMDMCertPurposeACMEADUE:
		if enrollment.EnrollmentID == nil || *enrollment.EnrollmentID == "" {
			return nil, ctxerr.New(ctx, "acme_adue enrollment has no IdP account")
		}
		// bound like the adue SCEP identity it replaces, so check-in treats it the same
		extension.Purpose = fleet.AppleMDMCertPurposeADUE
		extension.IDPAccountUUID = enrollment.EnrollmentID
	default:
		return nil, ctxerr.New(ctx, fmt.Sprintf("unsupported ACME purpose: %s", enrollment.Purpose))
	}

	ext, err := apple_mdm.BuildAppleMDMCertificateBindingExtension(extension)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "failed to build Apple MDM certificate binding extension")
	}

	// Each enrollment certifies one key, so a second order (a copied profile or a concurrent finalize) gets nothing.
	// Claimed last, so a CSR refused above or a failure before signing doesn't use the enrollment up.
	claimed, err := s.store.ClaimOrderForFinalization(ctx, enrollment.ID, orderID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "claiming order for finalization")
	}
	if !claimed {
		return nil, types.UnauthorizedError("This enrollment has already issued a certificate")
	}

	cert, err := signer.SignX509CSRWithCallback(parsedCSR, apple_mdm.AppleMDMAcmeCertificateSubject(newEnrollment), func(tmpl *x509.Certificate) {
		tmpl.ExtraExtensions = append(tmpl.ExtraExtensions, ext)
	})
	if err != nil {
		// No certificate exists, so give the order back for the device to finalize again.
		s.releaseOrderClaim(ctx, orderID)
		return nil, ctxerr.Wrap(ctx, err, "signing CSR")
	}

	// A certificate exists now, so a failure here keeps the claim: the enrollment can't issue a second one.
	err = s.store.FinalizeOrder(ctx, orderID, csr, cert.SerialNumber.Int64())
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "finalizing order")
	}
	order.Status = types.OrderStatusValid
	order.Finalized = true

	return s.createOrderResponse(ctx, enrollment, order, authorizations)
}

func parseDERCSR(csr string) (*x509.CertificateRequest, error) {
	// The CSR is base64 url encoded
	base64DecodedCSR, err := base64.RawURLEncoding.DecodeString(csr)
	if err != nil {
		return nil, types.BadCSRError(fmt.Sprintf("Error decoding base64 CSR: %s", err))
	}

	parsedCSR, err := x509.ParseCertificateRequest(base64DecodedCSR)
	if err != nil {
		return nil, fmt.Errorf("error parsing certificate request: %w", err)
	}

	return parsedCSR, nil
}

func (s *Service) GetOrder(ctx context.Context, enrollment *types.Enrollment, account *types.Account, orderID uint) (*types.OrderResponse, error) {
	// authorization is checked in the endpoint implementation for JWS-protected endpoints

	order, authorizations, err := s.store.GetOrderByID(ctx, account.ID, orderID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get order from datastore")
	}
	return s.createOrderResponse(ctx, enrollment, order, authorizations)
}

func (s *Service) ListAccountOrders(ctx context.Context, pathIdentifier string, account *types.Account) ([]string, error) {
	// authorization is checked in the endpoint implementation for JWS-protected endpoints

	orderIDs, err := s.store.ListAccountOrderIDs(ctx, account.ID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "listing account order IDs from datastore")
	}

	var orderURLs []string
	if len(orderIDs) > 0 {
		baseURL, err := s.getACMEBaseURL(ctx)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "getting base URL")
		}

		orderURLs = make([]string, len(orderIDs))
		for i, orderID := range orderIDs {
			orderURL, err := s.getACMEURLWithBaseURL(ctx, baseURL, pathIdentifier, "orders", fmt.Sprint(orderID))
			if err != nil {
				return nil, ctxerr.Wrap(ctx, err, "constructing order URL for account")
			}
			orderURLs[i] = orderURL
		}
	}
	return orderURLs, nil
}

func (s *Service) GetCertificate(ctx context.Context, accountID, orderID uint) (string, error) {
	// authorization is checked in the endpoint implementation for JWS-protected endpoints

	order, _, err := s.store.GetOrderByID(ctx, accountID, orderID)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "get order from datastore")
	}

	if err := order.IsCertificateReady(); err != nil {
		return "", err
	}

	certPEM, err := s.store.GetCertificatePEMByOrderID(ctx, accountID, orderID)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "get certificate from datastore")
	}
	if !strings.HasSuffix(certPEM, "\n") {
		certPEM += "\n"
	}

	// retrieve the root certificate
	rootPEMBytes, err := s.providers.GetCACertificatePEM(ctx)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "getting Apple SCEP/ACME root certificate")
	}
	block, _ := pem.Decode(rootPEMBytes)
	if block == nil || block.Type != "CERTIFICATE" {
		return "", ctxerr.New(ctx, "failed to parse PEM block from root SCEP/ACME certificate")
	}
	rootPEM := string(pem.EncodeToMemory(block))

	return certPEM + rootPEM, nil
}

// releaseOrderClaimTimeout bounds giving an order back after a signing failure.
const releaseOrderClaimTimeout = 10 * time.Second

// releaseOrderClaim returns a claimed order to ready after a signing failure. It's detached from the request, since signing may have failed because the request was canceled, but bounded, so it can't hold the response indefinitely.
func (s *Service) releaseOrderClaim(ctx context.Context, orderID uint) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseOrderClaimTimeout)
	defer cancel()
	if err := s.store.ReleaseOrderClaim(ctx, orderID); err != nil {
		s.logger.ErrorContext(ctx, "releasing ACME order claim after a signing failure", "order_id", orderID, "err", err)
	}
}
