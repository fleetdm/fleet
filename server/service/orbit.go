package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/ee/server/service/hostidentity/httpsig"
	shared_mdm "github.com/fleetdm/fleet/v4/pkg/mdm"
	"github.com/fleetdm/fleet/v4/pkg/str"
	"github.com/fleetdm/fleet/v4/server"
	"github.com/fleetdm/fleet/v4/server/contexts/capabilities"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	hostctx "github.com/fleetdm/fleet/v4/server/contexts/host"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/contexts/logging"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm"
	microsoft_mdm "github.com/fleetdm/fleet/v4/server/mdm/microsoft"
	"github.com/fleetdm/fleet/v4/server/mdm/msstore"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/service/osquery_utils"
	"github.com/fleetdm/fleet/v4/server/worker"
	"github.com/golang-jwt/jwt/v4"
)

// enrollOrbitResponse wraps the fleet type to add HijackRender.
type enrollOrbitResponse struct {
	fleet.EnrollOrbitResponse
}

// HijackRender so we can add a header with the server capabilities in the
// response, allowing Orbit to know what features are available without the
// need to enroll.
func (r enrollOrbitResponse) HijackRender(ctx context.Context, w http.ResponseWriter) {
	writeCapabilitiesHeader(w, fleet.GetServerOrbitCapabilities())
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")

	if err := enc.Encode(r); err != nil {
		encodeError(ctx, newOsqueryError(fmt.Sprintf("orbit enroll failed: %s", err)), w)
	}
}

func enrollOrbitEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*enrollOrbitRequest)
	ctx, err := svc.PreAuthOrbitEnroll(ctx, req.EnrollSecret)
	if err != nil {
		return enrollOrbitResponse{fleet.EnrollOrbitResponse{Err: err}}, nil
	}
	if err := decodeEnrollRest(req.rest, &req.EnrollOrbitRequest); err != nil {
		return enrollOrbitResponse{fleet.EnrollOrbitResponse{Err: err}}, nil
	}
	nodeKey, err := svc.EnrollOrbit(ctx, fleet.OrbitHostInfo{
		HardwareUUID:               req.HardwareUUID,
		HardwareSerial:             req.HardwareSerial,
		Hostname:                   req.Hostname,
		Platform:                   req.Platform,
		PlatformLike:               req.PlatformLike,
		OsqueryIdentifier:          req.OsqueryIdentifier,
		ComputerName:               req.ComputerName,
		HardwareModel:              req.HardwareModel,
		AutopilotDeviceID:          req.AutopilotDeviceID,
		WindowsZeroTouch:           req.WindowsZeroTouch,
		WindowsZeroTouchInstallKey: req.WindowsZeroTouchInstallKey,
		EntraIDToken:               req.EntraIDToken,
	}, req.EnrollSecret, req.EUAToken)
	if err != nil {
		return enrollOrbitResponse{fleet.EnrollOrbitResponse{Err: err}}, nil
	}
	return enrollOrbitResponse{fleet.EnrollOrbitResponse{OrbitNodeKey: nodeKey}}, nil
}

// windowsEnrollmentAutopilotDeviceID returns the Autopilot device ID a Windows MDM enrollment reported.
func (svc *Service) windowsEnrollmentAutopilotDeviceID(ctx context.Context, enrollmentID uint) (string, error) {
	device, err := svc.ds.MDMWindowsGetEnrolledDeviceByID(ctx, enrollmentID)
	switch {
	case fleet.IsNotFound(err):
		return "", nil
	case err != nil:
		return "", ctxerr.Wrap(ctx, err, "load windows mdm enrollment for its autopilot device id")
	}
	parsed, ok := fleet.ParseNonNilUUID(device.ZTDRegistrationID)
	if !ok {
		return "", nil
	}
	return parsed.String(), nil
}

// linkWindowsEnrollmentFromEUAToken links the user-driven Windows MDM enrollment whose fleetd install command carried euaToken. Fleet
// signs the token for that enrollment, so it names the enrollment exactly, also on devices that report a placeholder serial. Linking
// now, before orbit fetches its config and runs its one-shot setup-experience init, makes the Windows enrollment default fleet apply
// from the start. Without a valid token, osquery links the enrollment once it reports the MDM device ID.
func (svc *Service) linkWindowsEnrollmentFromEUAToken(ctx context.Context, host *fleet.Host, hostInfo fleet.OrbitHostInfo,
	agentEnrolledBefore bool, euaToken string,
) {
	if svc.wstepCertManager == nil {
		return
	}
	claims, err := svc.wstepCertManager.GetEUATokenClaims(euaToken)
	if err != nil {
		// fleetd keeps sending the token it was installed with, so an expired one is expected on every later enrollment.
		level := slog.LevelWarn
		if errors.Is(err, jwt.ErrTokenExpired) {
			level = slog.LevelDebug
		}
		svc.logger.Log(ctx, level, "not linking windows mdm enrollment from an invalid EUA token",
			"err", err, "host_uuid", host.UUID)
		return
	}
	device, err := svc.ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, claims.DeviceID)
	switch {
	case fleet.IsNotFound(err):
		svc.logger.DebugContext(ctx, "no windows mdm enrollment for the EUA token's device ID", "host_uuid", host.UUID,
			"device_id", claims.DeviceID)
		return
	case err != nil:
		svc.logger.ErrorContext(ctx, "failed to load windows mdm enrollment for EUA token link", "err", err, "host_uuid", host.UUID,
			"device_id", claims.DeviceID)
		ctxerr.Handle(ctx, err)
		return
	}
	// The device ID is not unique and the newest enrollment holding it is returned, so the user ties the row to the token.
	if !strings.EqualFold(device.MDMEnrollUserID, claims.UPN) {
		svc.logger.WarnContext(ctx, "windows mdm: not linking an enrollment whose user differs from the EUA token's",
			"device_id", device.MDMDeviceID, "host_uuid", host.UUID)
		return
	}
	// An enrollment already linked to another host keeps that link.
	if device.HostUUID != "" && !strings.EqualFold(device.HostUUID, host.UUID) {
		svc.logger.WarnContext(ctx, "windows mdm: not linking an enrollment that belongs to another host from an EUA token",
			"device_id", device.MDMDeviceID, "host_uuid", host.UUID)
		return
	}
	if device.HostUUID == "" {
		// As with a one-time enroll secret minted for the enrollment, link only a host no agent had enrolled as, and only when
		// the serial the device reported over MDM agrees.
		if agentEnrolledBefore {
			// Routine for a device reset or reimaged outside Fleet: osquery links it once it reports the MDM device ID.
			svc.logger.InfoContext(ctx, "windows mdm: not linking an EUA token's enrollment to a host an agent enrolled as",
				"device_id", device.MDMDeviceID, "host_id", host.ID)
			return
		}
		reportedSerial := ptr.ValOrZero(device.HardwareSerial)
		if reportedSerial != "" && !strings.EqualFold(reportedSerial, hostInfo.HardwareSerial) {
			svc.logger.WarnContext(ctx, "windows mdm: not linking an EUA token's enrollment to a host with another serial",
				"device_id", device.MDMDeviceID, "host_id", host.ID)
			return
		}
	}
	if svc.windowsHostClaimedByOtherHardware(ctx, device, host.UUID, "eua_token_device_id", claims.DeviceID) {
		return
	}
	linked, err := osquery_utils.LinkWindowsHostMDMEnrollment(ctx, svc.logger, svc.ds, host.ID, host.UUID, device.MDMDeviceID, true)
	if osquery_utils.IsWindowsMDMLinkRefused(err) {
		return
	}
	if err != nil {
		svc.logger.ErrorContext(ctx, "failed to link windows mdm enrollment from EUA token",
			"err", err, "host_uuid", host.UUID, "device_id", device.MDMDeviceID)
		ctxerr.Handle(ctx, err)
		return
	}
	if linked {
		// The enrollment predates this host record, so its mdm_enrolled activity was deferred; record it now that there is a host
		// to attribute it to, rather than waiting for the next management session.
		device.HostUUID = host.UUID
		svc.maybeCreateWindowsMDMEnrolledActivity(ctx, device)
	}
}

func (svc *Service) AuthenticateOrbitHost(ctx context.Context, orbitNodeKey string) (*fleet.Host, bool, error) {
	svc.authz.SkipAuthorization(ctx)

	if orbitNodeKey == "" {
		return nil, false, ctxerr.Wrap(ctx, fleet.NewAuthRequiredError("authentication error: missing orbit node key"))
	}

	host, err := svc.ds.LoadHostByOrbitNodeKey(ctx, orbitNodeKey)
	switch {
	case err == nil:
		// OK
	case fleet.IsNotFound(err):
		return nil, false, ctxerr.Wrap(ctx, fleet.NewAuthRequiredError("authentication error: invalid orbit node key"))
	default:
		return nil, false, ctxerr.Wrap(ctx, err, "authentication error orbit")
	}

	if *host.HasHostIdentityCert {
		err = httpsig.VerifyHostIdentity(ctx, svc.ds, host)
		if err != nil {
			return nil, false, ctxerr.Wrap(ctx, fleet.NewAuthRequiredError(fmt.Sprintf("authentication error orbit: %s", err.Error())))
		}
	}

	return host, svc.debugEnabledForHost(ctx, host.ID), nil
}

// euaTokenError records the underlying error on the log line and returns the
// uniform OrbitError shape the rest of EnrollOrbit uses, so an EUA token failure
// is answered with the same status and body as any other enroll failure. A
// cancelled request is passed through so the transport still answers 499.
func euaTokenError(ctx context.Context, err error, msg string) error {
	if errors.Is(err, context.Canceled) {
		return ctxerr.Wrap(ctx, err, msg)
	}
	recordErrorDetail(ctx, err)
	return fleet.OrbitError{Message: msg}
}

// processWindowsEUAToken validates a Fleet-signed EUA token from the Windows MSI
// installer, ensures the IdP account exists, and returns the UPN, device ID,
// and IdP account UUID. The actual host_mdm_idp_accounts row is written by
// the caller after the host row has been created by EnrollOrbit, so that the
// reconcileHostEmailsFromMdmIdpAccounts step inside AssociateHostMDMIdPAccount
// can populate host_emails for the hosts list device_mapping (issue #45066).
func (svc *Service) processWindowsEUAToken(ctx context.Context, hostUUID string, euaToken string) (upn string, deviceID string, idpAcctUUID string, err error) {
	if svc.wstepCertManager == nil {
		// Windows MDM is not configured on this server so the token cannot be validated.
		// Fall back to prompting the user for authentication.
		return "", "", "", fleet.NewOrbitIDPAuthRequiredError()
	}

	claims, tokenErr := svc.wstepCertManager.GetEUATokenClaims(euaToken)
	if tokenErr != nil {
		svc.logger.WarnContext(ctx, "EUA token validation failed, falling back to end user auth prompt",
			"err", tokenErr, "host_uuid", hostUUID)
		return "", "", "", fleet.NewOrbitIDPAuthRequiredError()
	}
	upn = claims.UPN
	deviceID = claims.DeviceID

	_, err = svc.ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, deviceID)
	if err != nil {
		if fleet.IsNotFound(err) {
			svc.logger.WarnContext(ctx, "EUA token device_id not found in windows mdm enrollments, falling back to end user auth prompt",
				"device_id", deviceID, "host_uuid", hostUUID)
			return "", "", "", fleet.NewOrbitIDPAuthRequiredError()
		}
		return "", "", "", euaTokenError(ctx, err, "getting windows mdm enrollment for EUA token")
	}

	idpAcctUUID, err = svc.ensureMDMIdPAccountForUPN(ctx, upn)
	if err != nil {
		return "", "", "", err
	}
	return upn, deviceID, idpAcctUUID, nil
}

// ensureMDMIdPAccountForUPN returns the UUID of the mdm_idp_accounts row for upn, creating it when missing.
func (svc *Service) ensureMDMIdPAccountForUPN(ctx context.Context, upn string) (string, error) {
	// Fetch first so we do not overwrite existing first/last names that may have been populated by SCIM provisioning.
	acct, err := svc.ds.GetMDMIdPAccountByEmail(ctx, upn)
	if err != nil && !fleet.IsNotFound(err) {
		return "", euaTokenError(ctx, err, "getting mdm idp account by email for end user")
	}
	if fleet.IsNotFound(err) {
		if err := svc.ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{Email: upn, Username: upn}); err != nil {
			return "", euaTokenError(ctx, err, "inserting mdm idp account for end user")
		}
		// Re-fetch to get the UUID assigned by the DB.
		acct, err = svc.ds.GetMDMIdPAccountByEmail(ctx, upn)
		if err != nil {
			return "", euaTokenError(ctx, err, "re-fetching mdm idp account after insert for end user")
		}
	}
	if acct == nil {
		return "", fleet.OrbitError{Message: "mdm idp account not found for end user"}
	}
	return acct.UUID, nil
}

// windowsOneTimeSecretEndUser returns the IdP account of the end user who signed in to enroll the Windows MDM enrollment a
// one-time enroll secret was minted for, or "" when that enrollment has no end user, such as a userless Autopilot enrollment.
func (svc *Service) windowsOneTimeSecretEndUser(ctx context.Context, enrollmentID uint) (string, error) {
	device, err := svc.ds.MDMWindowsGetEnrolledDeviceByID(ctx, enrollmentID)
	switch {
	case fleet.IsNotFound(err):
		return "", nil
	case err != nil:
		return "", euaTokenError(ctx, err, "getting windows mdm enrollment of one-time enroll secret")
	}
	if !microsoft_mdm.IsValidUPN(device.MDMEnrollUserID) {
		return "", nil
	}
	return svc.ensureMDMIdPAccountForUPN(ctx, device.MDMEnrollUserID)
}

// recordPendingEndUserAuth keeps the "Fleet asked this device's end user to sign
// in" record in step with the enroll response. The unauthenticated setup
// experience MDM SSO flow refuses any host UUID that is not recorded here.
// endUserAuthChecked says the host was subject to end user auth, so a success
// may have a prompt to clear; other hosts never had one.
func (svc *Service) recordPendingEndUserAuth(ctx context.Context, hostUUID string, enrollErr error, endUserAuthChecked bool) {
	if svc.keyValueStore == nil || hostUUID == "" {
		// Without a store there is nothing to keep in step: the SSO flow reads
		// the same nil store and fails closed.
		return
	}

	switch {
	case fleet.IsOrbitIDPAuthRequired(enrollErr):
		if err := shared_mdm.RecordEndUserAuthPrompt(ctx, svc.keyValueStore, hostUUID, svc.clock.Now()); err != nil {
			svc.logger.ErrorContext(ctx, "recording pending end user auth prompt",
				"err", err, "host_uuid", hostUUID)
		}
	case enrollErr == nil && endUserAuthChecked:
		if err := shared_mdm.ClearEndUserAuthPrompt(ctx, svc.keyValueStore, hostUUID); err != nil {
			svc.logger.ErrorContext(ctx, "clearing pending end user auth prompt",
				"err", err, "host_uuid", hostUUID)
		}
	}
}

// EnrollOrbit enrolls an Orbit instance to Fleet and returns the orbit node key.
func (svc *Service) EnrollOrbit(ctx context.Context, hostInfo fleet.OrbitHostInfo, enrollSecret string, euaToken string) (nodeKey string, err error) {
	// this is not a user-authenticated endpoint
	svc.authz.SkipAuthorization(ctx)

	// With Windows one-time enroll secrets, Fleet sends no EUA token, and one presented anyway isn't bound to the enrolling host.
	// The one-time secret confirms the end user instead.
	if svc.config.MDM.WindowsOneTimeEnrollSecrets {
		euaToken = ""
	}

	// hostInfo goes to the datastore, which has no use for the token.
	entraIDToken := hostInfo.EntraIDToken
	hostInfo.EntraIDToken = ""

	var endUserAuthChecked bool
	defer func() { svc.recordPendingEndUserAuth(ctx, hostInfo.HardwareUUID, err, endUserAuthChecked) }()

	// Force primary reads for the whole handler. EnrollOrbit is a
	// read-after-write flow: the Setup Experience SSO callback and the MSI
	// EUA token path both write to host_mdm_idp_accounts immediately before
	// orbit retries enrollment, and a stale replica read here would silently
	// reintroduce the IdP-association bugs we fixed in #45066 (and could
	// also re-trigger END_USER_AUTH_REQUIRED on the first read of
	// GetMDMIdPAccountByHostUUID). The enrollment endpoint is low-traffic
	// (runs once per device, not on every check-in), so the load impact on
	// the primary is negligible.
	ctx = ctxdb.RequirePrimary(ctx, true)

	// The Autopilot device ID is matched against a GUID and only identifies a Windows device. Anything else is dropped rather
	// than failing the enrollment, which then falls back to the other identifiers.
	if hostInfo.AutopilotDeviceID != "" {
		parsed, ok := fleet.ParseNonNilUUID(hostInfo.AutopilotDeviceID)
		if !ok || hostInfo.Platform != "windows" {
			svc.logger.DebugContext(ctx, "ignoring unusable autopilot device id at orbit enroll", "platform", hostInfo.Platform)
			hostInfo.AutopilotDeviceID = ""
		} else {
			hostInfo.AutopilotDeviceID = parsed.String()
		}
	}

	logging.WithLevel(
		logging.WithExtras(
			ctx,
			"hardware_uuid", hostInfo.HardwareUUID,
			"hardware_serial", hostInfo.HardwareSerial,
			"hostname", hostInfo.Hostname,
			"platform", hostInfo.Platform,
			"platform_like", hostInfo.PlatformLike,
			"osquery_identifier", hostInfo.OsqueryIdentifier,
			"computer_name", hostInfo.ComputerName,
			"hardware_model", hostInfo.HardwareModel,
			"autopilot_device_id", hostInfo.AutopilotDeviceID,
		),
		slog.LevelInfo,
	)

	attempt := enrollmentAttempt{
		plane:          fleet.EnrollmentPlaneOrbit,
		platform:       hostInfo.Platform,
		hardwareUUID:   hostInfo.HardwareUUID,
		hardwareSerial: hostInfo.HardwareSerial,
	}
	var (
		enrollTeamID *uint
		secretOpts   []fleet.DatastoreEnrollOrbitOption
	)
	resolved, err := svc.lookupEnrollSecret(ctx, enrollSecret)
	if err != nil {
		return "", orbitEnrollSecretError(ctx, err)
	}
	oneTime := resolved.oneTime
	if oneTime != nil {
		if !oneTime.MatchesHost(hostInfo.Platform, hostInfo.HardwareUUID, hostInfo.HardwareSerial) {
			svc.recordEnrollmentRejected(ctx, fleet.EnrollmentRejectedOneTimeSecretIdentifierMismatch, oneTime.HostID, attempt)
			return "", fleet.NewAuthFailedError("invalid secret")
		}
		enrollTeamID = oneTime.TeamID
		secretOpts = append(secretOpts, fleet.WithEnrollOrbitOneTimeEnrollSecret(oneTime.ID))
		if enrollmentID := oneTime.WindowsEnrollmentID(); enrollmentID != nil {
			autopilotDeviceID, err := svc.windowsEnrollmentAutopilotDeviceID(ctx, *enrollmentID)
			if err != nil {
				recordErrorDetail(ctx, err)
				return "", fleet.OrbitError{Message: "enroll failed"}
			}
			// We flag autopilot device ID difference. Maybe a device re-registered in Autopilot after it enrolled. The
			// enrollment's ID is used either way.
			if hostInfo.AutopilotDeviceID != "" && autopilotDeviceID != "" && hostInfo.AutopilotDeviceID != autopilotDeviceID {
				svc.logger.WarnContext(ctx, "orbit enroll: autopilot device id differs from the one-time secret's enrollment, using the enrollment's",
					"enrollment_id", *enrollmentID, "presented_autopilot_device_id", hostInfo.AutopilotDeviceID,
					"enrollment_autopilot_device_id", autopilotDeviceID)
			}
			hostInfo.AutopilotDeviceID = autopilotDeviceID
		}
	} else {
		enrollTeamID = resolved.shared.TeamID
		secretOpts = append(secretOpts, fleet.WithEnrollOrbitRejectSharedSecretForAppleMDMHosts(svc.config.MDM.AppleOneTimeEnrollSecrets))
	}

	identifier := hostInfo.OsqueryIdentifier
	if identifier == "" {
		identifier = hostInfo.HardwareUUID
	}

	identityCert, err := svc.ds.GetHostIdentityCertByName(ctx, identifier)
	if err != nil && !fleet.IsNotFound(err) {
		recordErrorDetail(ctx, err)
		return "", fleet.OrbitError{Message: "loading certificate"}
	}

	// If an identity certificate exists for this host, make sure the request had an HTTP message signature with the matching certificate.
	hostIdentityCert, httpSigPresent := httpsig.FromContext(ctx)
	if identityCert != nil {
		if !httpSigPresent {
			svc.recordEnrollmentRejected(ctx, fleet.EnrollmentRejectedHostIdentityCertRequired, identityCert.HostID, attempt)
			return "", fleet.NewAuthFailedError("authentication error: missing HTTP signature")
		}
		if identityCert.SerialNumber != hostIdentityCert.SerialNumber {
			svc.recordEnrollmentRejected(ctx, fleet.EnrollmentRejectedHostIdentityCertRequired, identityCert.HostID, attempt)
			return "", fleet.NewAuthFailedError("authentication error: certificate serial number mismatch")
		}
	} else if httpSigPresent { // but we couldn't find the cert in DB
		return "", fleet.NewAuthFailedError("authentication error: certificate matching HTTP message signature not found")
	}

	orbitNodeKey, err := server.GenerateRandomText(svc.config.Osquery.NodeKeySize)
	if err != nil {
		recordErrorDetail(ctx, err)
		return "", fleet.OrbitError{Message: "failed to generate orbit node key"}
	}

	appConfig, err := svc.ds.AppConfig(ctx)
	if err != nil {
		recordErrorDetail(ctx, err)
		return "", fleet.OrbitError{Message: "app config load failed"}
	}
	isEndUserAuthRequired := appConfig.MDM.MacOSSetup.EnableEndUserAuthentication
	// If the secret is for a team, get the team config as well.
	if enrollTeamID != nil {
		team, err := svc.ds.TeamLite(ctx, *enrollTeamID)
		if err != nil {
			recordErrorDetail(ctx, err)
			return "", fleet.OrbitError{Message: "failed to get fleet config"}
		}
		isEndUserAuthRequired = team.Config.MDM.MacOSSetup.EnableEndUserAuthentication
	}
	var zeroTouchRefusal string
	switch {
	case !hostInfo.WindowsZeroTouch:
	case hostInfo.Platform != "windows":
		zeroTouchRefusal = fleet.WindowsZeroTouchRefusedNotWindows
	// MySQL matches a whitespace-only UUID to an empty one, so it counts as missing.
	case strings.TrimSpace(hostInfo.HardwareUUID) == "":
		zeroTouchRefusal = fleet.WindowsZeroTouchRefusedNoUUID
	case !appConfig.MDM.WindowsEnabledAndConfigured:
		zeroTouchRefusal = fleet.WindowsZeroTouchRefusedMDMOff
	case !license.IsPremium(ctx):
		zeroTouchRefusal = fleet.WindowsZeroTouchRefusedNotPremium
	}
	windowsZeroTouch := hostInfo.WindowsZeroTouch && zeroTouchRefusal == ""

	var hostCreated, agentEnrolledBefore bool
	enrollOpts := append([]fleet.DatastoreEnrollOrbitOption{
		fleet.WithEnrollOrbitMDMEnabled(appConfig.MDM.EnabledAndConfigured),
		fleet.WithEnrollOrbitHostInfo(hostInfo),
		fleet.WithEnrollOrbitNodeKey(orbitNodeKey),
		fleet.WithEnrollOrbitTeamID(enrollTeamID),
		fleet.WithEnrollOrbitIdentityCert(identityCert),
		fleet.WithEnrollOrbitCreated(&hostCreated),
		fleet.WithEnrollOrbitAgentEnrolledBefore(&agentEnrolledBefore),
		fleet.WithEnrollOrbitRejectSharedSecretForWindowsMDMHosts(rejectSharedSecretForWindowsMDMHosts(svc.config.MDM, appConfig)),
		fleet.WithEnrollOrbitRejectSharedSecretForAndroidMDMHosts(rejectSharedSecretForAndroidMDMHosts(svc.config.MDM, appConfig)),
	}, secretOpts...)

	// A Windows host back from a reset belongs to its next end user, so the previous one is forgotten and the host doesn't
	// count as already enrolled for end user authentication. The matched host's stored platform decides, not the reported one.
	var windowsResetDone bool
	if hostInfo.HardwareUUID != "" {
		windowsResetDone, err = svc.ds.ClearEndUserAfterWindowsReset(ctx, enrollOpts...)
		if err != nil {
			recordErrorDetail(ctx, err)
			return "", fleet.OrbitError{Message: "failed to clear end user after reset"}
		}
	}

	// The device asserts zero-touch, and holding it replaces end user authentication at enrollment: a held host gets no profiles,
	// scripts or software until its end user signs in with the IdP at the Windows sign-in screen. So only a device in Windows setup
	// is held, which is a new host, one that never reported osquery, or one back from a reset. Otherwise anyone with an enroll
	// secret and a host's UUID could hold a managed host.
	if windowsZeroTouch {
		windowsZeroTouch, zeroTouchRefusal, err = svc.ds.WindowsZeroTouchHoldAllowed(ctx, hostInfo, appConfig.MDM.EnabledAndConfigured,
			windowsResetDone)
		if err != nil {
			recordErrorDetail(ctx, err)
			return "", fleet.OrbitError{Message: "failed to check windows zero-touch hold"}
		}
	}
	// fleetd then waits at the Windows sign-in screen, and the reason says how IT gets the device going again.
	if hostInfo.WindowsZeroTouch && !windowsZeroTouch {
		svc.logger.WarnContext(ctx, "not holding windows zero-touch host for the sign-in screen", "host_uuid", hostInfo.HardwareUUID,
			"reason", zeroTouchRefusal)
	}

	if windowsZeroTouch {
		// Clears a prompt from an earlier enrollment once this one succeeds, so a sign-in without the token can't replace the end user.
		endUserAuthChecked = true
		hold := fleet.WindowsZeroTouchEnrollHoldNew
		if windowsResetDone {
			hold = fleet.WindowsZeroTouchEnrollHoldAfterReset
		}
		enrollOpts = append(enrollOpts, fleet.WithEnrollOrbitWindowsZeroTouchHold(hold))
	}

	var euaIdpAcctUUID string

	if isEndUserAuthRequired && !windowsZeroTouch {
		if hostInfo.HardwareUUID == "" {
			return "", fleet.OrbitError{Message: "failed to get IdP account: hardware uuid is empty"}
		}
		endUserAuthChecked = true
		// Try to find an IdP account for this host.
		idpAccount, err := svc.ds.GetMDMIdPAccountByHostUUID(ctx, hostInfo.HardwareUUID)
		if err != nil {
			recordErrorDetail(ctx, err)
			return "", fleet.OrbitError{Message: "failed to get IdP account"}
		}
		if idpAccount == nil {
			h := fleet.Host{
				Platform:     hostInfo.Platform,
				PlatformLike: hostInfo.PlatformLike,
			}
			platform := h.FleetPlatform()
			// The AllowOrbitEndUserAuthBypass escape hatch lets clients that do not
			// advertise the end-user auth capability enroll anyway — pre-EUA agents,
			// installers built with `fleetctl package --bypass-end-user-auth`, and macOS
			// fleetd (which never advertises it because MDM enrollment normally handles
			// end user auth on macOS). It defaults to true; set it to false to strictly
			// enforce end user auth on every platform.
			mp, capsOK := capabilities.FromContext(ctx)
			clientSupportsEUA := capsOK && mp.Has(fleet.CapabilityEndUserAuth)
			// The end user signed in to enroll the MDM enrollment this secret was minted for, and the secret was delivered only over
			// that enrollment's MDM channel and is single use.
			var oneTimeSecretIdPAcctUUID string
			if enrollmentID := oneTime.WindowsEnrollmentID(); enrollmentID != nil && platform == "windows" {
				oneTimeSecretIdPAcctUUID, err = svc.windowsOneTimeSecretEndUser(ctx, *enrollmentID)
				if err != nil {
					return "", err
				}
			}
			switch {
			case oneTimeSecretIdPAcctUUID != "":
				euaIdpAcctUUID = oneTimeSecretIdPAcctUUID
			case platform == "windows" && euaToken != "":
				// A Windows host already authenticated during MDM enrollment and the
				// EUA token was passed by the MSI installer.
				_, _, idpAcctUUID, err := svc.processWindowsEUAToken(ctx, hostInfo.HardwareUUID, euaToken)
				if err != nil {
					return "", err
				}
				euaIdpAcctUUID = idpAcctUUID
				// Continue enrollment — do not return END_USER_AUTH_REQUIRED.
			case platform == "linux" && entraIDToken != "":
				idpAcctUUID, err := svc.processLinuxEntraIDToken(ctx, hostInfo.HardwareUUID, entraIDToken)
				if err != nil {
					return "", err
				}
				euaIdpAcctUUID = idpAcctUUID
			case svc.config.MDM.AllowOrbitEndUserAuthBypass && !clientSupportsEUA:
				svc.logger.WarnContext(ctx, "allowing enrollment without end-user authentication: end-user auth bypass is enabled and the client does not support end-user auth",
					"host_uuid", hostInfo.HardwareUUID,
					"platform", platform)
				// Continue enrollment — do not return END_USER_AUTH_REQUIRED.
			default:
				// A host that already exists in Fleet and was previously orbit-enrolled is re-enrolling (e.g. after a
				// service restart, node key file loss, or osquery DB rebuild), not enrolling for the first time. We must not
				// prompt for end user authentication again. See https://github.com/fleetdm/fleet/issues/46300.
				previouslyEnrolled, err := svc.ds.HostPreviouslyOrbitEnrolled(ctx, hostInfo, appConfig.MDM.EnabledAndConfigured)
				if err != nil {
					recordErrorDetail(ctx, err)
					return "", fleet.OrbitError{Message: "failed to check for prior orbit enrollment"}
				}
				if !previouslyEnrolled || windowsResetDone {
					// Report the unauthenticated host and let Orbit handle it (e.g. by prompting the user to authenticate).
					// Dereference the team ID so the log shows the numeric value; leave it nil for a global enroll secret.
					var teamID any
					if enrollTeamID != nil {
						teamID = *enrollTeamID
					}
					svc.logger.WarnContext(
						ctx, "blocking enrollment: end-user authentication required but not completed",
						"host_uuid", hostInfo.HardwareUUID,
						"hardware_serial", hostInfo.HardwareSerial,
						"platform", platform,
						"fleet_id", teamID,
					)
					authErr := fleet.NewOrbitIDPAuthRequiredError()
					authErr.EntraTokenRequest = svc.entraEUATokenRequest(ctx, platform, hostInfo.HardwareUUID)
					return "", authErr
				}
				svc.logger.InfoContext(ctx, "allowing re-enrollment without end-user authentication: host previously orbit-enrolled",
					"host_uuid", hostInfo.HardwareUUID)
			}
		}
	}

	host, err := svc.ds.EnrollOrbit(ctx, enrollOpts...)
	if err != nil {
		if rejected, ok := errors.AsType[*fleet.EnrollmentRejectedError](err); ok {
			svc.recordEnrollmentRejected(ctx, rejected.Reason, rejectedHostID(rejected, oneTime), attempt)
			svc.maybeResendAndroidAgentEnrollSecret(ctx, appConfig, rejected)
			return "", fleet.NewAuthFailedError("invalid secret")
		}
		recordErrorDetail(ctx, err)
		return "", fleet.OrbitError{Message: "failed to enroll"}
	}
	if host == nil {
		return "", fleet.OrbitError{Message: "failed to enroll"}
	}

	// fleetd enrolls orbit before osquery, so this is usually where the hosts row is created.
	// Raise the report cap for it right away so its first results are not rejected while the
	// cached host count waits for the cleanup cron to refresh it.
	if hostCreated && svc.liveQueryStore != nil {
		if err := svc.liveQueryStore.IncrQueryReportsHostCount(1); err != nil {
			svc.logger.DebugContext(ctx, "incr query reports host count in redis", "err", err, "host_id", host.ID)
		}
	}

	platform := host.FleetPlatform()

	// Now that EnrollOrbit has created the hosts row, reconcile host_emails with
	// any IdP association that was written before this point — either by
	// processWindowsEUAToken above (Windows MSI) or by the Orbit Setup
	// Experience SSO callback (Linux/Windows, ee/server/service/mdm.go). Without
	// this, the hosts list endpoint returns device_mapping: null even though
	// the single-host endpoint shows IdP info via SCIM (issue #45066).
	//
	// Scoped to Linux and Windows only: macOS hosts reconcile host_emails via
	// ReconcileMDMAppleEnrollRef during MDM enrollment.
	if isEndUserAuthRequired && (platform == "linux" || platform == "windows") {
		idpAcctUUID := euaIdpAcctUUID
		if idpAcctUUID == "" {
			// No EUA token in this request — see if the SSO callback already
			// wrote a host_mdm_idp_accounts row for this host UUID.
			if idp, err := svc.ds.GetMDMIdPAccountByHostUUID(ctx, hostInfo.HardwareUUID); err != nil {
				svc.logger.ErrorContext(ctx, "failed to look up mdm idp account for reconciliation",
					"err", err, "host_uuid", hostInfo.HardwareUUID)
			} else if idp != nil {
				idpAcctUUID = idp.UUID
			}
		}
		if idpAcctUUID != "" {
			previousAcctUUID, err := svc.ds.AssociateHostMDMIdPAccount(ctx, hostInfo.HardwareUUID, idpAcctUUID)
			if err != nil {
				svc.logger.ErrorContext(ctx, "failed to associate host with mdm idp account post-enrollment",
					"err", err, "host_uuid", hostInfo.HardwareUUID, "idp_acct_uuid", idpAcctUUID)
			} else {
				shared_mdm.LogHostIdPAccountLinkChange(ctx, svc.ds, svc.NewActivity, svc.logger, hostInfo.HardwareUUID, previousAcctUUID, idpAcctUUID)
			}
		}
	}

	if enrollmentID := oneTime.WindowsEnrollmentID(); enrollmentID != nil {
		// The secret was minted for a specific Windows MDM enrollment and delivered only over that enrollment's own MDM
		// channel, so presenting it identifies the enrollment outright. Prefer it since it is the best trust path.
		svc.linkWindowsEnrollmentFromOneTimeSecret(ctx, host, *enrollmentID)
	} else if platform == "windows" && appConfig.MDM.WindowsEnabledAndConfigured && euaToken != "" &&
		!svc.config.MDM.WindowsOneTimeEnrollSecrets {
		// With one-time enroll secrets, Fleet's fleetd install command carries one, and the branch above links its enrollment.
		// A token that signed in the end user above links here too, with the same checks.
		svc.linkWindowsEnrollmentFromEUAToken(ctx, host, hostInfo, agentEnrolledBefore, euaToken)
	}

	// Associate the newly-enrolled host with a SCIM user if applicable.
	// Do this only for linux and windows devices, as macOS devices
	// are associated during MDM enrollment.
	if platform == "linux" || platform == "windows" {
		svc.logger.DebugContext(ctx, "attempting to associate enrolled host with SCIM user", "host_id", host.ID, "platform", platform)
		if err := svc.ds.MaybeAssociateHostWithScimUser(ctx, host.ID); err != nil {
			svc.logger.ErrorContext(ctx, "failed to associate enrolled host with SCIM user", "err", err, "host_id", host.ID)
		}
	}

	if err := svc.NewActivity(
		ctx,
		nil,
		fleet.ActivityTypeFleetEnrolled{
			HostID:          host.ID,
			HostSerial:      hostInfo.HardwareSerial,
			HostDisplayName: host.DisplayName(),
		},
	); err != nil {
		svc.logger.ErrorContext(ctx, "record fleet enroll activity", "err", err)
	}

	// Non-fatal: enrollment must succeed even if the debug stamp fails.
	if err := svc.maybeStampOrbitDebugFromAgentOptions(ctx, host, appConfig); err != nil {
		svc.logger.ErrorContext(ctx, "failed to stamp orbit debug from agent options on enroll", "err", err)
	}

	return orbitNodeKey, nil
}

// maybeStampOrbitDebugFromAgentOptions stamps orbit_debug_until = now()+duration
// when the host's effective agent options set debug_logging_on_enroll_duration.
func (svc *Service) maybeStampOrbitDebugFromAgentOptions(ctx context.Context, host *fleet.Host, appConfig *fleet.AppConfig) error {
	rawOpts, err := svc.loadAgentOptionsForHost(ctx, host, appConfig)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "load agent options for enroll debug stamp")
	}
	if len(rawOpts) == 0 {
		return nil
	}

	var opts fleet.AgentOptions
	if err := json.Unmarshal(rawOpts, &opts); err != nil {
		return ctxerr.Wrap(ctx, err, "unmarshal agent options for enroll debug stamp")
	}
	if opts.Orbit == nil || opts.Orbit.DebugLoggingOnEnrollDuration <= 0 {
		return nil
	}

	// Defense in depth: validator already caps on write.
	seconds := min(opts.Orbit.DebugLoggingOnEnrollDuration, fleet.MaxOrbitDebugLoggingOnEnrollDurationSeconds)
	duration := time.Duration(seconds) * time.Second

	until := svc.clock.Now().Add(duration).UTC().Truncate(time.Second)
	if err := svc.ds.ExtendHostOrbitDebugUntil(ctx, host.ID, until); err != nil {
		return ctxerr.Wrap(ctx, err, "set orbit_debug_until on enroll")
	}
	svc.logger.InfoContext(
		ctx, "stamped orbit debug logging on enroll",
		"host_id", host.ID,
		"fleet_id", host.TeamID,
		"orbit_debug_until", until,
		"duration", duration.String(),
	)
	return nil
}

// loadAgentOptionsForHost returns the team's agent_options if the host is in
// a team, otherwise the global options from AppConfig.
func (svc *Service) loadAgentOptionsForHost(ctx context.Context, host *fleet.Host, appConfig *fleet.AppConfig) (json.RawMessage, error) {
	if host.TeamID != nil {
		opts, err := svc.ds.TeamAgentOptions(ctx, *host.TeamID)
		if err != nil {
			return nil, err
		}
		if opts == nil {
			return nil, nil
		}
		return *opts, nil
	}
	if appConfig.AgentOptions == nil {
		return nil, nil
	}
	return *appConfig.AgentOptions, nil
}

func getOrbitConfigEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	cfg, err := svc.GetOrbitConfig(ctx)
	if err != nil {
		return fleet.OrbitGetConfigResponse{Err: err}, nil
	}
	return fleet.OrbitGetConfigResponse{OrbitConfig: cfg}, nil
}

// resolveOrbitDebugLogging returns the merged command_line_flags and the
// *bool to set on OrbitConfig.DebugLogging. When the host's orbit_debug_until
// is unset or expired, returns (flags unchanged, nil). When active, merges
// verbose=true into the flags map without clobbering admin-specified values.
func resolveOrbitDebugLogging(ctx context.Context, host *fleet.Host, flags json.RawMessage) (json.RawMessage, *bool, error) {
	if host == nil || host.OrbitDebugUntil == nil || !host.OrbitDebugUntil.After(time.Now()) {
		return flags, nil, nil
	}

	adminFlags := map[string]any{}
	if len(flags) > 0 {
		if err := json.Unmarshal(flags, &adminFlags); err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "orbit debug logging: parse command_line_flags")
		}
	}
	if _, ok := adminFlags["verbose"]; !ok {
		adminFlags["verbose"] = true
	}

	merged, err := json.Marshal(adminFlags)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "orbit debug logging: marshal merged flags")
	}
	debug := true
	return merged, &debug, nil
}

// orbitConfigOnboardingWindow is how long after osquery enrolls a host keeps
// polling its orbit config at the default interval with orbit config nudges
// enabled.
const orbitConfigOnboardingWindow = time.Hour

// GetOrbitConfig returns the host's orbit config. With orbit config nudges enabled, connected agents poll it rarely, so
// a write changing its output must notify them: per-host writes via mysql's notifyOrbitConfig, fleet-wide and global
// ones via the orbitconfig_notify datastore decorator. A missed write is only picked up by the slow fallback poll.
func (svc *Service) GetOrbitConfig(ctx context.Context) (fleet.OrbitConfig, error) {
	// this is not a user-authenticated endpoint
	svc.authz.SkipAuthorization(ctx)

	host, ok := hostctx.FromContext(ctx)
	if !ok {
		return fleet.OrbitConfig{}, fleet.OrbitError{Message: "internal error: missing host from request context"}
	}
	recordOrbitConfigFallbackChanges(ctx, svc.logger, host.ID)

	appConfig, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return fleet.OrbitConfig{}, err
	}

	mdmInfo, err := svc.ds.GetHostMDM(ctx, host.ID)
	if err != nil && !fleet.IsNotFound(err) {
		return fleet.OrbitConfig{}, ctxerr.Wrap(ctx, err, "retrieving host mdm info")
	}

	// Derive the Fleet-MDM connection state from the host_mdm data fetched above rather than issuing a separate
	// IsHostConnectedToFleetMDM query.
	isConnectedToFleetMDM := mdmInfo != nil && mdmInfo.ConnectedToFleet

	windowsZeroTouch, windowsZeroTouchHeld, err := svc.windowsZeroTouchOrbitConfig(ctx, host, appConfig)
	if err != nil {
		return fleet.OrbitConfig{}, err
	}

	// set the host's orbit notifications for macOS MDM
	var notifs fleet.OrbitConfigNotifications
	if appConfig.MDM.EnabledAndConfigured && host.IsOsqueryEnrolled() && host.Platform == "darwin" {
		needsDEPEnrollment := mdmInfo != nil && !mdmInfo.Enrolled && host.IsDEPAssignedToFleet()

		if needsDEPEnrollment {
			notifs.RenewEnrollmentProfile = true
		}

		manualMigrationEligible, err := fleet.IsEligibleForManualMigration(host, mdmInfo, isConnectedToFleetMDM)
		if err != nil {
			return fleet.OrbitConfig{}, ctxerr.Wrap(ctx, err, "checking manual migration eligibility")
		}

		if appConfig.MDM.MacOSMigration.Enable &&
			(fleet.IsEligibleForDEPMigration(host, mdmInfo, isConnectedToFleetMDM) || manualMigrationEligible) {
			notifs.NeedsMDMMigration = true
		}

		if isConnectedToFleetMDM {
			// If there is no software or script configured for setup experience and this is the
			// first time orbit is calling the /config endpoint, then this host
			// will not have a row in host_mdm_apple_awaiting_configuration.
			// On subsequent calls to /config, the host WILL have a row in
			// host_mdm_apple_awaiting_configuration.
			inSetupAssistant, err := svc.ds.GetHostAwaitingConfiguration(ctx, host.UUID)
			if err != nil && !fleet.IsNotFound(err) {
				return fleet.OrbitConfig{}, ctxerr.Wrap(ctx, err, "checking if host is in setup experience")
			}

			if inSetupAssistant {
				notifs.RunSetupExperience = true
			}

			if inSetupAssistant {
				// If the client is running a fleetd that doesn't support setup
				// experience, then we should fall back to the "old way" of releasing
				// the device.
				mp, ok := capabilities.FromContext(ctx)
				if !ok || !mp.Has(fleet.CapabilitySetupExperience) {
					svc.logger.DebugContext(ctx, "host doesn't support setup experience, falling back to worker-based device release", "host_uuid", host.UUID)
					if err := svc.processReleaseDeviceForOldFleetd(ctx, host); err != nil {
						return fleet.OrbitConfig{}, err
					}
				}
			}
		}
	}

	// set the host's orbit notifications for Windows MDM
	if appConfig.MDM.WindowsEnabledAndConfigured && !appConfig.MDM.EnableTurnOnWindowsMDMManually {
		needsEnrollment := isEligibleForWindowsMDMEnrollment(host, mdmInfo)
		needsMigration := !needsEnrollment && appConfig.MDM.WindowsMigrationEnabled && isEligibleForWindowsMDMMigration(host, mdmInfo)
		if needsEnrollment || needsMigration {
			// checkWindowsMDMUUIDOwner would refuse the enrollment, and fleetd would retry it on every config fetch. A migration would
			// also unenroll the device from its current MDM first.
			ownerID, err := svc.ds.GetWindowsMDMUUIDOwner(ctx, host.UUID)
			if err != nil {
				return fleet.OrbitConfig{}, ctxerr.Wrap(ctx, err, "get windows mdm owner of host uuid")
			}
			if ownerID != 0 && ownerID != host.ID {
				svc.logger.DebugContext(ctx, "not asking host to enroll in windows mdm: another host with the same hardware UUID owns its MDM",
					"host_id", host.ID, "host_uuid", host.UUID, "owner_host_id", ownerID, "migration", needsMigration)
				needsEnrollment, needsMigration = false, false
			}
		}
		if needsEnrollment {
			discoURL, err := microsoft_mdm.ResolveWindowsMDMDiscovery(appConfig.ServerSettings.ServerURL)
			if err != nil {
				return fleet.OrbitConfig{}, err
			}
			notifs.WindowsMDMDiscoveryEndpoint = discoURL
			notifs.NeedsProgrammaticWindowsMDMEnrollment = true
		} else if needsMigration {
			notifs.NeedsMDMMigration = true

			// Set the host to refetch the "critical queries" quickly for some time,
			// to improve ingestion time of the unenroll and make the host eligible to
			// enroll into Fleet faster.
			if host.RefetchCriticalQueriesUntil == nil {
				refetchUntil := svc.clock.Now().Add(fleet.RefetchMDMUnenrollCriticalQueryDuration)
				host.RefetchCriticalQueriesUntil = &refetchUntil
				if err := svc.ds.UpdateHostRefetchCriticalQueriesUntil(ctx, host.ID, &refetchUntil); err != nil {
					return fleet.OrbitConfig{}, err
				}
			}
		}
	}
	if !appConfig.MDM.WindowsEnabledAndConfigured {
		if host.IsEligibleForWindowsMDMUnenrollment(isConnectedToFleetMDM) {
			notifs.NeedsProgrammaticWindowsMDMUnenrollment = true
		}
	}

	// Check if Windows host is in Autopilot setup experience. When awaiting_configuration is Pending or Active,
	// orbit should run the setup experience to install software during the ESP.
	//
	// We also gate on WindowsEnabledAndConfigured: if Windows MDM is being turned off, the unenrollment branch
	// above sets NeedsProgrammaticWindowsMDMUnenrollment, and we must not also set RunSetupExperience for the
	// same orbit response.
	if appConfig.MDM.WindowsEnabledAndConfigured &&
		host.Platform == "windows" &&
		isConnectedToFleetMDM {
		// One query returns the ESP awaiting-configuration value, whether the host has queued commands, and the persisted sync capability.
		state, err := svc.ds.GetMDMWindowsHostConfigState(ctx, host.UUID)
		if err != nil && !fleet.IsNotFound(err) {
			return fleet.OrbitConfig{}, ctxerr.Wrap(ctx, err, "checking Windows host config state")
		}
		if state != nil {
			// Setup waits for the host's profiles, which need the enrollment.
			if windowsZeroTouch != nil && windowsZeroTouch.Status != fleet.WindowsZeroTouchCompleted {
				svc.refetchWindowsZeroTouchHostWithUnmovedEnrollment(ctx, host, state)
			}

			// The live X-Fleet-Capabilities header is only present on this orbit-config request. Persist it (on change) so the OMA-DM
			// management session, which has no such header, can gate poll relaxation on the stored value. Best-effort: a failed write
			// self-heals on the next poll.
			syncCapable := false
			mlaCapable := false
			pinCapable := false
			if mp, ok := capabilities.FromContext(ctx); ok {
				syncCapable = mp.Has(fleet.CapabilityWindowsMDMSync)
				mlaCapable = mp.Has(fleet.CapabilityWindowsManagedLocalAccount)
				pinCapable = mp.Has(fleet.CapabilityWindowsBitLockerPIN)
			}
			if syncCapable != state.FleetdSyncCapable {
				if err := svc.ds.SetMDMWindowsEnrollmentFleetdSyncCapable(ctx, host.UUID, syncCapable); err != nil {
					svc.logger.WarnContext(ctx, "persisting Windows MDM sync capability", "host_uuid", host.UUID, "err", err)
				}
			}
			if pinCapable != state.FleetdBitLockerPINCapable {
				if err := svc.ds.SetMDMWindowsEnrollmentFleetdBitLockerPINCapable(ctx, host.UUID, pinCapable); err != nil {
					svc.logger.WarnContext(ctx, "persisting Windows BitLocker PIN capability", "host_uuid", host.UUID, "err", err)
				}
			}

			// Hand over a startup PIN the end user submitted.
			if pinCapable && state.BitLockerPINRequestPending {
				if err := svc.setBitLockerPINNotification(ctx, &notifs, host); err != nil {
					return fleet.OrbitConfig{}, ctxerr.Wrap(ctx, err, "setting bitlocker pin notification")
				}
			}

			// Ask a capable premium fleetd to create and escrow the Windows managed local admin account when the host's fleet has the
			// setting enabled. The request stops once the host escrows a password for this enrollment. Re-enrolling deletes the enrollment
			// row and with it the flag, so a re-imaged device is asked again.
			//
			// A rotation reuses the same notification: provisioning resets the password of an account fleetd already owns.
			if mlaCapable && (!state.ManagedLocalAccountEscrowed || state.ManagedLocalAccountRotationRequested) {
				if lic, _ := license.FromContext(ctx); lic != nil && lic.IsPremium() {
					if state.ManagedLocalAccountRotationRequested {
						// An explicit rotation is honored even if the setting was turned off since, matching macOS, where the
						// MDM command never consults the setting.
						notifs.CreateWindowsManagedLocalAccount = true
					} else {
						enabled, err := svc.windowsManagedLocalAccountEnabled(ctx, host, appConfig)
						if err != nil {
							return fleet.OrbitConfig{}, ctxerr.Wrap(ctx, err, "checking windows managed local account setting")
						}
						notifs.CreateWindowsManagedLocalAccount = enabled
					}
				}
			}

			switch {
			case state.AwaitingConfiguration == fleet.WindowsMDMAwaitingConfigurationPending ||
				state.AwaitingConfiguration == fleet.WindowsMDMAwaitingConfigurationActive:
				// During the Autopilot ESP, the setup experience flow delivers queued commands.
				notifs.RunSetupExperience = true
			case state.HasPendingCommands:
				// Outside the ESP: if this host's fleetd can start an on-demand OMA-DM session, ask it to sync now so queued commands apply
				// without waiting for the poll.
				if syncCapable {
					notifs.WindowsMDMSyncRequest = true
				}
			}
		}
	}

	// load the (active, ready to execute) pending script executions for that host
	pending, err := svc.ds.ListReadyToExecuteScriptsForHost(ctx, host.ID)
	if err != nil {
		return fleet.OrbitConfig{}, err
	}
	if len(pending) > 0 {
		execIDs := make([]string, 0, len(pending))
		for _, p := range pending {
			execIDs = append(execIDs, p.ExecutionID)
		}
		notifs.PendingScriptExecutionIDs = execIDs
	}

	if host.IsLUKSSupported() && host.DiskEncryptionEnabled != nil && *host.DiskEncryptionEnabled {
		escrow, err := svc.ds.GetHostEscrowState(ctx, host.ID)
		if err != nil {
			return fleet.OrbitConfig{}, ctxerr.Wrap(ctx, err, "getting host escrow state for linux escrow")
		}
		notifs.RunDiskEncryptionEscrow = escrow.Pending
	}
	if notifs.RunDiskEncryptionEscrow {
		// Escrow can be turned off after a host is already pending; without this
		// the user is asked for their passphrase and EscrowLUKSData then discards
		// it. Read only once the host is otherwise eligible, which is rare.
		//
		// Not folded into setDiskEncryptionNotifications: that function requires
		// MDM to be configured and the host connected to it, neither of which
		// applies to Linux escrow.
		diskEncryption, err := svc.ds.GetConfigEnableDiskEncryption(ctx, host.TeamID)
		if err != nil {
			return fleet.OrbitConfig{}, ctxerr.Wrap(ctx, err, "getting disk encryption settings for linux escrow")
		}
		notifs.RunDiskEncryptionEscrow = diskEncryption.LinuxEscrowEnabled
	}

	// load the (active, ready to execute) pending software install executions for that host
	pendingInstalls, err := svc.ds.ListReadyToExecuteSoftwareInstalls(ctx, host.ID)
	if err != nil {
		return fleet.OrbitConfig{}, err
	}
	if len(pendingInstalls) > 0 {
		notifs.PendingSoftwareInstallerIDs = pendingInstalls
	}

	// The WebSocket transport directive is server-config driven and applies to
	// all hosts regardless of team.
	var wsTransport *fleet.OrbitWebSocketTransportConfig
	if svc.config.WebSocket.TransportEnabled {
		wsTransport = &fleet.OrbitWebSocketTransportConfig{Enabled: true}
		// Onboarding hosts keep the default poll interval: many flags depend
		// on state ingested from osquery (host_mdm, the Windows MDM enrollment
		// link), which doesn't notify agents.
		// Orbit and Apple MDM enrollment create the host before osquery
		// enrolls, with osquery_host_id set and last_enrolled_at at the
		// "never" sentinel; only osquery enrollment moves it.
		osqueryEnrolled := host.IsOsqueryEnrolled() && host.LastEnrolledAt.After(common_mysql.GetDefaultNonZeroTime())
		onboarding := !osqueryEnrolled || svc.clock.Now().Sub(host.LastEnrolledAt) < orbitConfigOnboardingWindow
		if svc.config.WebSocket.OrbitConfigEnabled && !onboarding {
			wsTransport.OrbitConfigPollInterval = new(int(svc.config.WebSocket.OrbitConfigPollInterval.Seconds()))
		}
		// Onboarding hosts keep osquery's TLS config plugin, which retries
		// osquery enrollment on every refresh; orbit's doesn't. Switching
		// restarts orbit once (the config plugin is a command-line flag).
		if svc.config.WebSocket.OsqueryConfigEnabled && !onboarding {
			wsTransport.OsqueryConfigPollInterval = new(int(svc.config.WebSocket.OsqueryConfigPollInterval.Seconds()))
		}
		// No onboarding gate: Fleet Desktop doesn't depend on osquery
		// enrollment, and its inputs ingested from osquery reach it on the
		// fallback poll either way.
		if svc.config.WebSocket.DesktopEnabled {
			wsTransport.DesktopPollInterval = new(int(svc.config.WebSocket.DesktopPollInterval.Seconds()))
		}
	}

	entraDeviceTokenReq, err := svc.entraDeviceTokenRequest(ctx, host)
	if err != nil {
		return fleet.OrbitConfig{}, err
	}

	// team ID is not nil, get team specific flags and options
	if host.TeamID != nil {
		teamAgentOptions, err := svc.ds.TeamAgentOptions(ctx, *host.TeamID)
		if err != nil {
			return fleet.OrbitConfig{}, err
		}

		var opts fleet.AgentOptions
		if teamAgentOptions != nil && len(*teamAgentOptions) > 0 {
			if err := json.Unmarshal(*teamAgentOptions, &opts); err != nil {
				return fleet.OrbitConfig{}, err
			}
		}

		// Fall back to the global app config's script execution timeout when the
		// team has no explicit override. Other agent-options fields are intentionally
		// not inherited from the global config.
		if opts.ScriptExecutionTimeout == 0 && appConfig.AgentOptions != nil {
			var globalOpts fleet.AgentOptions
			if err := json.Unmarshal(*appConfig.AgentOptions, &globalOpts); err != nil {
				return fleet.OrbitConfig{}, ctxerr.Wrap(ctx, err, "unmarshal global agent options for script timeout fallback")
			}
			opts.ScriptExecutionTimeout = globalOpts.ScriptExecutionTimeout
		}

		extensionsFiltered, err := svc.filterExtensionsForHost(ctx, opts.Extensions, host)
		if err != nil {
			return fleet.OrbitConfig{}, err
		}

		mdmConfig, err := svc.ds.TeamMDMConfig(ctx, *host.TeamID)
		if err != nil {
			return fleet.OrbitConfig{}, err
		}

		// A held host has no end user yet, so its disk isn't encrypted until the IdP sign-in.
		if !windowsZeroTouchHeld {
			err = svc.setDiskEncryptionNotifications(
				ctx,
				&notifs,
				host,
				appConfig,
				mdmConfig.DiskEncryptionConfig(),
				isConnectedToFleetMDM,
				mdmInfo,
			)
			if err != nil {
				return fleet.OrbitConfig{}, ctxerr.Wrap(ctx, err, "setting team disk encryption notifications")
			}
		}

		var updateChannels *fleet.OrbitUpdateChannels
		if len(opts.UpdateChannels) > 0 {
			var uc fleet.OrbitUpdateChannels
			if err := json.Unmarshal(opts.UpdateChannels, &uc); err != nil {
				return fleet.OrbitConfig{}, err
			}
			updateChannels = &uc
		}

		// only unset this flag once we know there were no errors so this notification will be picked up by the agent
		if notifs.RunDiskEncryptionEscrow {
			_ = svc.ds.MarkEscrowSentToAgent(ctx, host.ID)
		}

		mergedFlags, debugLogging, err := resolveOrbitDebugLogging(ctx, host, opts.CommandLineStartUpFlags)
		if err != nil {
			return fleet.OrbitConfig{}, err
		}

		return fleet.OrbitConfig{
			ScriptExeTimeout:        opts.ScriptExecutionTimeout,
			Flags:                   mergedFlags,
			Extensions:              extensionsFiltered,
			Notifications:           notifs,
			UpdateChannels:          updateChannels,
			DebugLogging:            debugLogging,
			WebSocketTransport:      wsTransport,
			EntraDeviceTokenRequest: entraDeviceTokenReq,
			WindowsZeroTouch:        windowsZeroTouch,
		}, nil
	}

	// team ID is nil, get global flags and options
	var opts fleet.AgentOptions
	if appConfig.AgentOptions != nil {
		if err := json.Unmarshal(*appConfig.AgentOptions, &opts); err != nil {
			return fleet.OrbitConfig{}, err
		}
	}

	extensionsFiltered, err := svc.filterExtensionsForHost(ctx, opts.Extensions, host)
	if err != nil {
		return fleet.OrbitConfig{}, err
	}

	if !windowsZeroTouchHeld {
		err = svc.setDiskEncryptionNotifications(
			ctx,
			&notifs,
			host,
			appConfig,
			appConfig.MDM.DiskEncryptionConfig(),
			isConnectedToFleetMDM,
			mdmInfo,
		)
		if err != nil {
			return fleet.OrbitConfig{}, ctxerr.Wrap(ctx, err, "setting no-team disk encryption notifications")
		}
	}

	var updateChannels *fleet.OrbitUpdateChannels
	if len(opts.UpdateChannels) > 0 {
		var uc fleet.OrbitUpdateChannels
		if err := json.Unmarshal(opts.UpdateChannels, &uc); err != nil {
			return fleet.OrbitConfig{}, err
		}
		updateChannels = &uc
	}

	// only unset this flag once we know there were no errors so this notification will be picked up by the agent
	if notifs.RunDiskEncryptionEscrow {
		_ = svc.ds.MarkEscrowSentToAgent(ctx, host.ID)
	}

	mergedFlags, debugLogging, err := resolveOrbitDebugLogging(ctx, host, opts.CommandLineStartUpFlags)
	if err != nil {
		return fleet.OrbitConfig{}, err
	}

	return fleet.OrbitConfig{
		ScriptExeTimeout:        opts.ScriptExecutionTimeout,
		Flags:                   mergedFlags,
		Extensions:              extensionsFiltered,
		Notifications:           notifs,
		UpdateChannels:          updateChannels,
		DebugLogging:            debugLogging,
		WebSocketTransport:      wsTransport,
		EntraDeviceTokenRequest: entraDeviceTokenReq,
		WindowsZeroTouch:        windowsZeroTouch,
	}, nil
}

// windowsManagedLocalAccountEnabled reports whether the managed local account setting is enabled for the host's team.
func (svc *Service) windowsManagedLocalAccountEnabled(ctx context.Context, host *fleet.Host, appConfig *fleet.AppConfig) (bool, error) {
	if host.TeamID == nil {
		return appConfig.MDM.MacOSSetup.EnableManagedLocalAccountWindows.Value, nil
	}
	teamMDM, err := svc.ds.TeamMDMConfig(ctx, *host.TeamID)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "load team MDM config")
	}
	if teamMDM == nil {
		return false, nil
	}
	return teamMDM.MacOSSetup.EnableManagedLocalAccountWindows.Value, nil
}

func (svc *Service) processReleaseDeviceForOldFleetd(ctx context.Context, host *fleet.Host) error {
	var manualRelease bool
	if host.TeamID == nil {
		ac, err := svc.ds.AppConfig(ctx)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get AppConfig to read apple_enable_release_device_manually")
		}
		manualRelease = ac.MDM.MacOSSetup.EnableReleaseDeviceManually.Value
	} else {
		tm, err := svc.ds.TeamLite(ctx, *host.TeamID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get Team to read apple_enable_release_device_manually")
		}
		manualRelease = tm.Config.MDM.MacOSSetup.EnableReleaseDeviceManually.Value
	}

	if !manualRelease {
		// For the commands to await, since we're in an orbit endpoint we know that
		// fleetd has already been installed, so we only need to check for the
		// bootstrap package install and the SSO account configuration (both are
		// optional).
		bootstrapCmdUUID, err := svc.ds.GetHostBootstrapPackageCommand(ctx, host.UUID)
		if err != nil && !fleet.IsNotFound(err) {
			return ctxerr.Wrap(ctx, err, "get bootstrap package command")
		}

		// AccountConfiguration covers the (optional) command to setup SSO.
		adminTeamFilter := fleet.TeamFilter{
			User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
		}
		acctCmds, _, _, err := svc.ds.ListMDMCommands(ctx, adminTeamFilter, &fleet.MDMCommandListOptions{
			// PerPage 1: only acctCmds[0] is read below.
			ListOptions: fleet.ListOptions{PerPage: 1},
			Filters: fleet.MDMCommandFilters{
				HostIdentifier: host.UUID,
				RequestType:    "AccountConfiguration",
			},
		})
		if err != nil && !fleet.IsNotFound(err) {
			return ctxerr.Wrap(ctx, err, "list AccountConfiguration commands")
		}
		var acctConfigCmdUUID string
		if len(acctCmds) > 0 {
			// there may be more than one if e.g. the worker job that sends them had to
			// retry, but they would all be processed anyway so we can only care about
			// the first one.
			acctConfigCmdUUID = acctCmds[0].CommandUUID
		}

		// Enroll reference arg is not used in the release device task, passing empty string.
		if err := worker.QueueAppleMDMJob(ctx, svc.ds, svc.logger, worker.AppleMDMPostDEPReleaseDeviceTask,
			host.UUID, host.Platform, host.TeamID, "", false, false, bootstrapCmdUUID, acctConfigCmdUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "queue Apple Post-DEP release device job")
		}
	}

	// at this point we know for sure that it will get released, but we need to
	// ensure we won't continually enqueue new worker jobs for that host until it
	// is released. To do so, we clear up the setup experience data (since anyway
	// this host will not go through that new flow).
	if err := svc.ds.SetHostAwaitingConfiguration(ctx, host.UUID, false); err != nil {
		return ctxerr.Wrap(ctx, err, "unset host awaiting configuration")
	}

	return nil
}

// shouldEnableBitLockerProtection reports whether Fleet should ask the agent to repair a volume's BitLocker protectors.
func shouldEnableBitLockerProtection(host *fleet.Host) bool {
	// Only act on a volume that is encrypted.
	if host.DiskEncryptionEnabled == nil || !*host.DiskEncryptionEnabled {
		return false
	}

	// Protection positively reported as off.
	if host.BitLockerProtectionStatus != nil &&
		*host.BitLockerProtectionStatus == fleet.BitLockerProtectionStatusOff {
		return true
	}

	// Protection is on, but nothing on the volume can release the key at boot, so the next restart lands the end user
	// at the 48-digit recovery prompt. The agent adds a protector without touching protection itself.
	return host.BitLockerProtectionStatus != nil &&
		*host.BitLockerProtectionStatus == fleet.BitLockerProtectionStatusOn &&
		host.BitLockerBootProtectorSet != nil && !*host.BitLockerBootProtectorSet
}

func (svc *Service) setDiskEncryptionNotifications(
	ctx context.Context,
	notifs *fleet.OrbitConfigNotifications,
	host *fleet.Host,
	appConfig *fleet.AppConfig,
	diskEncryption fleet.DiskEncryptionConfig,
	isConnectedToFleetMDM bool,
	mdmInfo *fleet.HostMDM,
) error {
	// each platform's notifications are gated on that platform's own settings.
	// On macOS the only notification here drives Escrow Buddy, which exists to
	// produce a recovery key Fleet can escrow, so enforcement alone must not
	// trigger it: the profile carries no escrow payload in that case and the
	// key would have nowhere to go.
	var platformConfigured bool
	switch host.FleetPlatform() {
	case "darwin":
		platformConfigured = diskEncryption.MacOSEscrowEnabled
	case "windows":
		platformConfigured = diskEncryption.WindowsEnabled
	}
	anyMDMConfigured := appConfig.MDM.EnabledAndConfigured || appConfig.MDM.WindowsEnabledAndConfigured
	if !anyMDMConfigured ||
		!isConnectedToFleetMDM ||
		!host.IsOsqueryEnrolled() ||
		!platformConfigured {
		return nil
	}

	encryptionKey, err := svc.ds.GetHostDiskEncryptionKey(ctx, host.ID)
	if err != nil {
		if !fleet.IsNotFound(err) {
			return ctxerr.Wrap(ctx, err, "fetching host disk encryption key")
		}
	}

	switch host.FleetPlatform() {
	case "darwin":
		mp, ok := capabilities.FromContext(ctx)
		if !ok {
			svc.logger.DebugContext(ctx, "no capabilities in context, skipping disk encryption notification")
			return nil
		}

		if !mp.Has(fleet.CapabilityEscrowBuddy) {
			svc.logger.DebugContext(ctx, "host doesn't support Escrow Buddy, skipping disk encryption notification", "host_uuid", host.UUID)
			return nil
		}

		notifs.RotateDiskEncryptionKey = encryptionKey != nil && encryptionKey.Decryptable != nil && !*encryptionKey.Decryptable
	case "windows":
		// BitLocker is an optional component on Windows Server and is not managed there; BitLocker only supported with MDM.
		if mdmInfo == nil || mdmInfo.IsServer {
			return nil
		}

		needsEncryption := host.DiskEncryptionEnabled != nil && !*host.DiskEncryptionEnabled
		keyWasDecrypted := encryptionKey != nil && encryptionKey.Decryptable != nil && *encryptionKey.Decryptable
		encryptedWithoutKey := host.DiskEncryptionEnabled != nil && *host.DiskEncryptionEnabled && !keyWasDecrypted
		// Only the agent can clear a reported error, by reporting a later success, so a host that has one has to keep
		// being asked. The agent's own backoff bounds the retries.
		hasReportedError := encryptionKey != nil && encryptionKey.ClientError != ""
		notifs.EnforceBitLockerEncryption = needsEncryption || encryptedWithoutKey || hasReportedError
		// osquery's report can be older than the encryption, and a finished one must not get its key rotated.
		notifs.BitLockerKeyEscrowed = needsEncryption && keyWasDecrypted && !hasReportedError

		// A host already being told to encrypt is not also told to restore protection: the encrypt path owns the volume.
		if !notifs.EnforceBitLockerEncryption {
			notifs.EnableBitLockerProtection = shouldEnableBitLockerProtection(host)
		}
	}

	return nil
}

// filterExtensionsForHost filters a extensions configuration depending on the host platform and label membership.
//
// If all extensions are filtered, then it returns (nil, nil) (Orbit expects empty extensions if there
// are no extensions for the host.)
func (svc *Service) filterExtensionsForHost(ctx context.Context, extensions json.RawMessage, host *fleet.Host) (json.RawMessage, error) {
	if len(extensions) == 0 {
		return nil, nil
	}
	var extensionsInfo fleet.Extensions
	if err := json.Unmarshal(extensions, &extensionsInfo); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "unmarshal extensions config")
	}

	// Filter the extensions by platform.
	extensionsInfo.FilterByHostPlatform(host.Platform, host.CPUType)

	// Filter the extensions by labels (premium only feature).
	if license, _ := license.FromContext(ctx); license != nil && license.IsPremium() {
		// Collect all unique label names across all extensions.
		allLabels := make(map[string]struct{})
		for _, extInfo := range extensionsInfo {
			for _, l := range extInfo.Labels {
				allLabels[l] = struct{}{}
			}
		}

		if len(allLabels) > 0 {
			labelNames := make([]string, 0, len(allLabels))
			for l := range allLabels {
				labelNames = append(labelNames, l)
			}

			memberOf, err := svc.ds.HostMembershipForLabels(ctx, host.ID, labelNames)
			if err != nil {
				return nil, ctxerr.Wrap(ctx, err, "check host label membership")
			}

			for extensionName, extensionInfo := range extensionsInfo {
				allMatch := true
				for _, l := range extensionInfo.Labels {
					if _, ok := memberOf[l]; !ok {
						allMatch = false
						break
					}
				}
				if allMatch {
					extensionInfo.Labels = nil
					extensionsInfo[extensionName] = extensionInfo
				} else {
					delete(extensionsInfo, extensionName)
				}
			}
		}
	}
	// Orbit expects empty message if no extensions apply.
	if len(extensionsInfo) == 0 {
		return nil, nil
	}
	extensionsFiltered, err := json.Marshal(extensionsInfo)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "marshal extensions config")
	}
	return extensionsFiltered, nil
}

/////////////////////////////////////////////////////////////////////////////////
// Ping orbit endpoint
/////////////////////////////////////////////////////////////////////////////////

// orbitPingResponse wraps the fleet type to add HijackRender.
type orbitPingResponse struct {
	fleet.OrbitPingResponse
}

func (r orbitPingResponse) HijackRender(ctx context.Context, w http.ResponseWriter) {
	writeCapabilitiesHeader(w, fleet.GetServerOrbitCapabilities())
}

// NOTE: we're intentionally not reading the capabilities header in this
// endpoint as is unauthenticated and we don't want to trust whatever comes in
// there.
func orbitPingEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	svc.DisableAuthForPing(ctx)
	return orbitPingResponse{}, nil
}

/////////////////////////////////////////////////////////////////////////////////
// SetOrUpdateDeviceToken endpoint
/////////////////////////////////////////////////////////////////////////////////

func setOrUpdateDeviceTokenEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*fleet.SetOrUpdateDeviceTokenRequest)
	if err := svc.SetOrUpdateDeviceAuthToken(ctx, req.DeviceAuthToken); err != nil {
		return fleet.SetOrUpdateDeviceTokenResponse{Err: err}, nil
	}
	return fleet.SetOrUpdateDeviceTokenResponse{}, nil
}

func (svc *Service) SetOrUpdateDeviceAuthToken(ctx context.Context, deviceAuthToken string) error {
	// this is not a user-authenticated endpoint
	svc.authz.SkipAuthorization(ctx)

	if len(deviceAuthToken) == 0 {
		return badRequest("device auth token cannot be empty")
	}

	if url.QueryEscape(deviceAuthToken) != deviceAuthToken {
		return badRequest("device auth token contains invalid characters")
	}

	host, ok := hostctx.FromContext(ctx)
	if !ok {
		return newOsqueryError("internal error: missing host from request context")
	}

	if err := svc.ds.SetOrUpdateDeviceAuthToken(ctx, host.ID, deviceAuthToken); err != nil {
		if errors.As(err, &fleet.ConflictError{}) {
			return err
		}
		return newOsqueryError(fmt.Sprintf("internal error: failed to set or update device auth token: %s", err))
	}

	return nil
}

/////////////////////////////////////////////////////////////////////////////////
// Get Orbit pending script execution request
/////////////////////////////////////////////////////////////////////////////////

func getOrbitScriptEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*fleet.OrbitGetScriptRequest)
	script, err := svc.GetHostScript(ctx, req.ExecutionID)
	if err != nil {
		return fleet.OrbitGetScriptResponse{Err: err}, nil
	}
	return fleet.OrbitGetScriptResponse{HostScriptResult: script}, nil
}

func (svc *Service) GetHostScript(ctx context.Context, execID string) (*fleet.HostScriptResult, error) {
	// this is not a user-authenticated endpoint
	svc.authz.SkipAuthorization(ctx)

	host, ok := hostctx.FromContext(ctx)
	if !ok {
		return nil, fleet.OrbitError{Message: "internal error: missing host from request context"}
	}

	// get the script's details
	script, err := svc.ds.GetHostScriptExecutionResult(ctx, execID)
	if err != nil {
		return nil, err
	}
	// ensure it cannot get access to a different host's script
	if script.HostID != host.ID {
		return nil, ctxerr.Wrap(ctx, newNotFoundError(), "no script found for this host")
	}

	// We expose secret variables in the script content to the host. The exposed secrets are only intended to go to the device and not accessible via the UI/API.
	script.ScriptContents, err = svc.ds.ExpandEmbeddedSecrets(ctx, script.ScriptContents)
	if err != nil {
		// This error should never occur because we validate secret variables on script upload.
		return nil, ctxerr.Wrap(ctx, err, fmt.Sprintf("expand embedded secrets for host %d and script %s", host.ID, execID))
	}

	// Custom host vitals and Fleet variables expand only for executions without
	// a result, so a re-fetch can't record a second one.
	if script.ExitCode == nil {
		var expanded string
		var failureMessage string
		var notificationUUID string
		var nothingToShow bool
		// a notification's script is Fleet's own, and carries only its URL variable
		if isNotificationScript(script) {
			// Primary for the rest of the fetch: a replica can miss an app that just joined the notification, and
			// still list the apps pruning deletes, which the stand-in result's outcome reads back moments later.
			ctx = ctxdb.RequirePrimary(ctx, true)
			notificationUUID, err = svc.notificationsSvc.NotificationUUIDForExecution(ctx, script.ExecutionID)
			if err != nil {
				svc.logger.ErrorContext(ctx, "failed to find the end user notification a script belongs to", "execution_id", script.ExecutionID, "err", err)
				failureMessage = "Fleet couldn't find the notification this script belongs to."
			}
			if failureMessage == "" {
				failureMessage, nothingToShow = svc.setPatchNotificationPayloadForDisplay(ctx, host.ID, notificationUUID)
			}
			if failureMessage == "" {
				expanded, failureMessage = svc.expandNotificationURL(ctx, host, script, notificationUUID)
			}
		} else {
			// a Microsoft Store uninstall script carries the app's Store ID and package family name as variables
			if strings.Contains(script.ScriptContents, "MICROSOFT_STORE_ID") || strings.Contains(script.ScriptContents, "PACKAGE_ID") {
				// primary: activation wrote the row moments ago, and a stale miss would run the script unsubstituted
				storeID, packageFamilyName, err := svc.ds.GetMicrosoftStoreAppForExecution(ctxdb.RequirePrimary(ctx, true), script.ExecutionID)
				switch {
				case fleet.IsNotFound(err):
				case err != nil:
					return nil, ctxerr.Wrap(ctx, err, fmt.Sprintf("get Microsoft Store app for host %d and script %s", host.ID, execID))
				default:
					substituted, err := msstore.SubstituteStoreVariables(script.ScriptContents, storeID, packageFamilyName)
					if err != nil {
						failureMessage = err.Error()
					} else {
						script.ScriptContents = substituted
					}
				}
			}
			if failureMessage == "" {
				expanded, failureMessage, err = svc.expandScriptHostValues(ctx, host, script.ScriptContents)
				if err != nil {
					return nil, ctxerr.Wrap(ctx, err, fmt.Sprintf("expand variables for host %d and script %s", host.ID, execID))
				}
			}
		}
		if failureMessage != "" {
			// Record the failed result server-side so the execution leaves the
			// queue: returning an error would make fleetd stop processing its
			// whole script queue, while returning the script with an exit code
			// already set makes fleetd skip just this execution.
			saveErr := svc.SaveHostScriptResult(ctx, &fleet.HostScriptResultPayload{
				ExecutionID: script.ExecutionID,
				Output:      failureMessage,
				ExitCode:    fleet.ExitCodeFleetVarResolutionFailed,
			})
			// Closed even when the save failed partway: a stored result keeps fleetd from fetching the
			// script again, which would leave the notification dispatched until the stuck sweep. Logged
			// rather than returned, for the same reason as above. Left open, the notification is retried
			// and comes back here.
			if nothingToShow {
				if err := svc.failPatchNotificationWithNothingToShow(ctx, notificationUUID); err != nil {
					svc.logger.ErrorContext(ctx, "failed to fail a patch notification with no apps left", "notification_uuid", notificationUUID, "err", err)
				}
			}
			if saveErr != nil {
				return nil, ctxerr.Wrap(ctx, saveErr, "record fleet variable resolution failure")
			}
			script.ExitCode = new(int64(fleet.ExitCodeFleetVarResolutionFailed))
			script.Output = failureMessage
			return script, nil
		}
		script.ScriptContents = expanded
	}

	return script, nil
}

/////////////////////////////////////////////////////////////////////////////////
// Post Orbit script execution result
/////////////////////////////////////////////////////////////////////////////////

func postOrbitScriptResultEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*fleet.OrbitPostScriptResultRequest)
	if err := svc.SaveHostScriptResult(ctx, req.HostScriptResultPayload); err != nil {
		return fleet.OrbitPostScriptResultResponse{Err: err}, nil
	}
	return fleet.OrbitPostScriptResultResponse{}, nil
}

func (svc *Service) SaveHostScriptResult(ctx context.Context, result *fleet.HostScriptResultPayload) error {
	// this is not a user-authenticated endpoint
	svc.authz.SkipAuthorization(ctx)

	host, ok := hostctx.FromContext(ctx)
	if !ok {
		return fleet.OrbitError{Message: "internal error: missing host from request context"}
	}
	if result == nil {
		return ctxerr.Wrap(ctx, &fleet.BadRequestError{Message: "missing script result"}, "save host script result")
	}

	// always use the authenticated host's ID as host_id
	result.HostID = host.ID

	// Calculate attempt_number for policy automation retries by counting existing attempts
	attemptNumber, err := svc.getPolicyAutomationScriptAttemptNumber(ctx, host, result.ExecutionID)
	if err != nil {
		return err
	}

	hsr, action, err := svc.ds.SetHostScriptExecutionResult(ctx, result, attemptNumber)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "save host script result")
	}

	var isNotification bool
	if hsr != nil && isNotificationScript(hsr) {
		isNotification = true
	}

	err = svc.notificationsSvc.RecordOutcome(ctx, result.ExecutionID, int64(result.ExitCode), result.Output)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "record end user notification outcome")
	}

	// FIXME: datastore implementation of action seems rather brittle, can it be refactored?
	var fromSetupExperience bool
	if action == "" && fleet.IsSetupExperienceSupported(host.Platform) {
		// this might be a setup experience script result
		if updated, err := maybeUpdateSetupExperienceStatus(ctx, svc.ds, fleet.SetupExperienceScriptResult{
			HostUUID:    host.UUID,
			ExecutionID: result.ExecutionID,
			ExitCode:    result.ExitCode,
		}, svc.NewActivity); err != nil {
			return ctxerr.Wrap(ctx, err, "update setup experience status")
		} else if updated {
			svc.logger.DebugContext(ctx, "setup experience script result updated", "host_uuid", host.UUID, "execution_id", result.ExecutionID)
			fromSetupExperience = true
			_, err := svc.EnterpriseOverrides.SetupExperienceNextStep(ctx, host)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "getting next step for host setup experience")
			}
		}
	}

	// don't create a "past" activity if the result was for a canceled activity, or
	// for an end user notification
	if hsr != nil && !hsr.Canceled && !isNotification {
		var user *fleet.User
		if hsr.UserID != nil {
			user, err = svc.ds.UserByID(ctx, *hsr.UserID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "get host script execution user")
			}
		}
		var scriptName string

		switch {
		case hsr.ScriptID != nil:
			scr, err := svc.ds.Script(ctx, *hsr.ScriptID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "get saved script")
			}
			scriptName = scr.Name
		case hsr.SetupExperienceScriptID != nil:
			scr, err := svc.ds.GetSetupExperienceScriptByID(ctx, *hsr.SetupExperienceScriptID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "get setup experience script")
			}

			scriptName = scr.Name
		}

		switch action {
		case "uninstall":
			softwareTitleName, softwareDisplayName, selfService, appStoreID, versionName, err := svc.ds.GetDetailsForUninstallFromExecutionID(ctx, hsr.ExecutionID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "get software title from execution ID")
			}
			activityStatus := "failed"
			if hsr.ExitCode != nil && *hsr.ExitCode == 0 {
				activityStatus = "uninstalled"
			}
			var act fleet.ActivityDetails = fleet.ActivityTypeUninstalledSoftware{
				HostID:              host.ID,
				HostDisplayName:     host.DisplayName(),
				SoftwareTitle:       softwareTitleName,
				SoftwareDisplayName: ptr.ValOrZero(softwareDisplayName),
				ExecutionID:         hsr.ExecutionID,
				Status:              activityStatus,
				SelfService:         selfService,
			}
			if appStoreID != nil {
				act = fleet.ActivityUninstalledAppStoreApp{
					HostID:              host.ID,
					HostDisplayName:     host.DisplayName(),
					SoftwareTitle:       softwareTitleName,
					SoftwareDisplayName: ptr.ValOrZero(softwareDisplayName),
					AppStoreID:          *appStoreID,
					ExecutionID:         hsr.ExecutionID,
					Status:              activityStatus,
					SelfService:         selfService,
					HostPlatform:        host.Platform,
					VersionName:         versionName,
				}
			}
			if err := svc.NewActivity(ctx, user, act); err != nil {
				return ctxerr.Wrap(ctx, err, "create activity for script execution request")
			}

			// lastly, queue a vitals refetch so we get a proper view of inventory from osquery
			if activityStatus == "uninstalled" {
				if err := svc.ds.UpdateHostRefetchRequested(ctx, host.ID, true); err != nil {
					return ctxerr.Wrap(ctx, err, "queue host vitals refetch")
				}
			}
		case "wipe_ref":
			// a successful wipe means the host has been erased, so any other
			// upcoming activities queued behind the wipe will never run -
			// cancel them silently before falling through to record the
			// "ran script" activity for the wipe itself.
			if hsr.ExitCode != nil && *hsr.ExitCode == 0 {
				err = cancelActivitiesAndNotificationsForHost(ctx, svc.ds, svc.notificationsSvc, svc.logger, host.ID)
				if err != nil {
					return err
				}
			}
			fallthrough
		default:
			var policyName *string
			if hsr.PolicyID != nil {
				if policy, err := svc.ds.PolicyLite(ctx, *hsr.PolicyID); err == nil {
					policyName = &policy.Name // fall back to blank policy name if we can't retrieve the policy
				}
			}

			if err := svc.NewActivity(
				ctx,
				user,
				fleet.ActivityTypeRanScript{
					HostID:              host.ID,
					HostDisplayName:     host.DisplayName(),
					ScriptExecutionID:   hsr.ExecutionID,
					BatchExecutionID:    hsr.BatchExecutionID,
					ScriptName:          scriptName,
					Async:               !hsr.SyncRequest,
					PolicyID:            hsr.PolicyID,
					PolicyName:          policyName,
					FromSetupExperience: fromSetupExperience,
				},
			); err != nil {
				return ctxerr.Wrap(ctx, err, "create activity for script execution request")
			}

			if hsr.PolicyID != nil {
				scriptSucceeded := hsr.ExitCode != nil && *hsr.ExitCode == 0
				err = svc.ds.IncrementHostPolicyAutomationRunCount(ctx, *hsr.PolicyID, host.ID, fleet.ActivityTypeRanScript{}, scriptSucceeded)
				if err != nil {
					svc.logger.ErrorContext(ctx, "increment host policy automation run count for script", "host_id", host.ID, "execution_id", hsr.ExecutionID, "err", err)
				}
			}
		}
	}

	// If this is a policy automation script that failed, maybe retry
	if hsr != nil && hsr.PolicyID != nil && hsr.ScriptID != nil {
		scriptFailed := hsr.ExitCode == nil || *hsr.ExitCode != 0
		if scriptFailed {
			shouldRetry, err := svc.shouldRetryPolicyAutomationScript(ctx, host, hsr)
			if err != nil {
				svc.logger.ErrorContext(
					ctx,
					"failed to check if policy automation script should retry",
					"host_id", host.ID,
					"policy_id", *hsr.PolicyID,
					"err", err,
				)
			} else if shouldRetry {
				if err := svc.retryPolicyAutomationScript(ctx, host, hsr); err != nil {
					svc.logger.ErrorContext(
						ctx,
						"failed to queue policy automation script retry",
						"host_id", host.ID,
						"policy_id", *hsr.PolicyID,
						"err", err,
					)
				}
			}
		}
	}

	return nil
}

/////////////////////////////////////////////////////////////////////////////////
// Post Orbit device mapping (custom email)
/////////////////////////////////////////////////////////////////////////////////

func putOrbitDeviceMappingEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*fleet.OrbitPutDeviceMappingRequest)

	host, ok := hostctx.FromContext(ctx)
	if !ok {
		err := newOsqueryError("internal error: missing host from request context")
		return fleet.OrbitPutDeviceMappingResponse{Err: err}, nil
	}

	_, err := svc.SetHostDeviceMapping(ctx, host.ID, req.Email, fleet.DeviceMappingCustomReplacement)
	return fleet.OrbitPutDeviceMappingResponse{Err: err}, nil
}

/////////////////////////////////////////////////////////////////////////////////
// Post Orbit disk encryption key
/////////////////////////////////////////////////////////////////////////////////

func postOrbitDiskEncryptionKeyEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*fleet.OrbitPostDiskEncryptionKeyRequest)
	if err := svc.SetOrUpdateDiskEncryptionKey(ctx, string(req.EncryptionKey), req.ClientError); err != nil {
		return fleet.OrbitPostDiskEncryptionKeyResponse{Err: err}, nil
	}
	return fleet.OrbitPostDiskEncryptionKeyResponse{}, nil
}

func postOrbitDiskEncryptionProtectionEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*fleet.OrbitPostDiskEncryptionProtectionRequest)
	if err := svc.SetOrUpdateDiskEncryptionProtection(ctx, req.Outcome, req.ClientError); err != nil {
		return fleet.OrbitPostDiskEncryptionProtectionResponse{Err: err}, nil
	}
	return fleet.OrbitPostDiskEncryptionProtectionResponse{}, nil
}

// bitLockerProtectionErrorMaxLength matches the width of host_disks.bitlocker_protection_error.
const bitLockerProtectionErrorMaxLength = 255

// SetOrUpdateDiskEncryptionProtection records what the agent did about a host whose volume was encrypted but
// unprotected.
func (svc *Service) SetOrUpdateDiskEncryptionProtection(ctx context.Context, outcome fleet.DiskEncryptionProtectionOutcome, clientError string) error {
	// this is not a user-authenticated endpoint
	svc.authz.SkipAuthorization(ctx)

	host, ok := hostctx.FromContext(ctx)
	if !ok {
		return newOsqueryError("internal error: missing host from request context")
	}

	connected, err := svc.ds.IsHostConnectedToFleetMDM(ctx, host)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "checking if host is connected to Fleet")
	}
	if !connected {
		return badRequest("host is not enrolled with fleet MDM")
	}

	// clientError is untrusted input from fleetd: normalize it before judging whether it says anything.
	clientError = str.TruncateRunes(strings.TrimSpace(clientError), bitLockerProtectionErrorMaxLength)
	if outcome != fleet.DiskEncryptionProtectionRestored && clientError == "" {
		return fleet.NewInvalidArgumentError("client_error", fmt.Sprintf("cannot be empty when outcome is %q", outcome))
	}

	switch outcome {
	case fleet.DiskEncryptionProtectionRestored:
		// The agent's report is a claim, not an observation of record: osquery owns bitlocker_protection_status. Clear
		// the recorded reason and ask the host to refetch, so the status flips on evidence quickly.
		if err := svc.ds.SetOrUpdateHostBitLockerProtectionOutcome(ctx, host.ID, outcome, ""); err != nil {
			return ctxerr.Wrap(ctx, err, "clearing disk encryption protection error")
		}
		if err := svc.ds.UpdateHostRefetchRequested(ctx, host.ID, true); err != nil {
			return ctxerr.Wrap(ctx, err, "requesting refetch after restoring protection")
		}
	case fleet.DiskEncryptionProtectionDeferred, fleet.DiskEncryptionProtectionFailed:
		if err := svc.ds.SetOrUpdateHostBitLockerProtectionOutcome(ctx, host.ID, outcome, clientError); err != nil {
			return ctxerr.Wrap(ctx, err, "set disk encryption protection error")
		}
	default:
		return &fleet.BadRequestError{Message: fmt.Sprintf("unknown outcome %q", outcome)}
	}

	return nil
}

// holdsDiskEncryptionKey reports whether recoveryKey is the key Fleet already holds for the host.
func (svc *Service) holdsDiskEncryptionKey(ctx context.Context, hostID uint, recoveryKey string) (bool, error) {
	stored, err := svc.ds.GetHostDiskEncryptionKey(ctxdb.RequirePrimary(ctx, true), hostID)
	if err != nil {
		if fleet.IsNotFound(err) {
			return false, nil
		}
		return false, ctxerr.Wrap(ctx, err, "fetching host disk encryption key")
	}
	// Storing a key is what clears a reported error.
	if stored.ClientError != "" {
		return false, nil
	}
	// A stored key that can't be decrypted can't be compared, and storing the incoming one replaces it.
	decrypted, err := mdm.DecodeAndDecrypt(stored.Base64Encrypted, svc.config.Server.PrivateKey)
	return err == nil && decrypted == recoveryKey, nil
}

func (svc *Service) SetOrUpdateDiskEncryptionKey(ctx context.Context, encryptionKey, clientError string) error {
	// this is not a user-authenticated endpoint
	svc.authz.SkipAuthorization(ctx)

	host, ok := hostctx.FromContext(ctx)
	if !ok {
		return newOsqueryError("internal error: missing host from request context")
	}

	connected, err := svc.ds.IsHostConnectedToFleetMDM(ctx, host)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "checking if host is connected to Fleet")
	}

	if !connected {
		return badRequest("host is not enrolled with fleet")
	}

	// Only archive the key if disk encryption is enabled for this host (team/globally)
	if !osquery_utils.IsDiskEncryptionEscrowEnabledForHost(ctx, svc.logger, svc.ds, host) {
		svc.logger.DebugContext(
			ctx,
			"skipping key archival, disk encryption not enabled for host fleet/globally",
			"host_id", host.ID,
		)
		return nil
	}

	var (
		encryptedEncryptionKey string
		decryptable            *bool
	)

	// only set the encryption key if there was no client error
	if clientError == "" && encryptionKey != "" {
		held, err := svc.holdsDiskEncryptionKey(ctx, host.ID, encryptionKey)
		if err != nil {
			return err
		}
		if held {
			// The agent sends an unchanged key once the volume is fully encrypted, so only osquery's report is out of date.
			if err := svc.ds.UpdateHostRefetchRequested(ctx, host.ID, true); err != nil {
				return ctxerr.Wrap(ctx, err, "requesting refetch for unchanged disk encryption key")
			}
			return nil
		}

		enc, err := mdm.EncryptAndEncode(encryptionKey, svc.config.Server.PrivateKey)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "encrypt the key with the server private key")
		}
		encryptedEncryptionKey = enc
		decryptable = ptr.Bool(true)
	}

	keyArchived, err := svc.ds.SetOrUpdateHostDiskEncryptionKey(ctx, host, encryptedEncryptionKey, clientError, decryptable)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "set or update disk encryption key")
	}

	// We only want to record the activity if the key was successfully archived.
	if !keyArchived {
		return nil
	}
	if err := svc.NewActivity(
		ctx,
		nil,
		fleet.ActivityTypeEscrowedDiskEncryptionKey{
			HostID:          host.ID,
			HostDisplayName: host.DisplayName(),
		},
	); err != nil {
		// OK: this is not critical to the operation of the endpoint
		svc.logger.ErrorContext(
			ctx,
			"record fleet disk encryption key escrowed activity",
			"err", err,
		)
		ctxerr.Handle(ctx, err)
	}

	return nil
}

/////////////////////////////////////////////////////////////////////////////////
// Post Orbit LUKS (Linux disk encryption) data
/////////////////////////////////////////////////////////////////////////////////

func postOrbitLUKSEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*fleet.OrbitPostLUKSRequest)
	if err := svc.EscrowLUKSData(ctx, req.Passphrase, req.Salt, req.KeySlot, req.ClientError, req.KeyType, req.Status); err != nil {
		return fleet.OrbitPostLUKSResponse{Err: err}, nil
	}
	return fleet.OrbitPostLUKSResponse{}, nil
}

func (svc *Service) EscrowLUKSData(ctx context.Context, passphrase string, salt string, keySlot *uint, clientError string, keyType string, status string) error {
	// this is not a user-authenticated endpoint
	svc.authz.SkipAuthorization(ctx)

	host, ok := hostctx.FromContext(ctx)
	if !ok {
		return newOsqueryError("internal error: missing host from request context")
	}

	if !host.IsLUKSSupported() {
		return &fleet.BadRequestError{Message: "Fleet does not support LUKS disk encryption keys on this platform."}
	}

	if status != "" {
		return svc.reportLinuxEscrowStatus(ctx, host.ID, status)
	}

	if clientError != "" {
		return svc.ds.ReportEscrowError(ctx, host.ID, clientError)
	}

	// Only archive the key if disk encryption is enabled for this host (team/globally)
	if !osquery_utils.IsDiskEncryptionEscrowEnabledForHost(ctx, svc.logger, svc.ds, host) {
		svc.logger.DebugContext(
			ctx,
			"skipping LUKS key archival, disk encryption not enabled for host fleet/globally",
			"host_id", host.ID,
		)
		return nil
	}

	encryptedPassphrase, encryptedSalt, validatedKeySlot, err := svc.validateAndEncrypt(ctx, passphrase, salt, keySlot, keyType)
	if err != nil {
		_ = svc.ds.ReportEscrowError(ctx, host.ID, err.Error())
		return err
	}

	keyArchived, err := svc.ds.SaveLUKSData(ctx, host, encryptedPassphrase, encryptedSalt, validatedKeySlot)
	if err != nil {
		return err
	}

	// When only want to record a new activity if the current key was archived ...
	if !keyArchived {
		return nil
	}
	if err := svc.NewActivity(
		ctx,
		nil,
		fleet.ActivityTypeEscrowedDiskEncryptionKey{
			HostID:          host.ID,
			HostDisplayName: host.DisplayName(),
		},
	); err != nil {
		// OK: this is not critical to the operation of the endpoint
		svc.logger.ErrorContext(
			ctx,
			"record fleet disk encryption key escrowed activity",
			"err", err,
		)
		ctxerr.Handle(ctx, err)
	}

	return nil
}

func (svc *Service) reportLinuxEscrowStatus(ctx context.Context, hostID uint, status string) error {
	switch status {
	case fleet.LinuxEscrowStatusPrompting, fleet.LinuxEscrowStatusEscrowing:
		return svc.ds.SetEscrowInFlight(ctx, hostID, true)
	case fleet.LinuxEscrowStatusCanceled, fleet.LinuxEscrowStatusTimedOut:
		return svc.ds.SetEscrowInFlight(ctx, hostID, false)
	default:
		return &fleet.BadRequestError{Message: fmt.Sprintf("unknown LUKS escrow status %q", status)}
	}
}

/////////////////////////////////////////////////////////////////////////////////
// Post Orbit Windows managed local account password
/////////////////////////////////////////////////////////////////////////////////

func postOrbitManagedLocalAccountEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*fleet.OrbitPostManagedLocalAccountRequest)
	if err := svc.EscrowWindowsManagedLocalAccountPassword(ctx, req.Password, req.ClientError); err != nil {
		return fleet.OrbitPostManagedLocalAccountResponse{Err: err}, nil
	}
	return fleet.OrbitPostManagedLocalAccountResponse{}, nil
}

// managedLocalAccountMaxPasswordLength caps escrowed passwords as input hygiene. fleetd generates
// 32-character passwords; the ceiling only guards against a malformed or malicious request.
const managedLocalAccountMaxPasswordLength = 256

// managedLocalAccountMaxClientErrorLength bounds the device-reported error to the width of the
// client_error column it is stored in.
const managedLocalAccountMaxClientErrorLength = 255

func (svc *Service) EscrowWindowsManagedLocalAccountPassword(ctx context.Context, password string, clientError string) error {
	// this is not a user-authenticated endpoint
	svc.authz.SkipAuthorization(ctx)

	host, ok := hostctx.FromContext(ctx)
	if !ok {
		return newOsqueryError("internal error: missing host from request context")
	}

	// Eligibility is the host's Windows MDM enrollment
	if _, err := svc.ds.MDMWindowsGetEnrolledDeviceWithHostUUID(ctx, host.UUID); err != nil {
		if fleet.IsNotFound(err) {
			return &fleet.BadRequestError{Message: "managed local account escrow is only supported for Windows MDM hosts"}
		}
		return ctxerr.Wrap(ctx, err, "verify windows mdm enrollment for managed local account escrow")
	}

	// A device-side failure marks the account failed and records the reason, the same way BitLocker and LUKS escrow
	// errors are persisted, so it surfaces on the host instead of only in the logs. clientError is untrusted input from
	// fleetd: truncate by rune (not byte, which could split a multi-byte character) so it always fits the column and
	// stays valid UTF-8.
	if clientError != "" {
		clientError = str.TruncateRunes(clientError, managedLocalAccountMaxClientErrorLength)
		svc.logger.InfoContext(ctx, "fleetd reported an error creating the windows managed local account",
			"host_id", host.ID, "host_uuid", host.UUID, "client_error", clientError)
		if err := svc.ds.ReportManagedLocalAccountEscrowError(ctx, host.UUID, clientError); err != nil {
			return ctxerr.Wrap(ctx, err, "report windows managed local account escrow error")
		}

		// Clearing the request is also how we learn there was one, which decides whether this is a failed rotation.
		rotating, err := svc.ds.ClearMDMWindowsManagedLocalAccountRotationRequest(ctx, host.UUID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "clear windows managed local account rotation request after failure")
		}
		if rotating {
			// Attributed to Fleet, as on the macOS ack path: the failure arrives outside any user's request.
			if err := svc.NewActivity(ctx, nil, fleet.ActivityTypeFailedToRotateManagedLocalAccountPassword{
				HostID:          host.ID,
				HostDisplayName: host.DisplayName(),
				Detail:          clientError,
			}); err != nil {
				svc.logger.ErrorContext(ctx, "record failed to rotate managed local account activity", "err", err)
				ctxerr.Handle(ctx, err)
			}
		}

		// Decide on the escrowed flag, not on the just-consumed request: once a password is escrowed the account works,
		// and un-escrowing on a failure would re-run the same attempt every poll. It also makes a re-sent failure
		// report idempotent. Primary read: the flag was written moments ago, and a stale replica would un-escrow it.
		state, err := svc.ds.GetMDMWindowsHostConfigState(ctxdb.RequirePrimary(ctx, true), host.UUID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "read windows managed local account escrowed flag after failure")
		}
		if state.ManagedLocalAccountEscrowed {
			return nil
		}

		// The device never produced an account we know the password to, so keep asking it to create one.
		if _, err := svc.ds.SetMDMWindowsManagedLocalAccountEscrowed(ctx, host.UUID, false); err != nil {
			return ctxerr.Wrap(ctx, err, "clear windows managed local account escrowed flag")
		}
		return nil
	}

	if password == "" {
		return &fleet.BadRequestError{Message: "managed local account password must not be empty"}
	}
	if len(password) > managedLocalAccountMaxPasswordLength {
		return &fleet.BadRequestError{Message: "managed local account password is too long"}
	}

	// Store the password before anything else can fail.
	if err := svc.ds.SaveHostManagedLocalAccountFromEscrow(ctx, host.UUID, password); err != nil {
		return ctxerr.Wrap(ctx, err, "save windows managed local account password")
	}

	// Mark the enrollment provisioned so the host stops being asked. If this fails the password is
	// already safe and the host is simply asked again, which re-escrows the same way.
	created, err := svc.ds.SetMDMWindowsManagedLocalAccountEscrowed(ctx, host.UUID, true)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "set windows managed local account escrowed flag")
	}

	// The rotated activity is not logged here; as on macOS it is logged when the rotation is requested.
	if _, err := svc.ds.ClearMDMWindowsManagedLocalAccountRotationRequest(ctx, host.UUID); err != nil {
		return ctxerr.Wrap(ctx, err, "clear windows managed local account rotation request")
	}

	// The setting or license may have changed between the notification and this escrow. That does not change what we
	// store, only whether it is worth flagging, so this check is best-effort.
	if appConfig, err := svc.ds.AppConfig(ctx); err != nil {
		svc.logger.ErrorContext(ctx, "load app config to check managed local account setting after escrow", "err", err)
	} else if enabled, err := svc.windowsManagedLocalAccountEnabled(ctx, host, appConfig); err != nil {
		svc.logger.ErrorContext(ctx, "check windows managed local account setting after escrow", "err", err)
	} else if !enabled {
		svc.logger.WarnContext(ctx, "escrowed windows managed local account password although the setting is disabled",
			"host_id", host.ID, "host_uuid", host.UUID)
	}

	// We only want to record the activity if an account was actually created. A device that re-sends an
	// escrow it already made must not claim a second account.
	if !created {
		return nil
	}
	if err := svc.NewActivity(
		ctx,
		nil,
		fleet.ActivityTypeCreatedManagedLocalAccount{
			HostID:          host.ID,
			HostDisplayName: host.DisplayName(),
		},
	); err != nil {
		// OK: this is not critical to the operation of the endpoint
		svc.logger.ErrorContext(ctx, "record created managed local account activity", "err", err)
		ctxerr.Handle(ctx, err)
	}

	return nil
}

/////////////////////////////////////////////////////////////////////////////////
// Post Orbit Windows MDM enrollment account
/////////////////////////////////////////////////////////////////////////////////

func postOrbitWindowsMDMEnrollmentAccountEndpoint(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*fleet.OrbitPostWindowsMDMEnrollmentAccountRequest)
	if err := svc.SetOrbitWindowsMDMEnrollmentAccount(ctx, req.AccountSID); err != nil {
		return fleet.OrbitPostWindowsMDMEnrollmentAccountResponse{Err: err}, nil
	}
	return fleet.OrbitPostWindowsMDMEnrollmentAccountResponse{}, nil
}

// windowsSIDRegexp matches a SID string with every part in decimal: revision 1, a 48-bit identifier authority (at most 15 digits),
// and 1 to 15 32-bit sub-authorities (at most 10 digits each). The longest match is 184 characters, the size of account_sid.
var windowsSIDRegexp = regexp.MustCompile(`^S-1-\d{1,15}(-\d{1,10}){1,15}$`)

func (svc *Service) SetOrbitWindowsMDMEnrollmentAccount(ctx context.Context, accountSID string) error {
	// this is not a user-authenticated endpoint
	svc.authz.SkipAuthorization(ctx)

	host, ok := hostctx.FromContext(ctx)
	if !ok {
		return newOsqueryError("internal error: missing host from request context")
	}

	// Enrollments are keyed by hardware UUID, which other hosts can share: Linux on the same hardware, or a clone of the device.
	if host.Platform != "windows" {
		return &fleet.BadRequestError{Message: "only Windows hosts can report the account of a Windows MDM enrollment"}
	}
	if !windowsSIDRegexp.MatchString(accountSID) {
		return &fleet.BadRequestError{Message: "account_sid must be a Windows security identifier (SID)"}
	}
	// Only zero-touch setup moves the enrollment to SYSTEM. From another host, the report would keep user-scoped profiles away for good.
	if accountSID == fleet.WindowsSystemAccountSID {
		if _, err := svc.ds.GetWindowsZeroTouchHost(ctx, host.ID); err != nil {
			if fleet.IsNotFound(err) {
				return &fleet.BadRequestError{Message: "only a host set up with Windows zero-touch can move its Windows MDM enrollment to SYSTEM"}
			}
			return ctxerr.Wrap(ctx, err, "get windows zero-touch host")
		}
	}

	ownerID, err := svc.ds.GetWindowsMDMUUIDOwner(ctx, host.UUID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get windows mdm owner of host uuid")
	}
	if ownerID != 0 && ownerID != host.ID {
		return &fleet.BadRequestError{Message: "another host with the same hardware UUID owns the Windows MDM enrollment"}
	}

	device, err := svc.ds.MDMWindowsGetEnrolledDeviceWithHostUUID(ctx, host.UUID)
	if err != nil {
		if fleet.IsNotFound(err) {
			return &fleet.BadRequestError{Message: "the host isn't enrolled in Windows MDM"}
		}
		return ctxerr.Wrap(ctx, err, "get windows mdm enrollment to set its account")
	}
	// fleetd never moves an Entra ID enrollment. Accepting a false report would let a local admin keep the user's profiles away.
	if microsoft_mdm.IsValidUPN(device.MDMEnrollUserID) {
		return &fleet.BadRequestError{Message: "the account of an Entra ID enrollment can't change"}
	}

	if err := svc.ds.SetMDMWindowsEnrollmentAccountSID(ctx, device.ID, device.MDMEnrollUserID, accountSID); err != nil {
		return ctxerr.Wrap(ctx, err, "set windows mdm enrollment account")
	}
	return nil
}

// validateAndEncrypt validates the escrowed disk encryption secret and returns
// the encrypted passphrase, encrypted salt, and validated key slot to persist.
//
// For recovery-key escrow (keyType == LUKSKeyTypeRecoveryKey, used by
// TPM-backed FDE hosts such as Ubuntu 26) snapd owns the LUKS key slots, so
// there is no salt or numeric key slot to escrow: only the recovery key itself
// is required and the returned salt is empty and key slot is nil. For the
// legacy passphrase path, passphrase, salt, and key slot are all required.
func (svc *Service) validateAndEncrypt(ctx context.Context, passphrase string, salt string, keySlot *uint, keyType string) (encryptedPassphrase string, encryptedSalt string, validatedKeySlot *uint, err error) {
	recoveryKey := keyType == fleet.LUKSKeyTypeRecoveryKey
	switch {
	case recoveryKey && passphrase == "":
		return "", "", nil, badRequest("recovery key must be provided to escrow LUKS data")
	case recoveryKey && (salt != "" || keySlot != nil):
		// snapd owns the LUKS key slots on TPM-backed FDE hosts; salt and key
		// slot are meaningless on this path. Reject stray values instead of
		// silently discarding them so a client bug is loud, not hidden.
		return "", "", nil, badRequest("salt and key_slot must not be provided when escrowing a recovery key")
	case !recoveryKey && (passphrase == "" || salt == "" || keySlot == nil):
		return "", "", nil, badRequest("passphrase, salt, and key_slot must be provided to escrow LUKS data")
	}
	encryptedPassphrase, err = mdm.EncryptAndEncode(passphrase, svc.config.Server.PrivateKey)
	if err != nil {
		return "", "", nil, ctxerr.Wrap(ctx, err, "internal error: could not encrypt LUKS data")
	}

	if recoveryKey {
		// No salt or numeric key slot for snapd-managed recovery keys.
		return encryptedPassphrase, "", nil, nil
	}

	encryptedSalt, err = mdm.EncryptAndEncode(salt, svc.config.Server.PrivateKey)
	if err != nil {
		return "", "", nil, ctxerr.Wrap(ctx, err, "internal error: could not encrypt LUKS data")
	}

	return encryptedPassphrase, encryptedSalt, keySlot, nil
}

/////////////////////////////////////////////////////////////////////////////////
// Get Orbit pending software installations
/////////////////////////////////////////////////////////////////////////////////

func getOrbitSoftwareInstallDetails(ctx context.Context, request any, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*fleet.OrbitGetSoftwareInstallRequest)
	details, err := svc.GetSoftwareInstallDetails(ctx, req.InstallUUID)
	if err != nil {
		return fleet.OrbitGetSoftwareInstallResponse{Err: err}, nil
	}

	return fleet.OrbitGetSoftwareInstallResponse{SoftwareInstallDetails: details}, nil
}

func (svc *Service) GetSoftwareInstallDetails(ctx context.Context, installUUID string) (*fleet.SoftwareInstallDetails, error) {
	// this is not a user-authenticated endpoint
	svc.authz.SkipAuthorization(ctx)

	host, ok := hostctx.FromContext(ctx)
	if !ok {
		return nil, fleet.OrbitError{Message: "internal error: missing host from request context"}
	}

	details, err := svc.ds.GetSoftwareInstallDetails(ctx, installUUID)
	if err != nil {
		return nil, err
	}

	// ensure it cannot get access to a different host's installers
	if details.HostID != host.ID {
		return nil, ctxerr.Wrap(ctx, newNotFoundError(), "no installer found for this host")
	}

	var failures []string
	scripts := []*string{&details.InstallScript, &details.PostInstallScript, &details.UninstallScript}
	if details.VPPAppTeamID != nil {
		for _, script := range scripts {
			substituted, err := msstore.SubstituteStoreVariables(*script, details.AppStoreID, details.PackageFamilyName)
			if err != nil {
				failures = append(failures, err.Error())
				break
			}
			*script = substituted
		}
	}

	// resolve Fleet variables in the installer's scripts for this host, after
	// the secrets and custom host vitals expansions done by the datastore
	for _, script := range scripts {
		expanded, failureMessage, err := svc.expandScriptHostValues(ctx, host, *script)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, fmt.Sprintf("expand variables for host %d and install %s", host.ID, installUUID))
		}
		if failureMessage != "" {
			if !slices.Contains(failures, failureMessage) {
				failures = append(failures, failureMessage)
			}
			continue
		}
		*script = expanded
	}
	if len(failures) > 0 {
		// Record the failed result server-side so the install leaves the
		// pending queue, then return not-found: fleetd tolerates a not-found
		// details fetch, and with the queue advanced it stops asking. Skip
		// recording if the execution already has a result so a repeated fetch
		// can't record a second one (and its activity) for the same install.
		current, err := svc.ds.GetSoftwareInstallResults(ctx, installUUID)
		if err != nil && !fleet.IsNotFound(err) {
			return nil, ctxerr.Wrap(ctx, err, "check for existing result before recording fleet variable resolution failure")
		}
		if current == nil || current.Status == fleet.SoftwareInstallPending {
			failureMessage := strings.Join(failures, "\n")
			if err := svc.SaveHostSoftwareInstallResult(ctx, &fleet.HostSoftwareInstallResultPayload{
				InstallUUID:           installUUID,
				InstallScriptExitCode: new(int(fleet.ExitCodeFleetVarResolutionFailed)),
				InstallScriptOutput:   &failureMessage,
			}); err != nil {
				return nil, ctxerr.Wrap(ctx, err, "record fleet variable resolution failure for software install")
			}
		}
		return nil, ctxerr.Wrap(ctx, newNotFoundError(), "software install with unresolvable fleet variables")
	}

	return details, nil
}

// Download Orbit software installer request
/////////////////////////////////////////////////////////////////////////////////

func orbitDownloadSoftwareInstallerEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*fleet.OrbitDownloadSoftwareInstallerRequest)

	downloadRequested := req.Alt == "media"
	if !downloadRequested {
		// TODO: confirm error handling
		return orbitDownloadSoftwareInstallerResponse{Err: &fleet.BadRequestError{Message: "only alt=media is supported"}}, nil
	}

	p, err := svc.OrbitDownloadSoftwareInstaller(ctx, req.InstallerID)
	if err != nil {
		return orbitDownloadSoftwareInstallerResponse{Err: err}, nil
	}
	return orbitDownloadSoftwareInstallerResponse{payload: p}, nil
}

func (svc *Service) OrbitDownloadSoftwareInstaller(ctx context.Context, installerID uint) (*fleet.DownloadSoftwareInstallerPayload, error) {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return nil, fleet.ErrMissingLicense
}

/////////////////////////////////////////////////////////////////////////////////
// Post Orbit software install result
/////////////////////////////////////////////////////////////////////////////////

func postOrbitSoftwareInstallResultEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*fleet.OrbitPostSoftwareInstallResultRequest)
	if err := svc.SaveHostSoftwareInstallResult(ctx, req.HostSoftwareInstallResultPayload); err != nil {
		return fleet.OrbitPostSoftwareInstallResultResponse{Err: err}, nil
	}
	return fleet.OrbitPostSoftwareInstallResultResponse{}, nil
}

func (svc *Service) SaveHostSoftwareInstallResult(ctx context.Context, result *fleet.HostSoftwareInstallResultPayload) error {
	// this is not a user-authenticated endpoint
	svc.authz.SkipAuthorization(ctx)

	host, ok := hostctx.FromContext(ctx)
	if !ok {
		return newOsqueryError("internal error: missing host from request context")
	}

	// always use the authenticated host's ID as host_id
	result.HostID = host.ID

	// A pre-install query that returned no result stops fleetd before it downloads the
	// package, so no attempt against the installer was made.
	preInstallConditionFailed := result.Status() == fleet.SoftwareInstallFailed &&
		result.PreInstallConditionOutput != nil && *result.PreInstallConditionOutput == ""

	downloadAttempted := true
	if preInstallConditionFailed {
		downloadAttempted = false
	} else if result.InstallScriptExitCode != nil {
		// fleetd and the server set these exit codes before the installer is downloaded.
		switch *result.InstallScriptExitCode {
		case fleet.ExitCodeScriptsDisabled, fleet.ExitCodeInstallerNotFound, fleet.ExitCodeFleetVarResolutionFailed:
			downloadAttempted = false
		}
	}

	// If this is an intermediate failure that will be retried, handle it specially
	if result.RetriesRemaining > 0 {
		// Create a record while keeping the original pending
		_, originalInstall, err := svc.ds.CreateIntermediateInstallFailureRecord(ctx, result)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "save intermediate install failure")
		}

		// Only setup experience installs are retried by fleetd, and each retry downloads the installer again.
		if downloadAttempted && originalInstall.SoftwareInstallerID != nil && svc.installAttemptCounter != nil {
			var attempts int
			attempts, err = svc.installAttemptCounter.RecordAttempt(ctx, host.ID, *originalInstall.SoftwareInstallerID, fleet.PolicyAutomationInstallAttemptExpiry)
			if err != nil {
				svc.logger.ErrorContext(
					ctx, "failed to record automatic software install attempt",
					"host_id", host.ID,
					"software_installer_id", *originalInstall.SoftwareInstallerID,
					"err", err,
				)
			} else if attempts > fleet.MaxPolicyAutomationInstallAttempts {
				svc.logger.ErrorContext(
					ctx, "automatic software install attempt over the limit",
					"host_id", host.ID,
					"software_installer_id", *originalInstall.SoftwareInstallerID,
					"install_uuid", result.InstallUUID,
					"attempts", attempts,
					"max_attempts", fleet.MaxPolicyAutomationInstallAttempts,
				)
			}
		}

		// Don't create activities for intermediate failures during setup experience.
		// Only the final result (RetriesRemaining == 0) should create an activity.
		// This prevents multiple activity items from appearing when a package fails
		// during setup experience with retries enabled.
		// See https://github.com/fleetdm/fleet/issues/34818

		// Don't update setup experience status for intermediate failures
		return nil
	}

	existingInstall, err := svc.ds.GetSoftwareInstallResults(ctxdb.RequirePrimary(ctx, true), result.InstallUUID)
	if err != nil && !fleet.IsNotFound(err) {
		return ctxerr.Wrap(ctx, err, "get existing install")
	}

	// fleetd sends the final result again if the request fails, so the result can already be stored.
	var resultAlreadyStored bool
	if existingInstall != nil && existingInstall.Status != fleet.SoftwareInstallPending {
		resultAlreadyStored = true
	}

	// Calculate attempt_number for retries by counting existing attempts
	attemptNumber, err := svc.getSoftwareInstallerAttemptNumber(ctx, host, existingInstall)
	if err != nil {
		return err
	}

	// A patch policy install whose managed app-open query returned no result means the app was
	// open: a skip, not a failure. Key on the snapshotted override_pre_install_query flag on the
	// install row, not the current policies value and not policy_id, so that a policy deleted
	// between activation and this result callback (which nulls policy_id via ON DELETE SET NULL)
	// still classifies as a skip. An ordinary empty pre_install_query on a non-patch install has
	// override_pre_install_query = 0 and continues to fail and count toward the retry cap.
	var isAppOpenSkip bool
	if preInstallConditionFailed && existingInstall != nil {
		isAppOpenSkip = existingInstall.OverridePreInstallQuery
	}

	// Check if a non-policy install failure will be retried so we can skip
	// updating setup experience status during intermediate retries.
	willRetryNonPolicyOnFailure := false
	if attemptNumber != nil && *attemptNumber < fleet.MaxSoftwareInstallAttempts && result.Status() == fleet.SoftwareInstallFailed {
		if existingInstall != nil && existingInstall.PolicyID == nil {
			willRetryNonPolicyOnFailure = true
		}
	}

	var fromSetupExperience bool
	if fleet.IsSetupExperienceSupported(host.Platform) && !willRetryNonPolicyOnFailure {
		// This might be a setup experience software install result, so we attempt to update the
		// "Setup experience" status for that item.
		hostUUID, err := fleet.HostUUIDForSetupExperience(host)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "failed to get host's UUID for the setup experience")
		}
		if updated, err := maybeUpdateSetupExperienceStatus(ctx, svc.ds, fleet.SetupExperienceSoftwareInstallResult{
			HostUUID:        hostUUID,
			ExecutionID:     result.InstallUUID,
			InstallerStatus: result.Status(),
		}, svc.NewActivity); err != nil {
			return ctxerr.Wrap(ctx, err, "update setup experience status")
		} else if updated {
			svc.logger.DebugContext(
				ctx,
				"setup experience software install result updated",
				"host_uuid", hostUUID,
				"execution_id", result.InstallUUID,
			)
			fromSetupExperience = true
			// We need to trigger the next step to properly support setup experience on Linux.
			// On Linux, users can skip the setup experience by closing the "My device" page.
			if _, err := svc.EnterpriseOverrides.SetupExperienceNextStep(ctx, host); err != nil {
				return ctxerr.Wrap(ctx, err, "getting next step for host setup experience")
			}
		}
	}

	// attempt_number=0 keeps the skip out of the retry-sequence count, so it never consumes an attempt.
	attemptToStore := attemptNumber
	if isAppOpenSkip {
		attemptToStore = new(0)
	}

	installWasCanceled, err := svc.ds.SetHostSoftwareInstallResult(ctx, result, attemptToStore)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "save host software installation result")
	}

	// Count automatic installs that downloaded the installer, before anything below can fail.
	var isAutomaticInstall, isNewDownload bool
	var softwareInstallerID uint
	if existingInstall != nil && existingInstall.SoftwareInstallerID != nil && !installWasCanceled && (existingInstall.PolicyID != nil || fromSetupExperience) {
		isAutomaticInstall = true
		softwareInstallerID = *existingInstall.SoftwareInstallerID // existingInstall shouldn't be nil anyway
	}
	if downloadAttempted && !resultAlreadyStored && result.Status() != fleet.SoftwareInstallPending {
		isNewDownload = true
	}

	if isAutomaticInstall && isNewDownload && svc.installAttemptCounter != nil {
		var attempts int
		attempts, err = svc.installAttemptCounter.RecordAttempt(ctx, host.ID, softwareInstallerID, fleet.PolicyAutomationInstallAttemptExpiry)
		if err != nil {
			svc.logger.ErrorContext(
				ctx, "failed to record automatic software install attempt",
				"host_id", host.ID,
				"software_installer_id", softwareInstallerID,
				"err", err,
			)
		} else if attempts > fleet.MaxPolicyAutomationInstallAttempts {
			svc.logger.ErrorContext(
				ctx, "automatic software install attempt over the limit",
				"host_id", host.ID,
				"software_installer_id", softwareInstallerID,
				"install_uuid", result.InstallUUID,
				"attempts", attempts,
				"max_attempts", fleet.MaxPolicyAutomationInstallAttempts,
			)
		}
	}

	// do not create a "past" activity if the status is not terminal or if the activity
	// was canceled.
	if status := result.Status(); status != fleet.SoftwareInstallPending && !installWasCanceled {
		// Force read from primary to avoid replication lag issues where attempt_number might be NULL, and so the
		// host fleet read with the result reflects a transfer that just committed.
		ctx = ctxdb.RequirePrimary(ctx, true)
		hsi, err := svc.ds.GetSoftwareInstallResults(ctx, result.InstallUUID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get host software installation result information")
		}

		// Self-Service installs, and installs made by automations, will have a nil author for the activity.
		var user *fleet.User
		if !hsi.SelfService && hsi.UserID != nil {
			user, err = svc.ds.UserByID(ctx, *hsi.UserID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "get host software installation user")
			}
		}

		var policyName *string
		if hsi.PolicyID != nil {
			if policy, err := svc.ds.PolicyLite(ctx, *hsi.PolicyID); err == nil && policy != nil {
				policyName = &policy.Name // fall back to blank policy name if we can't retrieve the policy
			}

			// Skip the immediate-retry ladder for app-open skips; the next continuous run re-fires.
			if status == fleet.SoftwareInstallFailed && !isAppOpenSkip {
				shouldRetry, err := svc.shouldRetryPolicyAutomationSoftwareInstall(ctx, host, hsi)
				if err != nil {
					svc.logger.ErrorContext(
						ctx,
						"failed to check if policy automation software install should retry",
						"host_id", host.ID,
						"policy_id", *hsi.PolicyID,
						"err", err,
					)
				} else if shouldRetry {
					if err := svc.retrySoftwareInstall(ctx, host, hsi, false); err != nil {
						svc.logger.ErrorContext(
							ctx,
							"failed to queue policy automation software install retry",
							"host_id", host.ID,
							"policy_id", *hsi.PolicyID,
							"err", err,
						)
					}
				}
			}
		}

		// Non-policy install retry (host details, self-service, setup experience).
		// Errors here are logged but do not abort the handler. The primary
		// action, recording the install result from the device, must succeed
		// regardless of whether a retry can be scheduled. If retry scheduling
		// fails, the install is marked as failed (no retry) and the admin can
		// manually re-trigger.
		//
		// !isAppOpenSkip mirrors the policy retry gate above. Without it, a
		// snapshotted skip whose source policy was deleted between activation
		// and this result (policy_id nulled via ON DELETE SET NULL) would fall
		// through this gate and get retried as if it were a plain host-initiated
		// install.
		if hsi.PolicyID == nil && status == fleet.SoftwareInstallFailed && !isAppOpenSkip {
			shouldRetry, retryErr := svc.shouldRetrySoftwareInstall(ctx, hsi)
			if retryErr != nil {
				svc.logger.ErrorContext(
					ctx,
					"failed to check if software install should retry",
					"host_id", host.ID,
					"install_uuid", result.InstallUUID,
					"err", retryErr,
				)
			} else if shouldRetry {
				if retryErr := svc.retrySoftwareInstall(ctx, host, hsi, fromSetupExperience); retryErr != nil {
					svc.logger.ErrorContext(
						ctx,
						"failed to queue software install retry",
						"host_id", host.ID,
						"install_uuid", result.InstallUUID,
						"err", retryErr,
					)
				}
			}
		}

		var softwareDisplayName *string
		if hsi.SoftwareTitleID != nil {
			dn, dnErr := svc.ds.GetSoftwareTitleDisplayName(ctx, host.TeamID, *hsi.SoftwareTitleID)
			if dnErr != nil {
				svc.logger.WarnContext(ctx, "failed to look up software display name for install activity", "err", dnErr)
			}
			softwareDisplayName = dn
		}

		if hsi.VPPAppTeamID != nil {
			return svc.saveMicrosoftStoreAppInstallActivity(ctx, host, user, hsi, status, policyName, softwareDisplayName, fromSetupExperience)
		}

		if err := svc.NewActivity(
			ctx,
			user,
			fleet.ActivityTypeInstalledSoftware{
				HostID:               host.ID,
				HostDisplayName:      host.DisplayName(),
				SoftwareTitle:        hsi.SoftwareTitle,
				SoftwareDisplayName:  ptr.ValOrZero(softwareDisplayName),
				SoftwarePackage:      hsi.SoftwarePackage,
				HashSHA256:           hsi.HashSHA256,
				InstallUUID:          result.InstallUUID,
				Status:               string(status),
				Source:               hsi.Source,
				SelfService:          hsi.SelfService,
				PolicyID:             hsi.PolicyID,
				PolicyName:           policyName,
				FromSetupExperience:  fromSetupExperience,
				SkippedInstall:       isAppOpenSkip,
				PatchWhenClosed:      hsi.PatchWhenClosed,
				NotifyBeforePatching: hsi.NotifyBeforePatching,
				PatchDeadline:        hsi.PatchDeadline,
			},
		); err != nil {
			return ctxerr.Wrap(ctx, err, "create activity for software installation")
		}

		if hsi.PolicyID != nil {
			installSucceeded := status == fleet.SoftwareInstalled
			err = svc.ds.IncrementHostPolicyAutomationRunCount(ctx, *hsi.PolicyID, host.ID, fleet.ActivityTypeInstalledSoftware{}, installSucceeded)
			if err != nil {
				svc.logger.ErrorContext(ctx, "increment host policy automation run count for software install", "host_id", host.ID, "install_uuid", result.InstallUUID, "err", err)
			}
		}

		// The install result and its activity are already recorded, so a failure
		// here is logged rather than returned: failing the request would have orbit
		// report the same result again and emit a second activity.
		if isAppOpenSkip && (hsi.NotifyBeforePatching || hsi.PatchDeadline) {
			if err := svc.createPatchNotificationForEndUser(ctx, host, hsi); err != nil {
				svc.logger.ErrorContext(
					ctx,
					"failed to create patch notification for end user",
					"host_id", host.ID,
					"install_uuid", result.InstallUUID,
					"err", err,
				)
			}
		}

		// lastly, queue a vitals refetch so we get a proper view of inventory from osquery
		if status == fleet.SoftwareInstalled {
			if err := svc.ds.UpdateHostRefetchRequested(ctx, host.ID, true); err != nil {
				return ctxerr.Wrap(ctx, err, "queue host vitals refetch")
			}
		}
	}
	return nil
}

// saveMicrosoftStoreAppInstallActivity records a Microsoft Store app install result as an App Store app activity.
func (svc *Service) saveMicrosoftStoreAppInstallActivity(ctx context.Context, host *fleet.Host, user *fleet.User,
	hsi *fleet.HostSoftwareInstallerResult, status fleet.SoftwareInstallerStatus, policyName, softwareDisplayName *string,
	fromSetupExperience bool,
) error {
	if err := svc.NewActivity(ctx, user, fleet.ActivityInstalledAppStoreApp{
		HostID:              host.ID,
		HostDisplayName:     host.DisplayName(),
		SoftwareTitle:       hsi.SoftwareTitle,
		SoftwareDisplayName: ptr.ValOrZero(softwareDisplayName),
		AppStoreID:          ptr.ValOrZero(hsi.AppStoreID),
		InstallUUID:         hsi.InstallUUID,
		Status:              string(status),
		SelfService:         hsi.SelfService,
		PolicyID:            hsi.PolicyID,
		PolicyName:          policyName,
		HostPlatform:        string(fleet.WindowsPlatform),
		FromSetupExperience: fromSetupExperience,
		VersionName:         ptr.ValOrZero(hsi.VersionName),
	}); err != nil {
		return ctxerr.Wrap(ctx, err, "create activity for Microsoft Store app installation")
	}

	if hsi.PolicyID != nil {
		err := svc.ds.IncrementHostPolicyAutomationRunCount(ctx, *hsi.PolicyID, host.ID, fleet.ActivityInstalledAppStoreApp{}, status == fleet.SoftwareInstalled)
		if err != nil {
			svc.logger.ErrorContext(ctx, "increment host policy automation run count for Microsoft Store app install", "host_id", host.ID, "install_uuid", hsi.InstallUUID, "err", err)
		}
	}

	if status == fleet.SoftwareInstalled {
		if err := svc.ds.UpdateHostRefetchRequested(ctx, host.ID, true); err != nil {
			return ctxerr.Wrap(ctx, err, "queue host vitals refetch")
		}
	}
	return nil
}

// storeInstallAttemptLimitReached is installAttemptLimitReached for Microsoft Store apps, which have no installer to key
// the attempt counter on, so it counts their install rows instead.
func (svc *Service) storeInstallAttemptLimitReached(ctx context.Context, hostID, vppAppTeamID, policyID uint) bool {
	attempts, err := svc.ds.CountRecentPolicyStoreAppInstallAttempts(ctx, hostID, vppAppTeamID, fleet.PolicyAutomationInstallAttemptExpiry)
	if err != nil {
		// As with the counter, an error lets the install go ahead.
		svc.logger.ErrorContext(ctx, "failed to count automatic Microsoft Store app install attempts",
			"host_id", hostID, "vpp_app_team_id", vppAppTeamID, "err", err)
		return false
	}
	if attempts < fleet.MaxPolicyAutomationInstallAttempts {
		return false
	}
	svc.logger.WarnContext(ctx, "automatic Microsoft Store app install was attempted too many times for this host",
		"host_id", hostID, "policy_id", policyID, "vpp_app_team_id", vppAppTeamID,
		"attempts", attempts, "max_attempts", fleet.MaxPolicyAutomationInstallAttempts)
	return true
}

func (svc *Service) installAttemptLimitReached(ctx context.Context, hostID uint, softwareInstallerID uint, policyID uint) bool {
	if svc.installAttemptCounter == nil {
		return false
	}

	attempts, err := svc.installAttemptCounter.CountAttempts(ctx, hostID, softwareInstallerID)
	if err != nil {
		// A Redis error is treated the same as a count of 0, so the install goes ahead.
		svc.logger.ErrorContext(
			ctx, "failed to count automatic software install attempts",
			"host_id", hostID,
			"software_installer_id", softwareInstallerID,
			"err", err,
		)
		return false
	}

	if attempts < fleet.MaxPolicyAutomationInstallAttempts {
		return false
	}

	svc.logger.WarnContext(
		ctx, "automatic software install was attempted too many times for this host and installer",
		"host_id", hostID,
		"policy_id", policyID,
		"software_installer_id", softwareInstallerID,
		"attempts", attempts,
		"max_attempts", fleet.MaxPolicyAutomationInstallAttempts,
	)
	return true
}

// shouldRetryPolicyAutomationSoftwareInstall checks if a failed policy automation software install should be retried.
// Returns true if retry should be queued.
func (svc *Service) shouldRetryPolicyAutomationSoftwareInstall(ctx context.Context, host *fleet.Host, hsi *fleet.HostSoftwareInstallerResult) (bool, error) {
	if hsi.AttemptNumber == nil {
		// should not happen
		return false, ctxerr.New(ctx, "attempt_number is nil for policy automation install")
	}

	currentAttempt := *hsi.AttemptNumber

	if currentAttempt >= fleet.MaxPolicyAutomationRetries {
		return false, nil
	}

	if hsi.SoftwareInstallerID == nil && hsi.VPPAppTeamID == nil {
		return false, nil
	}

	if hsi.SoftwareInstallerID != nil && svc.installAttemptLimitReached(ctx, host.ID, *hsi.SoftwareInstallerID, *hsi.PolicyID) {
		return false, nil
	}
	if hsi.VPPAppTeamID != nil && svc.storeInstallAttemptLimitReached(ctx, host.ID, *hsi.VPPAppTeamID, *hsi.PolicyID) {
		return false, nil
	}

	// use the policy query lookup to check if this policy is still in scope
	inScopePolicies, err := svc.ds.PolicyQueriesForHostFiltered(ctx, host, []uint{*hsi.PolicyID})
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "check if policy is in scope for host")
	}
	if len(inScopePolicies) == 0 {
		return false, nil
	}

	// Check if policy is failing for this host
	policyFailing, err := svc.ds.IsPolicyFailing(ctx, *hsi.PolicyID, host.ID)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "check if policy is failing")
	}

	return policyFailing, nil
}

// shouldRetrySoftwareInstall checks if a failed non-policy software install should be retried.
func (svc *Service) shouldRetrySoftwareInstall(ctx context.Context, hsi *fleet.HostSoftwareInstallerResult) (bool, error) {
	if hsi.AttemptNumber == nil {
		return false, nil
	}
	return *hsi.AttemptNumber < fleet.MaxSoftwareInstallAttempts, nil
}

// retrySoftwareInstall queues a retry for a policy automation or non-policy software install.
func (svc *Service) retrySoftwareInstall(ctx context.Context, host *fleet.Host, hsi *fleet.HostSoftwareInstallerResult, fromSetupExperience bool) error {
	installOptions := fleet.HostSoftwareInstallOptions{
		SelfService:        hsi.SelfService,
		UserID:             hsi.UserID,
		PolicyID:           hsi.PolicyID,
		ForSetupExperience: fromSetupExperience,
	}
	// Delay policy automation retries like other Fleet-initiated installs and copy the app open
	// decision. Their attempt number comes from counting rows, so with_retries is not set.
	if hsi.PolicyID != nil {
		installOptions.DeferActivation = svc.deferFleetInitiatedActivation()
		installOptions.OverridePreInstallQuery = hsi.OverridePreInstallQuery
	} else {
		installOptions.WithRetries = true
	}

	if hsi.SoftwareInstallerID == nil {
		if hsi.VPPAppTeamID == nil {
			return ctxerr.New(ctx, "install retry without a software installer or App Store app version")
		}
		svc.logger.InfoContext(ctx, "queuing Microsoft Store app install retry",
			"host_id", host.ID, "policy_id", ptr.ValOrZero(hsi.PolicyID), "vpp_app_team_id", *hsi.VPPAppTeamID,
			"self_service", hsi.SelfService, "current_attempt", *hsi.AttemptNumber)
		_, err := svc.ds.InsertMicrosoftStoreAppInstallRequest(ctx, host.ID, *hsi.VPPAppTeamID, installOptions)
		return err
	}
	// Retry the version currently targeted by the title, not the (possibly
	// superseded) installer this attempt was frozen on, so a retry after an
	// auto-update installs the active version rather than looping on the old one.
	installerID, err := svc.ds.ResolveActiveInstallerForRetry(ctx, *hsi.SoftwareInstallerID)
	if err != nil {
		return err
	}
	svc.logger.InfoContext(
		ctx,
		"queuing software install retry",
		"host_id", host.ID,
		"policy_id", ptr.ValOrZero(hsi.PolicyID),
		"software_installer_id", installerID,
		"self_service", hsi.SelfService,
		"current_attempt", *hsi.AttemptNumber,
	)
	_, err = svc.ds.InsertSoftwareInstallRequest(ctx, host.ID, installerID, installOptions)
	return err
}

// shouldRetryPolicyAutomationScript checks if a failed policy automation script should be retried.
// Returns true if retry should be queued
func (svc *Service) shouldRetryPolicyAutomationScript(ctx context.Context, host *fleet.Host, hsr *fleet.HostScriptResult) (bool, error) {
	if hsr.AttemptNumber == nil {
		// should not happen
		return false, ctxerr.New(ctx, "attempt_number is nil for policy automation script")
	}

	currentAttempt := *hsr.AttemptNumber

	if currentAttempt >= fleet.MaxPolicyAutomationRetries {
		return false, nil
	}

	// use the policy query lookup to check if this policy is still in scope
	inScopePolicies, err := svc.ds.PolicyQueriesForHostFiltered(ctx, host, []uint{*hsr.PolicyID})
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "check if policy is in scope for host")
	}
	if len(inScopePolicies) == 0 {
		return false, nil
	}

	// Check if policy is failing for this host
	policyFailing, err := svc.ds.IsPolicyFailing(ctx, *hsr.PolicyID, host.ID)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "check if policy is failing")
	}

	return policyFailing, nil
}

// retryPolicyAutomationScript queues a retry for a policy automation script.
func (svc *Service) retryPolicyAutomationScript(ctx context.Context, host *fleet.Host, hsr *fleet.HostScriptResult) error {
	svc.logger.InfoContext(
		ctx,
		"queuing policy automation script retry",
		"host_id", host.ID,
		"policy_id", *hsr.PolicyID,
		"script_id", *hsr.ScriptID,
		"current_attempt", *hsr.AttemptNumber,
	)
	_, err := svc.ds.NewHostScriptExecutionRequest(ctx, &fleet.HostScriptRequestPayload{
		HostID:          host.ID,
		ScriptID:        hsr.ScriptID,
		PolicyID:        hsr.PolicyID,
		ScriptContentID: hsr.ScriptContentID,
		ScriptContents:  hsr.ScriptContents,
		DeferActivation: svc.deferFleetInitiatedActivation(),
	})
	return err
}

// getPolicyAutomationScriptAttemptNumber calculates the attempt number for a policy automation script.
// Returns nil for manual script runs (not triggered by policy automation).
func (svc *Service) getPolicyAutomationScriptAttemptNumber(ctx context.Context, host *fleet.Host, executionID string) (*int, error) {
	// First, check if this script execution already exists and has policy_id
	// (to know if this is a policy automation)
	existingResult, err := svc.ds.GetHostScriptExecutionResult(ctx, executionID)
	if err != nil && !fleet.IsNotFound(err) {
		return nil, ctxerr.Wrap(ctx, err, "get existing script result for attempt number calculation")
	}

	// Only calculate attempt_number for policy automation scripts
	if existingResult != nil && existingResult.PolicyID != nil && existingResult.ScriptID != nil {
		count, err := svc.ds.CountHostScriptAttempts(ctx, host.ID, *existingResult.ScriptID, *existingResult.PolicyID)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "count previous script attempts")
		}
		return &count, nil // count already includes current row since it was created when queued
	}

	return nil, nil // nil for manual runs
}

// getSoftwareInstallerAttemptNumber calculates the attempt number for a software install.
// Returns nil for installs that have neither a software_installer_id nor a vpp_app_team_id.
func (svc *Service) getSoftwareInstallerAttemptNumber(ctx context.Context, host *fleet.Host, currentInstall *fleet.HostSoftwareInstallerResult) (*int, error) {
	if currentInstall == nil || (currentInstall.SoftwareInstallerID == nil && currentInstall.VPPAppTeamID == nil) {
		return nil, nil
	}

	// Policy automation installs
	if currentInstall.PolicyID != nil {
		var count int
		var err error
		if currentInstall.SoftwareInstallerID != nil {
			count, err = svc.ds.CountHostSoftwareInstallAttempts(ctx, host.ID, *currentInstall.SoftwareInstallerID, *currentInstall.PolicyID)
		} else {
			count, err = svc.ds.CountHostStoreAppInstallAttempts(ctx, host.ID, *currentInstall.VPPAppTeamID, *currentInstall.PolicyID)
		}
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "count previous policy install attempts")
		}
		return &count, nil
	}

	// Non-policy installs (host details, self-service, setup experience):
	// attempt_number is set at activation time for retry-eligible installs
	// (those created with WithRetries=true). If nil, this install was not
	// created with retry support.
	return currentInstall.AttemptNumber, nil
}

/////////////////////////////////////////////////////////////////////////////////
// Get Orbit setup experience status
/////////////////////////////////////////////////////////////////////////////////

func getOrbitSetupExperienceStatusEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	req := request.(*fleet.GetOrbitSetupExperienceStatusRequest)
	results, err := svc.GetOrbitSetupExperienceStatus(ctx, req.OrbitNodeKey, req.ForceRelease, req.ResetFailedSetupSteps)
	if err != nil {
		return &fleet.GetOrbitSetupExperienceStatusResponse{Err: err}, nil
	}
	return &fleet.GetOrbitSetupExperienceStatusResponse{Results: results}, nil
}

func (svc *Service) GetOrbitSetupExperienceStatus(ctx context.Context, orbitNodeKey string, forceRelease bool, resetFailedSetupSteps bool) (*fleet.SetupExperienceStatusPayload, error) {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return nil, fleet.ErrMissingLicense
}

/////////////////////////////////////////////////////////////////////////////////
// Setup experience init
/////////////////////////////////////////////////////////////////////////////////

func orbitSetupExperienceInitEndpoint(ctx context.Context, request interface{}, svc fleet.Service) (fleet.Errorer, error) {
	_, ok := request.(*fleet.OrbitSetupExperienceInitRequest)
	if !ok {
		return nil, fmt.Errorf("internal error: invalid request type: %T", request)
	}
	result, err := svc.SetupExperienceInit(ctx)
	if err != nil {
		return fleet.OrbitSetupExperienceInitResponse{Err: err}, nil
	}
	return fleet.OrbitSetupExperienceInitResponse{
		Result: *result,
	}, nil
}

func (svc *Service) SetupExperienceInit(ctx context.Context) (*fleet.SetupExperienceInitResult, error) {
	// skipauth: No authorization check needed due to implementation returning
	// only license error.
	svc.authz.SkipAuthorization(ctx)

	return nil, fleet.ErrMissingLicense
}
