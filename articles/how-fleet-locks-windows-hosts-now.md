# How Fleet 5.1.0 changes Windows lock

Fleet’s old Windows lock turned off cached logins. For remote end users with an Active Directory account, that meant they couldn’t sign in after an unlock, because their computer couldn’t reach a domain controller. One IT team spent 30 to 60 minutes on each computer getting end users back in.

Fleet 5.1.0, targeted for early January 2027, changes how the lock works:

- **Lock** blocks all sign-ins with the “Deny log on locally” and “Deny log on through Remote Desktop Services” policies, disables local accounts, and restarts the host. Cached logins stay on.
- **Unlock** puts both policies and accounts back the way they were. Remote end users sign in right away, with no VPN or help desk call.

Hosts locked with the old lock can still be unlocked after you upgrade.

> **Note:** An Active Directory group policy that also sets these policies can overwrite Fleet’s lock. On these hosts, also disable the end user’s account in Active Directory. We’re [tracking a fix](https://github.com/fleetdm/fleet/issues/61962).

Learn more in the guide to [lock and wipe hosts](https://fleetdm.com/guides/lock-wipe-hosts).

<meta name="articleTitle" value="How Fleet 5.1.0 changes Windows lock">
<meta name="authorFullName" value="Noah Talerman">
<meta name="authorGitHubUsername" value="noahtalerman">
<meta name="category" value="articles">
<meta name="publishedOn" value="2026-12-18">
<meta name="description" value="Fleet’s old Windows lock could keep remote end users out after an unlock. Here’s how Fleet 5.1.0 fixes it.">
