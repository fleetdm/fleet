# Crypto agility is a device management problem

*The move to post-quantum cryptography won't be finished by a standards body or a cloud provider. It finishes when every laptop, server, and phone you manage has the new software and the new certificates, and someone has to roll that out.*

## Key takeaways

- **The migration lands on your devices.** Standards and cloud services can change centrally, but key exchange lives in each device's OS and libraries, and identity lives in certificates installed on each device.
- **Update speed is a cryptography control now.** Post-quantum key exchange arrives through OS and OpenSSH updates, so the hosts that lag on patches are the hosts that lag on post-quantum protection.
- **Short-lived, auto-renewed certificates make the algorithm swap routine.** When certificates renew on a schedule, changing the algorithm becomes a change to the certificate template instead of a reissuing project.
- **You can't rotate certificates you can't see.** A per-device view of certificates, including ones stored in hardware, is what turns "we think we're done" into a number.
- **Changes reviewed in Git can be rolled back.** Managing profiles, certificate settings, and update deadlines as code gives every cryptography change a review, a test rollout, and an undo.
- **Linux is where the old cryptography hides.** Servers and developer machines carry the most SSH keys and OpenSSL, and many device management tools barely see them.

<a purpose="cta-button" href="https://fleetdm.com/infrastructure-as-code">See config-as-code in Fleet</a>

When Amazon, Anthropic, Apple, Cloudflare, Google, Meta, Microsoft, OpenAI, and Oracle [urged organizations to speed up the move to post-quantum cryptography](https://fleetdm.com/articles/post-quantum-joint-statement-what-it-means-for-your-devices), most of the coverage focused on algorithms and timelines. Those matter. But for the people who manage devices, the harder question is how the new algorithms get onto thousands of hosts, and how fast the next change can follow.

That's crypto agility: the ability to change the cryptography your systems use without rebuilding them. It sounds like an engineering property of software. In practice, most of it is decided by how well you manage devices.

## The swap happens on endpoints

Post-quantum migration has two halves, and both end on the device.

Key exchange protects data in transit, and it's the half that defends against "harvest now, decrypt later." It's built into each device's operating system and crypto libraries. On macOS Tahoe 26, apps that use Apple's networking APIs offer hybrid post-quantum key exchange in TLS by default. A Linux server with OpenSSH 10 does the same for SSH. A host running last year's versions doesn't, no matter what your cloud provider supports.

Signatures and certificates prove identity: device certificates for Wi-Fi, VPN, and single sign-on, plus code signing and MDM enrollment. Replacing an RSA or elliptic-curve certificate with a post-quantum one means issuing a new certificate to every device that holds the old one. Post-quantum certificates aren't widely deployable on devices yet, because certificate authorities and operating systems both have to support them. When they are, every device needs a new one.

## Update speed is now a cryptography control

For years, OS update enforcement was about vulnerabilities: close the hole before someone uses it. Post-quantum key exchange adds a second reason. The protection ships in the update, so a fleet's patch lag is also its post-quantum lag.

Fleet enforces OS updates on macOS, iOS, iPadOS, and Windows with a [minimum version and deadline](https://fleetdm.com/guides/enforce-os-updates), and a policy can show exactly which hosts are still behind. The hosts that can't upgrade at all, like older Macs that can't run macOS 26, become a hardware refresh list with a security reason attached.

## Short-lived certificates make the swap routine

The certificate half is where agility is won or lost. A device certificate issued for ten years is a migration project when the algorithm has to change. A certificate that renews every year, or every few months, is already changing on a schedule. Change the algorithm in the certificate authority's template, and the next renewal cycle carries it to every device.

Fleet connects to certificate authorities including DigiCert, Microsoft NDES, Okta, Smallstep, EJBCA, Hydrant, Google CAS, and any SCEP or EST server. It [renews certificates automatically](https://fleetdm.com/guides/connect-end-user-to-wifi-with-certificate#renewal) on macOS, iOS, iPadOS, Windows, and Android hosts 30 days before they expire. Linux doesn't get automatic renewal yet, so Linux certificates need their own plan.

None of this makes post-quantum certificates available before your CA and operating systems support them. What it does is make sure that when they do, the rollout is a template change and a renewal cycle, not a quarter-long project.

## You can't rotate what you can't see

Every migration plan eventually asks the same question: which devices still have the old certificates? Answering it from a spreadsheet or a CA's issuance log misses certificates that were installed by hand, issued by another tool, or never renewed.

Fleet shows the [certificates installed on each host](https://fleetdm.com/guides/view-certificates-in-host-vitals) for macOS, iOS, iPadOS, and Windows, including hardware-bound certificates that Macs get through ACME, which don't appear in a normal certificate query. On Linux and everywhere else, [Fleet reports can inventory certificates and SSH keys](https://fleetdm.com/guides/inventory-quantum-vulnerable-cryptography-with-fleet) by algorithm and key size, and [policies can track readiness every day](https://fleetdm.com/guides/track-post-quantum-readiness-with-fleet-policies).

## Changes in Git can be rolled back

Changing cryptography is risky in a specific way. A bad change to an SSH server's key exchange settings can lock you out of the server. A bad certificate profile can knock a whole office off Wi-Fi. The fix for both is the same discipline software teams already use: review the change, test it on a few hosts, then roll it out, with a clear way back.

With Fleet's GitOps, configuration profiles, certificate authority settings, scripts, policies, and OS update deadlines all live in YAML in a Git repository. An algorithm change is a pull request that someone reviews. A [canary fleet](https://fleetdm.com/guides/canary-fleet-for-fleetd-updates) gets it first. If something breaks, reverting the commit restores the previous configuration on the next GitOps run.

## Linux is where old cryptography hides

The devices most likely to run old OpenSSH and OpenSSL, carry long-lived RSA keys, and sit outside the device management program are Linux servers and developer workstations. They're also the hosts where SSH is the front door.

Fleet manages Linux alongside macOS, Windows, iOS, iPadOS, Android, and ChromeOS, with the same reports, policies, and scripts. A policy can find Linux SSH servers that don't offer post-quantum key exchange and run a script to fix them, from the same place you enforce macOS updates.

## The next change is the real test

Post-quantum algorithms are the change in front of us, but they won't be the last one. The research that kicked off this round of urgency was a theoretical result against the new algorithms themselves. Organizations that can ship a cryptography change to every device in days, see exactly where it landed, and undo it if it breaks will handle the change after this one, too.

## See it live

- **Get a demo** of Fleet: [fleetdm.com/contact](https://fleetdm.com/contact)
- **Join a free GitOps workshop**: [fleetdm.com/gitops-workshop](https://fleetdm.com/gitops-workshop)

<meta name="articleTitle" value="Crypto agility is a device management problem">
<meta name="authorFullName" value="Kitzy">
<meta name="authorGitHubUsername" value="kitzy">
<meta name="category" value="articles">
<meta name="publishedOn" value="2026-12-04">
<meta name="description" value="Post-quantum migration finishes on your devices. Why update speed, certificate renewal, visibility, and GitOps decide crypto agility.">
