## ADDED Requirements

### Requirement: Runs only on a device being set up
fleetd SHALL run zero-touch only if it was installed from the provisioning files and Windows setup was running at its first start. It SHALL
decide this once and save it.

#### Scenario: Installed on a device in use
- **WHEN** the package is installed on a device that finished Windows setup
- **THEN** fleetd behaves as a regular install

#### Scenario: Regular package during Windows setup
- **WHEN** a regular fleetd package is installed while Windows setup is running, for example with Autopilot
- **THEN** fleetd doesn't ask for zero-touch, and the enrollment is a classic one

#### Scenario: Restart during setup
- **WHEN** the device restarts at any step
- **THEN** setup continues from that step

### Requirement: Run the setup experience at the sign-in screen
After the IdP sign-in, fleetd SHALL start the setup experience, show its progress in the web view, and offer the password step only when Fleet
says that every software install finished and that no device profile is pending.

#### Scenario: Everything succeeds
- **WHEN** all software installs finished, and every device profile is verified or failed
- **THEN** the progress page closes and the password step appears

#### Scenario: Profiles are still pending
- **WHEN** software installs finished and a device profile is still pending
- **THEN** the progress page stays until the profile is done

#### Scenario: Setup is still running after 3 hours and the fleet requires all software
- **WHEN** a software install or a device profile is still pending 3 hours after setup started, and the fleet requires all software
- **THEN** setup fails with "Setup couldn't finish. Contact your IT team.", the end user doesn't get to the password step, and fleetd
  reports the failure to Fleet

#### Scenario: Setup is still running after 3 hours and the fleet doesn't require all software
- **WHEN** a software install or a device profile is still pending 3 hours after setup started, and the fleet doesn't require all software
- **THEN** the password step appears, and the steps still running go on in the background

#### Scenario: A profile fails
- **WHEN** a device profile fails
- **THEN** setup continues to the password step, also if the fleet requires all software

#### Scenario: A required install fails
- **WHEN** a software install fails and the fleet requires all software
- **THEN** the device stays at the sign-in screen and tells the end user to contact their IT team

#### Scenario: An install that isn't required fails
- **WHEN** a software install fails and the fleet doesn't require all software
- **THEN** setup continues to the password step

### Requirement: Ctrl+Shift+X brings back the Windows sign-in screen
fleetd SHALL take the gate down for good when someone presses Ctrl+Shift+X at the sign-in screen, in every step: before the IdP sign-in,
during setup, after a failed install, and at the password step. It SHALL work without a connection to Fleet. It SHALL NOT change the hold in
Fleet, and MDM SHALL stay on.

#### Scenario: Managed local admin
- **WHEN** someone presses Ctrl+Shift+X and restarts the device as the screen says
- **THEN** Windows shows its normal sign-in options, and the managed local admin can sign in if the device has one

#### Scenario: Before the IdP sign-in
- **WHEN** someone presses Ctrl+Shift+X on a held host
- **THEN** the host stays held, and no profiles, scripts or software are sent

#### Scenario: Device is offline
- **WHEN** the key combination is pressed with no network
- **THEN** the gate still comes down

#### Scenario: After the IdP sign-in
- **WHEN** someone presses Ctrl+Shift+X during setup or after a failed install
- **THEN** the host keeps what Fleet already sent, and MDM goes on as on a regular host

### Requirement: Retire the unattend.xml account
fleetd SHALL change the password of the account that `unattend.xml` creates to a random one that it doesn't save, as soon as it sees the
account during Windows setup. It SHALL delete the account when the sign-in screen appears. It SHALL act only on an account that has both the
expected name and the expected description.

#### Scenario: During Windows setup
- **WHEN** fleetd has started and the account exists
- **THEN** within seconds the password from the file no longer works

#### Scenario: Sign-in screen appears
- **WHEN** Windows setup ends
- **THEN** the account is deleted, with its profile and the registry entry that hides it

#### Scenario: Restart during Windows setup
- **WHEN** the device restarts before Windows setup ends
- **THEN** fleetd changes the password again

#### Scenario: Setup ends early
- **WHEN** zero-touch is ended while Windows setup is still running
- **THEN** the account is still deleted once Windows setup ends

#### Scenario: A change fails
- **WHEN** changing the password or deleting the account fails
- **THEN** fleetd tries again until it works

#### Scenario: IT's own account has the same name
- **WHEN** a local account has the expected name and a different description
- **THEN** fleetd doesn't change or delete it

### Requirement: Clean up after setup
After the end user's first sign-in, or after zero-touch ended early, fleetd SHALL unregister the credential provider and its filter, delete
the hidden view account and its profile, and allow Shift+F10 again. It SHALL finish this after a restart, and then report the completion
unless setup ended early.

#### Scenario: End user reached the desktop
- **WHEN** the end user signed in to Windows
- **THEN** nothing of the sign-in screen components is registered, and Fleet shows setup as completed

#### Scenario: fleetd is uninstalled during setup
- **WHEN** fleetd is uninstalled while the gate is up
- **THEN** the credential provider and its filter are unregistered before their files are removed

### Requirement: Never lock people out
fleetd SHALL take the gate down when Fleet's config says the host's setup was canceled or has no zero-touch part, which is also the case
when Fleet is too old for it, when its saved state can't be read,
and when the WebView2 runtime is missing.

#### Scenario: Setting up after the IdP sign-in
- **WHEN** Fleet's config says the host is setting up
- **THEN** the gate stays up through setup, until the end user has chosen a password and signed in

#### Scenario: Fleet can't be reached
- **WHEN** fleetd hasn't received a config from Fleet
- **THEN** the gate stays up

#### Scenario: Older Fleet server
- **WHEN** the server's config has no zero-touch part
- **THEN** the gate comes down
