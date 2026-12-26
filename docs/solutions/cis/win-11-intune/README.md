# CIS Microsoft Intune for Windows 11 benchmark

Fleet's policies are written against the **CIS Microsoft Intune for Windows 11 Benchmark v5.0.0** (released June 25, 2026), for Windows 11 devices whose settings are delivered through an MDM (Intune Settings Catalog paths or the equivalent CSPs). CIS has since published v5.0.1; it doesn't change any recommendation's number, title, profile, or Settings Catalog path, so these policies cover both. You can refer to the [CIS website](https://www.cisecurity.org/benchmark/intune) for full details about this benchmark.

This is a different benchmark from the CIS Microsoft Windows 11 Enterprise benchmark (see [`../win-11`](../win-11)). Earlier versions of this README said "v8.1 of the CIS benchmark for Windows 11 Enterprise"; the `v8.1` came from the `framework:CISv8.1` tag, which refers to CIS Controls v8.1. The previous version of these files covered CIS Microsoft Intune for Windows 11 Benchmark v4.0.0.

For requirements and usage details, see the [CIS Benchmarks](https://fleetdm.com/docs/using-fleet/cis-benchmarks) documentation.

### Contents

| Folder | Description |
|--------|-------------|
| `policies/` | GitOps-compatible policy YAML (bl/l1/l2): import via `fleetctl apply` or reference with `- path:` in `fleet.yml` |
| `configuration-profiles/` | SyncML XML profiles: upload via Fleet UI or `fleetctl apply` to enforce a subset of the settings checked by the policies |
| `scripts/` | PowerShell script (registry-based settings): upload via Fleet UI or `fleetctl apply` and link as `run_script` remediation in the corresponding policy |

### Policy files

Policies are split by CIS profile:

| File | CIS profile | Policies | Description |
|------|-------------|----------|-------------|
| `bl_win11_intune.yml` | BitLocker (BL) | 29 | BitLocker and the device-installation/DMA settings that protect it. Apply together with Level 1 on devices that use BitLocker |
| `l1_win11_intune.yml` | Level 1 | 300 | Standard security configuration for most environments |
| `l2_win11_intune.yml` | Level 2 | 83 | High-security configuration for environments requiring stricter controls |

Every policy carries the tag scheme from [#34684](https://github.com/fleetdm/fleet/issues/34684) in a comment (`framework`, `benchmark`, `level`, `category`, `control`, `cis_safeguard_ids`). `cis_safeguard_ids` is the recommendation number in v5.0.0 (for example `CIS45.7`).

### Changes from v4.0.0

| Change | Count | Notes |
|--------|-------|-------|
| Added | 16 | SMB hardening for Lanman Server and Lanman Workstation (13), `Allow Toasts` above lock, `Allow Custom SSPs and APs to be loaded into LSASS`, `Require Ipps Policy` (L2). The 7 new Device Compliance recommendations are Manual (see Limitations) |
| Removed | 61 | Microsoft Defender Antivirus, attack surface reduction and exploit protection settings (36; Defender Antivirus now has its own CIS Microsoft Intune for Microsoft Defender Antivirus benchmark), Device Lock password settings (9), BitLocker startup authentication (5), and 11 legacy or redundant settings (for example the "if client/server agrees" SMB signing settings, `Do not store LAN Manager hash value`, two L2 services) |
| Changed value | 8 | Includes `Privilege Use Audit Sensitive Privilege Use` (now `Success`), firewall log file paths (any configured path), `Generate Security Audits` and `Impersonate Client` (add `RESTRICTED SERVICES\PrintSpoolerService`), Windows LAPS `Password Complexity` (passphrases conform) |
| Moved from L1 to L2 | 4 | `Interactive logon: Do not require CTRL+ALT+DEL`, `Limit Diagnostic Log Collection`, `Limit Dump Collection`, `Allow widgets` |
| Renumbered | 215 | Section numbers shifted after the removals; only the `cis_safeguard_ids` tag changed. Four policies that were missing the tag (`Accounts: Rename administrator/guest account`, `Interactive logon: Message text/title`) now have it |

Policy names didn't change unless the CIS title changed, so existing GitOps references keep working for unchanged recommendations.

### Limitations

The following v5.0.0 recommendations are Manual assessments and have no policy in these files. They're Intune compliance-policy settings that Intune evaluates in its own service, and a Fleet policy can't read an Intune compliance policy.

| CIS ID | Level | Recommendation |
|--------|-------|----------------|
| 106.1.1 | L1 | Ensure 'Device Health: BitLocker' is set to 'Require' |
| 106.1.2 | L1 | Ensure 'Device Health: Secure Boot' is set to 'Require' |
| 106.1.3 | L1 | Ensure 'Device Health: Code integrity' is set to 'Require' |
| 106.2.1.1 | L1 | Ensure 'System Security: Device Security: Firewall' is set to 'Require' |
| 106.2.1.2 | L1 | Ensure 'System Security: Device Security: Trusted Platform Module (TPM)' is set to 'Require' |
| 106.2.1.3 | L1 | Ensure 'System Security: Device Security: Antivirus' is set to 'Require' |
| 106.2.1.4 | L1 | Ensure 'System Security: Device Security: Antispyware' is set to 'Require' |

Other notes:

- **Microsoft Defender Antivirus.** v5.0.0 moved the Defender Antivirus and attack surface reduction settings to the separate CIS Microsoft Intune for Microsoft Defender Antivirus benchmark, so they're no longer in these files.
- **BitLocker.** Fleet doesn't accept a custom configuration profile with BitLocker settings, so these profiles don't include them. Use Fleet's disk encryption for the settings it manages, and Group Policy for the others.
- **Windows Hello for Business (98.x).** The CSP path includes your Microsoft Entra tenant ID, so you need your own profile.
- **Windows Pro.** On Windows 11 Pro 26H2, the CSP refused the settings for 23.2, 33.2, 33.3, 33.4, 55.4 and 55.5. Group Policy works.
- **Display language.** The user rights queries (90.x) match English account names. They may fail on hosts that use another display language.
- **Config Refresh (15.2).** The query reads the refresh time of any MDM enrollment on the host. It was tested on a host enrolled in Fleet, not in Intune.

### How these policies work

Most policies use `mdm_bridge` queries to read CSP (Configuration Service Provider) values via OMA-URI, allowing Fleet to verify settings that were applied through Intune or Fleet configuration profiles. Settings without a readable CSP result are checked in the registry.
