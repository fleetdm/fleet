# Fleet CryptoHealth - Market Brief

**Date:** 2026-12-07
**Status:** Internal only - do not publish

## Product concept

A built-in cryptographic health scanner inside Fleet. Admin enables it with a toggle, and within hours every endpoint's certificates, SSH keys, disk encryption, and TLS configuration are inventoried, scored (A-F), and monitored continuously. No new agent, no new vendor, no deployment project.

## Competitive landscape

### Direct competitors (cryptographic posture management)

| Company | Funding / Valuation | What they do | Weakness vs Fleet |
|---|---|---|---|
| QIZ Security | $36M raised (Series A, Dec 2026) | Cryptographic posture management, scans from outside | No endpoint presence, cannot remediate, point-in-time scans only |
| Venafi | Acquired by CyberArk for $1.5B (2024) | Certificate lifecycle management | Expensive ($100K-500K+/yr), months to deploy, no endpoint agent |
| Keyfactor | $600M+ raised | Certificate and PKI management | Enterprise-only pricing, complex deployment, no device management integration |
| DigiCert | Private, estimated $5B+ revenue | Certificate management and trust services | Focused on issuance not endpoint discovery, no agent |
| AppViewX | $200M+ raised | Certificate automation and orchestration | Network-level scanning, no endpoint visibility |

### Adjacent competitors (partial overlap)

| Company | Overlap | Why Fleet wins |
|---|---|---|
| Qualys | Vulnerability scanning includes some crypto checks | Not purpose-built for crypto, no MDM remediation |
| Tenable | Certificate scanning in vuln management | Add-on feature, not core focus, no endpoint agent |
| CrowdStrike | Endpoint security, some certificate visibility | Security-focused not compliance-focused, expensive |
| Intune / Jamf / SCCM | Device management competitors | None offer built-in crypto health scanning |

## Market size

### Certificate management market
- Global certificate lifecycle management market: $3.1B in 2025, projected $12.5B by 2030 (CAGR ~32%)
- Driven by: post-quantum migration mandates, cloud certificate explosion, compliance requirements

### Addressable segment for Fleet
- Mid-market and enterprise IT teams already managing devices (Fleet's existing customer profile)
- Companies facing compliance audits (SOC 2, PCI-DSS, HIPAA, FedRAMP) where certificate hygiene is a checkbox
- Any organization responding to NIST post-quantum standards (FIPS 203/204/205)
- Conservative estimate: 10-20% of the certificate management market is addressable by an endpoint-based approach = $300M-$600M opportunity

## Fleet's unique advantages

1. **Agent already deployed.** The hardest part of endpoint crypto scanning is getting software onto every device. Fleet already has osquery + fleetd on every endpoint. QIZ/Venafi would need years to replicate this.

2. **Continuous monitoring, not point-in-time.** osquery runs the cert query every 24 hours automatically. Competitors do periodic external scans that miss what's on the device.

3. **Remediation via MDM.** Fleet can push MDM profiles to enforce TLS minimums, rotate certificates, block weak cipher suites. Competitors can only report; Fleet can fix.

4. **Zero deployment cost.** For existing Fleet customers, it's a toggle. No new vendor evaluation, no new agent, no 6-month implementation.

5. **Coverage competitors cannot match.** Fleet sees certificates in the OS cert store, user cert stores, SSH keys, disk encryption status, WiFi encryption, Windows registry TLS settings. External scanners only see network-visible assets.

## Revenue model options

### Option A: Premium tier feature
- CryptoHealth available only on Fleet Premium
- Drives upgrades from Free tier
- Estimated uplift: $5-20/endpoint/year on top of existing Fleet pricing

### Option B: Standalone add-on
- CryptoHealth as a separate SKU
- Sold to existing Fleet customers and as a landing product for new customers
- Pricing: $20-50/endpoint/year (compare: Venafi is $50-200+/endpoint/year)

### Option C: Compliance bundle
- Package CryptoHealth with vulnerability scanning and policy compliance
- Position as "Fleet Compliance Suite"
- Higher price point, competes with Qualys/Tenable bundles

## Go-to-market triggers (why now)

1. **NSA warning (Nov 2026):** Urgent call for post-quantum encryption adoption. Every CISO is now being asked "what's our plan?"
2. **NIST PQC standards finalized:** FIPS 203/204/205 are published. Federal agencies have deadlines. Financial regulators are next.
3. **OpenAI + Google joint statement (Dec 2026):** Urged industry-wide encryption upgrades. Mainstream press coverage.
4. **QIZ Series A coverage:** The Israeli press article proves investor appetite and market demand.
5. **CyberArk/Venafi acquisition ($1.5B):** Validates the certificate management market at billion-dollar scale.

## QIZ article reference

The article that inspired this initiative was published on Channel 14 (Israel), December 7, 2026. It covers QIZ Security's $19M Series A (total $36M) led by Team8, with Bessemer and Merlin Ventures. QIZ co-founder Eitan Bermes stated that even the world's largest banks and Fortune Global 100 companies have encryption "20 years behind." They reported demand they "cannot keep up with" following the NSA warning.

## Key differentiator summary

QIZ and competitors scan organizations' encryption from the outside. Fleet CryptoHealth scans from the inside (every endpoint), continuously (not point-in-time), and can fix what it finds (MDM remediation). No other device management platform offers this.
