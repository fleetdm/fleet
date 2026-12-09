package mysql

// hostEnrollmentState names what has enrolled as a host row. Apple Business assignment is independent of it (see
// hostEnrollmentFacts.AppleBusinessAssigned): a host in any state can be assigned.
type hostEnrollmentState string

const (
	// Nothing has enrolled as the host, like a row synced from Apple Business that waits for its device.
	hostEnrollmentStatePending hostEnrollmentState = "pending"
	// fleetd has enrolled as the host and the host never had an Apple MDM enrollment.
	hostEnrollmentStateAgentOnly hostEnrollmentState = "agent_only"
	// The host has an enabled Apple MDM enrollment, with or without fleetd.
	hostEnrollmentStateMDMEnrolled hostEnrollmentState = "mdm_enrolled"
	// The host's Apple MDM enrollment is disabled (MDM was turned off or the device checked out) and its record remains.
	hostEnrollmentStateMDMOff hostEnrollmentState = "mdm_off"
)

// hostEnrollmentFacts is what enrollment guards need to know about an existing host row. MySQL computes every fact in one
// query so that guards agree on their meaning, and so that an empty UUID is judged by the same collation as the
// enrollment updates that only fill in a missing UUID.
type hostEnrollmentFacts struct {
	Platform       string `db:"platform"`
	HardwareSerial string `db:"hardware_serial"`
	UUID           string `db:"uuid"`
	HasUUID        bool   `db:"has_uuid"`
	// The planes are separate because a host can have enrolled on one and not the other.
	OrbitEnrolled   bool `db:"orbit_enrolled"`
	OsqueryEnrolled bool `db:"osquery_enrolled"`
	// AppleMDMEnrolled is an enabled device enrollment. AppleMDMRecord also counts a disabled one, which the device
	// enables again when it re-enrolls.
	AppleMDMEnrolled      bool `db:"apple_mdm_enrolled"`
	AppleMDMRecord        bool `db:"apple_mdm_record"`
	AppleBusinessAssigned bool `db:"apple_business_assigned"`
}

func (f hostEnrollmentFacts) AgentEnrolled() bool {
	return f.OrbitEnrolled || f.OsqueryEnrolled
}

func (f hostEnrollmentFacts) State() hostEnrollmentState {
	switch {
	case f.AppleMDMEnrolled:
		return hostEnrollmentStateMDMEnrolled
	case f.AppleMDMRecord:
		return hostEnrollmentStateMDMOff
	case f.AgentEnrolled():
		return hostEnrollmentStateAgentOnly
	default:
		return hostEnrollmentStatePending
	}
}

// hostEnrollmentFactsColumns selects a hostEnrollmentFacts for the hosts row aliased h.
const hostEnrollmentFactsColumns = `
	h.platform,
	h.hardware_serial,
	h.uuid,
	h.uuid <> '' AS has_uuid,
	h.orbit_node_key IS NOT NULL AS orbit_enrolled,
	h.node_key IS NOT NULL AS osquery_enrolled,
	EXISTS (SELECT 1 FROM nano_enrollments ne WHERE ne.id = h.uuid AND ne.enabled = 1) AS apple_mdm_enrolled,
	EXISTS (SELECT 1 FROM nano_enrollments ne WHERE ne.id = h.uuid) AS apple_mdm_record,
	EXISTS (SELECT 1 FROM host_dep_assignments hda WHERE hda.host_id = h.id AND hda.deleted_at IS NULL) AS apple_business_assigned`
