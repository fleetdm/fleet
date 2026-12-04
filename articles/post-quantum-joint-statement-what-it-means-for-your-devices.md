# What the post-quantum joint statement means for your devices

*Nine of the biggest names in tech have told every organization to speed up its move off today's encryption. Here's what happened, what it doesn't mean, and the first thing IT can do about it this week.*

## Key takeaways

- **This is a coordinated warning, not a panic.** The U.S. government and nine major tech companies agree that migration needs to speed up. They also agree that nothing in use today is broken right now.
- **AI moved the timeline.** Frontier AI models are now producing new results in the math that encryption depends on, so "wait for a quantum computer" is no longer a safe planning assumption.
- **Data stolen today can be read later.** Traffic and files encrypted with RSA or elliptic-curve keys can be recorded now and decrypted once the tools exist, so long-lived secrets are already exposed.
- **The new algorithms need room to change too.** The latest research touched the math behind the new post-quantum standards, which makes hybrid encryption and the ability to swap algorithms as important as the algorithms themselves.
- **A lot of your fleet may already be partly ready.** Current versions of macOS, iOS, OpenSSH, and OpenSSL already support post-quantum key exchange, so patching is the cheapest first step.
- **Migration starts with an inventory.** You can't replace RSA and elliptic-curve keys until you know which devices, certificates, and SSH keys use them.

<a purpose="cta-button" href="https://fleetdm.com/contact">Talk to Fleet about PQC readiness</a>

On December 2, 2026, Amazon, Anthropic, Apple, Cloudflare, Google, Meta, Microsoft, OpenAI, and Oracle published a [joint statement](https://www.anthropic.com/news/joint-statement-post-quantum-cryptography). It supports U.S. government guidance to move to the [NIST post-quantum cryptography (PQC) standards](https://csrc.nist.gov/projects/post-quantum-cryptography) and to speed up that migration. Cloudflare's CEO, Matthew Prince, added a blunter note on X: "Do not ignore this. Do not underestimate it."

Companies that compete on almost everything rarely sign the same page. So what changed, and what should the people who manage laptops, servers, and phones do about it?

## What happened

Three things landed in three days.

On November 30, Anthropic published [four research papers on lattice cryptography](https://github.com/anthropics/formal-math/tree/main/lattices), with results discovered by an internal research Claude model. The headline result is a quantum algorithm for structured lattices, the math under the new NIST standards ML-KEM and ML-DSA. Its advantage is asymptotic: it would matter if those standards were scaled up in a particular way, but against the standardized parameter sets it needs far more computation than attacks that were already known. Cryptographers who saw the results before release concluded in an [initial assessment](https://cirg.org/statements/1/) that the attack falls far short of compromising the current NIST standards.

On December 2, the Office of the National Cyber Director, NSA, and CISA issued a [joint statement on recent advances in cryptographic capabilities](https://www.cisa.gov/news-events/news/joint-statement-recent-advances-cryptographic-and-cybersecurity-capabilities). It says frontier AI models have started solving math problems that were previously unsolved, and that AI companies have disclosed discoveries affecting some cryptography in use today. It also says these advances "do not present an immediate and widespread threat." It points to Executive Order 14412, signed in June 2026, which speeds up the federal move to post-quantum cryptography.

The industry joint statement came the same day. It's an appeal, not a rule. It sets no deadline and names no products.

## Why Prince calls it "post-AI"

For years, post-quantum planning had one trigger: a quantum computer large enough to run Shor's algorithm, which breaks RSA and elliptic-curve cryptography (ECC). Nobody knew when that would arrive, so many organizations kept it on the roadmap and off the schedule.

The new variable is AI. If models can produce new cryptanalysis results, progress in breaking encryption no longer moves at the pace of human research alone. Prince suggested "post-AI" might be the more accurate name for the standards. His advice on scope was simple: assume anything that uses RSA or elliptic curves is affected.

That's the right posture for planning. It's not a reason to panic. The government's own statement is clear that today's systems aren't broken, and Prince himself said there's time before any of these techniques are released.

## Why waiting is the risky choice

Two problems make "later" expensive.

The first is "harvest now, decrypt later." An attacker can record encrypted traffic or copy encrypted files today and keep them until the tools to decrypt them exist. If the data still matters in five or ten years (credentials, source code, health or financial records, M&A plans), it's exposed now.

The second is time. Certificates, signing keys, and SSH keys often live for years. Root and intermediate certificate authorities can last a decade or more. Replacing them across thousands of devices takes planning, testing, and rollout, so the migration has to start well before the threat does.

## The new algorithms need room to change too

There's a nuance in this news that's easy to miss. The Anthropic research didn't target RSA or ECC. It targeted structured lattices, the math behind ML-KEM and ML-DSA, the replacements everyone is being told to adopt.

The result is theoretical and doesn't break those standards. But it's a reminder that "move to PQC" isn't a one-time swap. Two practices follow from that:

- **Hybrid key exchange.** Combine a classical algorithm (like X25519) with a post-quantum one (like ML-KEM). An attacker has to break both. This is how most current implementations already work.
- **Crypto agility.** Build systems where changing an algorithm means a configuration change, an OS update, or a certificate reissue, not a re-architecture. On endpoints, that's a device management problem.

## Where your fleet probably stands today

Much of the post-quantum key exchange work has already shipped in software your devices run. Being current is a large part of being ready.

- **Apple:** In iOS 26, iPadOS 26, macOS Tahoe 26, and visionOS 26, TLS 1.3 connections advertise hybrid X25519MLKEM768 key exchange by default for apps and services that use Apple's networking APIs. It only takes effect when the server supports it too. See Apple's guide to [preparing your network for quantum-secure encryption in TLS](https://support.apple.com/en-us/122756).
- **OpenSSH:** [OpenSSH 10.0](https://www.openssh.com/txt/release-10.0) made the hybrid `mlkem768x25519-sha256` key exchange the default. Older OpenSSH versions on Linux servers and developer machines won't use it.
- **OpenSSL:** [OpenSSL 3.5](https://openssl-library.org/news/openssl-3.5-notes) added ML-KEM and ML-DSA, and its TLS defaults now prefer hybrid post-quantum key exchange (X25519MLKEM768).
- **Windows:** Windows 11 (24H2 and 25H2) and Windows Server 2025 added ML-KEM and ML-DSA to the Windows cryptography APIs (CNG) in the [November 2025 update](https://techcommunity.microsoft.com/blog/microsoft-security-blog/-/4469093).

Key exchange is the easier half. Signatures and certificates (device identity, Wi-Fi and VPN authentication, code signing) still mostly use RSA and ECC, and replacing them means reissuing certificates across every device that holds one.

## Start with an inventory

You can't migrate what you can't find. The 2023 CISA, NSA, and NIST [quantum-readiness factsheet](https://www.cisa.gov/resources-tools/resources/quantum-readiness-migration-post-quantum-cryptography) puts a cryptographic inventory at the top of its roadmap, and that advice hasn't changed.

On endpoints, the inventory comes down to a few questions:

- Which certificates on each device use RSA or ECC keys, and how large are they?
- Which users and servers have RSA or ECDSA SSH keys?
- Which SSH servers offer post-quantum key exchange?
- Which devices run OS, OpenSSH, and OpenSSL versions that support post-quantum key exchange, and which don't?

Fleet can answer these across macOS, Windows, and Linux with data Fleet's agent already collects. For example, the [`certificates`](https://fleetdm.com/tables/certificates) table reports each certificate's key algorithm and key strength. This query skips the operating system's trust store and the certificates macOS manages itself:

```sql
SELECT common_name, key_algorithm, key_strength, signing_algorithm,
  datetime(CAST(not_valid_after AS INTEGER), 'unixepoch') AS expires
FROM certificates
WHERE ca = '0'
  AND issuer NOT LIKE '%O=System Identity%'
  AND path NOT LIKE '%/apsd.keychain';
```

The [`user_ssh_keys`](https://fleetdm.com/tables/user_ssh_keys) and [`fleetd_sshd_config`](https://fleetdm.com/tables/fleetd_sshd_config) tables cover SSH keys and server key exchange settings. Software and OS inventory shows which hosts are behind on the versions above. Turn those checks into policies, and readiness becomes a number you track every day instead of a spreadsheet you build once.

For the full set of reports, ready to save in the Fleet UI or with GitOps, see [Inventory quantum-vulnerable cryptography with Fleet](https://fleetdm.com/guides/inventory-quantum-vulnerable-cryptography-with-fleet).

## The clock started this week

Nothing broke on December 2. What changed is that governments and the companies running much of the internet now agree the migration can't wait for a quantum computer to show up. The organizations that handle this well will be the ones that already know where their keys live and can roll out a change to every device in days, not quarters.

## See it live

Start with the guide to [inventory quantum-vulnerable cryptography with Fleet](https://fleetdm.com/guides/inventory-quantum-vulnerable-cryptography-with-fleet).

- **Get a demo** of Fleet: [fleetdm.com/contact](https://fleetdm.com/contact)
- **Browse Fleet's policy library**: [fleetdm.com/policies](https://fleetdm.com/policies)
- **Join a free GitOps workshop**: [fleetdm.com/gitops-workshop](https://fleetdm.com/gitops-workshop)

<meta name="articleTitle" value="What the post-quantum joint statement means for your devices">
<meta name="authorFullName" value="Kitzy">
<meta name="authorGitHubUsername" value="kitzy">
<meta name="category" value="articles">
<meta name="publishedOn" value="2026-12-04">
<meta name="description" value="Nine tech companies urge a faster move to post-quantum cryptography. What changed, why AI matters, and where IT should start.">
