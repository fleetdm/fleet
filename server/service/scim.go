package service

import (
	"context"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/service/contract"
)

func getScimDetailsEndpoint(ctx context.Context, _ interface{}, svc fleet.Service) (fleet.Errorer, error) {
	details, err := svc.ScimDetails(ctx)
	if err != nil {
		return contract.ScimDetailsResponse{Err: err}, nil
	}
	return contract.ScimDetailsResponse{
		ScimDetails: details,
	}, nil
}

func (svc *Service) ScimDetails(ctx context.Context) (fleet.ScimDetails, error) {
	// skipauth: No authorization check needed due to implementation returning only license error.
	svc.authz.SkipAuthorization(ctx)
	return fleet.ScimDetails{}, fleet.ErrMissingLicense
}

func getScimCustomAttributesEndpoint(ctx context.Context, _ any, svc fleet.Service) (fleet.Errorer, error) {
	attributes, err := svc.ScimCustomAttributes(ctx)
	if err != nil {
		return contract.ScimCustomAttributesResponse{Err: err}, nil
	}
	return contract.ScimCustomAttributesResponse{CustomAttributes: attributes}, nil
}

func (svc *Service) ScimCustomAttributes(ctx context.Context) ([]fleet.ScimCustomAttribute, error) {
	// skipauth: No authorization check needed due to implementation returning only license error.
	svc.authz.SkipAuthorization(ctx)
	return nil, fleet.ErrMissingLicense
}
