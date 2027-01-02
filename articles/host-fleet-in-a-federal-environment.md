# Hosting Fleet in a federal environment

When you host Fleet yourself, the Fleet server runs inside your own authorization boundary. This guide maps Fleet to common federal cryptography and operations requirements, and names the federal source behind each one. It then shows how to harden a self-hosted Fleet server. Each table also shows Jamf Pro for comparison.

Fleet answers describe the latest released version of self-hosted Fleet. Fleet doesn't use a FIPS 140-3 validated cryptographic module, and Fleet isn't a FedRAMP-authorized service.

## What Fleet supports today

- Self-hosted deployment inside your boundary, with an optional TLS 1.3-only setting when the Fleet server terminates TLS.
- Hybrid post-quantum key exchange (ML-KEM) for TLS, on by default in Fleet 5.1.0 and later.
- SAML single sign-on (SSO) for admins. Users with SSO turned on can't log in with a password.
- macOS disk encryption enforcement, with FileVault recovery key escrow (Fleet Premium).
- Recovery Lock passwords that Fleet sets, stores, and rotates for each Apple silicon Mac (Fleet Premium).
- Optional hardware-attested device identity for Apple hosts that enroll through Apple Business (Fleet Premium).
- Certificates from your own certificate authority (CA), delivered in configuration profiles (Fleet Premium).

The tables below list each requirement, including the ones Fleet doesn't support.

## How to read the tables

- ✅ means supported. For Fleet, ❌ means not supported in the latest released version.
- The Federal basis column names the federal source and says when no source requires the item.
- Jamf Pro answers come from Jamf's public documentation and website, as of December 2026. For Jamf Pro, ❌ means we didn't find the feature in Jamf's public documentation. If we're wrong, let us know and we'll update the guide. Where Jamf Cloud and on-premises Jamf Pro differ, the cell names the edition.

## Federal requirements this guide uses

Federal standards bind agencies and the systems operated for them, not software vendors. Your organization meets a requirement. A product supports it, or it doesn't.

| Source | Applies to | What it says |
| --- | --- | --- |
| [FIPS 140-3](https://csrc.nist.gov/pubs/fips/140-3/final) and the [CMVP](https://csrc.nist.gov/projects/cryptographic-module-validation-program) | Federal agencies that use cryptography to protect sensitive information | Cryptography must run in a validated module. The CMVP treats data protected by non-validated cryptography as unprotected. |
| [NIST SP 800-53 Rev 5](https://doi.org/10.6028/NIST.SP.800-53r5) | Federal information systems | Security controls. Each agency sets many values, such as which cryptography to use (SC-13) and how to manage keys (SC-12). |
| [NIST SP 800-52 Rev 2](https://nvlpubs.nist.gov/nistpubs/SpecialPublications/NIST.SP.800-52r2.pdf) | Federal TLS servers and clients | TLS 1.2 or later, TLS 1.3 support since January 1, 2024, and a FIPS-validated module for TLS. |
| [NIST SP 800-131A Rev 2](https://csrc.nist.gov/pubs/sp/800/131/a/r2/final) | Federal agencies that protect sensitive, unclassified information | Acceptable algorithms and key lengths. AES-128, AES-256, SHA-256, and SHA-384 are all acceptable. SHA-1 signature generation is not. |
| [NIST SP 800-57 Part 1 Rev 5](https://nvlpubs.nist.gov/nistpubs/SpecialPublications/NIST.SP.800-57pt1r5.pdf) | Federal agencies | Key management, including one purpose for each key (section 5.2) and key lifetimes (section 5.3). |
| [NIST SP 800-63B-4](https://nvlpubs.nist.gov/nistpubs/SpecialPublications/NIST.SP.800-63B-4.pdf) and [NIST SP 800-132](https://nvlpubs.nist.gov/nistpubs/Legacy/SP/nistspecialpublication800-132.pdf) | Federal agencies | How to store passwords. |
| [OMB M-22-09](https://www.whitehouse.gov/wp-content/uploads/2022/01/M-22-09.pdf) | Federal agencies | Centralized identity and phishing-resistant multi-factor authentication. |
| [Executive Order 14412](https://www.whitehouse.gov/presidential-actions/2026/06/securing-the-nation-against-advanced-cryptographic-attacks/) and [OMB M-26-15](https://www.whitehouse.gov/wp-content/uploads/2026/06/M-26-15-Execution-of-the-Migration-to-Post-Quantum-Cryptography.pdf) | Federal agencies, except National Security Systems | The memo says agencies must run a prioritized post-quantum migration and support TLS 1.3 by January 2, 2030. The order directs OMB to require high value assets and high impact systems to use post-quantum key establishment by December 31, 2030, and post-quantum signatures by December 31, 2031. The memo lets agencies choose hybrid key exchange. |
| [NIST IR 8547](https://csrc.nist.gov/pubs/ir/8547/final) | Guidance for agencies and technology providers | NIST plans to deprecate quantum-vulnerable public-key algorithms after 2030 and disallow them under NIST standards after 2035. |
| CNSSP 15 and the Commercial National Security Algorithm Suite (CNSA) | National Security Systems only | A narrower algorithm set, such as AES-256, SHA-384, and P-384. Not required for other federal systems. |
| [FedRAMP Cryptographic Module Use](https://www.fedramp.gov/2026/reference/cryptographic-module-use/) | Cloud service providers that seek or hold a FedRAMP authorization | Rules for the provider's cryptographic modules. See [Run Fleet inside a FedRAMP boundary](#run-fleet-inside-a-fedramp-boundary). |

## Validated cryptography

| Requirement | Federal basis | Fleet | Jamf Pro |
| --- | --- | --- | --- |
| Server build that uses a FIPS 140-3 validated cryptographic module | FIPS 140-3; SP 800-53 SC-13; SP 800-52 section 3.3.3 | ❌ | ❌ |
| FIPS mode that confirms the validated module is active when the server starts | Not required. Supports SP 800-53 CM-6. | ❌ | ❌ |
| FIPS endpoints for the cloud services the server calls, such as AWS | Not required. Supports SP 800-53 SC-13. | ❌ No Fleet setting. | ❌ |

## Transport

| Requirement | Federal basis | Fleet | Jamf Pro |
| --- | --- | --- | --- |
| TLS 1.3-only connections to the server | Allowed, not required. SP 800-52 Rev 2 section 3.1. | ✅ Set [`server.tls_compatibility`](https://fleetdm.com/docs/configuration/fleet-server-configuration#server-tls-compatibility) to `modern`. Applies when the Fleet server terminates TLS. | ❌ On-premises Jamf Pro sets [protocols and ciphers in Tomcat](https://learn.jamf.com/r/en-US/jamf-pro-security-overview/Communication_Encryption_Jamf_Pro). |
| One TLS policy for the server's outbound connections, such as database, cache, and webhooks | Not required. Supports SP 800-52 Rev 2 section 4.1, which sets TLS versions for clients. | ❌ You turn on TLS for each connection. See [Turn on TLS for MySQL and Redis](#turn-on-tls-for-mysql-and-redis). | ❌ |
| CNSA TLS profile | National Security Systems only | ❌ | ❌ |
| Server refuses plaintext or unverified TLS connections to its database, cache, mail server, webhooks, and CAs | Not required of the product. Supports SP 800-53 SC-8(1) and CM-6. | ❌ | ❌ |
| Allow-list of signature algorithms for SAML SSO | Not required. SP 800-131A section 9 lists acceptable hashes for signatures. | ❌ Choose SHA-256 or stronger at your identity provider. | ❌ Jamf [recommends SHA-256 or higher](https://learn.jamf.com/r/en-US/jamf-pro-documentation-current/SAML-Based_Single_Sign-On). |
| Strict verification for SSO metadata, certificate chains, and token signature algorithms, enforced in FIPS mode | Not required. Supports SP 800-53 SC-8(1) and SC-23. | ❌ | ❌ |

## Post-quantum cryptography

| Requirement | Federal basis | Fleet | Jamf Pro |
| --- | --- | --- | --- |
| Post-quantum hybrid key exchange (ML-KEM) for TLS | Not required today. EO 14412 directs that high value assets and high impact systems use post-quantum key establishment by December 31, 2030. OMB M-26-15 lets agencies choose hybrid key exchange. | ✅ Fleet 5.1.0 and later. When the Fleet server terminates TLS, it offers X25519MLKEM768 and SecP384r1MLKEM1024 by default. fleetd, osquery, fleetctl, and current browsers use them with no setup. Windows MDM traffic uses them only after an admin [turns the hybrid groups on](https://fleetdm.com/guides/track-post-quantum-readiness-with-fleet-policies#require-post-quantum-key-exchange-in-tls-on-windows). The Fleet Android app doesn't offer them yet. | ❌ |
| Validated module with post-quantum signatures (ML-DSA) | Not required today. EO 14412 directs that high value assets and high impact systems use post-quantum signatures by December 31, 2031. | ❌ | ❌ |

## Data at rest and keys

| Requirement | Federal basis | Fleet | Jamf Pro |
| --- | --- | --- | --- |
| Enforce disk encryption on macOS | SP 800-53 SC-28(1) and AC-19(5) | ✅ [Enforce disk encryption](https://fleetdm.com/guides/enforce-disk-encryption). Fleet Premium. | ✅ [FileVault](https://learn.jamf.com/r/en-US/jamf-pro-documentation-current/FileVault) |
| Stored secrets encrypted with AES-256-GCM, with nonces generated inside a validated module | SP 800-38D section 8.2.2; SP 800-53 SC-28(1). AES-128 is also acceptable outside National Security Systems. | ❌ Fleet encrypts stored secrets, but not inside a validated module. | ❌ Jamf documents [AES-256 for sensitive database fields](https://learn.jamf.com/r/en-US/jamf-pro-security-overview/Database_Encryption). |
| Stored secrets wrapped by a key in your own key management service (KMS) or hardware security module (HSM), with key rotation | Not required. Supports SP 800-53 SC-12 and SC-28(3), and SP 800-57 Part 1 section 5.3. | ❌ Fleet can read its server private key from AWS Secrets Manager with [`server.private_key_arn`](https://fleetdm.com/docs/configuration/fleet-server-configuration#server-private-key-arn). | ✅ Jamf Cloud: [customer-managed keys with automatic rotation](https://www.jamf.com/blog/bring-your-own-key-byok-encryption-jamf-cloud/). ❌ for on-premises. |
| FileVault recovery keys escrowed to a dedicated key and stored with AES-256 | SP 800-57 Part 1 section 5.2; SP 800-53 SC-28(1). AES-256 is required only for National Security Systems. | ❌ Fleet escrows FileVault recovery keys, without a dedicated escrow key. | ❌ Jamf documents [256-bit AES for stored recovery keys](https://learn.jamf.com/r/en-US/jamf-pro-documentation-current/Choosing_a_Recovery_Key). |

## Signatures and hashes

| Requirement | Federal basis | Fleet | Jamf Pro |
| --- | --- | --- | --- |
| Configuration profiles signed with an approved hash and a dedicated signing key | SP 800-131A section 9; SP 800-57 Part 1 section 5.2. SHA-384 with P-384 is required only for National Security Systems. | ❌ | ❌ Jamf documents [signing uploaded profiles with your certificate](https://learn.jamf.com/r/en-US/jamf-pro-documentation-current/Uploading_a_Configuration_Profile_macOS). |
| Only approved hash functions for security-relevant content hashes and identifiers | SP 800-131A section 9 | ❌ | ❌ |

## Admin authentication

| Requirement | Federal basis | Fleet | Jamf Pro |
| --- | --- | --- | --- |
| SSO for admins, with password accounts only for emergency access | OMB M-22-09; SP 800-53 IA-2(1) and IA-2(2) | ✅ [SAML SSO](https://fleetdm.com/docs/deploy/single-sign-on-sso). A user with SSO turned on can't log in with a password. You choose which accounts keep a password. | ✅ [SAML SSO](https://learn.jamf.com/r/en-US/jamf-pro-documentation-current/SAML-Based_Single_Sign-On), with an option to bypass it. You choose which accounts keep a password. |
| Local passwords hashed with PBKDF2, a NIST-approved function | SP 800-53 IA-5(1); SP 800-63B-4 section 3.1.1.2; SP 800-132 | ❌ SSO accounts don't use a local password. | ❌ Jamf documents [a different function](https://learn.jamf.com/r/en-US/jamf-pro-security-overview/Database_Encryption). |
| Server sets and stores the Recovery Lock password for each Mac | Supports SP 800-53 IA-5 | ✅ [Recovery Lock password](https://fleetdm.com/guides/recovery-lock-password) on Apple silicon Macs. Fleet Premium. | ✅ [PreStage enrollment](https://learn.jamf.com/r/en-US/jamf-pro-documentation-current/Configuring_Remote_Management_Settings_during_Automated_Device_Enrollment) |

## Device identity

| Requirement | Federal basis | Fleet | Jamf Pro |
| --- | --- | --- | --- |
| Hardware-attested Apple device identity (ACME with Managed Device Attestation) | Supports SP 800-53 IA-3 and IA-3(4), and OMB M-22-09 | ✅ Set [`apple_require_hardware_attestation`](https://fleetdm.com/docs/configuration/yaml-files#controls). Covers Apple silicon Macs, and iPhones and iPads with an A11 Bionic chip or later on iOS or iPadOS 16 or later, that enroll through Apple Business. Fleet Premium. | ✅ Jamf describes [Managed Device Attestation with a Jamf Pro profile](https://www.jamf.com/blog/zero-touch-secure-access-jamf-network-relay/). |
| Device certificates from your own CA, through a SCEP proxy with a dynamic challenge | SP 800-53 SC-17 | ✅ Dynamic challenge with [Microsoft NDES](https://fleetdm.com/guides/connect-end-user-to-wifi-with-certificate#microsoft-ndes) and Smallstep. Fleet also supports other SCEP CAs and, on Linux, EST CAs. Covers certificates in configuration profiles. Fleet Premium. | ✅ [External SCEP CAs](https://learn.jamf.com/r/en-US/jamf-pro-documentation-current/Specifying_SCEP_Parameters_for_an_External_CA) and [AD CS](https://learn.jamf.com/r/en-US/technical-paper-integrating-ad-cs-current/Overview_ADCS) |
| Dedicated device-identity (ACME) CA that uses ECDSA P-384 with SHA-384 signatures | SP 800-57 Part 1 section 5.2. P-384 is required only for National Security Systems. | ❌ | ❌ |
| Setting that accepts only P-384 keys and ES384 signatures in device certificate (ACME) requests | Not required. P-384 is required only for National Security Systems. | ❌ | ❌ |
| Certificate revocation through a CRL or OCSP, with the location in each issued certificate | SP 800-53 IA-5(2) and SC-17 | ❌ For Fleet's built-in CA. | ❌ |

## Deployment and evidence

| Requirement | Federal basis | Fleet | Jamf Pro |
| --- | --- | --- | --- |
| Self-hosted deployment, so your organization controls the boundary | Not required | ✅ [Deploy Fleet](https://fleetdm.com/docs/deploy/deploy-fleet) | ✅ On-premises. See [system requirements](https://learn.jamf.com/r/en-US/jamf-pro-release-notes-current/System_Requirements). |
| Release tests that run with non-approved algorithms blocked (Go's `fips140=only` mode) | Not required of vendors. Supports SP 800-53 SC-13 and SA-11. | ❌ | ❌ |
| Published register of each remaining non-approved cryptographic operation, with the reason it's needed | Not required of vendors. OMB M-23-02 and M-26-15 require agencies to inventory their own cryptography. | ❌ | ❌ |
| Published inventory of cryptographic dependencies outside the validated module, with a release check that catches new ones | Not required of vendors. OMB M-23-02 and M-26-15 require agencies to inventory their own cryptography. | ❌ | ❌ |
| Server binary that leaves out unused cryptography, such as code for building host packages | Not required. Supports SP 800-53 CM-7. | ❌ | ❌ |
| Cryptography changes tested on current Apple devices before they become defaults | Not required | ❌ | ❌ |
| Logs or metrics that show the cryptography in use, such as module version and TLS policy | Supports SP 800-53 AU-2 and AU-3 | ❌ | ❌ |

## Run Fleet inside a FedRAMP boundary

If you're a cloud service provider and Fleet runs inside your authorization boundary, the [FedRAMP Cryptographic Module Use](https://www.fedramp.gov/2026/reference/cryptographic-module-use/) rule applies to you.

- The rule says providers must document the cryptographic modules in each service, and whether each one is validated under the CMVP.
- The rule also covers the use of validated modules to protect federal customer data. How strict it is depends on the class of your offering. Read the rule for your class.
- Fleet's server doesn't use a CMVP-validated module. Record that in your documentation and review it with your assessor.

If you're an agency that hosts Fleet for your own use, your agency authorizes the system under its own SP 800-53 controls.

## Harden a self-hosted Fleet server

This checklist uses settings that are in the latest released version of Fleet.

### What you'll need

- A self-hosted Fleet server, and access to its server configuration.
- A [server private key](https://fleetdm.com/docs/configuration/fleet-server-configuration#server-private-key). Fleet needs it to store disk encryption keys, Recovery Lock passwords, and certificate authority credentials.
- A Fleet Premium license for disk encryption, Recovery Lock passwords, hardware attestation, and certificates from your own CA.
- A SAML identity provider.
- TLS turned on at your MySQL and Redis servers.

### Host Fleet inside your boundary

Deploy Fleet on infrastructure that your organization authorizes. Follow [hosting Fleet](https://fleetdm.com/docs/deploy/deploy-fleet).

### Allow only TLS 1.3

Set [`server.tls_compatibility`](https://fleetdm.com/docs/configuration/fleet-server-configuration#server-tls-compatibility) to `modern` in the server configuration:

```yaml
server:
  tls_compatibility: modern
```

> **Warning:** Clients that don't support TLS 1.3 can't connect after this change. Confirm that your hosts and browsers support TLS 1.3 first.

> **Note:** This setting applies when the Fleet server terminates TLS. If a load balancer or proxy terminates TLS, set the TLS policy there.

### Turn on TLS for MySQL and Redis

Fleet doesn't use TLS for MySQL or Redis until you configure it.

For MySQL, pick the option that matches your database certificate. Learn more in the [`mysql.tls_config`](https://fleetdm.com/docs/configuration/fleet-server-configuration#mysql-tls-config) reference.

#### Option 1: A public or system-trusted CA signed the certificate

```yaml
mysql:
  tls_config: true
```

#### Option 2: A private CA signed the certificate

```yaml
mysql:
  tls_ca: /path/to/server-ca.pem
```

Replace `/path/to/server-ca.pem` with the path to your database CA certificate. If you use IAM authentication with Amazon RDS, Fleet uses the RDS CA certificates automatically.

> **Warning:** Don't set `mysql.tls_config` to `skip-verify`. That value turns off certificate verification.

For Redis, set `redis.use_tls`:

```yaml
redis:
  use_tls: true
```

### Require SSO for admins

1. Follow [single sign-on (SSO)](https://fleetdm.com/docs/deploy/single-sign-on-sso) to connect your identity provider.
2. At your identity provider, sign SAML assertions with SHA-256 or stronger, and require phishing-resistant multi-factor authentication.
3. In Fleet, turn on SSO for each admin.
4. Keep password login only for the emergency accounts your organization approves.

### Enforce disk encryption

Follow [enforce disk encryption](https://fleetdm.com/guides/enforce-disk-encryption). In GitOps, set `enable_disk_encryption` for each platform under `controls`:

```yaml
controls:
  apple_settings:
    enable_disk_encryption: true
```

### Optional: Escrow Recovery Lock passwords

Turn on the Recovery Lock password setting for your Apple silicon Macs. Fleet then sets a password on each Mac and stores it. Follow [Recovery Lock password](https://fleetdm.com/guides/recovery-lock-password) for the steps.

### Optional: Require hardware attestation for Apple hosts

Set `apple_require_hardware_attestation` under `controls` in your `default.yml` file. It applies to all fleets. Learn more in the [YAML files reference](https://fleetdm.com/docs/configuration/yaml-files#controls).

```yaml
controls:
  apple_require_hardware_attestation: true
```

Hosts with supported hardware that enroll through Apple Business then complete a device attestation challenge. Other hosts enroll with SCEP and aren't attested.

> **Warning:** The same reference describes `only_allow_apple_business_enrollment`. With both settings on, enrollment is ACME-only. Manual enrollment, over-the-air enrollment, and account-driven User Enrollment (BYOD) are blocked. Intel Macs can't enroll. Enrolled hosts that don't meet both conditions lose MDM when their certificate expires.

### Optional: Issue certificates from your own CA

Connect Fleet to your certificate authority, then deploy certificates in configuration profiles. Follow [deploy certificates to connect end users to third-party tools](https://fleetdm.com/guides/connect-end-user-to-wifi-with-certificate).

## Verify

1. Confirm that the server refuses TLS 1.2. Replace `fleet.example.com` with your Fleet server's address. The connection fails when the setting is active.

   ```bash
   openssl s_client -connect fleet.example.com:443 -tls1_2
   ```

2. Log in with the password of a user who has SSO turned on. Fleet refuses the login.
3. In Fleet, go to **Controls > OS settings > Disk encryption** and confirm that hosts report a status.

## Further reading

- [Fleet server configuration](https://fleetdm.com/docs/configuration/fleet-server-configuration)
- [Track post-quantum readiness with Fleet policies](https://fleetdm.com/guides/track-post-quantum-readiness-with-fleet-policies)
- [NIST Cryptographic Module Validation Program](https://csrc.nist.gov/projects/cryptographic-module-validation-program)

<meta name="articleTitle" value="Hosting Fleet in a federal environment">
<meta name="authorFullName" value="Dhruv Majumdar">
<meta name="authorGitHubUsername" value="karmine05">
<meta name="publishedOn" value="2027-01-04">
<meta name="category" value="guides">
<meta name="description" value="How Fleet maps to federal cryptography and operations requirements when you host it yourself, with a Jamf Pro comparison.">
