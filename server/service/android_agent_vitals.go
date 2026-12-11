package service

import (
	"context"
	"net"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	hostctx "github.com/fleetdm/fleet/v4/server/contexts/host"
	"github.com/fleetdm/fleet/v4/server/contexts/publicip"
	"github.com/fleetdm/fleet/v4/server/fleet"
)

type setAndroidAgentVitalsRequest struct {
	fleet.AndroidAgentVitals
	// PrivateIP is stored in hosts.primary_ip rather than with the vitals.
	PrivateIP string `json:"private_ip"`
}

type setAndroidAgentVitalsResponse struct {
	Err error `json:"error,omitempty"`
}

func (r setAndroidAgentVitalsResponse) Error() error { return r.Err }

func setAndroidAgentVitalsEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*setAndroidAgentVitalsRequest)
	if err := svc.SetAndroidAgentVitals(ctx, req.AndroidAgentVitals, req.PrivateIP); err != nil {
		return setAndroidAgentVitalsResponse{Err: err}, nil
	}
	return setAndroidAgentVitalsResponse{}, nil
}

func (svc *Service) SetAndroidAgentVitals(ctx context.Context, vitals fleet.AndroidAgentVitals, privateIP string) error {
	// skipauth: This endpoint uses node key authentication instead of user authentication.
	svc.authz.SkipAuthorization(ctx)

	host, ok := hostctx.FromContext(ctx)
	if !ok {
		return ctxerr.New(ctx, "missing host from request context")
	}
	// Orbit node keys are also issued to fleetd on desktop platforms; only the
	// Android agent may write Android vitals.
	if host.Platform != "android" {
		return fleet.NewPermissionError("only Android hosts can report Android agent vitals")
	}
	// Every vital is optional, so the agent can report the ones it can read;
	// unknown fields from a newer agent are dropped by the decoder.
	if vitals.IsEmpty() && privateIP == "" {
		return fleet.NewInvalidArgumentError("vitals", "at least one vital is required")
	}
	if privateIP != "" {
		ip := net.ParseIP(privateIP)
		if ip == nil {
			return fleet.NewInvalidArgumentError("private_ip", "must be an IP address")
		}
		// An agent reading its interface while offline can see one of these;
		// it's not the device's address, so keep the last one.
		if ip.IsLoopback() || ip.IsUnspecified() {
			privateIP = ""
		}
	}

	// A report with only private_ip still moves agent_vitals_reported_at.
	if err := svc.ds.SetHostAndroidAgentVitals(ctx, host.UUID, vitals); err != nil {
		return err
	}

	// AMAPI reports neither IP. The public IP is the one this request came
	// from, resolved through the trusted proxy settings as for osquery hosts,
	// and it's what the host API's GeoIP lookup uses. Unlike osquery hosts,
	// an unparseable one leaves the last good value, since the agent's report
	// is still valid. The datastore keeps an IP that's left empty, since the
	// host in the context comes from the host cache and can be stale.
	publicIP := publicip.FromContext(ctx)
	if publicIP != "" && net.ParseIP(publicIP) == nil {
		svc.logger.DebugContext(ctx, "ignoring unparseable public IP from android agent vitals report",
			"host_id", host.ID, "public_ip", publicIP)
		publicIP = ""
	}
	if publicIP == "" && privateIP == "" {
		return nil
	}
	_, err := svc.ds.SetAndroidHostIPs(ctx, host.ID, publicIP, privateIP)
	return err
}
