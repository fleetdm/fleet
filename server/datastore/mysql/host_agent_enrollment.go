package mysql

import (
	"context"
	"strings"

	"github.com/fleetdm/fleet/v4/ee/pkg/hostidentity/types"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/jmoiron/sqlx"
)

// agentEnrollment is what an orbit or osquery enrollment presents to the guards that decide whether it may enroll.
type agentEnrollment struct {
	Plane          fleet.EnrollmentPlane
	HardwareUUID   string
	HardwareSerial string
	// OsqueryIdentifier is what the enrolled host has as its osquery identifier.
	OsqueryIdentifier string
	// OneTimeEnrollSecretID is nil when the enrollment presented a shared enroll secret.
	OneTimeEnrollSecretID *uint
	// AndroidSecret is whether that one-time secret was minted for an Android host.
	AndroidSecret bool
	// IdentityCert is the host identity certificate that signed the enrollment request, if one did.
	IdentityCert *types.HostIdentityCertificate
	// WindowsZeroTouchInstallKey is the key a zero-touch install sent, if any.
	WindowsZeroTouchInstallKey string

	RejectSharedSecretForAppleMDMHosts   bool
	RejectSharedSecretForWindowsMDMHosts bool
	RejectSharedSecretForAndroidMDMHosts bool
}

func (e agentEnrollment) sharedSecret() bool {
	return e.OneTimeEnrollSecretID == nil
}

// androidDeviceIDReason is why an enrollment presenting an Android device's ID without that device's secret is refused.
func (e agentEnrollment) androidDeviceIDReason() string {
	if e.sharedSecret() {
		return fleet.EnrollmentRejectedSharedSecretForMDMManagedHost
	}
	return fleet.EnrollmentRejectedUUIDOfAnotherMDMHost
}

// orbitAgentEnrollment is the enrollment an orbit enroll request presents. androidSecret is whether its one-time secret, if
// it has one, was minted for an Android host.
func orbitAgentEnrollment(enrollConfig *fleet.DatastoreEnrollOrbitConfig, androidSecret bool) agentEnrollment {
	// Orbit uses the hardware UUID as osquery's identifier unless it sends another.
	osqueryIdentifier := enrollConfig.HostInfo.OsqueryIdentifier
	if osqueryIdentifier == "" {
		osqueryIdentifier = enrollConfig.HostInfo.HardwareUUID
	}
	return agentEnrollment{
		Plane:                                fleet.EnrollmentPlaneOrbit,
		HardwareUUID:                         enrollConfig.HostInfo.HardwareUUID,
		HardwareSerial:                       enrollConfig.HostInfo.HardwareSerial,
		OsqueryIdentifier:                    osqueryIdentifier,
		OneTimeEnrollSecretID:                enrollConfig.OneTimeEnrollSecretID,
		AndroidSecret:                        androidSecret,
		IdentityCert:                         enrollConfig.IdentityCert,
		WindowsZeroTouchInstallKey:           windowsZeroTouchInstallKeyOf(enrollConfig.HostInfo),
		RejectSharedSecretForAppleMDMHosts:   enrollConfig.RejectSharedSecretForAppleMDMHosts,
		RejectSharedSecretForWindowsMDMHosts: enrollConfig.RejectSharedSecretForWindowsMDMHosts,
		RejectSharedSecretForAndroidMDMHosts: enrollConfig.RejectSharedSecretForAndroidMDMHosts,
	}
}

// rejectAgentEnrollmentOverHostDB returns an EnrollmentRejectedError when the enrollment may not land on the host it
// matched. One-time secrets of any platform are checked by the callers, when they consume them.
func rejectAgentEnrollmentOverHostDB(ctx context.Context, tx sqlx.ExtContext, e agentEnrollment, matched *enrolledHostInfo) error {
	if err := checkEnrollmentHoldsHostIdentityCert(ctx, tx, matched.ID, e.IdentityCert); err != nil {
		return err
	}
	if e.sharedSecret() && e.RejectSharedSecretForAppleMDMHosts {
		if err := rejectSharedSecretForMDMManagedAppleHost(ctx, matched.ID, matched.hostEnrollmentFacts); err != nil {
			return err
		}
	}
	if e.sharedSecret() && e.RejectSharedSecretForWindowsMDMHosts {
		if err := rejectSharedSecretForMDMManagedWindowsHost(ctx, tx, matched.ID, matched.Platform, e.Plane,
			e.WindowsZeroTouchInstallKey); err != nil {
			return err
		}
	}
	if e.sharedSecret() && e.RejectSharedSecretForAndroidMDMHosts {
		if err := rejectSharedSecretForMDMManagedAndroidHost(ctx, matched.ID, matched.Platform); err != nil {
			return err
		}
	}
	// Only orbit's config carries a held host's zero-touch sign-in token.
	if e.Plane == fleet.EnrollmentPlaneOrbit && e.sharedSecret() && matched.OrbitEnrolled {
		if err := rejectSharedSecretOverWindowsZeroTouchHoldDB(ctx, tx, matched.ID, e.WindowsZeroTouchInstallKey); err != nil {
			return err
		}
	}
	if !e.AndroidSecret && e.RejectSharedSecretForAndroidMDMHosts {
		if err := rejectAndroidDeviceIdentifiers(ctx, tx, e.androidDeviceIDReason(), e.HardwareUUID, e.OsqueryIdentifier); err != nil {
			return err
		}
	}
	if !matched.HasUUID {
		return rejectUUIDOfAnotherMDMHost(ctx, tx, e.HardwareUUID, matched.ID)
	}
	// Apple MDM enrollment proved the host's UUID, so an agent reporting another hardware UUID isn't that device, even
	// when it matched the host by presenting the UUID as its osquery identifier. A one-time secret is checked against the
	// device it was minted for instead.
	if e.sharedSecret() && e.HardwareUUID != "" && matched.AppleMDMRecord && !strings.EqualFold(matched.UUID, e.HardwareUUID) {
		return ctxerr.Wrap(ctx, &fleet.EnrollmentRejectedError{Reason: fleet.EnrollmentRejectedUUIDOfAnotherMDMHost, HostID: &matched.ID},
			"enrolling hardware uuid differs from the apple mdm host's uuid")
	}
	return nil
}

// rejectAgentEnrollmentAsNewHostDB returns an EnrollmentRejectedError when the enrollment, which matched no host, may not
// create one.
func rejectAgentEnrollmentAsNewHostDB(ctx context.Context, tx sqlx.ExtContext, e agentEnrollment) error {
	if e.sharedSecret() && e.RejectSharedSecretForAppleMDMHosts {
		if err := rejectSharedSecretForMDMManagedAppleSerial(ctx, tx, e.HardwareSerial, e.HardwareUUID); err != nil {
			return err
		}
	}
	if e.sharedSecret() && e.RejectSharedSecretForWindowsMDMHosts {
		if err := rejectSharedSecretForMDMLinkedWindowsUUID(ctx, tx, e.HardwareUUID, e.Plane); err != nil {
			return err
		}
	}
	if !e.AndroidSecret && e.RejectSharedSecretForAndroidMDMHosts {
		if err := rejectAndroidDeviceIdentifiers(ctx, tx, e.androidDeviceIDReason(), e.HardwareUUID, e.OsqueryIdentifier); err != nil {
			return err
		}
	}
	return rejectUUIDOfAnotherMDMHost(ctx, tx, e.HardwareUUID, 0)
}
