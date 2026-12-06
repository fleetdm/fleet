## ADDED Requirements

### Requirement: Hold a host that enrolls during Windows setup
The server SHALL hold a Windows host that asks for zero-touch when it enrolls, if Windows MDM is on and the license is Premium. No setting
SHALL be needed, and the hold SHALL NOT depend on the host's fleet. The hold SHALL be saved in the same transaction as the enrollment.

#### Scenario: New device
- **WHEN** fleetd from the provisioning files enrolls a new device during Windows setup
- **THEN** the host appears in Fleet with the status `awaiting_sign_in`

#### Scenario: Fleet requires end user authentication
- **WHEN** the host's fleet requires end user authentication
- **THEN** the enrollment isn't refused, and the host is held until the IdP sign-in

#### Scenario: fleetd without the provisioning files
- **WHEN** fleetd enrolls without asking for zero-touch
- **THEN** the host isn't held

#### Scenario: Enrolls again during setup
- **WHEN** a held host enrolls again before its sign-in
- **THEN** the hold and its sign-in token stay as they are

#### Scenario: Device past Windows setup
- **WHEN** a host that already reported osquery, and wasn't reset since, enrolls and asks for zero-touch
- **THEN** it isn't held, and the enrollment goes through end user authentication as usual
- **AND** this keeps anyone with an enroll secret and a host's UUID from holding a managed host and signing in as its end user

#### Scenario: Reset device
- **WHEN** a host back from a reset enrolls and asks for zero-touch
- **THEN** it's held from the start, with a new sign-in token

### Requirement: A held host gets nothing
While a host is held, the server SHALL NOT send it profiles, scripts or software, and SHALL NOT start its setup experience. Locking and
unlocking the host SHALL still work. Windows MDM enrollment and the managed local admin SHALL NOT be held.

#### Scenario: Profiles in the fleet
- **WHEN** a held host is enrolled in MDM and its fleet has profiles
- **THEN** none are sent

#### Scenario: Software queued
- **WHEN** an admin installs software on a held host
- **THEN** the install waits in upcoming activities and starts after the release

#### Scenario: Lost before the sign-in
- **WHEN** an admin locks a held host
- **THEN** the lock runs

### Requirement: Only the host's own IdP sign-in releases it
The server SHALL send each held host's fleetd a sign-in URL with a random single-use token, and SHALL release the host only after an IdP
sign-in that started with that host's current token.

#### Scenario: End user signs in
- **WHEN** the end user completes the IdP sign-in from the sign-in screen
- **THEN** the IdP account is recorded as the host's end user, the status becomes `released`, queued work starts, and fleetd is told

#### Scenario: Only the host UUID is known
- **WHEN** someone starts a sign-in with a held host's UUID and no token or a wrong one
- **THEN** the host isn't released and no end user is recorded

#### Scenario: Token used before
- **WHEN** a sign-in starts with the token of a host that was already released
- **THEN** it's refused

### Requirement: Setup experience starts at the release
The server SHALL allow the setup experience on a released host however long ago the host enrolled, for 24 hours after the release. Its
status SHALL list every script and say whether all software is required.

#### Scenario: Device sat in a drawer
- **WHEN** the end user signs in three days after the device enrolled
- **THEN** the setup experience runs

### Requirement: Setup waits for device profiles
The server SHALL report a released host's device-scoped profiles in the setup status, including ones it hasn't queued yet. Verifying,
verified and failed SHALL count as done. Profiles held because they're user-scoped SHALL NOT be waited for. Profiles SHALL stop blocking
setup 15 minutes after the release (the limit is proposed), and SHALL NOT block a host that isn't enrolled in Windows MDM.

#### Scenario: Profile not queued yet
- **WHEN** the host was just released and its fleet's profiles haven't been queued
- **THEN** they count as pending

#### Scenario: User-scoped profile
- **WHEN** the only pending profile is user-scoped
- **THEN** setup doesn't wait for it

#### Scenario: Profile never finishes
- **WHEN** a device profile is still pending 15 minutes after the release
- **THEN** it no longer blocks setup, and Fleet keeps delivering it

#### Scenario: Not enrolled in MDM
- **WHEN** the device was offline during Windows setup and isn't enrolled in Windows MDM
- **THEN** setup doesn't wait for profiles

### Requirement: Tell the end user when no IdP is connected
If no IdP is connected for end user authentication, the sign-in page SHALL say that the IT team needs to connect one. Once they do, the end
user SHALL be able to sign in from the same screen, without a restart.

#### Scenario: No IdP
- **WHEN** the end user selects Sign in on a held host and no IdP is connected
- **THEN** the page shows "Your IT team needs to connect an identity provider (IdP) in Fleet before you can sign in. Once they do, select
  Sign in again." and the host stays held

#### Scenario: IdP connected later
- **WHEN** an admin connects an IdP and the end user selects Sign in again
- **THEN** the IdP's sign-in page opens, and setup continues

#### Scenario: IdP removed while a device waits
- **WHEN** an admin removes the IdP while a host is held
- **THEN** it's allowed, and the device shows the message

#### Scenario: The sign-in fails for another reason
- **WHEN** an IdP is connected and the sign-in can't start
- **THEN** the page shows its general error, not the message about the IdP

### Requirement: Let a host go when zero-touch can't work
The server SHALL end the hold with the status `canceled` when Windows MDM is turned off or the license is no longer Premium. If the host's
fleet requires end user authentication and nobody has signed in with the IdP, fleetd SHALL still take the gate down, but the server SHALL
NOT send the host profiles, scripts or software. Moving a held host to another fleet SHALL NOT end the hold. There SHALL be no cancel button
or API.

#### Scenario: Windows MDM turned off
- **WHEN** Windows MDM is turned off while a host is held, and its fleet doesn't require end user authentication
- **THEN** the hold ends and fleetd takes the gate down

#### Scenario: Windows MDM turned off in a fleet that requires end user authentication
- **WHEN** Windows MDM is turned off while a host is held, and its fleet requires end user authentication
- **THEN** fleetd takes the gate down, and queued scripts and software aren't sent without an IdP sign-in

#### Scenario: Moved to another fleet
- **WHEN** an admin moves a held host to another fleet
- **THEN** the host stays held, and after the IdP sign-in it gets what its new fleet has

### Requirement: Activities are per host
The server SHALL create a `zero_touch_host_added` activity when a host is held for the first time or again after a reset. There SHALL be
no activity for turning zero-touch on or off.

#### Scenario: New zero-touch host
- **WHEN** a host is held at its first enrollment
- **THEN** one `zero_touch_host_added` activity appears in the global feed and in the host's activity

#### Scenario: Enrolls again during setup
- **WHEN** the same host enrolls again while it's held
- **THEN** no second activity is created
