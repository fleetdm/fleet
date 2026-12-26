package fleet

import (
	"encoding/json"
	"time"
)

type JobState string

// The possible states for a job
//
//	Queued ───► Success
//	  │
//	  │
//	  └──────►Failure
const (
	JobStateQueued  JobState = "queued"
	JobStateSuccess JobState = "success"
	JobStateFailure JobState = "failure"
)

// Job describes an asynchronous job started via the worker package.
type Job struct {
	ID        uint             `json:"id" db:"id"`
	CreatedAt time.Time        `json:"created_at" db:"created_at"`
	UpdatedAt *time.Time       `json:"updated_at" db:"updated_at"`
	Name      string           `json:"name" db:"name"`
	Args      *json.RawMessage `json:"args" db:"args"`
	State     JobState         `json:"state" db:"state"`
	Retries   int              `json:"retries" db:"retries"`
	Error     string           `json:"error" db:"error"`
	NotBefore time.Time        `json:"not_before" db:"not_before"`
}

// FailedAppInstallJobName is the name of the job that records the activity of an app install Fleet failed before sending it to
// the host, and fails its setup experience step. It isn't an "apple_software" task because turning off Apple MDM deletes the
// queued jobs of that name.
const FailedAppInstallJobName = "failed_app_install"

// FailedAppInstallJobArgs identifies the failed install. The From fields are here because they come from the install's upcoming
// activity, which is gone by the time the job runs.
type FailedAppInstallJobArgs struct {
	HostUUID                string `json:"host_uuid"`
	CommandUUID             string `json:"command_uuid"`
	InHouse                 bool   `json:"in_house"`
	FailureReason           string `json:"failure_reason"`
	FromSetupExperience     bool   `json:"from_setup_experience"`
	FromAutoUpdate          bool   `json:"from_auto_update"`
	FromConfigurationResend bool   `json:"from_configuration_resend"`
}
