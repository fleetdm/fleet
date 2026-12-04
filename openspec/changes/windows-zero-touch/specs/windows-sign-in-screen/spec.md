## ADDED Requirements

### Requirement: Only Fleet's tile during setup
While setup runs, Fleet's credential provider SHALL be the only way to sign in that the Windows sign-in screen offers, and its password
fields SHALL stay hidden until setup is done. In Safe Mode, Windows' own options SHALL be available.

#### Scenario: Waiting for the sign-in
- **WHEN** the device is at the sign-in screen before the IdP sign-in
- **THEN** no other user or sign-in option is shown

#### Scenario: Safe Mode
- **WHEN** the device starts in Safe Mode
- **THEN** the normal sign-in options are shown

### Requirement: The end user chooses a local password
When fleetd says setup is done, the credential provider SHALL ask the end user for a password, create a local standard user from their IdP
account, and sign them in. The lock screen SHALL NOT appear in between.

#### Scenario: Setup done
- **WHEN** every setup step finished
- **THEN** the end user sees the password fields, chooses a password, and reaches the desktop without signing in again

#### Scenario: Passwords don't match or Windows refuses the password
- **WHEN** the two passwords differ, or the password doesn't meet the device's policy
- **THEN** a message says so, both fields are cleared, and the end user can try again

### Requirement: The web view shows only Fleet and the IdP
The web view SHALL run as a hidden account without administrator rights, SHALL navigate only to the origins fleetd gives it, and SHALL block
new windows, downloads, file pickers, dialogs and browser shortcuts.

#### Scenario: A link to another site
- **WHEN** a page in the view links to a site that isn't Fleet's or the IdP's
- **THEN** the view doesn't open it

#### Scenario: Browser shortcuts
- **WHEN** someone presses Ctrl+P, F1 or Alt+F4
- **THEN** nothing happens, and typing with an AltGr keyboard layout still works

### Requirement: Built, signed and released on their own
The components SHALL be built for x64 and ARM64 in CI, signed, and released as the `windows-sign-in` TUF target. They SHALL depend on fleetd
only through files and process arguments, so they can be released separately.

#### Scenario: Release
- **WHEN** a `windows-sign-in-v*` tag is pushed
- **THEN** CI produces one signed archive for each architecture that the TUF release script accepts
