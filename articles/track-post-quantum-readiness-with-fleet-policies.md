# Track post-quantum readiness with Fleet policies

An inventory tells you where RSA and elliptic-curve (ECC) cryptography lives today. Policies tell you, every day, which hosts are ready for post-quantum cryptography and which aren't, and they can fix some gaps on their own. This guide sets up four policies: Macs on an OS version that uses post-quantum TLS by default, Windows hosts with post-quantum key exchange turned on in TLS, Linux SSH servers that offer post-quantum key exchange, and device certificates that don't outlive RSA and ECC. It covers macOS, Windows, and Linux remediation for key exchange. All three platforms run the certificate policy, but this guide doesn't include an automatic fix for it.

## Prerequisites

- Fleet Premium, for script automations and OS update enforcement
- fleetd 1.64.0 or later on Linux hosts, for the `fleetd_sshd_config` table (named `sshd_config` in fleetd 1.64.0)
- Windows 11 24H2 or 25H2 with the May 2026 preview update ([KB5089573](https://support.microsoft.com/help/5089573)) or any later update, for post-quantum key exchange in TLS
- An admin or maintainer role on the fleets you want to apply the policies to
- Optional: the reports from [Inventory quantum-vulnerable cryptography with Fleet](https://fleetdm.com/guides/inventory-quantum-vulnerable-cryptography-with-fleet), to see how many hosts each policy will fail before you turn on automations

> **Note:** Script automations only run for policies assigned to a fleet, not global policies, and the script must be added to the same fleet.

## Choose what to enforce now

Post-quantum key exchange already ships in current operating systems and OpenSSH, so you can enforce it today. Post-quantum signatures and certificates mostly aren't deployable yet, so for those you track and plan.

| Policy | Platforms | Automation |
|---|---|---|
| macOS 26 or later | macOS | OS update enforcement |
| TLS offers post-quantum key exchange | Windows | Script |
| SSH server offers post-quantum key exchange | Linux | Script |
| No device certificates valid past 2035 | macOS, Windows, Linux | None at first. Reissue certificates through your CA. |

## Require macOS 26 or later

In macOS Tahoe 26 and later, apps that use Apple's networking APIs offer hybrid post-quantum key exchange (X25519MLKEM768) in TLS 1.3 by default.

1. Add a policy with this query, for macOS:

   ```sql
   SELECT 1 FROM os_version WHERE CAST(major AS INTEGER) >= 26;
   ```

2. Turn on OS update enforcement for the same fleet. Go to **Controls > OS updates**, select **macOS**, and set a minimum version and deadline.

> **Note:** Macs that can't run macOS 26 keep failing this policy. Use the failing host list as your hardware refresh list for post-quantum readiness.

iPhones and iPads don't run fleetd, so they can't run policies. Use OS update enforcement for iOS 26 and iPadOS 26 on those fleets.

## Require post-quantum key exchange in TLS on Windows

Windows 11 supports hybrid post-quantum key exchange in TLS 1.3, but it's off by default. Until you turn it on, apps that use the TLS built into Windows offer only classical key exchange. That includes PowerShell, `curl.exe`, and the Windows MDM client. Browsers such as Chrome, Edge, and Firefox use their own TLS libraries, so this setting doesn't affect them.

TLS calls a key exchange algorithm a group, and Windows keeps an ordered list of the groups it offers. Windows settings call them ECC curves. The hybrid post-quantum group this guide turns on is `X25519_MLKEM768`, which combines X25519 with ML-KEM-768.

1. Add a policy with this query, for Windows:

   ```sql
   SELECT 1 WHERE COALESCE(
     (SELECT data FROM registry
      WHERE path = 'HKEY_LOCAL_MACHINE\SOFTWARE\Policies\Microsoft\Cryptography\Configuration\SSL\00010002\EccCurves'
        AND data != ''),
     (SELECT data FROM registry
      WHERE path = 'HKEY_LOCAL_MACHINE\SYSTEM\CurrentControlSet\Control\Cryptography\Configuration\Local\SSL\00010002\EccCurves'),
     ''
   ) || ',' LIKE 'X25519\_MLKEM768,%' ESCAPE '\';
   ```

   The query reads the host's TLS group list from the registry and passes when `X25519_MLKEM768` is first on it. Windows offers its groups in list order, and some servers pick the first one they support. The first path is the list that Group Policy sets, which replaces the local list. The second path is the local list.

   > **Note:** Windows 10 hosts, and Windows 11 hosts that are behind on updates, keep failing this policy. Windows 10 doesn't support post-quantum key exchange in TLS.

2. Download [`enable-post-quantum-tls-key-exchange.ps1`](https://github.com/fleetdm/fleet/blob/main/docs/solutions/windows/scripts/enable-post-quantum-tls-key-exchange.ps1) and add it to the fleet's scripts. It needs no changes unless you need ML-KEM-1024.
3. Open the policy, add a **Run script** automation, and choose the script.

The script puts `X25519_MLKEM768` at the front of the host's TLS group list and keeps the other groups on the list after it. Connections to servers that don't support the group work as before. Apps use the new list the next time they start.

If a server only accepts ML-KEM-1024, for example one restricted to CNSA 2.0 algorithms, change `$HybridGroups` at the top of the script to `@('SecP384r1_MLKEM1024', 'X25519_MLKEM768')`. Then change the group name in the policy query to `SecP384r1\_MLKEM1024`. Keep the backslash, which makes the query match the underscore exactly.

> **Warning:** Try the automation on a small set of hosts first. Assign the policy to a test fleet, or limit it with `labels_include_any`, before you apply it everywhere. Windows sends a key share for the groups at the front of its list, so each group you add makes the first message of every TLS 1.3 connection larger. On Windows 11 25H2, that message grew from about 450 bytes to about 1,570 bytes with `X25519_MLKEM768`, and to about 3,170 bytes with both groups. Network devices that inspect TLS can mishandle a first message that spans several packets.

> **Note:** If Group Policy sets **ECC Curve Order**, the script doesn't change the host. It exits with an error that shows the policy's list. Put the group at the front of the Group Policy setting instead.

## Require post-quantum key exchange on Linux SSH servers

OpenSSH has offered hybrid post-quantum key exchange by default since version 9.0. Hosts that fail this policy usually have a `KexAlgorithms` line from a hardening baseline that leaves the post-quantum options out.

1. Add a policy with this query, for Linux:

   ```sql
   SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM fleetd_sshd_config)
   OR EXISTS (
     SELECT 1 FROM fleetd_sshd_config
     WHERE keyword = 'kexalgorithms'
       AND (value LIKE '%mlkem768x25519%' OR value LIKE '%sntrup761x25519%')
   );
   ```

   Hosts without an SSH server pass.

   > **Note:** fleetd 1.64.0 named this table `sshd_config`. Later fleetd versions renamed it to `fleetd_sshd_config`, because osquery 5.25.0 adds its own `sshd_config` table with different columns that replaces fleetd's. On hosts running fleetd 1.64.0 with osquery older than 5.25.0, replace `fleetd_sshd_config` with `sshd_config` in this query and in the GitOps policy file below.

2. Download [`enable-post-quantum-ssh-key-exchange.sh`](https://github.com/fleetdm/fleet/blob/main/docs/solutions/linux/scripts/enable-post-quantum-ssh-key-exchange.sh) and add it to the fleet's scripts. It needs no changes.
3. Open the policy, add a **Run script** automation, and choose the script.

The script adds the post-quantum algorithms the host's OpenSSH supports to the front of the SSH server's current `KexAlgorithms` list, in a drop-in file at `/etc/ssh/sshd_config.d/00-post-quantum-kex.conf`. It checks the config with `sshd -t` and reloads the SSH service. Existing sessions stay connected.

> **Warning:** Try the automation on a small set of hosts first. Assign the policy to a test fleet, or limit it with `labels_include_any`, before you apply it everywhere. The script removes its drop-in file and exits with an error if `sshd -t` fails, but a bad SSH config on a remote server is still the fastest way to lose access to it.

> **Note:** There's no policy here for users' SSH keys. OpenSSH doesn't offer post-quantum user key types yet. Post-quantum key exchange already protects recorded SSH sessions from "harvest now, decrypt later" attacks, which is the more urgent risk.

## Flag certificates that outlive RSA and ECC

NIST's draft transition plan for post-quantum cryptography, [NIST IR 8547](https://csrc.nist.gov/pubs/ir/8547/ipd), disallows RSA and ECC after 2035. A device certificate issued today with a 10- or 20-year lifetime outlives the algorithm that signs it. This policy fails hosts with a certificate that's valid past January 1, 2036.

```sql
SELECT 1 WHERE NOT EXISTS (
  SELECT 1 FROM certificates
  WHERE ca = '0'
    AND CAST(not_valid_after AS INTEGER) >= 2082758400
    AND issuer NOT LIKE '%O=System Identity%'
    AND path NOT LIKE '%/apsd.keychain'
);
```

Set the platforms to macOS, Windows, and Linux.

> **Note:** The last two `WHERE` lines skip certificates that macOS creates and manages: the `com.apple.systemdefault` and `com.apple.kerberos.kdc` system identities, which are valid until 2045, and the Apple Push Notification service certificate. Without them, every Mac fails.

> **Note:** This policy can't see certificates from ACME configuration profiles that are bound to the Mac's hardware, or any certificates on iPhones and iPads. A host can pass while one of those is valid past 2035. Check the lifetime in the ACME profile or your certificate authority's template, and review those certificates in [host vitals](https://fleetdm.com/guides/view-certificates-in-host-vitals).

Leave this policy without an automation at first. To fix a failing host, shorten the certificate lifetime in your certificate authority's template, then reissue the certificate. If the certificate comes from a SCEP or ACME configuration profile in Fleet, add a **Resend configuration profile** automation to the policy so failing hosts get a new certificate.

## Add the policies with GitOps

1. Save the scripts as `platforms/linux/scripts/enable-post-quantum-ssh-key-exchange.sh` and `platforms/windows/scripts/enable-post-quantum-tls-key-exchange.ps1`.
2. Create `platforms/linux/policies/post-quantum-ssh-key-exchange.yml`:

   ```yaml
   - name: Linux - SSH server offers post-quantum key exchange
     description: Checks that the SSH server offers hybrid post-quantum key exchange (mlkem768x25519 or sntrup761x25519).
     resolution: Fleet runs a script that adds post-quantum key exchange to the SSH server config. If it keeps failing, check the script output in the host's activity.
     query: SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM fleetd_sshd_config) OR EXISTS (SELECT 1 FROM fleetd_sshd_config WHERE keyword = 'kexalgorithms' AND (value LIKE '%mlkem768x25519%' OR value LIKE '%sntrup761x25519%'));
     platform: linux
     critical: false
     run_script:
       path: ../scripts/enable-post-quantum-ssh-key-exchange.sh
   ```

3. Create `platforms/macos/policies/post-quantum-macos-version.yml`:

   ```yaml
   - name: macOS - Running macOS 26 or later
     description: Checks that the Mac runs macOS 26 or later, which uses post-quantum key exchange in TLS by default.
     resolution: Install the latest macOS update. If your Mac can't run macOS 26, contact IT about a replacement.
     query: SELECT 1 FROM os_version WHERE CAST(major AS INTEGER) >= 26;
     platform: darwin
     critical: false
   ```

4. Create `platforms/windows/policies/post-quantum-tls-key-exchange.yml`:

   ```yaml
   - name: Windows - TLS offers post-quantum key exchange
     description: Checks that hybrid post-quantum key exchange (X25519_MLKEM768) is first on the Windows TLS group list.
     resolution: Fleet runs a script that turns on post-quantum key exchange in TLS. If it keeps failing, install the latest Windows update, then check the script output in the host's activity.
     query: SELECT 1 WHERE COALESCE((SELECT data FROM registry WHERE path = 'HKEY_LOCAL_MACHINE\SOFTWARE\Policies\Microsoft\Cryptography\Configuration\SSL\00010002\EccCurves' AND data != ''), (SELECT data FROM registry WHERE path = 'HKEY_LOCAL_MACHINE\SYSTEM\CurrentControlSet\Control\Cryptography\Configuration\Local\SSL\00010002\EccCurves'), '') || ',' LIKE 'X25519\_MLKEM768,%' ESCAPE '\';
     platform: windows
     critical: false
     run_script:
       path: ../scripts/enable-post-quantum-tls-key-exchange.ps1
   ```

5. Create `platforms/all/policies/certificates-valid-past-2035.yml`:

   ```yaml
   - name: No device certificates valid past 2035
     description: Checks for non-CA certificates valid past January 1, 2036, when NIST plans to disallow RSA and ECC.
     resolution: IT reissues the certificate with a shorter lifetime. No action needed from you.
     query: SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM certificates WHERE ca = '0' AND CAST(not_valid_after AS INTEGER) >= 2082758400 AND issuer NOT LIKE '%O=System Identity%' AND path NOT LIKE '%/apsd.keychain');
     platform: darwin,windows,linux
     critical: false
   ```

6. In the fleet file (for example, `fleets/workstations.yml`), make sure the scripts and policies are listed, and set the macOS update deadline:

   ```yaml
   controls:
     macos_updates:
       minimum_version: "latest"
       deadline_days: 14
     scripts:
       - paths: ../platforms/linux/scripts/*.sh
       - paths: ../platforms/windows/scripts/*.ps1
   policies:
     - paths: ../platforms/macos/policies/*.yml
     - paths: ../platforms/linux/policies/*.yml
     - paths: ../platforms/windows/policies/*.yml
     - paths: ../platforms/all/policies/*.yml
   ```

   Keep any other entries your fleet file already has under `controls` and `policies`.

7. Open a pull request and merge it after the dry run passes.

## Verify

1. Go to **Policies** and select the fleet. Each policy shows its passing and failing host counts after hosts check in, usually within an hour.
2. Select a failing Linux or Windows host, then find the **Activity** card on its host details page. Confirm the script ran and read its output.
3. After the script runs, the host passes its key exchange policy at its next policy check.
4. On a Windows host that passes, run this command in PowerShell. `curl.exe` uses the TLS built into Windows, and the response includes the key exchange group the connection used:

   ```powershell
   curl.exe -s https://www.cloudflare.com/cdn-cgi/trace
   ```

   Look for `kex=X25519MLKEM768`. Cloudflare reports the group under its standard name, which has no underscore.

## Troubleshoot

**The script says a `KexAlgorithms` line earlier in `/etc/ssh/sshd_config` takes precedence**

SSH uses the first value it reads for each setting. A hardening baseline set `KexAlgorithms` in the main config file before the `Include` line. Update that line in your baseline, or move it into a drop-in file.

**The script says `/etc/ssh/sshd_config` doesn't include `/etc/ssh/sshd_config.d/*.conf`**

Older distributions don't use drop-in files. Add the `KexAlgorithms` line from the script output to `/etc/ssh/sshd_config` through your configuration management tool.

**The script says OpenSSH doesn't support post-quantum key exchange**

The host's OpenSSH is older than 9.0. Update the OS or the `openssh-server` package.

**The SSH policy shows no results on some Linux hosts**

Those hosts run fleetd 1.64.0, which names the table `sshd_config`, or an older fleetd that doesn't have it. Update fleetd.

**The Windows script says the ECC Curve Order policy overrides it**

Group Policy sets the host's TLS group list, and that list replaces the local one. Add `X25519_MLKEM768` to the front of the **ECC Curve Order** setting, under **Computer Configuration > Administrative Templates > Network > SSL Configuration Settings**.

**The Windows script says the build doesn't support ML-KEM key exchange**

Windows 11 24H2 and 25H2 need build 26100.8524 or 26200.8524 or later. Windows 11 26H1 needs build 28000.2340 or later. Microsoft lists build 26100.33158 as the first for Windows Server 2025. Update Windows.

**A Windows host lists a post-quantum group, but connections don't use it**

Run `Get-TlsEccCurve` on the host, then check the spelling and the order.

Windows accepts a group name it doesn't recognize without an error, and then never offers it. Windows spells the group `X25519_MLKEM768`, with an underscore. OpenSSL and most other tools spell it `X25519MLKEM768`.

`Enable-TlsEccCurve` adds a group to the end of the list unless you pass `-Position 0`. A server that follows the client's order then picks a classical group. The policy in this guide only passes hosts with the Windows spelling first on the list.

## Further reading

- [What the post-quantum joint statement means for your devices](https://fleetdm.com/articles/post-quantum-joint-statement-what-it-means-for-your-devices)
- [Automatically run scripts](https://fleetdm.com/guides/policy-automation-run-script)
- [TLS supported groups in Windows 11 24H2, Windows Server 2025, and later](https://learn.microsoft.com/en-us/windows/win32/secauthn/tls-supported-groups-in-windows-11-24h2-and-later) (Microsoft)
- [Windows, TLS 1.3 and post quantum crypto FAQ](https://techcommunity.microsoft.com/blog/post-quantum-crypto-tech-blog/windows-tls-1-3-and-post-quantum-crypto-faq/4556389) (Microsoft)
- [Policies in GitOps](https://fleetdm.com/docs/configuration/yaml-files#policies)

<meta name="articleTitle" value="Track post-quantum readiness with Fleet policies">
<meta name="authorFullName" value="Kitzy">
<meta name="authorGitHubUsername" value="kitzy">
<meta name="category" value="guides">
<meta name="publishedOn" value="2026-12-04">
<meta name="description" value="Fleet policies and fixes for post-quantum readiness: macOS versions, Windows TLS, Linux SSH key exchange, and long-lived certificates.">
