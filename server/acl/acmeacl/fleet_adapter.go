// Package acmeacl provides the anti-corruption layer between the ACME
// bounded context and legacy Fleet code.
//
// This package is the ONLY place that imports both ACME types and fleet types.
// It translates between them, allowing the ACME context to remain decoupled
// from legacy code.
package acmeacl

import (
	"context"
	"crypto/x509"
	"encoding/pem"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/acme"
)

// FleetDatastoreAdapter adapts fleet.Datastore to the narrow
// acme.DataProviders interface that the ACME bounded context requires.
type FleetDatastoreAdapter struct {
	ds     fleet.Datastore
	signer acme.CSRSigner
	caCert *x509.Certificate
}

// AdapterOption configures a FleetDatastoreAdapter.
type AdapterOption func(*FleetDatastoreAdapter)

// WithCACertificate sets the certificate of the CA that signs ACME certificates, for a CA that isn't the one stored in the database (for example a CA whose key is in AWS KMS). It's returned to ACME clients after their certificate. A nil certificate keeps the CA stored in the database.
func WithCACertificate(cert *x509.Certificate) AdapterOption {
	return func(a *FleetDatastoreAdapter) {
		a.caCert = cert
	}
}

// NewFleetDatastoreAdapter creates a new adapter for the Fleet datastore.
func NewFleetDatastoreAdapter(ds fleet.Datastore, signer acme.CSRSigner, opts ...AdapterOption) *FleetDatastoreAdapter {
	a := &FleetDatastoreAdapter{ds: ds, signer: signer}
	for _, opt := range opts {
		opt(a)
	}
	return a
}

// Ensure FleetDatastoreAdapter implements acme.DataProviders
var _ acme.DataProviders = (*FleetDatastoreAdapter)(nil)

func (a *FleetDatastoreAdapter) ServerURL(ctx context.Context) (string, error) {
	appCfg, err := a.ds.AppConfig(ctx)
	if err != nil {
		return "", err
	}
	return appCfg.MDMUrl(), nil
}

func (a *FleetDatastoreAdapter) GetCACertificatePEM(ctx context.Context) ([]byte, error) {
	if a.caCert != nil {
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: a.caCert.Raw}), nil
	}
	assets, err := a.ds.GetAllMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert}, nil)
	if err != nil {
		return nil, err
	}
	return assets[fleet.MDMAssetCACert].Value, nil
}

func (a *FleetDatastoreAdapter) CSRSigner(_ context.Context) (acme.CSRSigner, error) {
	return a.signer, nil
}

func (a *FleetDatastoreAdapter) IsDEPEnrolled(ctx context.Context, serial string) (bool, error) {
	assignments, err := a.ds.GetHostDEPAssignmentsBySerial(ctx, serial)
	if err != nil {
		return false, err
	}
	return len(assignments) > 0, nil
}
