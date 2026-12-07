# Fleet CryptoHealth - Complete Work Plan

**Date:** 2026-12-07
**Status:** Internal only - do not publish
**Goal:** Match or exceed every capability offered by the leading certificate/crypto management vendors, implemented as a built-in Fleet feature.

## Capability matrix: what competitors do and what we will build

Sources: Keyfactor Command, DigiCert Trust Lifecycle Manager, AppViewX CLM, Qualys Certificate Assessment, QIZ Security (from press coverage), Venafi/Palo Alto NGTS (from documentation).

### Category 1: Discovery and Inventory

| Capability | Who does it | Fleet CryptoHealth plan | osquery table | Priority |
|---|---|---|---|---|
| System certificate store discovery | All competitors | Phase 2 (DONE) | `certificates` | Done |
| SSH key discovery | Keyfactor | Phase 6 | `user_ssh_keys`, `authorized_keys` | High |
| Disk encryption status | None (we're ahead) | Phase 7 | `disk_encryption` | High |
| TLS protocol configuration (Windows) | Qualys, QIZ | Phase 8 | `registry` (SCHANNEL) | Medium |
| WiFi encryption type | None (unique to Fleet) | Phase 9 | `wifi_networks` | Medium |
| Browser certificate stores (Firefox NSS) | DigiCert, Venafi | Phase 11 | Custom extension needed | Low |
| Java keystore (JKS/PKCS12) | Venafi, Keyfactor | Phase 12 | Custom extension needed | Low |
| Cloud certificate discovery (AWS ACM, Azure Key Vault) | Keyfactor, DigiCert, AppViewX | Phase 13 | Needs cloud API integration | Low |
| CT log monitoring (Certificate Transparency) | DigiCert | Phase 14 | External API, not osquery | Low |
| Network endpoint scanning | Qualys, QIZ | Not needed - we scan from inside the endpoint, which is better | N/A | N/A |

### Category 2: Analysis and Scoring

| Capability | Who does it | Fleet CryptoHealth plan | Priority |
|---|---|---|---|
| Certificate expiration tracking | All competitors | Phase 2 (DONE) | Done |
| Weak signing algorithm detection (SHA-1, MD5) | All competitors | Phase 2 (DONE) | Done |
| Weak key size detection (RSA < 2048) | All competitors | Phase 2 (DONE) | Done |
| Self-signed certificate detection | Qualys, DigiCert | Phase 2 (DONE) | Done |
| Overall health score (A-F grading) | Qualys | Phase 2 (DONE) | Done |
| TLS/SSL configuration grading | Qualys | Phase 8 | Medium |
| Cipher suite analysis | Qualys, QIZ | Phase 8 | Medium |
| Certificate chain validation | Qualys, DigiCert | Phase 10 | Medium |
| Post-quantum readiness assessment | QIZ, DigiCert, AppViewX | Phase 15 | High (market timing) |
| Cryptographic bill of materials (CBOM) | QIZ | Phase 16 | High (market timing) |
| NIST PQC standards mapping (FIPS 203/204/205) | QIZ | Phase 15 | High (market timing) |
| Vulnerability correlation with certificate data | Qualys | Phase 17 | Medium |

### Category 3: Monitoring and Alerting

| Capability | Who does it | Fleet CryptoHealth plan | Priority |
|---|---|---|---|
| Continuous monitoring (not point-in-time) | Keyfactor, Fleet advantage | Phase 5 | High |
| Expiration alerts (30/60/90 day warnings) | All competitors | Phase 5 | High |
| Policy violation detection | DigiCert, AppViewX | Phase 5 | High |
| Change detection ("new expired cert since yesterday") | Keyfactor | Phase 5 | High |
| Stale host detection (host hasn't reported) | None (unique to Fleet) | Phase 5 | High |
| Coverage tracking (X of Y hosts scanned) | None (unique to Fleet) | Phase 4 | High |
| Multi-channel alerting (email, Slack, webhook) | AppViewX, DigiCert | Phase 18 | Medium |
| SIEM integration (send findings to Splunk, etc.) | Qualys, AppViewX | Phase 19 | Medium |

### Category 4: Compliance and Governance

| Capability | Who does it | Fleet CryptoHealth plan | Priority |
|---|---|---|---|
| Cryptographic policy enforcement | DigiCert, AppViewX | Phase 20 | Medium |
| Role-based access control | All competitors | Already in Fleet (RBAC) | Done |
| Audit trail / activity log | All competitors | Already in Fleet (activities) | Done |
| Compliance reports (PDF) | All competitors | Phase 21 | Medium |
| SOC 2 / PCI-DSS / HIPAA certificate checks | Qualys, DigiCert | Phase 22 | High |
| FedRAMP compliance mapping | DigiCert | Phase 22 | High |
| Custom reporting and tagging | DigiCert, Keyfactor | Phase 23 | Low |

### Category 5: Remediation and Automation

| Capability | Who does it | Fleet CryptoHealth plan | Priority |
|---|---|---|---|
| Push MDM profiles to enforce TLS minimums | None (unique to Fleet) | Phase 9 | High |
| Certificate rotation via MDM | None (unique to Fleet) | Phase 9 | High |
| Block weak cipher suites via policy | None (unique to Fleet) | Phase 9 | High |
| Automated certificate renewal | Venafi, Keyfactor, DigiCert, AppViewX | Phase 24 | Medium |
| Self-service certificate enrollment | Keyfactor, AppViewX | Phase 25 | Low |
| One-click fix buttons in dashboard | None (unique to Fleet) | Phase 9 | High |
| Weak certificate auto-replacement | AppViewX | Phase 24 | Medium |
| ACME protocol support | DigiCert, Keyfactor | Phase 26 | Low |

### Category 6: Reporting and Visualization

| Capability | Who does it | Fleet CryptoHealth plan | Priority |
|---|---|---|---|
| Dashboard with health score | Qualys | Phase 4 | High |
| Certificate inventory table (sortable) | All competitors | Phase 4 | High |
| Score trend over time (chart) | Keyfactor | Phase 5 | High |
| Per-host certificate detail view | Qualys | Phase 4 | High |
| CSV/PDF/HTML export | Qualys, Keyfactor | Phase 21 | Medium |
| Executive summary report | DigiCert, AppViewX | Phase 21 | Medium |
| Custom dashboards | Qualys, DigiCert | Phase 23 | Low |

## Phased implementation plan

### Done
- **Phase 1:** Foundation (cron job, config) - `cryptohealth-v1-cron-refactor`
- **Phase 2:** Full query cycle (certificate query, analysis, A-F scoring) - `cryptohealth-v2-full-cycle`

### Next up
- **Phase 3:** UI settings toggle + basic results page (score card, cert table, coverage)
- **Phase 4:** Dashboard MVP (health score card, certificate inventory table, per-host view, coverage indicator)
- **Phase 5:** Continuous monitoring (score history, change detection, expiration alerts, stale host detection)

### Medium term
- **Phase 6:** SSH key scanning (`user_ssh_keys`, `authorized_keys`)
- **Phase 7:** Disk encryption audit (`disk_encryption`)
- **Phase 8:** TLS protocol scanning - Windows registry, cipher suite analysis
- **Phase 9:** Remediation via MDM (push profiles, enforce TLS, one-click fix)
- **Phase 10:** Certificate chain validation

### Post-quantum (high market value, ride the wave)
- **Phase 15:** Post-quantum readiness scoring (map to NIST FIPS 203/204/205)
- **Phase 16:** Cryptographic bill of materials (CBOM) generation

### Longer term
- **Phase 11-14:** Browser cert stores, Java keystores, cloud cert discovery, CT log monitoring
- **Phase 17-19:** Vulnerability correlation, multi-channel alerting, SIEM integration
- **Phase 20-23:** Policy enforcement, compliance reports, compliance framework mapping, custom reporting
- **Phase 24-26:** Automated cert renewal, self-service enrollment, ACME support

## Fleet's unique advantages (things no competitor can do)

These capabilities are ONLY possible because Fleet has an agent on every endpoint AND MDM:

1. **Disk encryption status** - no certificate vendor checks this
2. **WiFi encryption type** - completely unique
3. **Coverage tracking** ("892 of 1000 hosts scanned") - external scanners don't know what they're missing
4. **Stale host detection** - we know exactly which hosts haven't reported
5. **MDM remediation** - push fixes, not just reports
6. **Continuous endpoint monitoring** - osquery runs every 24h, not periodic external scans
7. **SSH key health** - most cert vendors focus on X.509 only
8. **Single deployment** - no new agent, no new vendor, toggle it on

## Queries we will need (complete list)

### Phase 2 (done)
```sql
SELECT common_name, subject, issuer, not_valid_after, signing_algorithm,
       key_algorithm, key_strength, self_signed, path
FROM certificates WHERE ca = 0
```

### Phase 6
```sql
SELECT uid, path, encrypted, key_type
FROM user_ssh_keys

SELECT uid, algorithm, key, key_file
FROM authorized_keys
```

### Phase 7
```sql
SELECT name, uuid, encrypted, type, encryption_status
FROM disk_encryption
```

### Phase 8 (Windows only)
```sql
SELECT path, name, data
FROM registry
WHERE path LIKE 'HKLM\SYSTEM\CurrentControlSet\Control\SecurityProviders\SCHANNEL\Protocols\%'

SELECT path, name, data
FROM registry
WHERE path LIKE 'HKLM\SYSTEM\CurrentControlSet\Control\SecurityProviders\SCHANNEL\CipherSuites\%'
```

### Phase 9
```sql
SELECT ssid, security_type, captive_portal
FROM wifi_networks
```

### Phase 10
```sql
SELECT common_name, subject, issuer, ca, self_signed,
       signing_algorithm, key_algorithm, key_strength,
       not_valid_before, not_valid_after, authority_key_id,
       subject_key_id
FROM certificates
```

## Success metrics

- Time from enable to first score: < 2 hours (depends on osquery check-in interval)
- Coverage: 90%+ of hosts within 24 hours
- Zero false positives on expired/weak detection (exact date/algo comparison)
- Dashboard load time: < 1 second
- No impact on Fleet server performance (cron runs hourly, lightweight analysis)
