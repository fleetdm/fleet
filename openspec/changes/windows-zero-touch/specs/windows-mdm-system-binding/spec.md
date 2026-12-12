## ADDED Requirements

### Requirement: fleetd moves the MDM enrollment to SYSTEM
On a zero-touch host, fleetd SHALL move Fleet's Windows MDM enrollment to the SYSTEM account without unenrolling the device, and SHALL
report it to Fleet once per enrollment. It SHALL retry until both work. Once zero-touch setup is finished and an enrollment was moved,
fleetd SHALL NOT move later ones (known limitation).

#### Scenario: Enrolled during Windows setup
- **WHEN** the device enrolled in Fleet's MDM under Windows setup's own account and reached the sign-in screen
- **THEN** fleetd moves the enrollment to SYSTEM and reports it, and no policy is rolled back or sent again

#### Scenario: Not enrolled yet
- **WHEN** the device has no Fleet MDM enrollment
- **THEN** fleetd changes nothing and tries again later

#### Scenario: Enrolled through Entra ID
- **WHEN** the device's Fleet MDM enrollment came from Entra ID, which Windows doesn't tie to a local account
- **THEN** fleetd changes nothing and reports nothing

#### Scenario: A user is deleted
- **WHEN** any local user and their profile are deleted from a device whose enrollment is on SYSTEM
- **THEN** the device stays enrolled in MDM

### Requirement: The server knows which account an enrollment was moved to
fleetd SHALL report the SID of the account it moved the enrollment to, with `POST /api/fleet/orbit/windows_mdm/enrollment_account`. The
server SHALL record it on the host's newest Windows MDM enrollment. A new enrollment SHALL start without it. An enrollment on any account
other than SYSTEM SHALL be treated by its login status, like one that never moved.

The server SHALL accept the report only from a Windows host, authenticated with its orbit node key. It SHALL refuse a report for an Entra ID
enrollment, from a host whose hardware UUID's enrollment belongs to another host, and of SYSTEM from a host that isn't a zero-touch host.
A false report would keep user-scoped profiles from being delivered or removed.

#### Scenario: False report for an Entra ID enrollment
- **WHEN** someone with the host's orbit node key reports SYSTEM for an Entra ID enrollment
- **THEN** the server refuses it, and user-scoped profiles are delivered as before

#### Scenario: False report from a host that isn't zero-touch
- **WHEN** someone with the orbit node key of a host without a zero-touch record reports SYSTEM
- **THEN** the server refuses it, and user-scoped profiles are delivered as before

#### Scenario: Enrolled again
- **WHEN** a host reported its enrollment on SYSTEM and then enrolls in MDM again
- **THEN** the new enrollment has no recorded account until fleetd reports it

#### Scenario: Enrolled again after setup finished
- **WHEN** a device whose zero-touch setup is finished enrolls in MDM again
- **THEN** the new enrollment has no recorded account, stays tied to the account Windows enrolled it with, and is treated like any other
  fleetd enrollment, also for user-scoped profiles

### Requirement: User-scoped profiles are held for SYSTEM enrollments
The server SHALL NOT send user-scoped profiles over MDM to an enrollment on SYSTEM, whatever login status Windows reports, and SHALL show
them as pending with a detail that says why.

#### Scenario: Windows reports a user
- **WHEN** a host on SYSTEM syncs with the login status `user` and its fleet has a user-scoped profile
- **THEN** the profile stays pending with the detail for zero-touch hosts, and device-scoped profiles are delivered

#### Scenario: Other hosts
- **WHEN** an enrollment isn't on SYSTEM
- **THEN** user-scoped profiles are delivered as before
