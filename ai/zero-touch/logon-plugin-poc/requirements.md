# Flow C requirements for the production version

Decisions made while fine-tuning the POC (iterations 1 to 7). Each links to where the POC shows it. Results: [results.md](results.md).

## End user experience

1. **Windows setup looks normal.** The end user goes through the usual OOBE pages (region, keyboard). Fleet doesn't hide them, and the demo videos show them (iteration 7).
2. **OOBE ends at the sign-in screen, with Fleet's page on it.** No auto-logon and no temporary account the end user sees. The page runs in a web view on the sign-in desktop under a hidden low-privilege account (iteration 5, [web/README.md](web/README.md)).
3. **The IdP sign-in happens in that web view**, on Fleet's own end user authentication page ("Authentication required", Sign in), then the IdP's form (iteration 6).
4. **Then Fleet's setup page shows the setup experience live** (software, scripts), and the password fields stay hidden until it's done (the hard gate).
5. **No lock screen between setup and the password step.** The end user lands on the password fields with the cursor in the first one (iteration 6: one Ctrl key press from SYSTEM).
6. **The password step offers only Fleet's tile.** No "Other user" tile and no other credential provider while the gate is up (product request, iteration 7: a credential provider filter in the same DLL). This also closes iteration 1's bypass, where "Other user" let anyone past the gate.
7. **Fleet Desktop works on the end user's desktop** right after the first sign-in (tray icon, My device).

## Device management

8. **fleetd and Windows MDM enroll during OOBE**, under OOBE's account (`defaultuser0`), before the end user signs in (iterations 2 to 5 and 7).
9. **Fleet holds profiles and setup software until the IdP sign-in**, then releases them while the device is still at the sign-in screen. Device-scoped profiles are verified before the end user has an account (iteration 7).
10. **Known gap: user-scoped profiles.** The OOBE enrollment belongs to `defaultuser0`, so user-scoped profiles don't reach the end user (iteration 2). Iteration 6 fixed this by enrolling MDM after the first sign-in, but that moves profiles outside the gate and was rejected (requirement 8). Unenrolling and re-enrolling as the end user is ruled out (it rolls back profiles and certificates). Every user of the device needs user-scoped profiles. Iteration 8 found Windows serves them only to the enrollment's one bound account, and that moving the binding (two registry values) works without unenrolling. The proposal is in [user-scoped-profiles.md](../user-scoped-profiles.md).

## Server work the POC stands in for

Iteration 7 uses Fleet's real SSO and account linking; a rig script does the rest from outside Fleet:
- **Hold an enrolled host until its end user signs in.** For example, a fleet setting: hosts enroll (fleetd and MDM) but get no profiles or setup software until an IdP account is linked. The POC enrolls into an empty hold fleet 67 and transfers the host to fleet 66.
- **Let an enrolled, held host start the `setup_experience` SSO.** Today Fleet accepts it only for a device it just answered with `END_USER_AUTH_REQUIRED` (an `eua_pending:<uuid>` record); the POC writes that record for the held host.
- **On the SAML callback, release the host and record its end user.** Fleet links the account (`host_mdm_idp_accounts`) but records the end user (`host_emails`, which the device API's `end_users` reads) only when fleetd enrolls. The POC inserts that row, then transfers the host.
- **Tell fleetd** so it starts the setup experience right away (the POC agent polls `setup_experience/init` until it's enabled).

## Constraints found along the way

- The web view must run below normal priority at the sign-in screen, or it starves setup on machines without a GPU (iteration 6).
- fleetd must not open its own end user authentication browser during OOBE (iteration 6: Edge over OOBE every 5 minutes). In the hold flow it doesn't, since the host enrolls without end user authentication.
- A real IdP lives on its own origins: the view's navigation allowlist has to come from Fleet's IdP settings, and help or password-reset links need a decision (iteration 6).
- Deleting the profile of the account an MDM enrollment is bound to deletes the enrollment and rolls back device policies, and Fleet doesn't notice (iterations 8 and 10; deleting only the account doesn't). Never leave it bound to `defaultuser0` or any account whose profile may be deleted; SYSTEM or the managed admin are the candidates.
- Shift+F10 during OOBE opens an administrator prompt, and Windows Recovery's Command Prompt can edit an unencrypted OS volume, gate state included (iteration 10). Production turns off Shift+F10 (`DisableCMDRequest.TAG`), turns BitLocker on before the gate, and doesn't trust gate state an offline edit can change.
- With the filter, the IT admin's hidden account can't sign in at the console while the gate is up. A product needs a break-glass path (for example a Fleet-issued unlock, or the filter lifting when the gate fails).
