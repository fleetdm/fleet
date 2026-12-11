# Inventory quantum-vulnerable cryptography with Fleet

Moving to post-quantum cryptography starts with knowing where RSA and elliptic-curve (ECC) keys live today. This guide sets up Fleet reports that find certificates with RSA and ECC keys, SSH keys by type, SSH servers that don't offer post-quantum key exchange, and hosts running crypto libraries too old to support it. It covers macOS, Windows, and Linux hosts. It doesn't cover network appliances, cloud key stores, or certificates that live only on servers Fleet doesn't manage.

## Prerequisites

- Fleet with fleetd installed on your hosts
- An admin or maintainer role in Fleet, globally or on the fleets you want to report on
- fleetd 1.64.0 or later on macOS and Linux hosts, for the `fleetd_sshd_config` table (named `sshd_config` in fleetd 1.64.0)
- Optional: a Fleet GitOps repository, to save the reports as code

## Find certificates with RSA and elliptic-curve keys

The [`certificates`](https://fleetdm.com/tables/certificates) table lists certificates on macOS, Windows, and Linux hosts, including each one's key algorithm and key strength.

1. In Fleet, go to **Reports** and select **Add report**.
2. Paste this query:

   ```sql
   SELECT common_name, issuer, key_algorithm, key_strength, signing_algorithm,
     datetime(CAST(not_valid_after AS INTEGER), 'unixepoch') AS expires, path
   FROM certificates
   WHERE ca = '0'
     AND issuer NOT LIKE '%O=System Identity%'
     AND path NOT LIKE '%/apsd.keychain';
   ```

3. Name it "Certificates by key algorithm", set the platforms to macOS, Windows, and Linux, and select **Save**.

RSA certificates report `rsaEncryption` as the key algorithm and the key size in bits as the key strength. Elliptic-curve certificates report `id-ecPublicKey`, and on macOS the key strength is the curve name (for example, `prime256v1` or `secp384r1`) instead of a bit count.

> **Note:** Without `ca = '0'`, the results include every root certificate in the operating system's trust store, hundreds of rows per host. Your OS vendor replaces those through OS updates. To include your own internal certificate authorities, replace `ca = '0'` with `(ca = '0' OR issuer LIKE '%Your CA name%')`.

> **Note:** The last two `WHERE` lines skip certificates that macOS creates and manages on every Mac: the `com.apple.systemdefault` and `com.apple.kerberos.kdc` system identities and the Apple Push Notification service certificate. You can't reissue them, so they'd only add noise.

> **Note:** On macOS, certificates from ACME configuration profiles can be bound to the Mac's hardware and don't appear in the `certificates` table. iPhones and iPads don't run fleetd, so this report doesn't cover them either. Fleet collects both over MDM: see them in each host's [certificates in host vitals](https://fleetdm.com/guides/view-certificates-in-host-vitals).

## Find SSH keys by type

SSH keys need two reports: private keys in users' home directories, and public keys that are allowed to log in.

### Private keys

The [`user_ssh_keys`](https://fleetdm.com/tables/user_ssh_keys) table works on macOS, Windows, and Linux. It must be joined against the `users` table.

```sql
SELECT u.username, k.path, k.key_type, k.key_length, k.encrypted
FROM users u
CROSS JOIN user_ssh_keys k USING (uid)
WHERE k.key_type != '';
```

> **Note:** This table only sees key files on disk. Keys held by a password manager's SSH agent, a hardware security key, or the Secure Enclave don't appear here.

### Authorized keys

The [`authorized_keys`](https://fleetdm.com/tables/authorized_keys) table works on macOS and Linux.

```sql
SELECT u.username, a.algorithm, a.key_file
FROM users u
CROSS JOIN authorized_keys a USING (uid);
```

Save both as reports, the same way as the certificates report.

## Check SSH server key exchange

The [`fleetd_sshd_config`](https://fleetdm.com/tables/fleetd_sshd_config) table reports the SSH server's effective configuration, including compiled-in defaults and `Include` files. This report shows whether each host's SSH server offers hybrid post-quantum key exchange (`mlkem768x25519-sha256` or `sntrup761x25519-sha512`).

```sql
SELECT
  CASE WHEN value LIKE '%mlkem768x25519%' OR value LIKE '%sntrup761x25519%'
    THEN 'yes' ELSE 'no' END AS post_quantum_kex,
  value AS kex_algorithms
FROM fleetd_sshd_config
WHERE keyword = 'kexalgorithms';
```

> **Note:** fleetd 1.64.0 named this table `sshd_config`. Later fleetd versions renamed it to `fleetd_sshd_config`, because osquery 5.25.0 adds its own `sshd_config` table with different columns that replaces fleetd's. On hosts running fleetd 1.64.0 with osquery older than 5.25.0, replace `fleetd_sshd_config` with `sshd_config` in these queries.

Set the platforms to macOS and Linux. Hosts that return `no` either run an OpenSSH version older than 9.0 or have a `KexAlgorithms` line in their SSH server config that leaves the post-quantum options out.

## Find hosts on older crypto libraries

Post-quantum key exchange depends on the software doing the connecting. Check these versions in Fleet's software and OS inventory:

| Component | Version with post-quantum key exchange | Where to check in Fleet |
|---|---|---|
| OpenSSH | 9.0 added `sntrup761x25519-sha512` as the default. 10.0 made `mlkem768x25519-sha256` the default. | **Software**, search `openssh` (Linux) |
| OpenSSL | 3.5 added ML-KEM and hybrid TLS key exchange. | **Software**, search `openssl` (Linux) |
| Apple platforms | iOS 26, iPadOS 26, and macOS Tahoe 26 use hybrid key exchange in TLS 1.3 by default. | **Hosts**, filter by OS version |

> **Note:** On macOS, OpenSSH ships with the operating system and doesn't appear as a separate software item. Use the macOS version instead.

To see which hosts have an older version, select the software item in **Software**, then select the version to see its hosts.

## Optional: check certificates on internal services

The [`curl_certificate`](https://fleetdm.com/tables/curl_certificate) table connects to a host name and reports the certificate and TLS connection it gets back. Run it as a live report from one or two hosts instead of saving it to run on every host.

```sql
SELECT hostname, tls_version, cipher_suite, signature_algorithm, valid_to
FROM curl_certificate
WHERE hostname = 'intranet.example.com:443';
```

Replace `intranet.example.com:443` with your service's host name and port.

> **Note:** `curl_certificate` doesn't report the key exchange group the connection used, so it can't confirm that a connection used post-quantum key exchange. Use it to find services with RSA-signed certificates and old TLS versions.

## Save the reports with GitOps

If you manage Fleet with GitOps, save the reports in a file instead of creating them in the UI.

1. Create `platforms/all/reports/pqc-inventory.yml`:

   ```yaml
   - name: Certificates by key algorithm
     description: Non-CA certificates with their key algorithm, key strength, and expiration, for post-quantum migration planning.
     query: SELECT common_name, issuer, key_algorithm, key_strength, signing_algorithm, datetime(CAST(not_valid_after AS INTEGER), 'unixepoch') AS expires, path FROM certificates WHERE ca = '0' AND issuer NOT LIKE '%O=System Identity%' AND path NOT LIKE '%/apsd.keychain';
     platform: darwin,windows,linux
     interval: 86400
   - name: SSH private keys by type
     description: SSH key files in users' home directories, with key type and length.
     query: SELECT u.username, k.path, k.key_type, k.key_length, k.encrypted FROM users u CROSS JOIN user_ssh_keys k USING (uid) WHERE k.key_type != '';
     platform: darwin,windows,linux
     interval: 86400
   - name: SSH authorized keys by algorithm
     description: Public keys allowed to log in over SSH, with their algorithm.
     query: SELECT u.username, a.algorithm, a.key_file FROM users u CROSS JOIN authorized_keys a USING (uid);
     platform: darwin,linux
     interval: 86400
   - name: SSH server post-quantum key exchange
     description: Whether the SSH server offers hybrid post-quantum key exchange.
     query: SELECT CASE WHEN value LIKE '%mlkem768x25519%' OR value LIKE '%sntrup761x25519%' THEN 'yes' ELSE 'no' END AS post_quantum_kex, value AS kex_algorithms FROM fleetd_sshd_config WHERE keyword = 'kexalgorithms';
     platform: darwin,linux
     interval: 86400
   ```

2. In each fleet file that should run them (for example, `fleets/workstations.yml`), add the file under `reports`:

   ```yaml
   reports:
     - paths: ../platforms/all/reports/*.yml
   ```

3. Open a pull request and merge it after the dry run passes.

## Verify

1. Go to **Hosts** and select a host you know well.
2. Select **Actions > Live report**, then choose **Certificates by key algorithm**.
3. Compare the results with the certificates you expect on it, such as its Wi-Fi, VPN, or device identity certificates.

Saved reports collect results on their interval, so give them up to a day before the report pages fill in.

## Troubleshoot

**`user_ssh_keys` returns nothing for users who use SSH**

Their keys probably live in an SSH agent or on hardware, not in `~/.ssh`. Check their `~/.ssh/config` for an `IdentityAgent` line.

**`fleetd_sshd_config` returns an error or no rows**

The host is running fleetd 1.64.0, which names the table `sshd_config`, or an older fleetd without it, or OpenSSH server isn't installed. Update fleetd, or check for `sshd` on the host.

**Thousands of certificate rows per host**

The `ca = '0'` filter is missing, so the results include the operating system's trust store.

## Further reading

- [What the post-quantum joint statement means for your devices](https://fleetdm.com/articles/post-quantum-joint-statement-what-it-means-for-your-devices)
- [Quantum-readiness: migration to post-quantum cryptography](https://www.cisa.gov/resources-tools/resources/quantum-readiness-migration-post-quantum-cryptography) (CISA, NSA, and NIST)
- [Reports in GitOps](https://fleetdm.com/docs/configuration/yaml-files#reports)

<meta name="articleTitle" value="Inventory quantum-vulnerable cryptography with Fleet">
<meta name="authorFullName" value="Kitzy">
<meta name="authorGitHubUsername" value="kitzy">
<meta name="category" value="guides">
<meta name="publishedOn" value="2026-12-04">
<meta name="description" value="Use Fleet reports to find RSA and elliptic-curve certificates, SSH keys, and SSH servers without post-quantum key exchange.">
