# Q1: can Fleet's setup experience live inside Windows OOBE?

Research for [#58692](https://github.com/fleetdm/fleet/issues/58692), condition of satisfaction 1. Goal stated in the issue: "Put a Fleet page inside Windows' own setup screens, the way Autopilot's Enrollment Status Page (ESP) works. No temporary account and no visible handoff."

Labels: **[Doc]** Microsoft or vendor documentation, **[Live]** reproduced on our rig (see [experiments.md](experiments.md)), **[Code]** Fleet source, **[Comm]** community report, **[Inf]** inference.

## Short answer

**No, not without Entra ID.**

1. **The ESP is documented only for Entra join, Autopilot and co-management.** Even there, it shows Microsoft's progress UI with counts; it can't render Fleet's page. [Doc]
2. **No supported OOBE extension point can host third-party UI.** That covers oobe.xml, the unattend OOBE settings, .ppkg `ProvisioningCommands`, `RunSynchronous` and `SetupComplete.cmd`. [Doc]
3. **The unsupported route also fails on 25H2.** Windows that fleetd launches into the OOBE session, as `defaultuser0` or as SYSTEM, even TopMost, **stay hidden behind the OOBE card**. Only processes OOBE starts itself (Shift+F10) draw on top. [Live, Run C]
4. **No competitor does it either.** Workspace ONE, MDT, Hexnode, JumpCloud and Applivery all use either an auto-logged-on local staging account (the POC's pattern) or the normal first desktop. [Doc] [Comm]

What *is* possible during OOBE, headless:

- fleetd can already be installed (Run H: .ppkg during specialize).
- Orbit enrolls in Fleet, and **Windows MDM enrollment succeeds inside OOBE** (Run G). Profiles started arriving before the first account existed.

So Fleet can start working during OOBE. It just can't show anything or make OOBE wait. [Live]

The realistic ways to shrink the visible handoff:

- the supported polish in [section 6](#6-making-the-pocs-handoff-less-visible-cheap-supported);
- longer term, a logon-screen credential provider ([section 5](#5-the-realistic-way-to-remove-the-temporary-account-a-credential-provider)). That removes the temporary account entirely and also serves #57799 (keep the Windows password in sync with the IdP password).

## 1. The ESP is an Entra-only surface

**What Microsoft documents.** [Doc]

- The ESP "can be deployed during the default out-of-box experience (OOBE) for Microsoft Entra join, and any Windows Autopilot provisioning scenario." ([Intune ESP](https://learn.microsoft.com/en-us/intune/device-enrollment/windows/setup-status-page))
- The other documented trigger is ConfigMgr co-management. "ESP doesn't apply to a Windows device that was enrolled with Group Policy (GPO)." ([ESP troubleshooting](https://learn.microsoft.com/en-us/troubleshoot/mem/intune/device-enrollment/understand-troubleshoot-esp))
- The DMClient CSP nodes Fleet already uses are scoped to Entra in their own descriptions ([DMClient CSP](https://learn.microsoft.com/en-us/windows/client-management/mdm/dmclient-csp)):
  - `BlockInStatusPage`: "whether or not the MDM progress page is blocking in the Microsoft Entra joined or DJ++ case".
  - `SkipDeviceStatusPage`: "skips after Microsoft Entra joined or Microsoft Entra hybrid joined in OOBE".
- Bulk enrollment through a provisioning package (the only MDM enrollment a .ppkg can do without Entra) accepts `AuthPolicy` `OnPremise` or `Certificate` only. That rules out any web view, and the ESP is never mentioned ([Provisioning CSP](https://learn.microsoft.com/en-us/windows/client-management/mdm/provisioning-csp), [bulk enrollment](https://learn.microsoft.com/en-us/windows/client-management/bulk-enrollment-using-windows-provisioning-tool)).
- Even Microsoft's Entra-join .ppkg flow for schools has no ESP: "After the device arrives at the logon screen Intune will continue to apply policies and install applications in the background." ([enroll-package](https://learn.microsoft.com/en-us/education/windows/tutorial-school-deployment/enroll-package))

**What the ESP can show, even where it exists.** The MDM can:

- set `CustomErrorText`;
- register tracked items through EnrollmentStatusTracking, which the ESP shows as counts;
- choose the failure buttons.

No node takes a URL or HTML ([EnrollmentStatusTracking CSP](https://learn.microsoft.com/en-us/windows/client-management/mdm/enrollmentstatustracking-csp)). So even with Entra, the mockup in #58692 (Fleet's own software list inside the OOBE card) isn't achievable through the ESP. Fleet would get Microsoft's three-phase ESP with counts. [Doc]

**Where Windows renders MDM-hosted web pages in OOBE.** Only during Entra join: "The enrollment flow provides an opportunity for the MDM service to render its own UI, using a web view ... in Windows 11 the web view is rendered within an iframe" ([Entra integration](https://learn.microsoft.com/en-us/windows/client-management/azure-active-directory-integration-with-mdm)). That is Fleet's Terms of Use page today. It renders once, before enrollment, not as a progress page. [Doc] [Code]

**Fleet's own ESP gate.** `storeWindowsMDMEnrolledDevice` sets `awaiting_configuration=Pending` only when `enrollType == WindowsMDMEnrollTypeAutomatic && isInOOBE` (`server/service/microsoft_mdm.go`). `authBinarySecurityToken` accepts exactly two token types: an orbit node key (programmatic) or an Entra JWT (automatic). So Fleet couldn't even accept a .ppkg bulk enrollment (`OnPremise` with a static secret) without new server-side auth. [Code]

**Inference, partly live.** The device-phase ESP is a CloudExperienceHost page inside the Entra join page sequence, and an MDM-only enrollment has no step that hands off to it. [Inf]

- In Run G, fleetd's programmatic MDM enrollment happened *during* OOBE: Fleet recorded `not_in_oobe=0`. OOBE carried on with no ESP.
- Fleet sent no `FirstSyncStatus` hold commands in that run, because Fleet's gate is `Automatic` only. So "would Windows honor the holds for a non-Entra enrollment made inside OOBE" is still untested. It would need a server branch that treats `Programmatic && inOOBE` as `Pending`. [Live] [Code]
- Microsoft scopes `BlockInStatusPage` and `SkipDeviceStatusPage` to the Entra and DJ++ cases, so I'd expect no effect, and it would be unsupported even if it worked. [Inf]

## 2. Supported OOBE extension points can't host Fleet's UI

| Mechanism | When | UI | Context | Notes |
|---|---|---|---|---|
| oobe.xml OEM registration pages | Last OOBE screens | Fixed template: title, customer-info fields, 3 checkboxes, links to local `linkfileN.html` | n/a | Data is encrypted to an OEM public key and collected later by an OEM Store app or service. OOBE doesn't wait on it ([doc](https://learn.microsoft.com/en-us/windows-hardware/customize/desktop/oem-registration-pages-in-windows-11)) |
| oobe.xml EULA, defaults, HID pairing | OOBE | Text and images only | n/a | ([doc](https://learn.microsoft.com/en-us/windows-hardware/customize/desktop/oobexml-in-windows-11)) |
| Unattend `OOBE` settings | OOBE | Hide or show Microsoft pages only | n/a | ([doc](https://learn.microsoft.com/en-us/windows-hardware/customize/desktop/unattend/microsoft-windows-shell-setup-oobe)) |
| Unattend `RunSynchronous` (specialize) | Before OOBE | None | SYSTEM | ([doc](https://learn.microsoft.com/en-us/windows-hardware/customize/desktop/unattend/microsoft-windows-deployment-runsynchronous)) |
| .ppkg `ProvisioningCommands` | During OOBE, right after the package applies, before the account pages | None (30 min timeout) | SYSTEM | ([doc](https://learn.microsoft.com/en-us/windows/configuration/provisioning-packages/provisioning-script-to-install-app)) |
| `FirstLogonCommands` | After OOBE, before the desktop shows | Whatever the command opens | The logging-on user, elevated if admin | "Windows 10 doesn't support setting a custom shell prior to OOBE." ([doc](https://learn.microsoft.com/en-us/windows-hardware/customize/desktop/unattend/microsoft-windows-shell-setup-firstlogoncommands)) |
| `SetupComplete.cmd` | End of setup | Hidden | SYSTEM | "disabled when using OEM product keys, except on Enterprise editions" ([doc](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/add-a-custom-script-to-windows-setup)), so it's useless on OEM Pro laptops |
| `ms-cxh://` deep links | Undocumented | Microsoft pages | n/a | Unsupported |

Windows also enforces "a post-OOBE quiet period, during which no apps automatically launch to show any user interface" ([doc](https://learn.microsoft.com/en-us/windows-hardware/customize/desktop/customize-oobe-in-windows-11)). It applies to apps auto-launching on the end user's first desktop. [Doc]

## 3. Painting over OOBE from fleetd (unsupported)

OOBE runs CloudExperienceHost in an interactive session that belongs to a temporary local admin, `defaultuser0`. [Comm] [Live]

- Live, Run C: session 1 is `defaultuser0` from the first OOBE page until "Getting things ready". The OOBE UI is `WWAHost.exe` running as `defaultuser0`, next to an `explorer.exe`.
- `defaultuser0` is deleted at the end of OOBE, and the auto-logon user gets a new session (2).

A SYSTEM service can start a process in that session with `CreateProcessAsUser`. Fleet's own provisioning-package guide already hit this by accident: fleetd opened a URL during OOBE and Windows showed "Get an app to open this 'https' link" (`articles/preinstall-fleets-agent-on-windows-with-a-provisioning-package.md`). [Code]

**Live result (Run C, Windows 11 Pro 25H2 26200.9974, at the region page):**

| Launched into session 1 by a SYSTEM service | Process | Visible over OOBE? |
|---|---|---|
| `cmd.exe` with the `defaultuser0` token (`WTSQueryUserToken`) | runs as `ZTOEM\defaultuser0` | **No** |
| PowerShell WinForms window, `TopMost=true`, `Activate()` on show, with the `defaultuser0` token | runs | **No** |
| Same window as SYSTEM (token session id swapped to 1) | runs as `NT AUTHORITY\SYSTEM` | **No** |
| `msedge.exe --kiosk ...` with the `defaultuser0` token | exits within seconds | No |
| `osk.exe` (signed UIAccess app) | refused: "requires elevation"; via `cmd /c start` it never started | No |
| Shift+F10, launched by OOBE itself | `Administrator: cmd.exe` | **Yes**, but keyboard focus stays with OOBE until clicked |

So a background agent can't put a window in front of OOBE on current builds. The only window that appears is one OOBE starts itself.

The probing also left OOBE in a bad state once: the next page showed "Something went wrong, OOBEKEYBOARD" until "Try again". Fighting OOBE for focus or z-order is the kind of thing that breaks OOBE for the end user.

Why this isn't a product path even where it works: [Doc] [Comm] [Inf]

- Microsoft blocks WebView2 under SYSTEM: "too great a risk if compromised" ([WebView2Feedback #1907](https://github.com/MicrosoftEdge/WebView2Feedback/issues/1907)). A browser launched as SYSTEM in OOBE would hand the end user a SYSTEM file dialog.
- The `defaultuser0` session is itself a local admin. Public research shows breakouts from OOBE into an admin shell ([cybersecuritynews](https://cybersecuritynews.com/breaking-windows-out-of-box-experience/)). Shift+F10 is disabled only with `DisableCMDRequest.TAG` ([oofhours](https://oofhours.com/?p=1549)).
- Nothing guarantees z-order or focus against CloudExperienceHost, and OOBE has no notion that it should wait for Fleet. The window vanishes when `defaultuser0` is torn down at the end of OOBE.
- MDM enrollments are bound to the user session they're made in. Live:
  - **Run G:** an enrollment made inside OOBE was bound to `defaultuser0`, and it kept working after OOBE deleted that account.
  - **Run H2:** an enrollment made in the `fleet-provision` session was **deleted by Windows** when the POC-style teardown removed that account. See [experiments.md](experiments.md#run-h2-oem-sealed-device-same-two-ppkg-locations-plus-a-firstlogoncommands-fallback-the-unattend-only-path), and the #57796 note in the [README](README.md).

## 4. What competitors do

No vendor I could find gets custom UI into OOBE without Entra. [Doc] [Comm]

- **Workspace ONE Drop Ship (Online and Offline).**
  - Uses a .ppkg plus unattend.xml and an auto-logged-on local staging user. Online "only supports AD domain join and workgroup scenarios" ([oofhours](https://oofhours.com/2024/08/12/windows-device-provisioning-with-workspace-one-part-4-other-provisioning-scenarios/)).
  - A community build replaces `explorer.exe` with a progress app via Shell Launcher v2 ([workspacewannes](https://workspacewannes.be/custom-dropship-provisioning-revisited/)). That is the same pattern as Fleet's POC kiosk.
- **MDT.** "will auto-logon Windows using the local Administrator account in order to run its task sequence" ([doc](https://learn.microsoft.com/en-us/archive/blogs/deploymentguys/back-to-basics-1-locking-the-computer-during-deployment)). Same pattern.
- **ConfigMgr.** TSProgressUI runs in WinPE or pushes into a user session from SYSTEM. "Unless you boot and execute your TS UI in WinPE, no one will see it" ([doc](https://learn.microsoft.com/en-us/archive/blogs/cameronk/creating-a-user-interactive-task-sequence-experience)).
- **Hexnode, JumpCloud, Applivery, Iru (Kandji), NinjaOne, ManageEngine.**
  - Hexnode, JumpCloud and Applivery use a .ppkg, then the normal desktop.
  - Applivery notes an enrollment made from OOBE "gets tied to that temporary session and is silently removed", and enrolls from a RunOnce at first logon instead ([Applivery](https://docs.applivery.com/en/device-management/windows/enrollment/provisioning-package-enrollment.md)).
  - Iru supports Autopilot or a manual portal only.

## 5. The realistic way to remove the temporary account: a credential provider

The only shipping pattern that drops the temporary desktop is a Windows **credential provider**: IdP sign-in on the Windows logon screen. [Doc] [Comm] [Inf]

- **Google Credential Provider for Windows (GCPW)** ([doc](https://support.google.com/a/answer/9250915)):
  - Supported on Pro and Enterprise (no ARM), with no domain join.
  - "Add Work Account" on the logon screen; "A new Windows profile is created".
  - Runs Chrome for the sign-in under a hidden low-privilege local `gaia` account, not SYSTEM ([Bitdefender analysis](https://www.bitdefender.com/en-us/blog/businessinsights/the-chain-reaction-new-methods-for-extending-local-breaches-in-google-workspace)).
- **JumpCloud self-service account provisioning** ([doc](https://jumpcloud.com/support/get-started-self-service-account-provisioning)):
  - Sign-in at the logon screen uses a JumpCloud password or redirects to an external IdP, shows "Setting up local account" and creates the account.
  - With an external IdP, users then "create a local password", the same as the POC's password page.
  - "Active Directory (AD) and Entra ID joined devices aren't supported"; Home isn't supported.
- **Okta Desktop MFA** needs AD or Entra join. Okta's Desktop Password Sync is macOS-only ([doc](https://help.okta.com/oie/en-us/content/topics/oda/windows-mfa/configure-win-mfa.htm)).

What that would look like for Fleet [Inf]:

1. Unattend hides every OOBE page except the network page and creates no visible account.
2. The device lands on the logon screen, where a Fleet credential provider tile opens the IdP sign-in.
3. fleetd creates the local user from the IdP identity and signs them straight in.
4. The setup experience runs on the user's own first desktop.

It's also the only route to #57799 (keep the local password in sync with the IdP password), though not enough on its own: with SAML, Fleet never sees the IdP password. The full comparison with the temporary account is in the [README](README.md#logon-screen-plugin-vs-temporary-account).

The cost is large:

- a native COM DLL loaded by LogonUI (C++ or Rust, not Go);
- a low-privilege helper account to host the browser;
- signing;
- a much larger security review surface, since a crash or bug at the logon screen can lock users out.

It is a separate project, not a variant of the POC.

## 6. Making the POC's handoff less visible (cheap, supported)

The POC already has no Explorer: a full-screen Edge kiosk on the hidden `fleet-provision` account. The remaining visible seams are:

1. the OOBE-to-desktop transition ("Hi", first-logon animation);
2. the logoff to the sign-in screen at the end;
3. the end user typing their new password.

Supported knobs [Doc] [Inf]:

- **Shell Launcher v2** or the `Winlogon\Shell` value for `fleet-provision` only. The custom shell (fleetd's UI or Edge kiosk) starts instead of Explorer, so there's no desktop flash and no taskbar. This is the documented version of the POC's `HideDesktop`, and it is what the Workspace ONE community build uses.
- **`EnableFirstLogonAnimation=0`** (Policies\System). Removes the "Hi / Getting things ready" animation before the temp account's shell appears.
- **Visual continuity.** Fleet's kiosk page can use the OOBE look: card on the blurred-wallpaper background, as in the #58692 mockup. The end user can't tell the setup moved from OOBE to a desktop session.
- **Ending the flow.** After account creation, sign the new user in automatically once: set one-shot AutoAdminLogon for the new user with the password they just chose, then clear it. That removes the "type your new password right after choosing it" step. It needs a security review, since the password briefly sits in the Winlogon registry, which is the same exposure the provisioning account already has.

None of this removes the temporary account. It removes the parts of it the end user can see.
