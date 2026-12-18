# How Fleet locks Windows hosts now, and why we changed it

*Fleet's old Windows lock could keep remote end users out after you unlocked their host. Here's what went wrong, what's changing in Fleet 5.1.0, and what the new lock still can't do.*

> Fleet 5.1.0 isn't out yet. It's targeted for early January 2027.

## Key takeaways

- **The old lock could strand remote workers.** It turned off cached logins, so end users off your network couldn't sign in again after an unlock.
- **Recovery was slow and manual.** One team spent 30 to 60 minutes per computer, and weeks overall, getting end users back in.
- **The new lock, coming in Fleet 5.1.0, blocks sign-in without touching cached logins.** Unlock puts everything back the way it was, so remote end users can sign in right away.
- **One limit remains.** An Active Directory group policy can overwrite the lock, so also disable the end user's account in Active Directory on those hosts.

<a purpose="cta-button" href="https://fleetdm.com/guides/lock-wipe-hosts">Learn how to lock a host</a>

## What went wrong

The old lock signed out all users, turned off cached logins, and shut down the host. Turning off cached logins meant Windows forgot the end user's credentials.

That's fine for a host in the office. But a remote end user with an Active Directory account needs those cached credentials to sign in when the host can't reach a domain controller. After an unlock, they were stuck. The help desk had to walk each person through recovery, one computer at a time.

## What's changing

Starting in Fleet 5.1.0, Fleet will lock a Windows host by blocking all sign-ins with the "Deny log on locally" and "Deny log on through Remote Desktop Services" policies. It will also disable local accounts and restart the host. It will leave cached logins alone.

When you unlock the host, Fleet will restore both policies to the values they had before the lock and re-enable the accounts it disabled. Remote end users sign in with their cached credentials, with no VPN or help desk call.

Hosts locked with the old lock can be unlocked after you upgrade to Fleet 5.1.0.

## What the new lock can't do yet

If an Active Directory group policy also sets "Deny log on locally" or "Deny log on through Remote Desktop Services", it can overwrite Fleet's lock the next time the host refreshes its policies. On these hosts, also disable the end user's account in Active Directory when you lock the host. We're tracking a fix in [#61962](https://github.com/fleetdm/fleet/issues/61962).

## See it live

Start with the guide to [lock and wipe hosts](https://fleetdm.com/guides/lock-wipe-hosts).

- **Get a demo** of Fleet: [fleetdm.com/contact](https://fleetdm.com/contact)

<meta name="articleTitle" value="How Fleet locks Windows hosts now, and why we changed it">
<meta name="authorFullName" value="Noah Talerman">
<meta name="authorGitHubUsername" value="noahtalerman">
<meta name="category" value="articles">
<meta name="publishedOn" value="2026-12-28">
<meta name="description" value="Fleet's old Windows lock could keep remote end users out after an unlock. What's changing in Fleet 5.1.0, and its remaining limit.">
