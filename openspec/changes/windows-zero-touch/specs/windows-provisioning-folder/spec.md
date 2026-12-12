## ADDED Requirements

### Requirement: Generate a folder for new devices
`fleetctl` SHALL generate a folder with the fleetd MSI, `unattend.xml`, a script that puts the files in place on a device, and a README. It
SHALL work on macOS, Windows and Linux, for x64 and ARM64. The command's name is open question D.

#### Scenario: Generate
- **WHEN** an admin runs the command with the Fleet URL and an enroll secret
- **THEN** the folder has everything a supported device needs, and the README says which devices are supported and how to use the files

#### Scenario: Set up a device from the folder
- **WHEN** the script has put the files on a new device and the device is turned on
- **THEN** Windows setup installs fleetd and skips the account page, and the device reaches Fleet's sign-in page

### Requirement: The MSI works offline
The MSI SHALL include the sign-in screen components, so that the gate is up even if the device has no network during Windows setup. It SHALL
turn off Shift+F10 until setup is done.

#### Scenario: No network during Windows setup
- **WHEN** the device reaches the sign-in screen without having been online
- **THEN** Fleet's tile is the only option shown

### Requirement: The account's password isn't shared between folders (proposed)
`fleetctl` SHALL generate a new random password for the account in `unattend.xml` each time it generates a folder. The account SHALL have
the name and description that fleetd looks for.

#### Scenario: Two folders
- **WHEN** the command runs twice
- **THEN** the passwords in the two files differ

### Requirement: The README warns about IT's way in
The README SHALL recommend turning on the managed local admin in Fleet before handing out devices, and SHALL say that without it the key
combination can lead to a device that nobody can sign in to.

#### Scenario: Managed local admin off
- **WHEN** an admin reads the README before setting up devices
- **THEN** it tells them what happens on a device without a managed local admin and how to turn it on

### Requirement: Other packages don't change
Packages generated without zero-touch SHALL be the same as before.

#### Scenario: Regular MSI
- **WHEN** an admin runs `fleetctl package --type=msi` without the zero-touch option
- **THEN** the package has no sign-in screen components and doesn't turn off Shift+F10
