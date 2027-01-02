package contract

import "github.com/fleetdm/fleet/v4/server/fleet"

type ScimDetailsResponse struct {
	fleet.ScimDetails
	Err error `json:"-"`
}

func (r ScimDetailsResponse) Error() error {
	return r.Err
}

type ScimCustomAttributesResponse struct {
	CustomAttributes []fleet.ScimCustomAttribute `json:"custom_attributes"`
	Err              error                       `json:"-"`
}

func (r ScimCustomAttributesResponse) Error() error {
	return r.Err
}
