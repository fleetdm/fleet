package scep

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Azure/go-ntlmssp"
	"github.com/docker/go-units"
	"github.com/fleetdm/fleet/v4/ee/server/service/certissue"
	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	scepclient "github.com/fleetdm/fleet/v4/server/mdm/scep/client"
	scepserver "github.com/fleetdm/fleet/v4/server/mdm/scep/server"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/google/uuid"
	"golang.org/x/net/html/charset"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

var (
	_              scepserver.ServiceWithIdentifier = (*scepProxyService)(nil)
	challengeRegex                                  = regexp.MustCompile(`(?i)The enrollment challenge password is: <B> (?P<password>\S*)`)
)

const (
	fullPasswordCache              = "The password cache is full."
	ndesInsufficientPermissions    = "You do not have sufficient permission to enroll with SCEP."
	MessageSCEPProxyNotConfigured  = "SCEP proxy is not configured"
	NDESChallengeInvalidAfter      = 57 * time.Minute
	SmallstepChallengeInvalidAfter = 4 * time.Minute
	// windowsSCEPFailureWriteTimeout bounds the detached write that records a Windows SCEP profile failure, so it can
	// still persist when the originating request context is already at its deadline.
	windowsSCEPFailureWriteTimeout = 5 * time.Second
)

// decodeHTMLResponse decodes HTTP response body to a string, handling various encodings.
// Windows NDES servers return UTF-16 LE (often without BOM), while Okta returns UTF-8.
//
// Detection order:
//  1. UTF-16 LE heuristic (for Windows NDES compatibility; checked first because
//     charset detection libraries can't parse meta tags in UTF-16 encoded content)
//  2. Content-Type charset header and BOM detection via charset.DetermineEncoding
//  3. Fall back to UTF-8
func decodeHTMLResponse(body []byte, contentType string) string {
	if len(body) == 0 {
		return ""
	}

	// Check for UTF-16 LE first. Windows NDES servers return UTF-16 LE without BOM
	// and without proper Content-Type charset. We must detect this before trying
	// charset.DetermineEncoding, which would fail to parse meta tags in UTF-16 bytes.
	if looksLikeUTF16LE(body) {
		// Use BOMOverride to handle BOM if present (strips it from output)
		utf16le := unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM)
		decoder := unicode.BOMOverride(utf16le.NewDecoder())
		if decoded, _, err := transform.Bytes(decoder, body); err == nil {
			return string(decoded)
		}
	}

	// Standard HTML5 encoding detection:
	// - Checks Content-Type charset parameter
	// - Detects BOM (Byte Order Mark)
	// - Prescans for meta charset tags
	enc, _, _ := charset.DetermineEncoding(body, contentType)
	if enc != nil {
		if decoded, _, err := transform.Bytes(enc.NewDecoder(), body); err == nil {
			return string(decoded)
		}
	}

	// Default: treat as UTF-8
	return string(body)
}

// looksLikeUTF16LE checks if the body appears to be UTF-16 LE encoded.
// Detection is done in order of reliability:
// 1. BOM (Byte Order Mark) - most authoritative
// 2. HTML pattern - UTF-16 LE HTML starts with '<' 0x00
// 3. Null byte percentage - fallback heuristic
func looksLikeUTF16LE(body []byte) bool {
	if len(body) < 4 {
		return false
	}

	// 1. Check for UTF-16 LE BOM (FF FE) - most reliable indicator
	if body[0] == 0xFF && body[1] == 0xFE {
		return true
	}

	// 2. Check for HTML pattern: '<' followed by 0x00
	// HTML content starts with '<' (e.g., "<HTML>", "<!DOCTYPE>")
	// In UTF-16 LE, this becomes 0x3C 0x00 - very unlikely in valid UTF-8
	if body[0] == '<' && body[1] == 0x00 {
		return true
	}

	// 3. Fallback: count null bytes at odd positions
	// UTF-16 LE ASCII has null at every odd position (char, 0x00, char, 0x00, ...)
	// Require 90% to reduce false positives from UTF-8 with occasional nulls

	// utf16DetectionSampleSize is the number of bytes to examine when detecting UTF-16 LE encoding.
	const utf16DetectionSampleSize = 100
	checkLen := min(len(body), utf16DetectionSampleSize)
	nullCount := 0
	for i := 1; i < checkLen; i += 2 {
		if body[i] == 0x00 {
			nullCount++
		}
	}
	checked := checkLen / 2
	return checked > 0 && float64(nullCount)/float64(checked) >= 0.9 // 90%
}

// scepCertificateRequest abstracts the common operations needed for SCEP certificate
// requests across different platforms (Apple, Windows, Android).
type scepCertificateRequest interface {
	// GetStatus returns the delivery status of the certificate request.
	// Returns empty string if status is not set.
	GetStatus() fleet.MDMDeliveryStatus
	// GetChallengeRetrievedAt returns when the challenge was retrieved (for expiration checks).
	GetChallengeRetrievedAt() *time.Time
	// GetCAType returns the certificate authority type (NDES, Smallstep, CustomSCEPProxy).
	GetCAType() fleet.CAConfigAssetType
	// GetCAName returns the name of the certificate authority.
	GetCAName() string
	// GetProfileUUID returns the profile/template UUID.
	GetProfileUUID() string
}

// hostMDMCertificateProfileAdapter adapts HostMDMCertificateProfile to scepCertificateRequest.
type hostMDMCertificateProfileAdapter struct {
	profile *fleet.HostMDMCertificateProfile
}

func (a *hostMDMCertificateProfileAdapter) GetStatus() fleet.MDMDeliveryStatus {
	if a.profile.Status == nil {
		return ""
	}
	return *a.profile.Status
}

func (a *hostMDMCertificateProfileAdapter) GetChallengeRetrievedAt() *time.Time {
	return a.profile.ChallengeRetrievedAt
}

func (a *hostMDMCertificateProfileAdapter) GetCAType() fleet.CAConfigAssetType {
	return a.profile.Type
}

func (a *hostMDMCertificateProfileAdapter) GetCAName() string {
	return a.profile.CAName
}

func (a *hostMDMCertificateProfileAdapter) GetProfileUUID() string {
	return a.profile.ProfileUUID
}

// certificateTemplateForHostAdapter adapts CertificateTemplateForHost to scepCertificateRequest.
type certificateTemplateForHostAdapter struct {
	template    *fleet.CertificateTemplateForHost
	profileUUID string
}

func (a *certificateTemplateForHostAdapter) GetStatus() fleet.MDMDeliveryStatus {
	if a.template.Status == nil {
		return ""
	}
	return fleet.CertificateTemplateStatusToMDMDeliveryStatus(*a.template.Status)
}

func (a *certificateTemplateForHostAdapter) GetChallengeRetrievedAt() *time.Time {
	// Android certificate templates don't track challenge retrieval time;
	// they use one-time fleet challenges validated via ConsumeChallenge.
	return nil
}

func (a *certificateTemplateForHostAdapter) GetCAType() fleet.CAConfigAssetType {
	return a.template.CAType
}

func (a *certificateTemplateForHostAdapter) GetCAName() string {
	return a.template.CAName
}

func (a *certificateTemplateForHostAdapter) GetProfileUUID() string {
	return a.profileUUID
}

type scepProxyService struct {
	ds fleet.Datastore
	// info logging is implemented in the service middleware layer.
	debugLogger *slog.Logger
	Timeout     *time.Duration
}

// NewSCEPProxyService creates a new scep proxy service
func NewSCEPProxyService(ds fleet.Datastore, logger *slog.Logger, timeout *time.Duration) scepserver.ServiceWithIdentifier {
	if timeout == nil {
		timeout = ptr.Duration(30 * time.Second)
	}
	return &scepProxyService{
		ds:          ds,
		debugLogger: logger,
		Timeout:     timeout,
	}
}

// GetCACaps returns a list of SCEP options which are supported by the server.
// It is a pass-through call to the SCEP server.
func (svc *scepProxyService) GetCACaps(ctx context.Context, identifier string) ([]byte, error) {
	scepURL, err := svc.validateIdentifier(ctx, identifier, false)
	if err != nil {
		return nil, err
	}

	client, err := scepclient.New(scepURL, svc.debugLogger, scepclient.WithTimeout(svc.Timeout))
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "creating SCEP client")
	}
	res, err := client.GetCACaps(ctx)
	if err != nil {
		svc.debugLogger.ErrorContext(ctx, "SCEP proxy GetCACaps failed", "scep_url", scepURL, "err", err)
		return res, sanitizeUpstreamError(ctx, err, "Could not GetCACaps from SCEP server")
	}
	return res, nil
}

// sanitizeUpstreamError converts an error from the upstream CA into one that is safe to hand back to the SCEP client. The proxy route is
// unauthenticated and the transport writes the error text straight into the response body, so the CA URL and the
// CA's response body must stay in the logs only. A deadline-exceeded cause is preserved because the endpoint maps it to a 408.
func sanitizeUpstreamError(ctx context.Context, err error, message string) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return ctxerr.Wrap(ctx, context.DeadlineExceeded, message)
	}
	return ctxerr.New(ctx, message)
}

// GetCACert returns the CA certificate(s) from SCEP server.
// It is a pass-through call to the SCEP server, except that Windows requests drop the message.
func (svc *scepProxyService) GetCACert(ctx context.Context, message string, identifier string) ([]byte, int, error) {
	scepURL, err := svc.validateIdentifier(ctx, identifier, false)
	if err != nil {
		return nil, 0, err
	}

	// Windows hard-codes message=default, which CAs that pick the CA by name (e.g. EJBCA) reject. Without it the CA answers
	// with its default CA, the same request ValidateSCEPURL makes when the CA is added.
	if _, profileUUID, ok := parseHostAndProfileFromSCEPIdentifier(identifier); ok &&
		strings.HasPrefix(profileUUID, fleet.MDMWindowsProfileUUIDPrefix) {
		message = ""
	}

	client, err := scepclient.New(scepURL, svc.debugLogger, scepclient.WithTimeout(svc.Timeout))
	if err != nil {
		return nil, 0, ctxerr.Wrap(ctx, err, "creating SCEP client")
	}
	res, num, err := client.GetCACert(ctx, message)
	if err != nil {
		// GetCACert doesn't check the Fleet challenge, so it can't be told apart from the SCEP CSP replaying a superseded
		// delivery. Only the delivery the host acknowledged is charged.
		svc.recordWindowsSCEPProxyFailure(ctx, identifier, "GetCACert", true, err)
		svc.debugLogger.ErrorContext(ctx, "SCEP proxy GetCACert failed", "scep_url", scepURL, "err", err)
		return res, num, sanitizeUpstreamError(ctx, err, "Could not GetCACert from SCEP server")
	}
	return res, num, nil
}

// NOTE: Any changes to this method must ensure that the challenge portion of the identifer is
// properly validated using the before proceeding with the PKIOperation.
func (svc *scepProxyService) PKIOperation(ctx context.Context, data []byte, identifier string) ([]byte, error) {
	// We only check for expired NDES challenge during this (the last) SCEP request to account for previous requests having large network delays
	scepURL, err := svc.validateIdentifier(ctx, identifier, true) // checkChallenge must be true to validate the challenge portion of the identifier
	if err != nil {
		return nil, err
	}

	client, err := scepclient.New(scepURL, svc.debugLogger, scepclient.WithTimeout(svc.Timeout))
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "creating SCEP client")
	}
	res, err := client.PKIOperation(ctx, data)
	if err != nil {
		svc.recordWindowsSCEPProxyFailure(ctx, identifier, "PKIOperation", false, err)
		svc.debugLogger.ErrorContext(ctx, "SCEP proxy PKIOperation failed", "scep_url", scepURL, "err", err)
		return res, sanitizeUpstreamError(ctx, err, "Could not do PKIOperation on SCEP server")
	}
	return res, nil
}

// recordWindowsSCEPProxyFailure records a per-profile upstream error the proxy observed against a Windows SCEP profile.
// The datastore decides whether that means another delivery attempt or a terminal failure.
func (svc *scepProxyService) recordWindowsSCEPProxyFailure(ctx context.Context, identifier, operation string, onlyIfVerifying bool,
	upstreamErr error,
) {
	// A canceled request context (device disconnected mid-exchange, reverse proxy aborted, or server shutting down) is
	// not an upstream CA failure and must not mark the profile failed. Genuine upstream timeouts arrive as
	// context.DeadlineExceeded / net timeouts and are still surfaced.
	if errors.Is(upstreamErr, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	hostUUID, profileUUID, ok := parseHostAndProfileFromSCEPIdentifier(identifier)
	if !ok || !strings.HasPrefix(profileUUID, fleet.MDMWindowsProfileUUIDPrefix) {
		return
	}
	detail := fmt.Sprintf("SCEP %s failed: %s", operation, classifySCEPProxyError(upstreamErr))
	// Detach the write from the request's deadline/cancellation: an upstream timeout often leaves the request context
	// already at its deadline, and we must still persist the failure we observed. WithoutCancel preserves request
	// values (tracing, etc.) while dropping the deadline; the write gets its own short timeout.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), windowsSCEPFailureWriteTimeout)
	defer cancel()
	changed, retried, err := svc.ds.SetMDMWindowsHostProfileFailedOrRetry(writeCtx, hostUUID, profileUUID, detail, onlyIfVerifying)
	if err != nil {
		svc.debugLogger.ErrorContext(ctx, "recording Windows SCEP proxy failure",
			"host_uuid", hostUUID, "profile_uuid", profileUUID, "err", err)
		ctxerr.Handle(ctx, err)
		return
	}
	if !changed {
		return
	}
	svc.debugLogger.DebugContext(ctx, "recorded Windows SCEP proxy failure",
		"host_uuid", hostUUID, "profile_uuid", profileUUID, "operation", operation, "will_retry", retried)
}

// parseHostAndProfileFromSCEPIdentifier extracts the host and profile UUIDs from the SCEP proxy identifier
// ("hostUUID,profileUUID,caName,challenge"). It intentionally does no validation beyond the two leading fields; full
// validation lives in validateIdentifier.
func parseHostAndProfileFromSCEPIdentifier(identifier string) (hostUUID, profileUUID string, ok bool) {
	parts, err := scepserver.SplitIdentifier(identifier)
	if err != nil {
		return "", "", false
	}
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

var scepProxyHTTPStatusRegex = regexp.MustCompile(`status (\d{3})`)

// classifySCEPProxyError renders a short, stable, human-readable reason for a Windows profile's failure detail.
func classifySCEPProxyError(err error) string {
	if err == nil {
		return "unknown error"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	msg := err.Error()
	if m := scepProxyHTTPStatusRegex.FindStringSubmatch(msg); m != nil {
		return "HTTP " + m[1]
	}
	switch {
	case strings.Contains(msg, "connection refused"):
		return "connection refused"
	case strings.Contains(msg, "no such host"):
		return "DNS resolution error"
	default:
		return "upstream error"
	}
}

func (svc *scepProxyService) validateIdentifier(ctx context.Context, identifier string, checkChallenge bool) (string,
	error,
) {
	groupedCAs, err := svc.ds.GetGroupedCertificateAuthorities(ctx, false)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "getting grouped certificate authorities")
	}

	parsedIDs, err := scepserver.SplitIdentifier(identifier)
	if err != nil {
		// The router decodes the path variable once, so a double-encoded "%" (e.g. "%25zz") still gets here
		// Return error that implements kithttp.StatusCoder interface
		return "", &scepserver.BadRequestError{Message: "invalid identifier in URL path"}
	}
	if len(parsedIDs) < 2 || parsedIDs[0] == "" || parsedIDs[1] == "" {
		// Return error that implements kithttp.StatusCoder interface
		return "", &scepserver.BadRequestError{Message: "invalid identifier in URL path"}
	}
	hostUUID := parsedIDs[0]
	profileUUID := parsedIDs[1]
	caName := "NDES" // default
	if len(parsedIDs) > 2 {
		caName = parsedIDs[2]
	}
	var fleetChallenge string
	if len(parsedIDs) > 3 {
		fleetChallenge = parsedIDs[3]
	}

	if !strings.HasPrefix(profileUUID, fleet.MDMAppleProfileUUIDPrefix) &&
		!strings.HasPrefix(profileUUID, fleet.MDMWindowsProfileUUIDPrefix) &&
		!strings.HasPrefix(profileUUID, fleet.MDMAndroidProfileUUIDPrefix) {
		return "", &scepserver.BadRequestError{Message: fmt.Sprintf("invalid profile UUID (only Apple, Windows, and Android config profiles are supported): %s",
			profileUUID)}
	}

	challengeScope := fleet.ChallengeScope{HostUUID: hostUUID, ProfileUUID: profileUUID, CAName: caName}
	isWindows := strings.HasPrefix(profileUUID, fleet.MDMWindowsProfileUUIDPrefix)

	var certReq scepCertificateRequest
	var windowsCommandUUID string

	switch {
	case strings.HasPrefix(profileUUID, fleet.MDMAppleProfileUUIDPrefix):
		profile, err := svc.ds.GetAppleHostMDMCertificateProfile(ctx, hostUUID, profileUUID, caName)
		if err != nil {
			return "", ctxerr.Wrap(ctx, err, "getting host MDM profile")
		}
		if profile != nil {
			certReq = &hostMDMCertificateProfileAdapter{profile: profile}
		}

	case strings.HasPrefix(profileUUID, fleet.MDMWindowsProfileUUIDPrefix):
		profile, err := svc.ds.GetWindowsHostMDMCertificateProfile(ctx, hostUUID, profileUUID, caName)
		if err != nil {
			return "", ctxerr.Wrap(ctx, err, "getting host MDM profile")
		}
		if profile != nil {
			certReq = &hostMDMCertificateProfileAdapter{profile: profile}
			windowsCommandUUID = profile.CommandUUID
		}

	case strings.HasPrefix(profileUUID, fleet.MDMAndroidProfileUUIDPrefix):
		// Android identifier format: {hostUUID},g{certificateTemplateID},{caType},{challenge}
		// Parse the certificate template ID from the profileUUID (e.g., "g123" -> 123)
		certTemplateIDStr := strings.TrimPrefix(profileUUID, fleet.MDMAndroidProfileUUIDPrefix)
		certTemplateID, err := strconv.ParseUint(certTemplateIDStr, 10, 32)
		if err != nil {
			return "", &scepserver.BadRequestError{Message: fmt.Sprintf("invalid Android certificate template ID: %s", certTemplateIDStr)}
		}

		template, err := svc.ds.GetCertificateTemplateForHost(ctx, hostUUID, uint(certTemplateID))
		switch {
		case fleet.IsNotFound(err):
			// Leave certReq nil so an unknown host or template is answered like an unknown Apple or Windows profile
		case err != nil:
			return "", ctxerr.Wrap(ctx, err, "getting Android certificate template")
		default:
			certReq = &certificateTemplateForHostAdapter{
				template:    template,
				profileUUID: profileUUID,
			}
		}
		// The third field of an Android identifier is the CA type, and the template already determines the CA.
		challengeScope.CAName = ""
	}

	if certReq == nil {
		// Return error that implements kithttp.StatusCoder interface
		return "", &scepserver.BadRequestError{Message: "unknown identifier in URL path"}
	}
	// Windows rows move to verifying when the device acknowledges the install, which can be before its SCEP exchange is over.
	status := certReq.GetStatus()
	if status != fleet.MDMDeliveryPending && (!isWindows || status != fleet.MDMDeliveryVerifying) {
		// This could happen if Fleet DB was updated before the profile was updated on the host.
		// We expect another certificate request from the host once the profile is updated.
		if status == "" {
			status = "null"
		}
		// FIXME: MDM client will report a failed status for the profile when we return bad request, which consumes the sole retry attempt.
		// Seems like we should proactively use ResendHostCertificateProfile here too?
		return "", &scepserver.BadRequestError{Message: fmt.Sprintf("profile status (%s) is not 'pending' for host:%s profile:%s", status,
			hostUUID, profileUUID)}
	}
	var scepURL string

	switch certReq.GetCAType() {
	case fleet.CAConfigNDES:
		if groupedCAs.NDESSCEP == nil {
			// Return error that implements kithttp.StatusCoder interface
			return "", &scepserver.BadRequestError{Message: MessageSCEPProxyNotConfigured}
		}
		// This route is unauthenticated and a failed PKIOperation is charged to the host's profile, so the install
		// command UUID in the fourth field is what authorizes a Windows request. A refused request must change nothing.
		if isWindows && (windowsCommandUUID == "" ||
			subtle.ConstantTimeCompare([]byte(fleetChallenge), []byte(windowsCommandUUID)) != 1) {
			return "", &scepserver.BadRequestError{Message: "identifier does not match the profile's current delivery"}
		}
		challengeRetrievedAt := certReq.GetChallengeRetrievedAt()
		if checkChallenge && challengeRetrievedAt != nil && challengeRetrievedAt.Add(NDESChallengeInvalidAfter).Before(time.Now()) {
			// The challenge password was retrieved for this profile, and is now invalid.
			// We need to resend the profile with a new challenge password.
			// Note: we don't actually know if it is invalid, and we can't get that exact feedback from SCEP server.
			if err := svc.resendProfileForExpiredChallenge(ctx, hostUUID, profileUUID); err != nil {
				return "", ctxerr.Wrap(ctx, err, "resending host profile after expired challenge")
			}
			return "", &scepserver.BadRequestError{Message: "challenge password has expired"}
		}
		scepURL = groupedCAs.NDESSCEP.URL

	case fleet.CAConfigSmallstep:
		if len(groupedCAs.Smallstep) < 1 {
			return "", &scepserver.BadRequestError{Message: MessageSCEPProxyNotConfigured}
		}
		for _, ca := range groupedCAs.Smallstep {
			if ca.Name == certReq.GetCAName() {
				scepURL = ca.URL
				break
			}
		}

		// FIXME: See comment in datastore method regarding how we resend profiles with dynamic content
		challengeRetrievedAt := certReq.GetChallengeRetrievedAt()
		if checkChallenge && challengeRetrievedAt != nil && challengeRetrievedAt.Add(SmallstepChallengeInvalidAfter).Before(time.Now()) {
			// The challenge password was retrieved for this profile, and is now invalid.
			// We need to resend the profile with a new challenge password.
			// Note: we don't actually know if it is invalid, and we can't get that exact feedback from SCEP server.
			if err := svc.ds.ResendHostCertificateProfile(ctx, hostUUID, profileUUID); err != nil {
				return "", ctxerr.Wrap(ctx, err, "resending host mdm profile")
			}
			return "", &scepserver.BadRequestError{Message: "challenge password has expired"}
		}

	case fleet.CAConfigCustomSCEPProxy:
		if len(groupedCAs.CustomScepProxy) < 1 {
			return "", &scepserver.BadRequestError{Message: MessageSCEPProxyNotConfigured}
		}
		for _, ca := range groupedCAs.CustomScepProxy {
			if ca.Name == certReq.GetCAName() {
				scepURL = ca.URL
				break
			}
		}

		if checkChallenge {
			if err := svc.handleFleetChallenge(ctx, fleetChallenge, challengeScope); err != nil {
				// FIXME: The layered logging implementation of the scepProxyService not
				// intuitive. Can we make it so that we return fleet.ErrWithInternal to
				// better capture/log the context errors here?
				svc.debugLogger.ErrorContext(ctx, "custom scep proxy: failed to handle fleet challenge",
					"host_uuid", hostUUID,
					"profile_uuid", profileUUID,
					"err", err,
				)
				return "", &scepserver.BadRequestError{
					Message: "custom scep challenge failed",
				}
			}
		}
	}
	if scepURL == "" {
		return "", &scepserver.BadRequestError{Message: MessageSCEPProxyNotConfigured}
	}
	return scepURL, nil
}

// resendProfileForExpiredChallenge resends a SCEP profile whose challenge has expired so the
// reconcile cron regenerates it with a fresh challenge.
//
// A challenge Fleet turns away is a timing condition, not a host install failure: the device never got the chance to
// install anything, so the attempt must not consume the host's limited profile retries. The platform tables are
// separate, so the platform is picked off the profile UUID prefix; Android falls back to the generic resend.
//
// Two different challenges reach this code:
//   - Fleet's one-time challenge, used only by custom SCEP proxy CAs.
//   - The SCEP challenge password for NDES which has expired.
//
// The two platforms deliberately differ in what they do to the retry counter, so do not "align" them:
//   - Apple RESETS it to zero, and additionally clears the stale in-flight command so a late failure ACK for the
//     superseded command cannot strand the profile as "failed".
//   - Windows PRESERVES it, because of a loop the custom SCEP proxy path produces. A delivery whose PKIOperation
//     genuinely fails at the CA has already spent its Fleet challenge getting there, and burns a retry. Fleet queues a
//     redelivery carrying a fresh Fleet challenge, but before it reaches the device the SCEP CSP re-drives the exchange
//     on its own, replaying the profile it still holds and therefore the Fleet challenge that was just consumed. That
//     replay is rejected and lands here. Resetting it on a genuine CA failure is not correct.
func (svc *scepProxyService) resendProfileForExpiredChallenge(ctx context.Context, hostUUID, profileUUID string) error {
	switch {
	case strings.HasPrefix(profileUUID, fleet.MDMAppleProfileUUIDPrefix):
		return svc.ds.ResendHostCertificateProfile(ctx, hostUUID, profileUUID)
	case strings.HasPrefix(profileUUID, fleet.MDMWindowsProfileUUIDPrefix):
		return svc.ds.ResendWindowsHostCertificateProfile(ctx, hostUUID, profileUUID)
	}
	return svc.ds.ResendHostMDMProfile(ctx, hostUUID, profileUUID)
}

func (svc *scepProxyService) GetNextCACert(_ context.Context) ([]byte, error) {
	// NDES on Windows Server 2022 does not support this, as advertised via GetCACaps
	return nil, errors.New("GetNextCACert is not implemented for SCEP proxy")
}

// handleFleetChallenge handles the validation of the fleet challenge for custom SCEP profiles as
// well as resending the profile if the challenge cannot be validated. If it is valid, it returns
// nil. If it cannot be validated or if any errors occur while validating or resending the profile,
// it returns a concatenated error.
//
// TODO: Consider refactoring to differentiate between invalid challenge and other errors. As it
// stands, we're resending the profile in both cases.
func (svc *scepProxyService) handleFleetChallenge(ctx context.Context, fleetChallenge string, scope fleet.ChallengeScope) error {
	var errs []error

	resendProfile := svc.ds.ResendHostCertificateProfile
	if strings.HasPrefix(scope.ProfileUUID, fleet.MDMWindowsProfileUUIDPrefix) {
		resendProfile = svc.ds.ResendWindowsHostCertificateProfile
	}

	if err := svc.ds.ConsumeChallenge(ctx, fleetChallenge, scope); err != nil {
		errs = append(errs, ctxerr.Wrap(ctx, err, "custom scep proxy: validating challenge"))
		// FIXME: See comment in datastore method regarding how we resend profiles with dynamic content
		if err := resendProfile(ctx, scope.HostUUID, scope.ProfileUUID); err != nil {
			errs = append(errs, ctxerr.Wrap(ctx, err, "custom scep proxy: resending host mdm profile"))
		}
	}

	if len(errs) > 0 {
		return ctxerr.Wrap(ctx, errors.Join(errs...), "custom scep proxy: failed to handle fleet challenge")
	}

	return nil
}

type SCEPConfigService struct {
	logger *slog.Logger
	// Timeout is the timeout for SCEP requests.
	Timeout *time.Duration
}

func NewSCEPConfigService(logger *slog.Logger, timeout *time.Duration) fleet.SCEPConfigService {
	if timeout == nil {
		timeout = ptr.Duration(30 * time.Second)
	}
	return &SCEPConfigService{
		logger:  logger,
		Timeout: timeout,
	}
}

// Compile check that SCEPConfigService implements the interface.
var _ fleet.SCEPConfigService = (*SCEPConfigService)(nil)

func (s *SCEPConfigService) ValidateNDESSCEPAdminURL(ctx context.Context, proxy fleet.NDESSCEPProxyCA) error {
	_, err := s.GetNDESSCEPChallenge(ctx, proxy)
	return err
}

func (s *SCEPConfigService) GetNDESSCEPChallenge(ctx context.Context, proxy fleet.NDESSCEPProxyCA) (string, error) {
	adminURL, username, password := proxy.AdminURL, proxy.Username, proxy.Password
	// Get the challenge from NDES. AllowBasicAuth: true opts into the
	// upstream Negotiator's Basic-auth fallback, which is currently
	// opt-in.
	client := fleethttp.NewClient(fleethttp.WithTimeout(*s.Timeout))
	client.Transport = ntlmssp.Negotiator{
		RoundTripper:   fleethttp.NewTransport(),
		AllowBasicAuth: true,
	}
	req, err := http.NewRequest(http.MethodGet, adminURL, http.NoBody)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "creating request")
	}
	req.SetBasicAuth(username, password)
	startRequestTime := time.Now()
	resp, err := client.Do(req)
	endRequestTime := time.Now()
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "sending request")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		s.logger.WarnContext(ctx, "NDES admin URL returned non-200",
			"ca_type", fleet.CATypeNDESSCEPProxy,
			"status_code", resp.StatusCode,
			"request_duration", endRequestTime.Sub(startRequestTime).Seconds(),
		)
		// A 5xx means NDES answered but could not serve the request, which is the shape an IIS restart or an
		// overloaded NDES takes; that clears on its own and must not be reported as bad credentials.
		if certissue.IsTransientStatus(resp.StatusCode) {
			return "", ctxerr.Wrap(ctx, NewNDESTransientError(fmt.Sprintf(
				"NDES admin URL returned status %d; could not retrieve the enrollment challenge password",
				resp.StatusCode)))
		}
		return "", ctxerr.Wrap(ctx, NDESInvalidError{msg: fmt.Sprintf(
			"unexpected status code: %d; could not retrieve the enrollment challenge password; invalid admin URL or credentials; please correct and try again",
			resp.StatusCode)})
	}

	// Read raw bytes first to detect encoding
	rawBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "reading response body")
	}

	htmlString := decodeHTMLResponse(rawBody, resp.Header.Get("Content-Type"))

	matches := challengeRegex.FindStringSubmatch(htmlString)
	challenge := ""
	if matches != nil {
		challenge = matches[challengeRegex.SubexpIndex("password")]
	}
	if challenge == "" {
		switch {
		case strings.Contains(htmlString, fullPasswordCache):
			return "", ctxerr.Wrap(ctx,
				NewNDESPasswordCacheFullError("the password cache is full; please increase the number of cached passwords in NDES; by default, NDES caches 5 passwords and they expire 60 minutes after they are created"))
		case strings.Contains(htmlString, ndesInsufficientPermissions):
			return "", ctxerr.Wrap(ctx,
				NewNDESInsufficientPermissionsError("this account does not have sufficient permissions to enroll with SCEP. Please use a different account with NDES SCEP enroll permissions."))
		}

		s.logger.WarnContext(ctx, "failed to parse NDES challenge from admin URL response",
			"ca_type", fleet.CATypeNDESSCEPProxy,
			"status_code", http.StatusOK,
			"raw_response_length", len(htmlString),
			"request_duration", endRequestTime.Sub(startRequestTime).Seconds(),
		)
		return "", ctxerr.Wrap(ctx,
			NewNDESInvalidError("could not retrieve the enrollment challenge password; invalid admin URL or credentials; please correct and try again"))
	}
	return challenge, nil
}

func (s *SCEPConfigService) ValidateSCEPURL(ctx context.Context, url string) error {
	client, err := scepclient.New(url, s.logger, scepclient.WithTimeout(s.Timeout))
	if err != nil {
		return ctxerr.Wrap(ctx, err, "creating SCEP client; invalid SCEP URL; please correct and try again")
	}

	certs, _, err := client.GetCACert(ctx, "")
	if err != nil {
		return ctxerr.Wrap(ctx, err, "could not retrieve CA certificate from SCEP URL; invalid SCEP URL; please correct and try again")
	}
	if len(certs) == 0 {
		return ctxerr.New(ctx, "SCEP URL did not return a CA certificate")
	}
	return nil
}

func (s *SCEPConfigService) ValidateSmallstepChallengeURL(ctx context.Context, ca fleet.SmallstepSCEPProxyCA) error {
	_, err := s.GetSmallstepSCEPChallenge(ctx, ca)
	return err
}

func (s *SCEPConfigService) GetSmallstepSCEPChallenge(ctx context.Context, ca fleet.SmallstepSCEPProxyCA) (string, error) {
	// Get the challenge from Smallstep
	client := fleethttp.NewClient(fleethttp.WithTimeout(30 * time.Second))
	var reqBody bytes.Buffer
	if err := json.NewEncoder(&reqBody).Encode(fleet.SmallstepChallengeRequestBody{
		Webhook: fleet.SmallstepChallengeWebhook{
			ID:             1,
			WebhookEvent:   "SCEPChallenge",
			EventTimestamp: time.Now().Unix(),
			Name:           "SCEPChallenge",
		},
		Event: fleet.SmallstepChallengeEvent{
			SCEPServerURL:     ca.URL,
			PayloadIdentifier: uuid.New().String(),
			PayloadTypes:      []string{"com.apple.security.scep"},
		},
	}); err != nil {
		return "", ctxerr.Wrap(ctx, err, "encoding params as JSON")
	}
	req, err := http.NewRequest(http.MethodPost, ca.ChallengeURL, &reqBody)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "creating request")
	}
	req.SetBasicAuth(ca.Username, ca.Password)
	req.Header.Set("Content-Type", "application/json")
	startRequestTime := time.Now()
	resp, err := client.Do(req)
	endRequestTime := time.Now()
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "sending request")
	}
	if resp.StatusCode != http.StatusOK {
		reader := io.LimitReader(resp.Body, units.MiB*2)
		if b, err := io.ReadAll(reader); err == nil {
			s.logger.DebugContext(ctx, "failed to get Smallstep SCEP challenge",
				"status_code", resp.StatusCode, "status", resp.Status, "ca_type", fleet.CATypeSmallstep,
				"raw_response", string(b), "request_duration", endRequestTime.Sub(startRequestTime).Seconds())
		} else {
			s.logger.DebugContext(ctx, "failed to get Smallstep SCEP challenge and failed to read response body",
				"status_code", resp.StatusCode, "status", resp.Status, "ca_type", fleet.CATypeSmallstep,
				"read_error", err.Error(), "request_duration", endRequestTime.Sub(startRequestTime).Seconds())
		}
		return "", ctxerr.Wrap(ctx, fmt.Errorf("status code %d", resp.StatusCode), "getting Smallstep SCEP challenge")
	}
	defer resp.Body.Close()

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "reading response body")
	}

	return string(b), nil
}

// NDESTransientError is a challenge-fetch failure where NDES answered but could not serve the request, so it is
// expected to clear without anyone acting.
type NDESTransientError struct {
	msg string
}

func (e NDESTransientError) Error() string {
	return e.msg
}

func NewNDESTransientError(msg string) NDESTransientError {
	return NDESTransientError{msg: msg}
}

type NDESInvalidError struct {
	msg string
}

func (e NDESInvalidError) Error() string {
	return e.msg
}

func NewNDESInvalidError(msg string) NDESInvalidError {
	return NDESInvalidError{msg: msg}
}

type NDESPasswordCacheFullError struct {
	msg string
}

func (e NDESPasswordCacheFullError) Error() string {
	return e.msg
}

func NewNDESPasswordCacheFullError(msg string) NDESPasswordCacheFullError {
	return NDESPasswordCacheFullError{msg: msg}
}

type NDESInsufficientPermissionsError struct {
	msg string
}

func (e NDESInsufficientPermissionsError) Error() string {
	return e.msg
}

func NewNDESInsufficientPermissionsError(msg string) NDESInsufficientPermissionsError {
	return NDESInsufficientPermissionsError{msg: msg}
}

// IsTerminalNDESChallengeError reports whether a challenge-fetch failure needs someone to act before Fleet could
// possibly succeed. The three classified failures all do: bad admin credentials, an exhausted password cache (which
// only clears when an admin raises the cache size or cached passwords age out after an hour), and an account without
// SCEP enroll permission.
//
// Keep this in step with NDESChallengeErrorToDetail below; they classify the same set.
func IsTerminalNDESChallengeError(err error) bool {
	_, invalid := errors.AsType[NDESInvalidError](err)
	_, cacheFull := errors.AsType[NDESPasswordCacheFullError](err)
	_, noPermissions := errors.AsType[NDESInsufficientPermissionsError](err)
	return invalid || cacheFull || noPermissions
}

// NDESChallengeErrorToDetail translates NDES-specific error types into user-friendly messages
// for profile failure details. Used by both Apple and Windows NDES profile processing, which leave
// the profile queued on a transient failure, so that message promises another attempt.
func NDESChallengeErrorToDetail(err error) string {
	return ndesChallengeErrorToDetail(err, true)
}

// NDESChallengeErrorToScriptDetail is NDESChallengeErrorToDetail for a script run, which is
// recorded as failed on any challenge failure, so no retry is promised.
func NDESChallengeErrorToScriptDetail(err error) string {
	return ndesChallengeErrorToDetail(err, false)
}

func ndesChallengeErrorToDetail(err error, willRetry bool) string {
	varName := fleet.FleetVarNDESSCEPChallenge.WithPrefix()
	switch {
	case errors.As(err, &NDESInvalidError{}):
		return fmt.Sprintf("Invalid NDES admin credentials. Fleet couldn't populate %s. "+
			"Please update credentials in Settings > Integrations > Certificate authorities.", varName)
	case errors.As(err, &NDESPasswordCacheFullError{}):
		return fmt.Sprintf("The NDES password cache is full. Fleet couldn't populate %s. "+
			"Please increase the number of cached passwords in NDES and try again.", varName)
	case errors.As(err, &NDESInsufficientPermissionsError{}):
		return fmt.Sprintf("This account does not have sufficient permissions to enroll with SCEP. Fleet couldn't populate %s. "+
			"Please update the account with NDES SCEP enroll permissions and try again.", varName)
	case errors.As(err, &NDESTransientError{}):
		var retry string
		if willRetry {
			retry = " and will try again"
		}
		return fmt.Sprintf("Fleet couldn't reach NDES to populate %s%s. %s", varName, retry, err.Error())
	default:
		return fmt.Sprintf("Fleet couldn't populate %s. %s", varName, err.Error())
	}
}
