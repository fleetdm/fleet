package service

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	shared_mdm "github.com/fleetdm/fleet/v4/pkg/mdm"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/contexts/logging"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/android"
	"github.com/fleetdm/fleet/v4/server/mdm/android/service/androidmgmt"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/worker"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"google.golang.org/api/androidmanagement/v1"
)

const (
	DeviceOwnershipCompanyOwned    = "COMPANY_OWNED"
	DeviceOwnershipPersonallyOwned = "PERSONALLY_OWNED"
)

type PubSubPushRequest struct {
	Token                 string `query:"token"`
	android.PubSubMessage `json:"message"`
}

func pubSubPushEndpoint(ctx context.Context, request interface{}, svc android.Service) fleet.Errorer {
	req := request.(*PubSubPushRequest)
	err := svc.ProcessPubSubPush(ctx, req.Token, &req.PubSubMessage)
	return android.DefaultResponse{Err: err}
}

func (svc *Service) ProcessPubSubPush(ctx context.Context, token string, message *android.PubSubMessage) error {
	notificationType, ok := message.Attributes["notificationType"]
	if !ok || len(notificationType) == 0 {
		// Nothing to process
		svc.authz.SkipAuthorization(ctx)
		return nil
	}
	svc.logger.DebugContext(ctx, "Received PubSub message", "notification", notificationType)
	if android.NotificationType(notificationType) == android.PubSubTest {
		// Nothing to process
		svc.authz.SkipAuthorization(ctx)
		return nil
	}

	var rawData []byte
	if len(message.Data) > 0 {
		var err error
		rawData, err = base64.StdEncoding.DecodeString(message.Data)
		if err != nil {
			svc.authz.SkipAuthorization(ctx)
			return ctxerr.Wrap(ctx, err, "base64 decode message.data")
		}
	}

	switch android.NotificationType(notificationType) {
	case android.PubSubEnrollment:
		return svc.handlePubSubEnrollment(ctx, token, rawData, message.MessageID, message.PublishTime)
	case android.PubSubStatusReport:
		return svc.handlePubSubStatusReport(ctx, token, rawData, message.MessageID, message.PublishTime)
	case android.PubSubCommand:
		return svc.handlePubSubCommand(ctx, token, rawData, message.MessageID, message.PublishTime)
	default:
		// Ignore unknown notification types
		svc.logger.DebugContext(ctx, "Ignoring PubSub notification type", "notification", notificationType)
		svc.authz.SkipAuthorization(ctx)
		return nil
	}
}

func (svc *Service) authenticatePubSub(ctx context.Context, token string) error {
	svc.authz.SkipAuthorization(ctx)
	// On a simple not configured error return status OK to avoid PubSub retry looping after
	// disabling Android MDM
	_, err := svc.checkIfAndroidNotConfigured(ctx, http.StatusOK)
	if err != nil {
		return err
	}

	// Verify the token
	//
	// GetAllMDMConfigAssetsByName does one DB read of the hash, but decrypted asset value is cached, so we don't pay the CPU decryption cost.
	// If this `mdm_config_assets` access becomes a bottleneck, we can cache the decrypted value without re-checking the hash.
	//
	// Note: We could also check that the device belongs to our enterprise, for additional security. We would need an Android cached_mysql for that.
	// "name": "enterprises/LC044q09r2/devices/3dc9d72fbd517bbc",
	assets, err := svc.ds.GetAllMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetAndroidPubSubToken}, nil)
	switch {
	case fleet.IsNotFound(err):
		return fleet.NewAuthFailedError("missing Android PubSub token in Fleet")
	case err != nil:
		return ctxerr.Wrap(ctx, err, "getting Android PubSub token")
	}
	goldenToken, ok := assets[fleet.MDMAssetAndroidPubSubToken]
	if !ok || len(goldenToken.Value) == 0 || subtle.ConstantTimeCompare(goldenToken.Value, []byte(token)) != 1 {
		return fleet.NewAuthFailedError("invalid Android PubSub token")
	}
	return nil
}

func (svc *Service) getClientAuthenticationSecret(ctx context.Context) (string, error) {
	assets, err := svc.ds.GetAllMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetAndroidFleetServerSecret}, nil)
	switch {
	case fleet.IsNotFound(err):
		return "", nil
	case err != nil:
		return "", ctxerr.Wrap(ctx, err, "getting Android authentication secret")
	}
	return string(assets[fleet.MDMAssetAndroidFleetServerSecret].Value), nil
}

// clearAndroidBYOWipeRef drops host_mdm_actions for a BYO Android host whose work-profile AMAPI WIPE just completed (DELETED
// state from STATUS_REPORT/ENROLLMENT). On BYO the device is not factory-reset (only the work profile is removed) so
// HostLockWipeStatus.IsWiped() must return false post-unenroll, otherwise the host page shows a misleading "Wiped" badge.
//
// Returns nil on success, on NotFound, and on COBO (which is a no-op). Returns a wrapped error on transient DB issues so the
// caller can decide whether to bubble (Pub/Sub retry) or swallow (reconcile janitor continues to next host).
func clearAndroidBYOWipeRef(ctx context.Context, ds fleet.Datastore, hostID uint) error {
	hostMDM, err := ds.GetHostMDM(ctx, hostID)
	switch {
	case fleet.IsNotFound(err):
		return nil
	case err != nil:
		return ctxerr.Wrap(ctx, err, "android byo wipe-ref cleanup: get host_mdm")
	case hostMDM == nil || !hostMDM.IsPersonalEnrollment:
		return nil
	}
	if err := ds.ClearHostMDMActions(ctx, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "android byo wipe-ref cleanup: clear host_mdm_actions")
	}
	return nil
}

// handlePubSubCommand processes an AMAPI COMMAND notification, which AMAPI delivers as an Operation envelope whose Name
// is the operation_name we recorded at IssueCommand time. The envelope's Error field, when populated, indicates AMAPI
// rejected the command (or the device rejected it); otherwise the device executed it successfully. We correlate the
// notification to the Fleet row via operation_name and transition the mdm_android_commands row from pending to
// acknowledged or error. host_mdm_actions does not need updating: HostLockWipeStatus reads the row status string
// directly.
func (svc *Service) handlePubSubCommand(ctx context.Context, token string, rawData []byte, messageID, publishTime string) error {
	if err := svc.authenticatePubSub(ctx, token); err != nil {
		return err
	}

	var op androidmanagement.Operation
	if err := json.Unmarshal(rawData, &op); err != nil {
		return ctxerr.Wrap(ctx, err, "decode android pub/sub COMMAND payload")
	}
	if op.Name == "" {
		// AMAPI promises Name on every notification we issue, so an empty name means the payload is malformed (or possibly a
		// different shape we don't recognize). Log and ack to avoid Pub/Sub retry loops.
		svc.logger.WarnContext(ctx, "android pub/sub COMMAND missing operation name", "raw_size", len(rawData))
		return nil
	}

	// Google long-running Operations use done=false for in-progress states. AMAPI's COMMAND notifications today only fire
	// when done=true, but guard defensively: if the operation isn't terminal yet, don't transition state. Ack so Pub/Sub
	// doesn't retry.
	if !op.Done {
		svc.logger.DebugContext(ctx, "android pub/sub COMMAND not yet done, skipping state transition",
			"operation_name", op.Name)
		return nil
	}

	cmd, err := svc.fleetDS.GetMDMAndroidCommandByOperationName(ctx, op.Name)
	if err != nil {
		if fleet.IsNotFound(err) {
			// Two cases to distinguish:
			//   1. Race: AMAPI delivered the notification before our IssueCommand-then-insert
			//      transaction committed. The row will exist on retry.
			//   2. Device (and its command rows) are gone -- COBO unenroll deleted the device from
			//      AMAPI, manual cleanup removed the row, etc. Retrying forever is wasteful.
			// We disambiguate by asking AMAPI whether the device still exists. If AMAPI returns
			// NotFound, the command is genuinely orphaned -- ack. Otherwise return error so
			// Pub/Sub retries (race window will resolve, transient errors will recover).
			return svc.ackOrRetryUnknownAndroidOperation(ctx, op.Name, err)
		}
		return ctxerr.Wrap(ctx, err, "lookup android command by operation name")
	}

	// Already-terminal rows. AMAPI may redeliver a notification at-least-once.
	// For WIPE+acknowledged specifically, still re-run androidWipeAckUnenroll so transient DB
	// failures on the original delivery recover on this retry.
	if cmd.Status != string(android.MDMAndroidCommandStatusPending) {
		if cmd.CommandType == string(android.MDMAndroidCommandTypeWipe) && cmd.Status == string(android.MDMAndroidCommandStatusAcknowledged) {
			rerun, err := isWipeOfGoneCurrentDevice(ctx, svc.fleetDS, svc.getAMAPIDevice, cmd)
			if err != nil {
				return err
			}
			if rerun {
				if err := androidWipeAckUnenroll(ctx, svc.fleetDS, svc.newActivity, cmd,
					svc.pubSubDedupRecorder(ctx, messageID, publishTime)); err != nil {
					return err
				}
			}
		}
		svc.logger.InfoContext(ctx, "android pub/sub COMMAND already terminal, ignoring",
			"operation_name", op.Name, "command_uuid", cmd.CommandUUID, "current_status", cmd.Status)
		return nil
	}

	verifiedOp, err := svc.verifiedOperation(ctx, cmd, &op)
	if err != nil {
		return err
	}
	if verifiedOp == nil {
		return nil
	}
	op = *verifiedOp

	newStatus, errCode, errMsg := androidOperationTerminalState(&op)

	redactOperationSensitiveFields(&op)

	// Store the raw Operation JSON so custom command results can be retrieved via the API.
	var rawResult *string
	if resultJSON, err := json.Marshal(op); err == nil {
		s := string(resultJSON)
		rawResult = &s
	}

	if err := setAndroidCommandTerminalState(ctx, svc.fleetDS, svc.newActivity, cmd, newStatus, errCode, errMsg, rawResult,
		svc.pubSubDedupRecorder(ctx, messageID, publishTime)); err != nil {
		return err
	}

	svc.logger.InfoContext(ctx, "android pub/sub COMMAND processed",
		"operation_name", op.Name,
		"command_uuid", cmd.CommandUUID,
		"command_type", cmd.CommandType,
		"new_status", newStatus,
	)
	return nil
}

// androidOperationTerminalState maps a done AMAPI Operation to the terminal status to write on the
// mdm_android_commands row, plus the error code/message to record. The command succeeded only when
// neither Operation.Error nor the Command's errorCode in the Operation metadata reports a failure.
func androidOperationTerminalState(op *androidmanagement.Operation) (status string, errCode, errMsg *string) {
	if op == nil {
		code, message := "UNKNOWN", "AMAPI returned no operation for the command"
		return string(android.MDMAndroidCommandStatusError), &code, &message
	}
	// AMAPI documents the Command's errorCode as more specific than Operation.Error: a rejected
	// RESET_PASSWORD has errorCode INVALID_VALUE and an Operation error with only the code 3. It can
	// also report a failure through errorCode alone.
	var command struct {
		ErrorCode string `json:"errorCode"`
	}
	if len(op.Metadata) > 0 && json.Unmarshal(op.Metadata, &command) == nil &&
		command.ErrorCode != "" && command.ErrorCode != "COMMAND_ERROR_CODE_UNSPECIFIED" {
		code := command.ErrorCode
		message := "The device couldn't run the command: " + command.ErrorCode
		if op.Error != nil && op.Error.Message != "" {
			message = op.Error.Message
		}
		return string(android.MDMAndroidCommandStatusError), &code, &message
	}
	if op.Error != nil {
		code := googleStatusCode(op.Error.Code)
		message := op.Error.Message
		return string(android.MDMAndroidCommandStatusError), &code, &message
	}
	return string(android.MDMAndroidCommandStatusAcknowledged), nil, nil
}

// setAndroidCommandTerminalState moves a pending mdm_android_commands row to a terminal status and runs
// the post-WIPE-ack side effects. Shared by the Pub/Sub COMMAND handler and the command reconciler cron
// so the two paths cannot drift. onUnenrolled is passed through to androidWipeAckUnenroll; see its doc
// comment.
func setAndroidCommandTerminalState(ctx context.Context, ds fleet.Datastore, newActivityFn fleet.NewActivityFunc,
	cmd *android.MDMAndroidCommand, status string, errCode, errMsg, rawResult *string, onUnenrolled func(hostID uint),
) error {
	// WIPE ack is the authoritative signal that the device has been wiped (BYO: work profile removed; COBO: full factory reset). Flip
	// host_mdm.enrolled to 0 here rather than waiting on a separate STATUS_REPORT / ENROLLMENT with state=DELETED, which AMAPI does
	// not reliably send for a factory-reset COBO device (the agent is gone, nothing left to phone home). For BYO the DELETED
	// notification typically arrives and is now a no-op because we already flipped state.
	//
	// This runs before the status write, not after: androidWipeAckUnenroll is idempotent, so a failure
	// here leaving the row pending is recoverable (Pub/Sub redelivers, and the reconciler cron only
	// selects pending rows). Writing the status first would strand a row as acknowledged with its side
	// effects never applied, which the reconciler could never pick up again.
	if cmd.CommandType == string(android.MDMAndroidCommandTypeWipe) && status == string(android.MDMAndroidCommandStatusAcknowledged) {
		if err := androidWipeAckUnenroll(ctx, ds, newActivityFn, cmd, onUnenrolled); err != nil {
			return err
		}
	}

	if err := ds.UpdateMDMAndroidCommandStatus(ctx, cmd.CommandUUID, status, errCode, errMsg, rawResult); err != nil {
		return ctxerr.Wrap(ctx, err, "update android command status")
	}
	return nil
}

// androidWipeAckUnenroll runs after a successful WIPE ack: flips host_mdm.enrolled, clears host_mdm_actions for BYO (so the
// "Wiped" badge does not stick on a host whose only the work profile was removed), and emits mdm_unenrolled if state actually
// changed. Returns errors so Pub/Sub retries on transient DB failures.
//
// onUnenrolled, when non-nil, runs only if this call actually flipped the host to unenrolled. The Pub/Sub
// path uses it to record dedup state for the notification that drove the wipe; the reconciler cron passes
// nil because it has no Pub/Sub message to dedup against.
func androidWipeAckUnenroll(ctx context.Context, ds fleet.Datastore, newActivityFn fleet.NewActivityFunc,
	cmd *android.MDMAndroidCommand, onUnenrolled func(hostID uint),
) error {
	// Primary: a replica that hasn't caught up with a device change would still return the previous device ID.
	ah, err := ds.AndroidHostLiteByHostUUID(ctxdb.RequirePrimary(ctx, true), cmd.HostUUID)
	if err != nil && !fleet.IsNotFound(err) {
		return ctxerr.Wrap(ctx, err, "android wipe-ack unenroll: lookup host by uuid")
	}
	// No host found (e.g. deleted from Fleet) leaves nothing to unenroll; returning nil lets the command reach a terminal state.
	if err != nil || ah == nil || ah.Host == nil {
		return nil
	}
	// A wipe of an earlier device must not unenroll the host from the device it has moved to.
	if ah.Device == nil || deviceIDFromOperationName(cmd.OperationName) != ah.Device.DeviceID {
		logging.WithExtras(ctx, "android_wipe_unenroll_skipped", "wipe is not for the host's current device",
			"command_uuid", cmd.CommandUUID)
		return nil
	}

	// BYO needs host_mdm_actions cleared so IsWiped() returns false post-ack -- only the work
	// profile was removed, not the device. COBO leaves wipe_ref intact so the "Wiped" badge sticks.
	if err := clearAndroidBYOWipeRef(ctx, ds, ah.Host.ID); err != nil {
		return ctxerr.Wrap(ctx, err, "android wipe-ack unenroll: clear byo wipe-ref")
	}

	didUnenroll, err := ds.SetAndroidHostUnenrolled(ctx, ah.Host.ID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "android wipe-ack unenroll: set host_mdm unenrolled")
	}

	if !didUnenroll {
		// Already unenrolled (e.g. the API wrapper for BYO Unenroll already ran, a prior DELETED
		// notification beat us, or a prior delivery flipped state and is now retrying). No state
		// change, no activity. This also means activity emission is NOT retried on redelivery --
		// the tradeoff is no duplicate activity rows after a successful first delivery, at the cost
		// of losing the activity in the rare "flip succeeded then activity failed" race. The state
		// flip is what matters; the activity loss is detectable via logs.
		//
		// We also do NOT re-record dedup state here: a redelivery of an already-terminal wipe must
		// not move last_pubsub_event_time backwards to the (older) wipe publish time if a newer
		// notification has since been recorded.
		return nil
	}

	// Advance the dedup event time to the wipe notification's publish time. This is the
	// authoritative COBO unenroll signal (AMAPI does not reliably send DELETED for a
	// factory-reset device), and the COMMAND envelope carries no device timestamp. Recording
	// it here means a STATUS_REPORT published before the wipe but delivered afterwards (Pub/Sub
	// is unordered) is dropped as stale by handlePubSubStatusReport, so it cannot re-enroll a
	// device that was just wiped. Only done when this delivery actually flipped state.
	if onUnenrolled != nil {
		onUnenrolled(ah.Host.ID)
	}

	displayName := ""
	if hosts, herr := ds.ListHostsLiteByIDs(ctx, []uint{ah.Host.ID}); herr == nil && len(hosts) == 1 && hosts[0] != nil {
		displayName = hosts[0].DisplayName()
	}
	if err := newActivityFn(ctx, nil, fleet.ActivityTypeMDMUnenrolled{
		HostID:           ah.Host.ID,
		HostDisplayName:  displayName,
		InstalledFromDEP: false,
		Platform:         "android",
	}); err != nil {
		return ctxerr.Wrap(ctx, err, "android wipe-ack unenroll: emit mdm_unenrolled activity")
	}
	return nil
}

// ackOrRetryUnknownAndroidOperation is the NotFound branch of handlePubSubCommand. It looks up
// the host associated with the AMAPI device referenced by opName in Fleet's DB to distinguish
// "race window, row will arrive" (host still exists -> retry) from "host was deleted, row is
// genuinely orphaned" (host NotFound -> ack). lookupErr is the original NotFound from the
// command row lookup, returned wrapped when we choose to retry. On any non-NotFound DB error we
// retry (transient errors will recover).
func (svc *Service) ackOrRetryUnknownAndroidOperation(ctx context.Context, opName string, lookupErr error) error {
	deviceID := deviceIDFromOperationName(opName)
	if deviceID == "" {
		svc.logger.WarnContext(ctx, "android pub/sub COMMAND with malformed operation name, acking",
			"operation_name", opName)
		return nil
	}

	exists, err := svc.fleetDS.AndroidDeviceExistsByDeviceID(ctx, deviceID)
	if err != nil {
		// DB lookup failed (transient) -- retry; the next attempt will likely succeed.
		svc.logger.WarnContext(ctx, "android pub/sub COMMAND device existence check failed, retrying",
			"operation_name", opName, "device_id", deviceID, "err", err)
		return ctxerr.Wrap(ctx, lookupErr, "android command row not yet persisted, retry")
	}
	if !exists {
		svc.logger.WarnContext(ctx, "android pub/sub COMMAND for unknown device (deleted from Fleet), acking",
			"operation_name", opName, "device_id", deviceID)
		return nil
	}

	// Host exists in Fleet but the command row doesn't (yet) -- most likely the race window.
	svc.logger.WarnContext(ctx, "android pub/sub COMMAND row not yet persisted for live host, retrying",
		"operation_name", opName, "device_id", deviceID)
	return ctxerr.Wrap(ctx, lookupErr, "android command row not yet persisted, retry")
}

// deviceIDFromOperationName extracts the AMAPI device_id from an AMAPI operation name.
// Operation names look like `enterprises/X/devices/Y/operations/Z`; we return Y. Returns "" if
// the format doesn't match.
func deviceIDFromOperationName(opName string) string {
	_, rest, ok := strings.Cut(opName, "/devices/")
	if !ok {
		return ""
	}
	deviceID, _, ok := strings.Cut(rest, "/operations/")
	if !ok || deviceID == "" {
		return ""
	}
	return deviceID
}

// googleStatusCode renders the int64 status code from googlerpc.Status into a short identifier
// for storage in mdm_android_commands.error_code. We keep the int representation because the
// google.rpc.Code enum is stable and round-trippable through the AMAPI REST surface.
func googleStatusCode(code int64) string {
	return fmt.Sprintf("%d", code)
}

// pubSubEventTime derives the AMAPI event timestamp used for staleness comparison.
// It prefers the device's LastStatusReportTime (present on STATUS_REPORT and,
// usually, ENROLLMENT device payloads) and falls back to the Pub/Sub envelope
// publishTime. Returns nil when neither is a parseable RFC3339 timestamp, in which
// case the staleness check is skipped and only messageId dedup applies.
//
// Caveat: the two sources are different Google clocks (device status time vs.
// Pub/Sub publish time). ENROLLMENT payloads often omit LastStatusReportTime, so a
// comparison may end up device-time vs. publish-time. Both are Google-side and close
// in practice, so the risk of misordering is low, but callers should not assume
// same-clock semantics.
//
// A time further in the future than maxPubSubEventSkew is ignored: it would be stored as
// the host's last event time and make every later legitimate notification look stale.
// Without a usable time the message is not checked for staleness and leaves the stored
// time unchanged.
func (svc *Service) pubSubEventTime(deviceTime, publishTime string) *time.Time {
	latest := svc.clock.Now().Add(maxPubSubEventSkew)
	for _, ts := range []string{deviceTime, publishTime} {
		if ts == "" {
			continue
		}
		if t, err := time.Parse(time.RFC3339, ts); err == nil && !t.After(latest) {
			return &t
		}
	}
	return nil
}

// maxPubSubEventSkew is how far ahead of the Fleet server's clock an AMAPI event time
// may be before it is treated as invalid.
const maxPubSubEventSkew = 5 * time.Minute

// isDuplicateOrStalePubSub reports whether an AMAPI notification for hostID should
// be skipped because it is a redelivery (same messageId as the last processed) or
// arrived out of order (event timestamp older than the last processed). Google
// Pub/Sub gives at-least-once, unordered delivery, so both cases occur in normal
// operation. A host with no recorded state yet is never a duplicate.
func (svc *Service) isDuplicateOrStalePubSub(ctx context.Context, hostID uint, messageID string, eventTime *time.Time) (bool, error) {
	// Force the primary: Pub/Sub redeliveries commonly arrive within seconds, inside the
	// replica-lag window, and reading a stale (empty) row here would let the redelivery
	// reprocess — defeating the dedup.
	lastMessageID, lastEventTime, err := svc.ds.GetAndroidPubSubDedupState(ctxdb.RequirePrimary(ctx, true), hostID)
	if err != nil {
		if fleet.IsNotFound(err) {
			return false, nil
		}
		return false, ctxerr.Wrap(ctx, err, "get android pubsub dedup state")
	}
	if messageID != "" && messageID == lastMessageID {
		svc.logger.DebugContext(ctx, "skipping duplicate Android PubSub message", "host_id", hostID, "message_id", messageID)
		return true, nil
	}
	// A recorded time beyond the allowed skew cannot be a real event time and would make every
	// later notification for the host look stale, so it is ignored.
	if lastEventTime != nil && lastEventTime.After(svc.clock.Now().Add(maxPubSubEventSkew)) {
		lastEventTime = nil
	}
	if eventTime != nil && lastEventTime != nil && eventTime.Before(*lastEventTime) {
		svc.logger.DebugContext(ctx, "skipping stale Android PubSub message", "host_id", hostID,
			"message_id", messageID, "event_time", eventTime, "last_event_time", lastEventTime)
		return true, nil
	}
	return false, nil
}

// recordPubSubProcessed stores the messageId and event timestamp of a
// successfully-handled notification so future duplicate/stale deliveries for the
// host are dropped. Failure is non-fatal: the message was already processed, and
// returning an error would trigger a Pub/Sub retry that reprocesses (and could
// re-emit) the same work. A missed record only weakens dedup for the narrow
// redelivery window.
func (svc *Service) recordPubSubProcessed(ctx context.Context, hostID uint, messageID string, eventTime *time.Time) {
	if err := svc.ds.SetAndroidPubSubDedupState(ctx, hostID, messageID, eventTime); err != nil {
		// Logged at Warn, not Error: a NotFound here means the android_devices row was deleted
		// between resolving the host and this write (a benign host-deletion race), not a fault
		// that needs alerting.
		svc.logger.WarnContext(ctx, "failed to record Android PubSub dedup state",
			"host_id", hostID, "message_id", messageID, "err", err)
	}
}

// pubSubDedupRecorder builds the onUnenrolled callback for androidWipeAckUnenroll from a COMMAND
// notification's envelope. The COMMAND payload carries no device timestamp, so publishTime is the
// only available event time.
func (svc *Service) pubSubDedupRecorder(ctx context.Context, messageID, publishTime string) func(hostID uint) {
	return func(hostID uint) {
		svc.recordPubSubProcessed(ctx, hostID, messageID, svc.pubSubEventTime("", publishTime))
	}
}

func (svc *Service) handlePubSubStatusReport(ctx context.Context, token string, rawData []byte, messageID, publishTime string) error {
	err := svc.authenticatePubSub(ctx, token)
	if err != nil {
		return err
	}

	var device androidmanagement.Device
	err = json.Unmarshal(rawData, &device)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "unmarshal Android status report message")
	}

	eventTime := svc.pubSubEventTime(device.LastStatusReportTime, publishTime)

	// NOTE: uncomment as needed, can be useful for debugging as the pubsub report
	// can be very large - it is not practical to print so it saves it to a file,
	// different names for all instances of the pubsub, and under an extension that
	// is git-ignored.
	// dump := spew.Sdump(device)
	// ts := time.Now().UnixNano()
	// _ = os.WriteFile(fmt.Sprintf("host_%s_version_%d_timestamps_%d.log", device.HardwareInfo.EnterpriseSpecificId, device.AppliedPolicyVersion, ts), []byte(dump), 0644)

	// Consider both appliedState and state fields for deletion, to handle variations in payloads.
	isDeleted := strings.ToUpper(device.AppliedState) == string(android.DeviceStateDeleted)
	if !isDeleted {
		var alt struct {
			AppliedState string `json:"appliedState"`
			State        string `json:"state"`
		}
		// Best-effort parse; ignore error if shape doesn't match.
		_ = json.Unmarshal(rawData, &alt)
		if strings.ToUpper(alt.AppliedState) == string(android.DeviceStateDeleted) || strings.ToUpper(alt.State) == string(android.DeviceStateDeleted) {
			isDeleted = true
		}
	}

	// Validate the device payload up front.
	if err := svc.validatePubSubDevice(ctx, &device, isDeleted); err != nil {
		return err
	}

	if isDeleted {
		svc.logger.DebugContext(ctx, "Android device deleted from MDM", "device.name", device.Name,
			"device.enterpriseSpecificId", device.HardwareInfo.EnterpriseSpecificId)

		// User-initiated unenroll (work profile removed) or device deleted via AMAPI.
		// Flip host_mdm to unenrolled and emit an activity.
		host, err := svc.getExistingHost(ctx, &device)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get host for deleted android device")
		}
		if host != nil {
			// Drop duplicate/out-of-order deliveries before touching enrollment state.
			// This is what stops a stale DELETED (redelivered after a re-ENROLLMENT)
			// from unenrolling a live host, and advancing the recorded event time here
			// stops a later stale STATUS_REPORT from wrongly re-enrolling it.
			if skip, err := svc.isDuplicateOrStalePubSub(ctx, host.Host.ID, messageID, eventTime); err != nil {
				return err
			} else if skip {
				return nil
			}
			if err := svc.verifyDeviceDeleted(ctx, host, &device); err != nil {
				return err
			}

			// Capture BYO-ness BEFORE flipping host_mdm.enrolled, then clear host_mdm_actions for BYO
			// so the post-ack "Wiped" badge clears (BYO unenroll only wipes the work profile).
			if err := clearAndroidBYOWipeRef(ctx, svc.fleetDS, host.Host.ID); err != nil {
				return ctxerr.Wrap(ctx, err, "clear byo wipe-ref on DELETED state")
			}

			didUnenroll, err := svc.ds.SetAndroidHostUnenrolled(ctx, host.Host.ID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "set android host unenrolled on DELETED state")
			}

			// cancel any apps pending install for this host
			users, acts, err := svc.ds.MarkAllPendingVPPInstallsAsFailedForAndroidHost(ctx, host.Host.ID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "mark pending vpp installs as failed for deleted android host")
			}
			if len(users) != len(acts) {
				return ctxerr.New(ctx, "number of users and activities must match, this is a Fleet development bug")
			}
			for i, act := range acts {
				user := users[i]
				if err := svc.newActivity(ctx, user, act); err != nil {
					return ctxerr.Wrap(ctx, err, "create failed app install activity")
				}
			}

			svc.recordPubSubProcessed(ctx, host.Host.ID, messageID, eventTime)

			if !didUnenroll {
				return nil // Skip activity, if we didn't update the enrollment state.
			}

			// Emit system activity: mdm_unenrolled. For Android BYOD, InstalledFromDEP is always false.
			var displayName, serial string
			if hosts, herr := svc.fleetDS.ListHostsLiteByIDs(ctx, []uint{host.Host.ID}); herr == nil && len(hosts) == 1 && hosts[0] != nil {
				displayName = hosts[0].DisplayName()
				serial = hosts[0].HardwareSerial
			}
			_ = svc.newActivity(ctx, nil, fleet.ActivityTypeMDMUnenrolled{
				HostID:           host.Host.ID,
				HostSerial:       serial,
				HostDisplayName:  displayName,
				InstalledFromDEP: false,
				Platform:         "android",
			})
		}
		return nil
	}

	host, err := svc.getExistingHost(ctx, &device)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "getting existing Android host")
	}
	if host == nil {
		svc.logger.DebugContext(ctx, "Device not found in Fleet. Perhaps it was deleted, "+
			"but it is still connected via Android MDM. Re-enrolling", "device.name", device.Name,
			"device.enterpriseSpecificId", device.HardwareInfo.EnterpriseSpecificId)
		if _, err := svc.enrollHost(ctx, &device); err != nil {
			svc.logger.DebugContext(ctx, "Error re-enrolling Android host", "data", rawData)
			return ctxerr.Wrap(ctx, err, "re-enrolling deleted Android host")
		}
		// Re-fetch the host so the subsequent updateHost/updateHostSoftware calls have a
		// non-nil host. Force primary: enrollHost just INSERTed the host on the writer,
		// and the default reader can be on a replica that hasn't caught up yet.
		host, err = svc.getExistingHost(ctxdb.RequirePrimary(ctx, true), &device)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "getting re-enrolled Android host")
		}
		if host == nil {
			return ctxerr.Errorf(ctx, "re-enrolled Android host not found: enterpriseSpecificId=%s",
				device.HardwareInfo.EnterpriseSpecificId)
		}
	}

	// Drop duplicate/out-of-order deliveries. A freshly re-enrolled host (host was
	// nil above) has no recorded state, so this is a no-op for that case.
	if skip, err := svc.isDuplicateOrStalePubSub(ctx, host.Host.ID, messageID, eventTime); err != nil {
		return err
	} else if skip {
		return nil
	}
	if err := svc.verifyDeviceChange(ctx, host, &device); err != nil {
		return err
	}

	err = svc.updateHost(ctx, &device, host, false)
	if err != nil {
		svc.logger.DebugContext(ctx, "Error updating Android host", "data", rawData)
		return ctxerr.Wrap(ctx, err, "enrolling Android host")
	}

	// A live device sending a STATUS_REPORT is by definition still managed. If it is
	// currently marked unenrolled (e.g. a stale DELETED slipped through before dedup
	// state existed), restore enrollment so it does not stay stuck unenrolled until a
	// fresh ENROLLMENT. The staleness check above prevents a stale STATUS_REPORT from
	// re-enrolling a host that was legitimately unenrolled (including via a WIPE ack,
	// whose unenroll path records the wipe's event time).
	if didEnroll, err := svc.ds.SetAndroidHostEnrolled(ctx, host.Host.ID); err != nil {
		return ctxerr.Wrap(ctx, err, "restore android host enrollment on status report")
	} else if didEnroll {
		svc.logger.InfoContext(ctx, "restored Android host enrollment from status report", "host_id", host.Host.ID)
	}

	err = svc.updateHostSoftware(ctx, &device, host)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "updating Android host software")
	}

	svc.recordPubSubProcessed(ctx, host.Host.ID, messageID, eventTime)
	return nil
}

// largely based on refetch apps code from Apple MDM service methods
func (svc *Service) updateHostSoftware(ctx context.Context, device *androidmanagement.Device, host *fleet.AndroidHost) error {
	// Do nothing if no app reports returned
	if len(device.ApplicationReports) == 0 {
		return nil
	}
	truncateString := func(item any, length int) string {
		str, ok := item.(string)
		if !ok {
			return ""
		}
		runes := []rune(str)
		if len(runes) > length {
			return string(runes[:length])
		}
		return str
	}
	software := []fleet.Software{}
	for _, app := range device.ApplicationReports {
		if app.State != "INSTALLED" {
			continue
		}
		sw := fleet.Software{
			Name:          truncateString(app.DisplayName, fleet.SoftwareNameMaxLength),
			Version:       truncateString(app.VersionName, fleet.SoftwareVersionMaxLength),
			ApplicationID: ptr.String(truncateString(app.PackageName, fleet.SoftwareBundleIdentifierMaxLength)),
			Source:        "android_apps",
			Installed:     true,
		}
		software = append(software, sw)
	}

	_, err := svc.fleetDS.UpdateHostSoftware(ctx, host.Host.ID, software)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "updating Android host software")
	}
	return nil
}

func (svc *Service) handlePubSubEnrollment(ctx context.Context, token string, rawData []byte, messageID, publishTime string) error {
	err := svc.authenticatePubSub(ctx, token)
	if err != nil {
		return err
	}

	var device androidmanagement.Device
	err = json.Unmarshal(rawData, &device)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "unmarshal Android enrollment message")
	}

	eventTime := svc.pubSubEventTime(device.LastStatusReportTime, publishTime)

	// Some deployments may report work profile removal under ENROLLMENT notifications.
	// Detect DELETED here too and treat as unenrollment confirmation.
	isDeleted := strings.ToUpper(device.AppliedState) == string(android.DeviceStateDeleted)
	if !isDeleted {
		var alt struct {
			AppliedState string `json:"appliedState"`
			State        string `json:"state"`
		}
		_ = json.Unmarshal(rawData, &alt)
		if strings.ToUpper(alt.AppliedState) == string(android.DeviceStateDeleted) || strings.ToUpper(alt.State) == string(android.DeviceStateDeleted) {
			isDeleted = true
		}
	}

	// Validate up front so the DELETED branch below (getExistingHost/getComputerName)
	// cannot dereference a nil *HardwareInfo before enrollHost's own validateDevice runs.
	if err := svc.validatePubSubDevice(ctx, &device, isDeleted); err != nil {
		return err
	}

	if isDeleted {
		// Bypass re-enrollment and flip host to unenrolled.
		host, herr := svc.getExistingHost(ctx, &device)
		if herr != nil {
			return ctxerr.Wrap(ctx, herr, "get host for deleted android device (ENROLLMENT)")
		}
		if host != nil {
			// Drop duplicate/out-of-order deliveries before touching enrollment state.
			if skip, err := svc.isDuplicateOrStalePubSub(ctx, host.Host.ID, messageID, eventTime); err != nil {
				return err
			} else if skip {
				return nil
			}
			if err := svc.verifyDeviceDeleted(ctx, host, &device); err != nil {
				return err
			}

			// Capture BYO-ness BEFORE flipping host_mdm.enrolled, then clear host_mdm_actions for BYO
			// so the post-ack "Wiped" badge clears (BYO unenroll only wipes the work profile).
			if err := clearAndroidBYOWipeRef(ctx, svc.fleetDS, host.Host.ID); err != nil {
				return ctxerr.Wrap(ctx, err, "clear byo wipe-ref on DELETED state (ENROLLMENT)")
			}

			didUnenroll, err := svc.ds.SetAndroidHostUnenrolled(ctx, host.Host.ID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "set android host unenrolled on DELETED state (ENROLLMENT)")
			}

			// cancel any apps pending install for this host
			users, acts, err := svc.ds.MarkAllPendingVPPInstallsAsFailedForAndroidHost(ctx, host.Host.ID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "mark pending vpp installs as failed for deleted android host")
			}
			if len(users) != len(acts) {
				return ctxerr.New(ctx, "number of users and activities must match, this is a Fleet development bug")
			}
			for i, act := range acts {
				user := users[i]
				if err := svc.newActivity(ctx, user, act); err != nil {
					return ctxerr.Wrap(ctx, err, "create failed app install activity")
				}
			}

			svc.recordPubSubProcessed(ctx, host.Host.ID, messageID, eventTime)

			if !didUnenroll {
				// Already unenrolled (e.g. a DELETED delivered under STATUS_REPORT beat this one,
				// or a redelivery that messageId dedup did not catch). Skip the activity so the
				// feed does not gain a duplicate mdm_unenrolled row — same rule as the
				// STATUS_REPORT DELETED branch.
				return nil
			}

			var displayName, serial string
			if hosts, herr := svc.fleetDS.ListHostsLiteByIDs(ctx, []uint{host.Host.ID}); herr == nil && len(hosts) == 1 && hosts[0] != nil {
				displayName = hosts[0].DisplayName()
				serial = hosts[0].HardwareSerial
			}
			_ = svc.newActivity(ctx, nil, fleet.ActivityTypeMDMUnenrolled{
				HostID:           host.Host.ID,
				HostSerial:       serial,
				HostDisplayName:  displayName,
				InstalledFromDEP: false,
				Platform:         "android",
			})
		}
		return nil
	}

	// Drop duplicate ENROLLMENT deliveries before enrolling: a redelivered ENROLLMENT
	// for an existing host would otherwise re-queue the setup-experience job (duplicate
	// VPP installs and activities). A device brand-new to Fleet has no row to check
	// against yet; its state is recorded below so a redelivery is caught.
	// Force the primary so a redelivered ENROLLMENT sees a host that a prior delivery just
	// created (and thus its recorded dedup state), instead of missing it on a lagging replica
	// and re-queuing the setup experience.
	existing, herr := svc.getExistingHost(ctxdb.RequirePrimary(ctx, true), &device)
	if herr != nil {
		return ctxerr.Wrap(ctx, herr, "getting existing Android host for enrollment dedup")
	}
	if existing != nil {
		if skip, err := svc.isDuplicateOrStalePubSub(ctx, existing.Host.ID, messageID, eventTime); err != nil {
			return err
		} else if skip {
			return nil
		}
	}

	hostID, err := svc.enrollHost(ctx, &device)
	if err != nil {
		svc.logger.DebugContext(ctx, "Error enrolling Android host", "data", rawData)
		return ctxerr.Wrap(ctx, err, "enrolling Android host")
	}

	// Record dedup state using the ID enrollHost resolved, rather than re-reading the host
	// from the payload. A re-read can fail (replica lag, DB hiccup, a deploy returning 5xx)
	// *after* enrollment and the setup-experience job have already run — the delivery would
	// still be acked with no dedup state written, and the redelivery would re-queue the
	// setup experience. That is the exact failure this dedup exists to prevent.
	svc.recordPubSubProcessed(ctx, hostID, messageID, eventTime)
	return nil
}

// enrollHost enrolls (or re-enrolls) the device and returns the Fleet host ID of the
// resulting host. Returning the ID lets callers record follow-up state without a second
// lookup: a lookup that fails *after* enrollment has already run leaves the Pub/Sub
// delivery acked with that state unwritten, which is exactly the window a 5xx-inducing
// deploy or DB hiccup opens.
func (svc *Service) enrollHost(ctx context.Context, device *androidmanagement.Device) (uint, error) {
	err := svc.validateDevice(ctx, device)
	if err != nil {
		return 0, err
	}

	// Enqueue a job to send any necessary self-service software.
	// Like Martin said below, this should properly be part of a device lifecycle action.

	// Device may already be present in Fleet if device user removed the MDM profile and then re-enrolled
	host, err := svc.getExistingHost(ctx, device)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "getting existing Android host")
	}

	// TODO(mna): in the next iteration of Android work (as we're short on time
	// to make it in the release), we should refactor this to use the MDM
	// lifecycle and update the lifecycle to support Android, so that TurnOnMDM
	// inserts the host_mdm, and TurnOffMDM deletes it.

	if host != nil {
		svc.logger.DebugContext(ctx, "The enrolling Android host is already present in Fleet. Updating fleet if needed",
			"device.name", device.Name, "device.enterpriseSpecificId", device.HardwareInfo.EnterpriseSpecificId)
		if err := svc.verifyReenrollment(ctx, device); err != nil {
			return 0, err
		}
		teamID, idpUUID, err := svc.resolveTeamFromEnrollmentData(ctx, device.EnrollmentTokenData)
		if err != nil {
			return 0, err
		}
		host.TeamID = teamID

		if idpUUID != "" {
			previousAcctUUID, err := svc.ds.AssociateHostMDMIdPAccount(ctx, host.Host.UUID, idpUUID)
			if err != nil {
				return 0, ctxerr.Wrap(ctx, err, "updating IdP account on re-enrollment")
			}
			shared_mdm.LogHostIdPAccountLinkChange(ctx, svc.ds, svc.newActivity, svc.logger, host.Host.UUID, previousAcctUUID, idpUUID)
		}

		if err := svc.updateHost(ctx, device, host, true); err != nil {
			return 0, err
		}
		return host.Host.ID, nil
	}

	// Device is new to Fleet
	if err := svc.verifyNewHostDevice(ctx, device); err != nil {
		return 0, err
	}
	return svc.addNewHost(ctx, device)
}

func (svc *Service) getExistingHost(ctx context.Context, device *androidmanagement.Device) (*fleet.AndroidHost, error) {
	hostKey := getAndroidHostKey(device)
	host, err := svc.getHostIfPresent(ctx, hostKey)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting Android host if present")
	}
	return host, nil
}

// validatePubSubDevice validates a Pub/Sub device payload. A DELETED notice only
// needs hardwareInfo to find the host: AMAPI can send it without softwareInfo or
// memoryInfo (e.g. after a company-owned device is wiped), and rejecting it would
// leave the host enrolled until the device reconciler runs.
func (svc *Service) validatePubSubDevice(ctx context.Context, device *androidmanagement.Device, isDeleted bool) error {
	if isDeleted {
		return svc.validateDeviceHardwareInfo(ctx, device)
	}
	return svc.validateDevice(ctx, device)
}

// Validation errors are returned with HTTP 200 so Pub/Sub acks the delivery
// instead of retrying. The missing field is either a permanent payload shape
// issue or a policy setting (e.g. softwareInfoEnabled) — retrying the same
// message will not change either.
func (svc *Service) validateDeviceHardwareInfo(ctx context.Context, device *androidmanagement.Device) error {
	if device.HardwareInfo == nil {
		svc.logger.WarnContext(ctx, "Android device payload missing hardwareInfo",
			"device.name", device.Name,
			"device.appliedState", device.AppliedState,
			"device.state", device.State,
		)
		return fleet.NewInvalidArgumentError("device", fmt.Sprintf("missing hardware info for Android device %s", device.Name)).WithStatus(http.StatusOK)
	}
	return nil
}

func (svc *Service) validateDevice(ctx context.Context, device *androidmanagement.Device) error {
	if err := svc.validateDeviceHardwareInfo(ctx, device); err != nil {
		return err
	}
	if device.SoftwareInfo == nil {
		svc.logger.WarnContext(ctx, "Android device payload missing softwareInfo",
			"device.name", device.Name,
			"device.enterpriseSpecificId", device.HardwareInfo.EnterpriseSpecificId,
		)
		return fleet.NewInvalidArgumentError("device", fmt.Sprintf("missing software info for Android device %s. Are policy statusReportingSettings set correctly?", device.Name)).WithStatus(http.StatusOK)
	}
	if device.MemoryInfo == nil {
		svc.logger.WarnContext(ctx, "Android device payload missing memoryInfo",
			"device.name", device.Name,
			"device.enterpriseSpecificId", device.HardwareInfo.EnterpriseSpecificId,
		)
		return fleet.NewInvalidArgumentError("device", fmt.Sprintf("missing memory info for Android device %s", device.Name)).WithStatus(http.StatusOK)
	}
	return nil
}

func (svc *Service) updateHost(ctx context.Context, device *androidmanagement.Device, host *fleet.AndroidHost, fromEnroll bool) error {
	err := svc.validateDevice(ctx, device)
	if err != nil {
		return err
	}

	if fromEnroll {
		// Clear the state the re-enrolled device no longer has (dynamic labels, pending
		// commands and software installs) before anything below writes this enrollment's
		// data, so the reset cannot undo the writes below and cannot fail installs after
		// verifyDeviceSoftware has just verified them.
		appCfg, err := svc.ds.AppConfig(ctx)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get app config for android reenroll reset")
		}
		users, acts, err := svc.ds.AndroidResetOnReenrollment(ctx, host.Host.ID, host.Host.UUID,
			appCfg.ActivityExpirySettings.PreserveHostActivitiesOnReenrollment)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "reset state on android reenroll")
		}
		if len(users) != len(acts) {
			return ctxerr.New(ctx, "number of users and activities must match, this is a Fleet development bug")
		}
		for i, act := range acts {
			if err := svc.newActivity(ctx, users[i], act); err != nil {
				return ctxerr.Wrap(ctx, err, "create failed app install activity on android reenroll")
			}
		}
	}

	if device.AppliedPolicyName != "" {
		policy, err := svc.getPolicyID(ctx, device)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "getting Android policy ID")
		}
		policySyncTime, err := time.Parse(time.RFC3339, device.LastPolicySyncTime)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "parsing Android policy sync time")
		}
		host.Device.AppliedPolicyID = policy
		if device.AppliedPolicyVersion != 0 {
			host.Device.AppliedPolicyVersion = &device.AppliedPolicyVersion
		}
		host.Device.LastPolicySyncTime = ptr.Time(policySyncTime)
		// Profiles are only ever delivered in the host-specific policy. The applied version
		// of any other policy (e.g. the default one a device enrolls with) says nothing
		// about them.
		if policy != nil && *policy == host.UUID {
			svc.verifyDevicePolicy(ctx, host.UUID, device)
			err = svc.fleetDS.SetHostAndroidSoftwareInstallsVerified(ctx, host.Host.ID, device.AppliedPolicyVersion)
			if err != nil {
				svc.logger.ErrorContext(ctx, "failed to verify android software installs", "host_uuid", host.UUID, "err", err)
			}
		}
		svc.verifyDeviceSoftware(ctx, host.Host, device, fromEnroll)
	} else if fromEnroll {
		// Re-enrollment of a previously-enrolled host: the freshly-enrolled device has not applied any policy yet.
		// Clear stale data so that the host-specific policy is applied correctly.
		host.Device.AppliedPolicyID = nil
		host.Device.AppliedPolicyVersion = nil
		host.Device.LastPolicySyncTime = nil
	}

	deviceID, err := svc.getDeviceID(ctx, device)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "getting device ID")
	}
	host.Device.DeviceID = deviceID

	computerName, err := getComputerName(ctx, svc.fleetDS, device, &host.Host.ID, host.Host.UUID, "")
	if err != nil {
		return ctxerr.Wrap(ctx, err, "getting computer name for host")
	}
	host.Host.ComputerName = computerName
	host.Host.Hostname = computerName
	host.Host.Platform = "android"
	host.Host.OSVersion = androidHostOSVersion(device.SoftwareInfo)
	host.Host.Build = device.SoftwareInfo.AndroidBuildNumber
	host.Host.Memory = device.MemoryInfo.TotalRam

	// A payload without a measurement calculates as "not supported" (-1). UpdateAndroidHost
	// keeps the host's last real measurement instead of writing that over it.
	host.Host.GigsTotalDiskSpace, host.Host.GigsDiskSpaceAvailable, host.Host.PercentDiskSpaceAvailable = svc.calculateAndroidStorageMetrics(ctx, device, true)

	host.Host.HardwareSerial = device.HardwareInfo.SerialNumber
	host.Host.CPUType = device.HardwareInfo.Hardware
	host.Host.HardwareModel = getHardwareModel(device)
	host.Host.HardwareVendor = device.HardwareInfo.Brand
	// Android hosts do not support dynamic labels so we should keep their labelUpdatedAt updated at every
	// checkin to match platforms that do and make label logic simpler
	host.LabelUpdatedAt = time.Now()
	if device.LastStatusReportTime != "" {
		lastStatusReportTime, err := time.Parse(time.RFC3339, device.LastStatusReportTime)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "parsing Android last status report time")
		}
		host.DetailUpdatedAt = lastStatusReportTime
	}

	setAndroidHostUUID(host, device)
	companyOwned := device.Ownership == DeviceOwnershipCompanyOwned

	err = svc.ds.UpdateAndroidHost(ctx, host, fromEnroll, companyOwned)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "enrolling Android host")
	}

	if err := svc.ds.SetOrUpdateHostMDMAndroidDeviceVitals(ctx, host.Host.UUID, androidDeviceVitals(device)); err != nil {
		return ctxerr.Wrap(ctx, err, "updating Android host vitals")
	}

	if fromEnroll {
		if err := svc.fleetDS.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(host.TeamID, []uint{host.Host.ID})); err != nil {
			return ctxerr.Wrap(ctx, err, "setting team for re-enrolled Android host")
		}
		if err := svc.ds.UpdateTeamIDOnAndroidDevices(ctx, []string{host.Host.UUID}, host.TeamID); err != nil {
			return ctxerr.Wrap(ctx, err, "syncing android_devices team_id for re-enrolled Android host")
		}
	}

	// Populate the operating_systems table so the host can be filtered via
	// `GET /api/v1/fleet/hosts?os_name=Android&os_version=<version>` and show
	// up in the /os_versions aggregation alongside other platforms.
	if err := svc.updateHostOperatingSystem(ctx, host.Host.ID, device); err != nil {
		return err
	}

	if fromEnroll {
		// Drop stale host_mdm_actions from a previous enrollment cycle so the re-enrolled device starts in "unlocked" device status with
		// no Lock/Wipe/Clear-passcode pending or Wiped badges.
		if err := svc.fleetDS.ClearHostMDMActions(ctx, host.Host.ID); err != nil {
			svc.logger.ErrorContext(ctx, "failed to clear host_mdm_actions on android re-enrollment", "host_id", host.Host.ID, "err", err)
			return ctxerr.Wrap(ctx, err, "clear host_mdm_actions on android re-enrollment")
		}
		// Delete any existing certificate template records for this host. The device has
		// lost all certificates on re-enrollment (work profile removed and re-installed, or
		// unenrolled/re-enrolled). This also clears stale rows from a previous team if the
		// host is re-enrolling into a different team via a new enroll secret.
		if err := svc.fleetDS.DeleteAllHostCertificateTemplates(ctx, host.Host.UUID); err != nil {
			svc.logger.ErrorContext(ctx, "failed to delete existing certificate templates for re-enrolled host", "host_uuid", host.Host.UUID, "err", err)
			return ctxerr.Wrap(ctx, err, "deleting existing certificate templates for re-enrolled host")
		}
		// Create pending certificate templates for this re-enrolled host.
		// Use teamID = 0 for hosts with no team (certificate_templates uses team_id = 0 for "no team").
		teamID := uint(0)
		if host.Host.TeamID != nil {
			teamID = *host.Host.TeamID
		}
		if _, err := svc.fleetDS.CreatePendingCertificateTemplatesForNewHost(ctx, host.Host.UUID, teamID); err != nil {
			svc.logger.ErrorContext(ctx, "failed to create pending certificate templates for re-enrolled host", "host_uuid", host.Host.UUID, "err", err)
			return ctxerr.Wrap(ctx, err, "creating pending certificate templates for re-enrolled host")
		}

		enterprise, err := svc.ds.GetEnterprise(ctx)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get android enterprise")
		}

		svc.clearReusedHostPolicyApps(ctx, enterprise.Name(), host.Host.ID, host.Host.UUID, host.Device.AppliedPolicyID)

		err = worker.QueueRunAndroidSetupExperience(ctx, svc.fleetDS, svc.logger,
			host.Host.UUID, host.Host.TeamID, enterprise.Name())
		if err != nil {
			return ctxerr.Wrap(ctx, err, "enqueuing run android setup experience for host job")
		}
	}

	// Enrollment activities are intentionally not emitted for Android at this time.
	return nil
}

// clearReusedHostPolicyApps empties the app list of the host-specific policy of a device that
// isn't on it yet. A re-enrolled host reuses that policy, which still lists the apps of its
// previous enrollment, and the profile reconciler may move the device to it before the setup
// experience replaces them. On failure the setup experience still replaces them before it
// moves the device, so this only logs.
func (svc *Service) clearReusedHostPolicyApps(ctx context.Context, enterpriseName string, hostID uint, hostUUID string, appliedPolicyID *string) {
	if appliedPolicyID != nil && !android.IsDefaultPolicyID(*appliedPolicyID) {
		return
	}
	// Don't hold the Pub/Sub push on quota errors, this is best-effort.
	_, err := svc.SetAppsForAndroidPolicy(androidmgmt.WithoutRetry(ctx), enterpriseName, nil, map[string]string{hostUUID: hostUUID})
	if err != nil {
		svc.logger.WarnContext(ctx, "failed to clear the apps of the android host policy on enrollment", "host_uuid", hostUUID, "err", err)
		return
	}
	// Delete the host's install rows too, because the policy no longer has those apps. Otherwise, if the Android
	// app reconciler checks the host before setup experience runs, it would see the apps as sent and send nothing.
	err = svc.fleetDS.ReplaceHostAndroidSoftwareInstalls(ctx, hostID, nil)
	if err != nil {
		svc.logger.WarnContext(ctx, "failed to delete the android software installs of the previous enrollment", "host_uuid", hostUUID, "err", err)
	}
}

// androidDeviceVitals extracts the host vitals that live in
// host_mdm_android_device_vitals from an AMAPI device.
//
// Every section of the device is optional: AMAPI omits deviceSettings and
// securityPosture unless the applied policy enables the matching status
// reporting setting, omits networkInfo.telephonyInfos for anything but a
// fully managed device, and omits softwareInfo fields the device's Android
// version doesn't report. A section that's absent yields nil columns rather
// than zero values, so "not reported" stays distinguishable from "reported as
// false/empty".
func androidDeviceVitals(device *androidmanagement.Device) fleet.MDMAndroidDeviceVitals {
	var vitals fleet.MDMAndroidDeviceVitals

	// api_level is a bigint, matching AMAPI's int64, so any value it reports
	// stores as-is; 0 just means it wasn't reported.
	if device.ApiLevel > 0 {
		vitals.APILevel = new(device.ApiLevel)
	}

	if ds := device.DeviceSettings; ds != nil {
		vitals.AdbEnabled = new(ds.AdbEnabled)
		vitals.PasscodeProtected = new(ds.IsDeviceSecure)
		vitals.PlayProtectEnabled = new(ds.VerifyAppsEnabled)
		vitals.EncryptionType = optionalVital(reportedEnum(ds.EncryptionStatus))
	}

	if hw := device.HardwareInfo; hw != nil {
		vitals.Manufacturer = optionalVital(hw.Manufacturer)
	}

	if sw := device.SoftwareInfo; sw != nil {
		vitals.SecurityUpdateVersion = optionalVital(sw.SecurityPatchLevel)
		vitals.DeviceKernelVersion = optionalVital(sw.DeviceKernelVersion)
		vitals.BootloaderVersion = optionalVital(sw.BootloaderVersion)
		if sw.SystemUpdateInfo != nil {
			vitals.SystemUpdateStatus = optionalVital(reportedEnum(sw.SystemUpdateInfo.UpdateStatus))
		}
	}

	if sp := device.SecurityPosture; sp != nil {
		vitals.SecurityPosture = optionalVital(reportedEnum(sp.DevicePosture))
		for _, detail := range sp.PostureDetails {
			if detail == nil {
				continue
			}
			// Only the default message of each piece of advice is kept: Fleet
			// has no device locale to pick a localized variant with.
			var advice []string
			for _, msg := range detail.Advice {
				if msg != nil && msg.DefaultMessage != "" {
					advice = append(advice, msg.DefaultMessage)
				}
			}
			risk := reportedEnum(detail.SecurityRisk)
			if risk == "" && len(advice) == 0 {
				continue
			}
			vitals.SecurityPostureDetails = append(vitals.SecurityPostureDetails, fleet.MDMAndroidPostureDetail{
				SecurityRisk: risk,
				Advice:       advice,
			})
		}
	}

	// AMAPI only reports telephonyInfos, imei and meid for fully managed
	// devices. Fleet drops them as well on an explicitly personally-owned
	// device, which also clears identifiers left over from a company-owned
	// enrollment if the device comes back as personally owned.
	//
	// Ownership that is absent or OWNERSHIP_UNSPECIFIED is deliberately NOT
	// treated as personally owned: AMAPI omits the field on some status
	// reports, and since this write is a full overwrite, doing so would erase
	// the numbers captured at enrollment on the next report. What the API
	// returns is gated on Fleet's own enrollment record instead, in
	// getHostDetails.
	if ni := device.NetworkInfo; ni != nil && device.Ownership != DeviceOwnershipPersonallyOwned {
		// A device reports imei or meid depending on its radio, not both.
		vitals.IMEI = optionalVital(ni.Imei)
		vitals.MEID = optionalVital(ni.Meid)

		for _, info := range ni.TelephonyInfos {
			if info == nil {
				continue
			}
			vitals.TelephonyInfos = append(vitals.TelephonyInfos, fleet.MDMAndroidTelephonyInfo{
				PhoneNumber:     truncateVital(info.PhoneNumber),
				CarrierName:     truncateVital(info.CarrierName),
				ICCID:           truncateVital(info.IccId),
				ActivationState: reportedEnum(info.ActivationState),
				ConfigMode:      reportedEnum(info.ConfigMode),
			})
		}
	}

	return vitals
}

// optionalVital returns nil for the empty string, so that a value AMAPI didn't
// report is stored as NULL rather than "", and truncates anything longer than
// the column. The values come from the device, so an oversized one would
// otherwise fail the whole status report under MySQL strict mode and leave the
// host stuck retrying.
func optionalVital(s string) *string {
	if s == "" {
		return nil
	}
	return new(truncateVital(s))
}

// truncateVital truncates by runes, not bytes: the columns are
// varchar(MDMAndroidDeviceVitalMaxLength), which MySQL counts in characters,
// and slicing a multi-byte string by bytes can cut mid-rune and produce
// invalid UTF-8 that a utf8mb4 column rejects.
func truncateVital(s string) string {
	runes := []rune(s)
	if len(runes) > fleet.MDMAndroidDeviceVitalMaxLength {
		return string(runes[:fleet.MDMAndroidDeviceVitalMaxLength])
	}
	return s
}

// reportedEnum blanks out AMAPI's *_UNSPECIFIED sentinels, which mean "no data
// for this field" rather than naming a state. They're common — every physical
// SIM reports ACTIVATION_STATE_UNSPECIFIED, for instance — so storing them
// would ship placeholder values the API consumer has to know to ignore.
func reportedEnum(s string) string {
	// UPDATE_STATUS_UNKNOWN is the system-update enum's "no data" member
	// (reported when the device's API level is below 26, or Android Device
	// Policy is outdated); it carries no _UNSPECIFIED suffix but means the
	// same thing.
	if s == "UPDATE_STATUS_UNKNOWN" || strings.HasSuffix(s, "_UNSPECIFIED") {
		return ""
	}
	return s
}

// androidOSVersion folds the Android version with the security patch level when
// present, e.g. "16 (2026-05-01)", falling back to the bare version ("16") when
// the device does not report a patch level (older devices may not). The major
// version + security patch level pair is the vulnerability-relevant granularity
// for Android (AMAPI exposes no "minor" version).
func androidOSVersion(sw *androidmanagement.SoftwareInfo) string {
	if sw == nil {
		return ""
	}
	if sw.AndroidVersion == "" || sw.SecurityPatchLevel == "" {
		return sw.AndroidVersion
	}
	return fmt.Sprintf("%s (%s)", sw.AndroidVersion, sw.SecurityPatchLevel)
}

// androidHostOSVersion returns the value stored in hosts.os_version, e.g.
// "Android 16 (2026-05-01)". All SoftwareInfo fields are optional per the
// Android Management API, so a device may report no version at all; in that
// case we store "Android" without a dangling space or patch level.
func androidHostOSVersion(sw *androidmanagement.SoftwareInfo) string {
	version := androidOSVersion(sw)
	if version == "" {
		return "Android"
	}
	return "Android " + version
}

// updateHostOperatingSystem upserts the host's OS into the operating_systems
// and host_operating_system tables. Without this, Android hosts cannot be
// filtered via the os_name/os_version host list parameters and do not appear
// in the /os_versions aggregation.
func (svc *Service) updateHostOperatingSystem(ctx context.Context, hostID uint, device *androidmanagement.Device) error {
	if device.SoftwareInfo == nil || device.SoftwareInfo.AndroidVersion == "" {
		return nil
	}
	if err := svc.fleetDS.UpdateHostOperatingSystem(ctx, hostID, fleet.OperatingSystem{
		Name:     "Android",
		Version:  androidOSVersion(device.SoftwareInfo),
		Platform: "android",
	}); err != nil {
		return ctxerr.Wrap(ctx, err, "update Android host operating system")
	}
	return nil
}

func getAndroidHostKey(device *androidmanagement.Device) string {
	if device.HardwareInfo.EnterpriseSpecificId != "" {
		return device.HardwareInfo.EnterpriseSpecificId
	}
	// Fallback to a generated UUID based on device serial and manufacturer. This will happen on
	// devices enrolled with work profiles prior to Android 12 or company-owned devices, both of
	// which report serials. Both enterpriseSpecificId and our generated UUID are stable across
	// unenroll/re-enroll cycles for the same device + Android Enterprise, though if a new enterprise
	// is created the EnterpriseSpecificID will change
	generatedUUIDInput := fmt.Sprintf("%s:%s", device.HardwareInfo.Brand, device.HardwareInfo.SerialNumber)
	hashedUUIDBytes := sha256.Sum256([]byte(generatedUUIDInput))
	generatedUUID := hex.EncodeToString(hashedUUIDBytes[:])
	return generatedUUID
}

func setAndroidHostUUID(host *fleet.AndroidHost, device *androidmanagement.Device) {
	uuidKey := getAndroidHostKey(device)
	host.SetNodeKey(uuidKey)
	host.Host.UUID = uuidKey
	host.Device.EnterpriseSpecificID = ptr.String(uuidKey)
}

// addNewHost inserts a host that is new to Fleet and returns its Fleet host ID.
func (svc *Service) addNewHost(ctx context.Context, device *androidmanagement.Device) (uint, error) {
	// Validate before dereferencing device.SoftwareInfo/MemoryInfo/HardwareInfo
	// below. enrollHost already validates before dispatching here, but this keeps
	// addNewHost self-contained so it cannot panic if called from another path,
	// matching updateHost.
	if err := svc.validateDevice(ctx, device); err != nil {
		return 0, err
	}

	teamID, idpUUID, err := svc.resolveTeamFromEnrollmentData(ctx, device.EnrollmentTokenData)
	if err != nil {
		return 0, err
	}

	deviceID, err := svc.getDeviceID(ctx, device)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "getting device ID")
	}

	gigsTotalDiskSpace, gigsDiskSpaceAvailable, percentDiskSpaceAvailable := svc.calculateAndroidStorageMetrics(ctx, device, false)

	computerName, err := getComputerName(ctx, svc.fleetDS, device, nil, "", idpUUID)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "getting computer name for new host")
	}

	host := &fleet.AndroidHost{
		Host: &fleet.Host{
			TeamID:                    teamID,
			ComputerName:              computerName,
			Hostname:                  computerName,
			Platform:                  "android",
			OSVersion:                 androidHostOSVersion(device.SoftwareInfo),
			Build:                     device.SoftwareInfo.AndroidBuildNumber,
			Memory:                    device.MemoryInfo.TotalRam,
			GigsTotalDiskSpace:        gigsTotalDiskSpace,
			GigsDiskSpaceAvailable:    gigsDiskSpaceAvailable,
			PercentDiskSpaceAvailable: percentDiskSpaceAvailable,
			HardwareSerial:            device.HardwareInfo.SerialNumber,
			CPUType:                   device.HardwareInfo.Hardware,
			HardwareModel:             getHardwareModel(device),
			HardwareVendor:            device.HardwareInfo.Brand,
			LabelUpdatedAt:            time.Now(),
			DetailUpdatedAt:           time.Time{},
		},
		Device: &android.Device{
			DeviceID: deviceID,
		},
	}
	setAndroidHostUUID(host, device)
	if device.AppliedPolicyName != "" {
		policy, err := svc.getPolicyID(ctx, device)
		if err != nil {
			return 0, ctxerr.Wrap(ctx, err, "getting Android policy ID")
		}
		policySyncTime, err := time.Parse(time.RFC3339, device.LastPolicySyncTime)
		if err != nil {
			return 0, ctxerr.Wrap(ctx, err, "parsing Android policy sync time")
		}
		host.Device.AppliedPolicyID = policy
		if device.AppliedPolicyVersion != 0 {
			host.Device.AppliedPolicyVersion = &device.AppliedPolicyVersion
		}
		host.Device.LastPolicySyncTime = ptr.Time(policySyncTime)
	}
	companyOwned := device.Ownership == DeviceOwnershipCompanyOwned

	fleetHost, err := svc.ds.NewAndroidHost(ctx, host, companyOwned)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "enrolling Android host")
	}

	vitals := androidDeviceVitals(device)
	if err := svc.ds.SetOrUpdateHostMDMAndroidDeviceVitals(ctx, fleetHost.Host.UUID, vitals); err != nil {
		return 0, ctxerr.Wrap(ctx, err, "setting Android host vitals")
	}

	// Populate the operating_systems table so the host can be filtered via
	// `GET /api/v1/fleet/hosts?os_name=Android&os_version=<version>` and show
	// up in the /os_versions aggregation alongside other platforms.
	if err := svc.updateHostOperatingSystem(ctx, fleetHost.Host.ID, device); err != nil {
		return 0, err
	}

	if idpUUID != "" {
		svc.logger.InfoContext(ctx, "associating android host with idp account", "host_uuid", host.UUID, "idp_uuid", idpUUID)
		previousAcctUUID, err := svc.ds.AssociateHostMDMIdPAccount(ctx, host.UUID, idpUUID)
		if err != nil {
			return 0, ctxerr.Wrap(ctx, err, "associating host with idp account")
		}
		shared_mdm.LogHostIdPAccountLinkChange(ctx, svc.ds, svc.newActivity, svc.logger, host.UUID, previousAcctUUID, idpUUID)
		if err := svc.fleetDS.MaybeAssociateHostWithScimUser(ctx, fleetHost.Host.ID); err != nil {
			return 0, ctxerr.Wrap(ctx, err, "associating android host with scim user")
		}
	}

	// Create pending certificate templates for this newly enrolled host.
	// Use certTeamID = 0 for hosts with no team (certificate_templates uses team_id = 0 for "no team").
	certTeamID := uint(0)
	if teamID != nil {
		certTeamID = *teamID
	}
	if _, err := svc.fleetDS.CreatePendingCertificateTemplatesForNewHost(ctx, fleetHost.Host.UUID, certTeamID); err != nil {
		svc.logger.ErrorContext(ctx, "failed to create pending certificate templates for new host", "host_uuid", fleetHost.Host.UUID, "err", err)
		return 0, ctxerr.Wrap(ctx, err, "creating pending certificate templates for new host")
	}

	enterprise, err := svc.ds.GetEnterprise(ctx)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "get android enterprise")
	}

	svc.clearReusedHostPolicyApps(ctx, enterprise.Name(), fleetHost.Host.ID, fleetHost.Host.UUID, host.Device.AppliedPolicyID)

	err = worker.QueueRunAndroidSetupExperience(ctx, svc.fleetDS, svc.logger,
		fleetHost.Host.UUID, fleetHost.Host.TeamID, enterprise.Name())
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "enqueuing run android setup experience for host job")
	}

	return fleetHost.Host.ID, nil
}

func getHardwareModel(device *androidmanagement.Device) string {
	return cases.Title(language.English, cases.Compact).String(device.HardwareInfo.Brand) + " " + device.HardwareInfo.Model
}

// Priority: SCIM full name (via GetEndUsers) → IdP fullname (mdm_idp_accounts) → hardware model.
// For existing hosts pass hostID + hostUUID
// For new hosts (not yet inserted) pass hostID=nil and enrollmentIdpUUID from the enrollment token.
func getComputerName(ctx context.Context, ds fleet.Datastore, device *androidmanagement.Device, hostID *uint, hostUUID, enrollmentIdpUUID string) (string, error) {
	hardwareModel := getHardwareModel(device)

	var endUsers []fleet.HostEndUser
	if hostID != nil {
		var err error
		endUsers, err = fleet.GetEndUsers(ctx, ds, *hostID)
		if err != nil {
			return "", ctxerr.Wrap(ctx, err, "getting end users")
		}
	}

	if len(endUsers) > 0 && endUsers[0].IdpFullName != "" {
		return endUsers[0].IdpFullName + "'s " + hardwareModel, nil
	}

	var idpAcct *fleet.MDMIdPAccount
	var err error
	switch {
	case hostUUID != "":
		idpAcct, err = ds.GetMDMIdPAccountByHostUUID(ctx, hostUUID)
	case enrollmentIdpUUID != "":
		idpAcct, err = ds.GetMDMIdPAccountByUUID(ctx, enrollmentIdpUUID)
	}
	if err != nil && !fleet.IsNotFound(err) {
		return "", ctxerr.Wrap(ctx, err, "getting IdP account")
	}

	if idpAcct != nil {
		if name := strings.TrimSpace(idpAcct.Fullname); name != "" {
			return name + "'s " + hardwareModel, nil
		}
	}

	return hardwareModel, nil
}

func (svc *Service) getHostIfPresent(ctx context.Context, enterpriseSpecificID string) (*fleet.AndroidHost, error) {
	host, err := svc.ds.AndroidHostLite(ctx, enterpriseSpecificID)
	switch {
	case fleet.IsNotFound(err):
		return nil, nil
	case err != nil:
		return nil, ctxerr.Wrap(ctx, err, "getting Android host")
	}
	return host, nil
}

func (svc *Service) getDeviceID(ctx context.Context, device *androidmanagement.Device) (string, error) {
	nameParts := strings.Split(device.Name, "/")
	if len(nameParts) != 4 {
		return "", ctxerr.Errorf(ctx, "invalid Android device name: %s", device.Name)
	}
	deviceID := nameParts[3]
	return deviceID, nil
}

func (svc *Service) getPolicyID(ctx context.Context, device *androidmanagement.Device) (*string, error) {
	nameParts := strings.Split(device.AppliedPolicyName, "/")
	if len(nameParts) != 4 {
		return nil, ctxerr.Errorf(ctx, "invalid Android policy name: %s", device.AppliedPolicyName)
	}
	if len(nameParts[3]) == 0 {
		svc.logger.ErrorContext(ctx, "Empty Android policy ID", "device.name", device.Name,
			"device.enterpriseSpecificID", device.HardwareInfo.EnterpriseSpecificId, "device.AppliedPolicyName",
			device.AppliedPolicyName)
		return nil, nil
	}
	return ptr.String(nameParts[3]), nil
}

func (svc *Service) verifyDevicePolicy(ctx context.Context, hostUUID string, device *androidmanagement.Device) {
	appliedPolicyVersion := device.AppliedPolicyVersion

	svc.logger.DebugContext(ctx, "Verifying Android device policy", "host_uuid", hostUUID, "applied_policy_version", appliedPolicyVersion,
		"non_compliance_count", len(device.NonComplianceDetails))

	// Get all host_mdm_android_profiles that are pending or failed due to non compliance reasons,
	// and included_in_policy_version <= device.AppliedPolicyVersion. That way we can either fully
	// verify the profile, or mark as failed if the field it tries to set is not compliant.

	// Get all profiles that are pending or failed install
	pendingInstallProfiles, err := svc.ds.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersion(ctx, hostUUID, appliedPolicyVersion)
	if err != nil {
		svc.logger.ErrorContext(ctx, "error getting pending profiles", "err", err)
		return
	}

	svc.logger.DebugContext(ctx, "pending install profiles for verification", "host_uuid", hostUUID,
		"pending_count", len(pendingInstallProfiles), "applied_policy_version", appliedPolicyVersion)

	switch {
	case len(pendingInstallProfiles) == 0:
		// Nothing to verify. Non-compliance can still be reported for settings that are not
		// profiles, such as apps added by certificate delivery or app installs.
	case len(device.NonComplianceDetails) == 0:
		// If nonComplianceDetails is empty, verify all profiles that are pending or failed install, and remove the pending remove ones.
		var verifiedProfiles []*fleet.MDMAndroidProfilePayload
		for _, profile := range pendingInstallProfiles {
			verifiedProfiles = append(verifiedProfiles, &fleet.MDMAndroidProfilePayload{
				HostUUID:      profile.HostUUID,
				Status:        &fleet.MDMDeliveryVerified,
				OperationType: profile.OperationType,
				ProfileUUID:   profile.ProfileUUID,
				// The profile is verified, so any detail recorded by an earlier
				// failed report is stale and must not be carried over.
				Detail:                  "",
				ProfileName:             profile.ProfileName,
				PolicyRequestUUID:       profile.PolicyRequestUUID,
				DeviceRequestUUID:       profile.DeviceRequestUUID,
				RequestFailCount:        profile.RequestFailCount,
				IncludedInPolicyVersion: profile.IncludedInPolicyVersion,
				Checksum:                profile.Checksum,
			})
		}

		err = svc.ds.BulkUpsertMDMAndroidHostProfiles(ctx, verifiedProfiles)
		if err != nil {
			svc.logger.ErrorContext(ctx, "error verifying pending install profiles", "err", err)
		}

	default:
		// Find the policy request UUID from the most recent profile PATCH
		// that the device has applied. We use <= instead of == because
		// non-profile PATCHes (e.g. cert delivery, app installs) can bump
		// the device's applied version without re-sending profiles.
		var policyRequestUUID string
		var maxVersion int64
		for _, profile := range pendingInstallProfiles {
			if profile.PolicyRequestUUID != nil && profile.IncludedInPolicyVersion != nil {
				v := int64(*profile.IncludedInPolicyVersion)
				if v <= device.AppliedPolicyVersion && v > maxVersion {
					maxVersion = v
					policyRequestUUID = *profile.PolicyRequestUUID
				}
			}
		}

		if policyRequestUUID == "" {
			var nilPolicyReqCount, nilVersionCount int
			for _, p := range pendingInstallProfiles {
				if p.PolicyRequestUUID == nil {
					nilPolicyReqCount++
				}
				if p.IncludedInPolicyVersion == nil {
					nilVersionCount++
				}
			}
			svc.logger.WarnContext(ctx, "no matching policy request UUID found for non-compliance verification",
				"host_uuid", hostUUID, "applied_policy_version", appliedPolicyVersion,
				"pending_profiles", len(pendingInstallProfiles),
				"nil_policy_request_uuid", nilPolicyReqCount, "nil_included_in_policy_version", nilVersionCount,
				"non_compliance_count", len(device.NonComplianceDetails))
			break
		}

		// Iterate over all policy request uuids, fetch them and unmarshal the payload into the type.
		// Then re-use the map above, so we can iterate over it again, but now the payload is already unmarshalled.
		policyRequest, err := svc.ds.GetAndroidPolicyRequestByUUID(ctx, policyRequestUUID)
		if err != nil && !fleet.IsNotFound(err) {
			svc.logger.ErrorContext(ctx, "error getting policy request", "err", err, "policy_request_uuid", policyRequestUUID, "host_uuid", hostUUID)
			return
		}

		if fleet.IsNotFound(err) {
			svc.logger.ErrorContext(ctx, "policy request not found", "policy_request_uuid", policyRequestUUID, "host_uuid", hostUUID)
			return
		}

		var policyRequestPayload fleet.AndroidPolicyRequestPayload
		err = json.Unmarshal(policyRequest.Payload, &policyRequestPayload)
		if err != nil {
			svc.logger.ErrorContext(ctx, "error unmarshalling policy request payload", "err", err, "policy_request_uuid", policyRequestUUID, "host_uuid", hostUUID)
			return
		}

		// Go over nonComplianceDetails, lookup the setting name, and get the corresponding profile based on the policyRequestPayload metadata settings origin.
		// Update the status of the profiles to failed, and add the correct detail error message.
		failedProfileUUIDsWithNonCompliances := make(map[string][]*androidmanagement.NonComplianceDetail)
		for _, nonCompliance := range device.NonComplianceDetails {
			profileUUIDToMarkAsFailed := policyRequestPayload.Metadata.SettingsOrigin[nonCompliance.SettingName]
			if _, ok := failedProfileUUIDsWithNonCompliances[profileUUIDToMarkAsFailed]; !ok {
				failedProfileUUIDsWithNonCompliances[profileUUIDToMarkAsFailed] = []*androidmanagement.NonComplianceDetail{}
			}

			failedProfileUUIDsWithNonCompliances[profileUUIDToMarkAsFailed] = append(failedProfileUUIDsWithNonCompliances[profileUUIDToMarkAsFailed], nonCompliance)
		}

		var profiles []*fleet.MDMAndroidProfilePayload
		for _, profile := range pendingInstallProfiles {
			status := &fleet.MDMDeliveryVerified
			// A verified profile has no detail; only a profile that is still
			// non-compliant carries an error message. Defaulting to the stored
			// detail would leave a stale failure message on a profile that has
			// since become compliant.
			detail := ""
			canReverify := false

			if nonCompliance, ok := failedProfileUUIDsWithNonCompliances[profile.ProfileUUID]; ok {
				status = &fleet.MDMDeliveryFailed
				detail = buildNonComplianceErrorMessage(nonCompliance)
				// profiles that failed due to non compliance reasons can be reverified on status reports
				canReverify = true
			}

			profiles = append(profiles, &fleet.MDMAndroidProfilePayload{
				HostUUID:                profile.HostUUID,
				Status:                  status,
				ProfileUUID:             profile.ProfileUUID,
				OperationType:           profile.OperationType,
				DeviceRequestUUID:       profile.DeviceRequestUUID,
				RequestFailCount:        profile.RequestFailCount,
				IncludedInPolicyVersion: profile.IncludedInPolicyVersion,
				Checksum:                profile.Checksum,
				ProfileName:             profile.ProfileName,
				PolicyRequestUUID:       profile.PolicyRequestUUID,
				Detail:                  detail,
				CanReverify:             canReverify,
			})
		}

		err = svc.ds.BulkUpsertMDMAndroidHostProfiles(ctx, profiles)
		if err != nil {
			svc.logger.ErrorContext(ctx, "error upserting android profiles", "err", err, "host_uuid", hostUUID)
			return
		}
	}

	// Bulk delete any pending or failed remove profiles.
	err = svc.ds.BulkDeleteMDMAndroidHostProfiles(ctx, hostUUID, appliedPolicyVersion)
	if err != nil {
		svc.logger.ErrorContext(ctx, "error deleting pending or failed remove profiles", "err", err, "host_uuid", hostUUID)
	}
}

func (svc *Service) verifyDeviceSoftware(ctx context.Context, host *fleet.Host, device *androidmanagement.Device, fromEnroll bool) {
	appliedPolicyVersion := device.AppliedPolicyVersion
	hostUUID := host.UUID

	svc.logger.DebugContext(ctx, "Verifying Android device software", "host_uuid", hostUUID, "applied_policy_version", appliedPolicyVersion)

	// Get all host_vpp_software_installs that are pending, and set in a policy version <= device.AppliedPolicyVersion.
	// That way we can either fully verify the app install, or mark as failed if the app is not compliant.

	pendingInstallApps, err := svc.ds.ListHostMDMAndroidVPPAppsPendingInstallWithVersion(ctx, hostUUID, appliedPolicyVersion)
	if err != nil {
		svc.logger.ErrorContext(ctx, "error getting pending vpp installs", "err", err)
		return
	}
	// A failure is not final: the device can report an app installed after Fleet gave up
	// on it, e.g. when it was offline past the install timeout or the report listing the
	// app arrived after the one that failed it. Not on enrollment though, as the host's
	// enrollment time isn't updated yet, so the installs that re-enrolling just failed would
	// count as current.
	installedPackages := make(map[string]bool, len(device.ApplicationReports))
	for _, appReport := range device.ApplicationReports {
		if appReport.State == "INSTALLED" {
			installedPackages[appReport.PackageName] = true
		}
	}
	var failedInstallApps []*fleet.HostAndroidVPPSoftwareInstall
	if !fromEnroll && len(installedPackages) > 0 {
		failedInstallApps, err = svc.listFailedInstallsReportedInstalled(ctx, host.ID, installedPackages)
		if err != nil {
			// Still verify this report's pending installs; the failed ones can be recovered
			// by a later report.
			svc.logger.ErrorContext(ctx, "error getting failed vpp installs", "err", err)
			failedInstallApps = nil
		}
	}
	if len(pendingInstallApps) == 0 && len(failedInstallApps) == 0 {
		return
	}

	// index pending installs by package name
	pendingByPackageName := make(map[string]*fleet.HostAndroidVPPSoftwareInstall, len(pendingInstallApps))
	for _, app := range pendingInstallApps {
		pendingByPackageName[app.AdamID] = app
	}
	// index non-compliance reports by package name, currently we don't care about why it wasn't
	// compliant, as soon as it is non-compliant we will mark the install as failed
	nonCompliantByPackageName := make(map[string]*androidmanagement.NonComplianceDetail)
	for _, report := range device.NonComplianceDetails {
		if _, ok := pendingByPackageName[report.PackageName]; ok {
			// this is a package we're tracking, keep its non-compliance report
			nonCompliantByPackageName[report.PackageName] = report
		}
	}

	// track for each app if it should be marked verified (true) or failed (false)
	markVerified := make(map[string]bool, len(pendingInstallApps))
	for _, appReport := range device.ApplicationReports {
		if _, ok := pendingByPackageName[appReport.PackageName]; ok {
			// TODO(mna): what if appReport.State is "REMOVED", and the user removed it before
			// the "INSTALLED" state was reported? Should we say it was installed successfully,
			// and how do we even know it was installed at all? Does it matter? Not handling for
			// now, could be something to improve when we implement standard app install support
			// for Android.

			// NOTE: I've seen appReport.State == INSTALLED while a non-compliant report says
			// "IN_PROGRESS", but on the device the app was indeed installed and no further
			// pub-sub report came in, so I think the best approach is to mark it as successfully
			// installed (regardless of any non-compliance report) if its state is INSTALLED.
			if appReport.State == "INSTALLED" {
				// definitely installed successfully
				markVerified[appReport.PackageName] = true
				svc.logger.DebugContext(ctx, "Software marked as verified", "host_uuid", hostUUID, "package_name", appReport.PackageName)
				continue
			}
		}
		svc.logger.DebugContext(ctx, "Software not marked as verified, checking if failed", "host_uuid", hostUUID, "package_name", appReport.PackageName)
	}

	// for the remaining apps, mark as failed if non-conformant
	for packageName, install := range pendingByPackageName {
		if _, ok := markVerified[packageName]; ok {
			// already marked as verified
			continue
		}

		if report := nonCompliantByPackageName[packageName]; report != nil {
			if report.NonComplianceReason == "PENDING" || report.InstallationFailureReason == "IN_PROGRESS" {
				// keep as pending, the understanding is that another pub-sub will follow when the app's state
				// chances to installed or failed.
				svc.logger.DebugContext(ctx, "Software not reported as installed yet, will remain pending", "host_uuid", hostUUID, "package_name", packageName,
					"non_compliance_reason", report.NonComplianceReason,
					"installation_failure_reason", report.InstallationFailureReason)
				continue
			}

			// otherwise it has failed to install, mark as failed
			markVerified[packageName] = false
			svc.logger.ErrorContext(ctx, "Software failed to install", "host_uuid", hostUUID, "package_name", packageName,
				"non_compliance_reason", report.NonComplianceReason,
				"installation_failure_reason", report.InstallationFailureReason,
				"specific_non_compliance_reason", report.SpecificNonComplianceReason)
			continue
		}

		// Absent from both reports is not a failure by itself: a real one arrives as a
		// non-compliance report, so wait for a later message as the in-progress case above
		// does. But an app that left the host's policy before installing (fleet transfer, app
		// deleted, GitOps) is never reported again, so give up once the install is too old.
		if svc.installReapTimeout > 0 && install.CreatedAt != nil && svc.clock.Since(*install.CreatedAt) >= svc.installReapTimeout {
			markVerified[packageName] = false
			svc.logger.WarnContext(ctx, "Software failed to install: not reported by the device within the install timeout", "host_uuid", hostUUID, "package_name", packageName,
				"install_created_at", *install.CreatedAt, "install_reap_timeout", svc.installReapTimeout)
			continue
		}
		svc.logger.DebugContext(ctx, "Software not reported as installed or failed yet, will remain pending", "host_uuid", hostUUID, "package_name", packageName)
	}

	var toVerifyUUIDs, toFailUUIDs []string
	for packageName, install := range pendingByPackageName {
		// ignore those not in markVerified, as they will enter a final state in a future
		// pub-sub message.
		if verified, ok := markVerified[packageName]; ok {
			if verified {
				toVerifyUUIDs = append(toVerifyUUIDs, install.CommandUUID)
			} else {
				toFailUUIDs = append(toFailUUIDs, install.CommandUUID)
			}
		}
	}
	for _, install := range failedInstallApps {
		// The pending installs come from the replica, which can still list an install the
		// primary already failed; that install was handled above.
		if slices.ContainsFunc(pendingInstallApps, func(pending *fleet.HostAndroidVPPSoftwareInstall) bool {
			return pending.CommandUUID == install.CommandUUID
		}) {
			continue
		}
		toVerifyUUIDs = append(toVerifyUUIDs, install.CommandUUID)
		svc.logger.InfoContext(ctx, "Previously failed software reported as installed, marking as verified", "host_uuid", hostUUID, "package_name", install.AdamID)
	}
	if err := svc.ds.BulkSetVPPInstallsAsVerified(ctx, host.ID, toVerifyUUIDs); err != nil {
		svc.logger.ErrorContext(ctx, "error marking vpp installs as verified", "err", err, "host_uuid", hostUUID)
		return
	}
	if err := svc.ds.BulkSetVPPInstallsAsFailed(ctx, host.ID, toFailUUIDs); err != nil {
		svc.logger.ErrorContext(ctx, "error marking vpp installs as failed", "err", err, "host_uuid", hostUUID)
		return
	}

	createPastActivity := func(cmdUUID string, status fleet.SoftwareInstallerStatus) (stop bool) {
		user, act, err := svc.ds.GetPastActivityDataForAndroidVPPAppInstall(ctx, cmdUUID, status)
		if err != nil {
			if fleet.IsNotFound(err) {
				// shouldn't happen, but no need to fail
				return false
			}
			// otherwise it's a DB error and we should fail
			svc.logger.ErrorContext(ctx, "error getting past activity for installed software", "err", err, "host_uuid", hostUUID)
			return true
		}
		if act == nil {
			// could happen if command is not found, but shouldn't
			svc.logger.DebugContext(ctx, "getting past activity for installed software did not find the command", "host_uuid", hostUUID)
			return false
		}
		act.FromSetupExperience = true // currently, all Android app installs are from setup experience
		if err := svc.newActivity(ctx, user, act); err != nil {
			svc.logger.ErrorContext(ctx, "error creating past activity for installed software", "err", err, "host_uuid", hostUUID)
			return true
		}
		return false
	}

	// create the matching past activities
	for _, cmd := range toVerifyUUIDs {
		if stop := createPastActivity(cmd, fleet.SoftwareInstalled); stop {
			return
		}
	}
	for _, cmd := range toFailUUIDs {
		if stop := createPastActivity(cmd, fleet.SoftwareInstallFailed); stop {
			return
		}
	}
}

// listFailedInstallsReportedInstalled returns the host's failed installs whose app the
// status report lists as installed. Nearly every report lists installed apps, so the
// replica is checked first. A match is confirmed on the primary, because reports for a
// host arrive seconds apart and a lagging replica would still list an install the previous
// report already verified, which would then be verified again with a second "installed"
// activity. A failure the replica hasn't caught up with yet is recovered by a later report.
func (svc *Service) listFailedInstallsReportedInstalled(ctx context.Context, hostID uint, installedPackages map[string]bool,
) ([]*fleet.HostAndroidVPPSoftwareInstall, error) {
	reportedInstalled := func(installs []*fleet.HostAndroidVPPSoftwareInstall) []*fleet.HostAndroidVPPSoftwareInstall {
		return slices.DeleteFunc(installs, func(install *fleet.HostAndroidVPPSoftwareInstall) bool {
			return !installedPackages[install.AdamID]
		})
	}

	candidates, err := svc.ds.ListHostMDMAndroidVPPAppsLatestFailedInstall(ctx, hostID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list failed installs")
	}
	if len(reportedInstalled(candidates)) == 0 {
		return nil, nil
	}

	confirmed, err := svc.ds.ListHostMDMAndroidVPPAppsLatestFailedInstall(ctxdb.RequirePrimary(ctx, true), hostID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list failed installs from primary")
	}
	return reportedInstalled(confirmed), nil
}

func buildNonComplianceErrorMessage(nonCompliance []*androidmanagement.NonComplianceDetail) string {
	failedSettings := []string{}
	failedReasons := []string{}

	if len(nonCompliance) == 0 {
		// Should not happen but here as a fallback
		return "Settings couldn't apply to a host for unknown reasons."
	}

	for _, detail := range nonCompliance {
		failedSettings = append(failedSettings, fmt.Sprintf("%q", detail.SettingName))
		failedReasons = append(failedReasons, detail.NonComplianceReason)
	}

	// make the error gramatically correct depending on the number of errors
	pluralModifier := ""
	var failedSettingsString, failedReasonsString string
	if len(failedSettings) > 1 {
		pluralModifier = "s"
		failedSettingsString = strings.Join(failedSettings[:len(failedSettings)-1], ", ") + ", and "
		failedReasonsString = strings.Join(failedReasons[:len(failedReasons)-1], ", ") + ", and "
	}
	failedSettingsString += failedSettings[len(failedSettings)-1]
	failedReasonsString += failedReasons[len(failedReasons)-1]

	return fmt.Sprintf("%s setting%s couldn't apply to a host.\nReason%s: %s. Other settings are applied.", failedSettingsString, pluralModifier, pluralModifier, failedReasonsString)
}

// calculateAndroidStorageMetrics processes Android device memory events and calculates storage metrics.
// Returns -1 for both available space and percentage values when we don't receive the AMAPI fields needed to calculate storage.
func (svc *Service) calculateAndroidStorageMetrics(
	ctx context.Context,
	device *androidmanagement.Device,
	isUpdate bool,
) (gigsTotalDiskSpace, gigsDiskSpaceAvailable, percentDiskSpaceAvailable float64) {
	if device.MemoryInfo == nil || device.MemoryInfo.TotalInternalStorage <= 0 {
		return 0, 0, 0
	}

	totalStorageBytes := device.MemoryInfo.TotalInternalStorage

	// Determine log message prefix based on context
	logPrefix := "Processing Android memory events"
	logSuffix := ""
	if isUpdate {
		logSuffix = " (update)"
	}

	// Log memory events for debugging
	svc.logger.DebugContext(ctx, logPrefix+logSuffix,
		"device_id", device.HardwareInfo.EnterpriseSpecificId,
		"total_internal_storage", totalStorageBytes,
		"memory_events_count", len(device.MemoryEvents),
	)

	var totalAvailableBytes int64
	var hasMeasuredEvents bool

	// Track the latest external storage detection event to avoid accumulation
	var latestExternalStorageBytes int64
	var latestExternalStorageTime time.Time

	// Track the latest measured events to avoid accumulation
	var latestInternalMeasuredBytes int64
	var latestInternalMeasuredTime time.Time
	var latestExternalMeasuredBytes int64
	var latestExternalMeasuredTime time.Time

	for _, event := range device.MemoryEvents {
		svc.logger.DebugContext(ctx, "Android memory event"+logSuffix,
			"event_type", event.EventType,
			"byte_count", event.ByteCount,
			"create_time", event.CreateTime,
		)

		eventTime, err := time.Parse(time.RFC3339, event.CreateTime)
		if err != nil {
			// Log parse error but continue processing
			svc.logger.DebugContext(ctx, "Failed to parse event time"+logSuffix,
				"event_type", event.EventType,
				"create_time", event.CreateTime,
				"error", err,
			)
			continue
		}

		switch event.EventType {
		case "EXTERNAL_STORAGE_DETECTED":
			// Only use the most recent EXTERNAL_STORAGE_DETECTED event
			if eventTime.After(latestExternalStorageTime) {
				latestExternalStorageBytes = event.ByteCount
				latestExternalStorageTime = eventTime
			}
		case "INTERNAL_STORAGE_MEASURED":
			// Only use the most recent INTERNAL_STORAGE_MEASURED event
			if eventTime.After(latestInternalMeasuredTime) {
				latestInternalMeasuredBytes = event.ByteCount
				latestInternalMeasuredTime = eventTime
				hasMeasuredEvents = true
			}
		case "EXTERNAL_STORAGE_MEASURED":
			// Only use the most recent EXTERNAL_STORAGE_MEASURED event
			if eventTime.After(latestExternalMeasuredTime) {
				latestExternalMeasuredBytes = event.ByteCount
				latestExternalMeasuredTime = eventTime
				hasMeasuredEvents = true
			}
		}
	}

	// Add the latest external storage value (if any) to the total
	if latestExternalStorageBytes > 0 {
		totalStorageBytes += latestExternalStorageBytes
	}

	// Calculate total available from the latest measured events
	totalAvailableBytes = latestInternalMeasuredBytes + latestExternalMeasuredBytes

	if totalStorageBytes > 0 {
		gigsTotalDiskSpace = float64(totalStorageBytes) / (1024 * 1024 * 1024)

		// If we only have DETECTED events (no MEASURED events), available space measurement isn't supported
		// We can still report total storage capacity but not how much is free/used
		// We use -1 as sentinel value to indicate "not supported"
		if !hasMeasuredEvents {
			gigsDiskSpaceAvailable = -1
			percentDiskSpaceAvailable = -1

			svc.logger.DebugContext(ctx, "Android storage measurement not supported"+logSuffix,
				"device_id", device.HardwareInfo.EnterpriseSpecificId,
				"total_storage_bytes", totalStorageBytes,
				"reason", "Only DETECTED events, no MEASURED events",
			)
		} else {
			gigsDiskSpaceAvailable = float64(totalAvailableBytes) / (1024 * 1024 * 1024)
			percentDiskSpaceAvailable = (float64(totalAvailableBytes) / float64(totalStorageBytes)) * 100

			svc.logger.DebugContext(ctx, "Android storage calculation complete"+logSuffix,
				"total_storage_bytes", totalStorageBytes,
				"total_available_bytes", totalAvailableBytes,
				"gigs_total", gigsTotalDiskSpace,
				"gigs_available", gigsDiskSpaceAvailable,
				"percent_available", percentDiskSpaceAvailable,
			)
		}
	}

	return gigsTotalDiskSpace, gigsDiskSpaceAvailable, percentDiskSpaceAvailable
}
