package android

import (
	"database/sql"
	"encoding/json"
	"maps"
	"strconv"
	"strings"
	"time"
)

// DefaultAndroidPolicyID is the global policy that enrollment tokens pointed at before fleets got their own
// default policy. Zero-touch tokens created back then still point at it.
const DefaultAndroidPolicyID = 1

// fleetDefaultPolicyPrefix is letters only, since AMAPI doesn't document which characters policy IDs allow.
const fleetDefaultPolicyPrefix = "fleet"

// FleetDefaultPolicyID returns the ID of the policy a fleet's hosts enroll with. teamID 0 is Unassigned.
func FleetDefaultPolicyID(teamID uint) string {
	return fleetDefaultPolicyPrefix + strconv.FormatUint(uint64(teamID), 10)
}

// IsDefaultPolicyID reports whether policyID is an enrollment policy rather than a host's own policy.
func IsDefaultPolicyID(policyID string) bool {
	if policyID == strconv.Itoa(DefaultAndroidPolicyID) {
		return true
	}
	digits, ok := strings.CutPrefix(policyID, fleetDefaultPolicyPrefix)
	if !ok {
		return false
	}
	teamID, err := strconv.ParseUint(digits, 10, 32)
	return err == nil && FleetDefaultPolicyID(uint(teamID)) == policyID
}

type SignupDetails struct {
	Url  string
	Name string
}

type Enterprise struct {
	ID           uint   `db:"id"`
	EnterpriseID string `db:"enterprise_id"`
}

func (e Enterprise) Name() string {
	return "enterprises/" + e.EnterpriseID
}

func (e Enterprise) IsValid() bool {
	return e.EnterpriseID != ""
}

func (e Enterprise) AuthzType() string {
	return "android_enterprise"
}

type EnterpriseDetails struct {
	Enterprise
	SignupName  string `db:"signup_name"`
	SignupToken string `db:"signup_token"`
	TopicID     string `db:"pubsub_topic_id"`
	UserID      uint   `db:"user_id"`
}

type EnrollmentToken struct {
	EnrollmentToken  string `json:"android_enrollment_token"`
	EnrollmentURL    string `json:"android_enrollment_url"`
	EnrollmentQRCode string `json:"android_enrollment_qr_code"`
}

type ZeroTouchToken struct {
	ID         uint      `db:"id" json:"id"`
	TeamID     *uint     `db:"team_id" json:"fleet_id"`
	TokenName  string    `db:"token_name" json:"token_name"`
	TokenValue string    `db:"token_value" json:"token_value"`
	ExpiresAt  time.Time `db:"expires_at" json:"expires_at"`
	CreatedAt  time.Time `db:"created_at" json:"created_at"`
	UpdatedAt  time.Time `db:"updated_at" json:"updated_at"`
	// UsesFleetPolicy is false for tokens created against the global DefaultAndroidPolicyID.
	UsesFleetPolicy bool `db:"uses_fleet_policy" json:"-"`
}

type Device struct {
	ID                   uint       `db:"id"`
	HostID               uint       `db:"host_id"`
	DeviceID             string     `db:"device_id"`
	EnterpriseSpecificID *string    `db:"enterprise_specific_id"`
	LastPolicySyncTime   *time.Time `db:"last_policy_sync_time"`
	AppliedPolicyID      *string    `db:"applied_policy_id"`
	AppliedPolicyVersion *int64     `db:"applied_policy_version"`
}

type AgentManagedConfiguration struct {
	ServerURL              string                     `json:"server_url"`
	HostUUID               string                     `json:"host_uuid"`
	EnrollSecret           string                     `json:"enroll_secret"`
	CertificateTemplateIDs []AgentCertificateTemplate `json:"certificate_templates,omitempty"`
}

type AgentCertificateTemplate struct {
	ID        uint   `json:"id"`
	Status    string `json:"status"`
	Operation string `json:"operation"`
	UUID      string `json:"uuid"`
}

// MDMAndroidPolicyRequest represents a request made to the Android Management
// API (AMAPI) to patch the policy or the device (as made by
// androidsvc.ReconcileProfiles).
type MDMAndroidPolicyRequest struct {
	RequestUUID          string           `db:"request_uuid"`
	RequestName          string           `db:"request_name"`
	PolicyID             string           `db:"policy_id"`
	Payload              []byte           `db:"payload"`
	StatusCode           int              `db:"status_code"`
	ErrorDetails         sql.Null[string] `db:"error_details"`
	AppliedPolicyVersion sql.Null[int64]  `db:"applied_policy_version"`
	PolicyVersion        sql.Null[int64]  `db:"policy_version"`
}

const (
	AppStatusAvailable      = "AVAILABLE"
	AppStatusPreinstalled   = "PREINSTALLED"
	AppStatusForceInstalled = "FORCE_INSTALLED"
)

// MDMAndroidCommand represents a single AMAPI command Fleet issued via EnterprisesDevicesService.IssueCommand (Lock,
// Wipe, Clear passcode). One row is inserted at issue time and updated by the Pub/Sub COMMAND handler when the device
// acks or AMAPI rejects. CommandUUID is the Fleet-generated identifier that host_mdm_actions.{lock_ref, wipe_ref}
// points to for Android hosts; OperationName is the AMAPI-assigned operation name used to correlate Pub/Sub
// notifications back to the originating command.
type MDMAndroidCommand struct {
	CommandUUID   string           `db:"command_uuid"`
	HostUUID      string           `db:"host_uuid"`
	OperationName string           `db:"operation_name"`
	CommandType   string           `db:"command_type"`
	RawCommand    sql.Null[string] `db:"raw_command"`
	Status        string           `db:"status"`
	ErrorCode     sql.Null[string] `db:"error_code"`
	ErrorMessage  sql.Null[string] `db:"error_message"`
	RawResult     sql.Null[string] `db:"raw_result"`
	CreatedAt     time.Time        `db:"created_at"`
	UpdatedAt     time.Time        `db:"updated_at"`
}

// MDMAndroidCommandType is the AMAPI command type for an MDMAndroidCommand row. Values are the strings AMAPI uses on
// the wire (Command.type), so they double as the value we send in IssueCommand and the value we read back from Pub/Sub
// COMMAND notifications.
type MDMAndroidCommandType string

const (
	MDMAndroidCommandTypeLock                MDMAndroidCommandType = "LOCK"
	MDMAndroidCommandTypeResetPassword       MDMAndroidCommandType = "RESET_PASSWORD"
	MDMAndroidCommandTypeWipe                MDMAndroidCommandType = "WIPE"
	MDMAndroidCommandTypeReboot              MDMAndroidCommandType = "REBOOT"
	MDMAndroidCommandTypeRelinquishOwnership MDMAndroidCommandType = "RELINQUISH_OWNERSHIP"
	MDMAndroidCommandTypeStartLostMode       MDMAndroidCommandType = "START_LOST_MODE"
	MDMAndroidCommandTypeStopLostMode        MDMAndroidCommandType = "STOP_LOST_MODE"
)

// OperationWithoutCommandInputs returns a stored AMAPI Operation (JSON) whose Command metadata keeps only the fields that
// identify the command and report its outcome. It returns nil if rawOperation isn't a JSON object.
func OperationWithoutCommandInputs(rawOperation []byte) []byte {
	if len(rawOperation) == 0 {
		return rawOperation
	}
	var op map[string]json.RawMessage
	if err := json.Unmarshal(rawOperation, &op); err != nil || op == nil {
		return nil
	}
	if rawMetadata, ok := op["metadata"]; ok {
		var metadata map[string]json.RawMessage
		if err := json.Unmarshal(rawMetadata, &metadata); err != nil {
			delete(op, "metadata")
		} else {
			maps.DeleteFunc(metadata, func(field string, _ json.RawMessage) bool { return !isCommandOutputField(field) })
			b, err := json.Marshal(metadata)
			if err != nil {
				return nil
			}
			op["metadata"] = b
		}
	}
	b, err := json.Marshal(op)
	if err != nil {
		return nil
	}
	return b
}

// isCommandOutputField reports whether an AMAPI Command field identifies the command or reports its outcome. AMAPI names
// each command's result field after the command plus "Status" (clearAppsDataStatus), so other fields are treated as inputs.
func isCommandOutputField(field string) bool {
	switch field {
	case "@type", "type", "createTime", "userName", "errorCode":
		return true
	}
	return strings.HasSuffix(field, "Status")
}

// AndroidMDMRequiresPremiumCmdMessage is the error message displayed by fleetctl mdm
// run-command when a Premium license is required for an Android command. Keep in sync
// with the androidMDMPremiumCommands set in server/service/mdm.go.
const AndroidMDMRequiresPremiumCmdMessage = "Missing or invalid license. LOCK and RESET_PASSWORD commands are available in Fleet Premium only."

// MDMAndroidCommandStatus is the lifecycle state of an MDMAndroidCommand row.
type MDMAndroidCommandStatus string

const (
	// MDMAndroidCommandStatusPending — Fleet has called IssueCommand and AMAPI accepted, but the Pub/Sub COMMAND
	// notification with the device-side result has not yet arrived.
	MDMAndroidCommandStatusPending MDMAndroidCommandStatus = "Pending"
	// MDMAndroidCommandStatusAcknowledged — Pub/Sub COMMAND notification arrived and the device successfully executed the
	// command (no AMAPI error_code). server/fleet imports this constant in HostLockWipeStatus.IsLocked/IsWiped.
	MDMAndroidCommandStatusAcknowledged MDMAndroidCommandStatus = "Acknowledged"
	// MDMAndroidCommandStatusError — Pub/Sub COMMAND notification arrived with a non-empty AMAPI error_code (e.g.
	// UNSUPPORTED, API_LEVEL, INVALID_VALUE).
	MDMAndroidCommandStatusError MDMAndroidCommandStatus = "Error"
)
