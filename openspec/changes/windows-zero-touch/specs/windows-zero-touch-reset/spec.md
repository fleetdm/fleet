## ADDED Requirements

### Requirement: A reset device goes through zero-touch again
A device set up with zero-touch SHALL come back to Fleet's sign-in page after Fleet's Reset action, or after Reset this PC with "Remove
everything" on the device. The server SHALL hold the host again until the IdP sign-in, and SHALL keep one host record for it.

#### Scenario: Reset after setup finished
- **WHEN** IT resets a device whose zero-touch setup finished
- **THEN** the device reaches Fleet's sign-in page, the host is held with a new sign-in token, and the next end user sets it up from there

#### Scenario: Reset after Ctrl+Shift+X before the IdP sign-in
- **WHEN** IT resets a device whose host is still waiting for the IdP sign-in
- **THEN** the device reaches Fleet's sign-in page, the hold and its token stay, and the IdP sign-in finishes setup

#### Scenario: Nothing left from before
- **WHEN** a reset device reaches the sign-in page
- **THEN** no account from the previous user or from `unattend.xml` is left, and its new MDM enrollment is moved to SYSTEM again

#### Scenario: Wipe action
- **WHEN** IT uses Fleet's Wipe action
- **THEN** zero-touch isn't expected to come back, because the wipe removes provisioning data

#### Scenario: Other devices
- **WHEN** a device that wasn't set up with zero-touch is reset
- **THEN** nothing changes for it
