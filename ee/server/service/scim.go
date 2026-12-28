package service

import (
	"context"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
)

func (svc *Service) ScimDetails(ctx context.Context) (fleet.ScimDetails, error) {
	err := svc.authz.Authorize(ctx, &fleet.ScimUser{}, fleet.ActionRead)
	if err != nil {
		return fleet.ScimDetails{}, err
	}

	request, err := svc.ds.ScimLastRequest(ctx)
	if err != nil {
		return fleet.ScimDetails{}, ctxerr.Wrap(ctx, err, "scim details")
	}
	return fleet.ScimDetails{
		LastRequest: request,
	}, nil
}

func (svc *Service) ScimCustomAttributes(ctx context.Context) ([]fleet.ScimCustomAttribute, error) {
	if err := svc.authz.Authorize(ctx, &fleet.ScimUser{}, fleet.ActionRead); err != nil {
		return nil, err
	}

	names, err := svc.ds.ListScimCustomAttributeNames(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "scim custom attributes")
	}
	attributes := make([]fleet.ScimCustomAttribute, 0, len(names))
	for _, name := range names {
		attributes = append(attributes, fleet.ScimCustomAttribute{Name: name})
	}
	return attributes, nil
}
