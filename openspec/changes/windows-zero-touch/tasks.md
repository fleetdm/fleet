Each group is one pull request off `main`, unless it says otherwise. "Draft PR" is #60106. Groups 1, 2, 3 and 6 can start now. Groups 4 and
5 need group 3 and can then go in parallel. Group 7 needs group 4.

## 1. Fixes that don't depend on the feature

- [ ] 1.1 End user sign-in page: let the Sign in button retry a failed attempt, with an error message (draft PR, `MDMAppleSSOPage`)
- [ ] 1.2 `BuildMSI`: copy the target list so one package's options don't leak into the next (draft PR, `maps.Clone`)

## 2. Native sign-in components

- [ ] 2.1 Bring over `orbit/windows-sign-in`, its CI workflow, the `.tar.gz` support in `fleetctl updates add`, and the TUF release script
  and its README
- [ ] 2.2 Get the first MSVC build for x64 and ARM64 through CI, with signing (so far only a GNU build has run on a device)
- [x] 2.3 Probe on the VM: register Ctrl+Shift+X from a SYSTEM process on the sign-in desktop, over the web view and over the password step.
  Pick between D5 and its fallback (D5 works, see its probe result)
- [ ] 2.4 Add the break-out message to the credential provider's tile: show the `status` that fleetd writes with the `done` phase
- [ ] 2.5 Code review by someone who hasn't worked on it, focused on what runs inside LogonUI
- [ ] 2.6 Publish the `windows-sign-in` TUF target

## 3. Contract and SYSTEM binding

- [ ] 3.1 Add the wire format: the enroll flag, the `windows_zero_touch` orbit config object, the enrollment account and result
  requests, and the `client` methods
- [ ] 3.2 Migration: `mdm_windows_enrollments.account_sid`
- [ ] 3.3 Server: record the reported account, stop reading the login status as a person for enrollments on SYSTEM, and hold
  user-scoped profiles with their own detail
- [ ] 3.4 Accept the report only from a Windows host that owns its hardware UUID's enrollment, and never for an Entra ID enrollment. 4.15
  limits it further
- [ ] 3.5 fleetd: `BindFleetMDMEnrollmentToSystem`, with no caller yet
- [ ] 3.6 Datastore and service tests, with existing user-scope tests unchanged

## 4. Server: hold and sign-in

- [ ] 4.1 Migration: `windows_zero_touch_hosts`, with a current timestamp and the title that `AddMigration` now takes
- [ ] 4.2 Hold at enrollment, in the enrollment transaction: fleetd asks, Windows MDM on, Premium. No setting
- [ ] 4.3 Write the profile hold again for the reconciler's `host_mdm_uuid_owners` query, and check the query plan
- [ ] 4.4 Hold upcoming activities except lock and unlock, and start the queue at the IdP sign-in
- [ ] 4.5 Sign-in token, checked at the start of the sign-in and in the SAML callback; record the end user; end the hold (`setting_up`)
- [ ] 4.6 Setup experience: not while held, and allowed for 24 hours after the IdP sign-in
- [ ] 4.7 End the hold when Windows MDM is turned off or Premium is gone. If the fleet requires end user authentication, take only the gate
  down and keep holding profiles, scripts and software. Keep the hold when the host moves to another fleet
- [x] 4.8 No `zero_touch_host_added` activity in the first release
- [ ] 4.9 Own error when a held host starts a sign-in and no IdP is connected, so the page can tell it from other failures
- [ ] 4.10 Leave out the setting: app config, fleets, GitOps, `generate-gitops`, its test data, the IdP checks, and the enabled and disabled
  activities
- [ ] 4.11 Leave out the cancel endpoint, its `api_endpoints.yml` entry and the `canceled_windows_zero_touch` activity. Keep the `canceled`
  status for 4.7
- [ ] 4.12 Datastore and integration tests for every scenario in `windows-zero-touch-hold`
- [ ] 4.13 Changes entry for the story
- [ ] 4.14 Device profiles in the setup status (D10): queue missing ones, leave out held user-scoped ones, list them for 24 hours after the IdP sign-in, and
  skip hosts that aren't enrolled in Windows MDM
- [ ] 4.15 Accept a report of SYSTEM only from a host with a zero-touch record, so that no other host can use it to keep user-scoped
  profiles away

## 5. fleetd

- [x] 5.1 Bring over `orbit/pkg/zerotouch`, the hidden broker command, the wiring in `orbit.go` after the early update check, and the
  `windows-sign-in` target
- [x] 5.2 Ctrl+Shift+X in every step, offline too, following 2.3. Take the gate down and save that, without telling Fleet
- [x] 5.3 `unattend.xml` account: new `System` method that changes the password, called on every step before the phase switch
- [x] 5.4 `unattend.xml` account: new `System` method that deletes the account, its profile and its `SpecialAccounts\UserList` entry once
  Windows setup ended. The runner isn't finished until it's gone
- [x] 5.5 Reserve the account's name in `reservedUsernames`
- [x] 5.6 Runner tests: password changed before the delete; no delete during Windows setup; ending early during Windows setup still deletes
  later; failures retried; a restart in each phase; break-out in each phase
- [x] 5.7 `orbit/changes` entry
- [x] 5.8 Password step only once no profile in the setup status is pending; a failed profile doesn't block. Tests for pending, failed and
  none

## 6. Packaging and provisioning folder

- [ ] 6.1 Bring over the MSI changes: sign-in components bundled, Shift+F10 off, cleanup at uninstall
- [ ] 6.2 (Later, question D) Investigate the .ppkg, and try the folder's files on a device from a reseller or OEM that was sealed again at
  the factory, and write down which devices are supported
- [ ] 6.3 (Later, question D) Choose the command's name
- [ ] 6.4 Generate `unattend.xml` for x64 and ARM64: install the MSI during Windows setup, skip the account page, create the account with
  the name and description from 5.3 and a random password
- [ ] 6.5 Try the account as a standard user on the VM, and use that if Windows still skips its account page
- [ ] 6.6 Write the install script and the README, with the managed local admin warning
- [ ] 6.7 (Question I) If Windows 10 is in: check WebView2's license terms and its installer during Windows setup, then add it to the folder
- [ ] 6.8 Tests for the generated files and for an unchanged regular MSI

## 7. Frontend

- [ ] 7.1 Show the host's zero-touch state as a tag on host details
- [x] 7.2 No `zero_touch_host_added` activity in the first release
- [ ] 7.3 Sign-in page: show the message about the missing IdP for 4.9's error. The Sign in button retries (1.1)
- [ ] 7.4 Leave out the setting and the cancel action, modal and activity

## 8. End to end

- [ ] 8.1 Full run on the VM from a generated folder: sign-in, settings and software, password, desktop, MDM still on
- [ ] 8.2 The password from `unattend.xml` stops working during Windows setup; the account is gone at the sign-in screen; Windows doesn't
  bring back its account page, also after a restart during setup
- [ ] 8.3 Ctrl+Shift+X in each step, online and offline
- [ ] 8.4 A required install fails: the device stays blocked, and the key combination gets IT in through the managed local admin
- [ ] 8.5 Ctrl+Shift+X before the IdP sign-in: nothing is sent to the host, and resetting the device brings back the sign-in page
- [ ] 8.6 Real hardware, ARM64, and a real IdP with MFA. Check for "This URL is invalid or expired" after the sign-in, which the story
  reports
- [ ] 8.7 One-time enroll secrets on: a new device works, and a reimaged or reset one behaves as group 10 decided
- [ ] 8.8 Released fleetd with the new server, and new fleetd with a released server
- [ ] 8.9 No IdP connected: the message shows on the device; after connecting one, the same screen signs in without a restart
- [ ] 8.10 Classic enrollments aren't held: the zero-touch package on a device already set up, and a regular package during Windows setup
- [ ] 8.11 A slow profile delays the password step, a failing one doesn't block it, and a stuck profile or install fails setup after 3 hours when all software is required, and lets the end user in otherwise

## 9. Docs and follow-ups

- [ ] 9.1 User-facing docs in a separate PR: the guide, supported devices, the managed local admin, the IdP requirement, and the limits on
  user-scoped profiles, reimaged devices, MDM enrollments after setup, and Ctrl+Shift+X before the IdP sign-in
- [ ] 9.2 File follow-ups: the .ppkg investigation, unlinking the old MDM enrollment after a Fleet wipe, and
  the Windows Hello PIN if it isn't in the first release

## 10. Reset

- [ ] 10.1 On a VM set up from the folder, try Fleet's Reset action and Reset this PC with "Remove everything", after a finished setup and
  after Ctrl+Shift+X before the IdP sign-in. Record which files survive, which ones Windows applies again, and what the device shows
- [ ] 10.2 Put the files where both resets apply them again, in the folder from group 6, and change fleetd if it needs to
- [ ] 10.3 Server: a reset host is held again, keeps one host record, and is moved to SYSTEM again. Integration tests for a finished setup
  and for a host still waiting
- [ ] 10.4 Product decides on "Keep my files" and on one-time enroll secrets; implement the decisions
- [ ] 10.5 Docs: which reset to use, and what the end user sees
