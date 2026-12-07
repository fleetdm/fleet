package service

import (
	"context"

	"github.com/fleetdm/fleet/v4/server/fleet"
)

type getCryptoHealthResultsRequest struct{}

type getCryptoHealthResultsResponse struct {
	*fleet.CryptoHealthScan
	Err error `json:"error,omitempty"`
}

func (r getCryptoHealthResultsResponse) Error() error { return r.Err }

func getCryptoHealthResultsEndpoint(ctx context.Context, _ interface{}, svc fleet.Service) (fleet.Errorer, error) {
	scan, err := svc.GetLatestCryptoHealthScan(ctx)
	if err != nil {
		return getCryptoHealthResultsResponse{Err: err}, nil
	}
	return getCryptoHealthResultsResponse{CryptoHealthScan: scan}, nil
}

func (svc *Service) GetLatestCryptoHealthScan(ctx context.Context) (*fleet.CryptoHealthScan, error) {
	if err := svc.authz.Authorize(ctx, &fleet.AppConfig{}, fleet.ActionRead); err != nil {
		return nil, err
	}
	return svc.ds.GetLatestCryptoHealthScan(ctx)
}
