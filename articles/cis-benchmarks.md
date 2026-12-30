# CIS Benchmarks

CIS Benchmarks are consensus-based security configuration guidelines from the [Center for Internet Security](https://www.cisecurity.org/cis-benchmarks) (CIS). Fleet provides CIS Benchmark policies so you can check your hosts against them.

CIS Benchmark policies are available in all Fleet tiers, including Fleet Free.

Fleet provides policies for the following benchmarks:

| Platform | CIS Benchmark version | Folder |
|----------|-----------------------|--------|
| macOS 15 Sequoia | v2.1.0 | [`macos-15/`](https://github.com/fleetdm/fleet/tree/main/docs/solutions/cis/macos-15) |
| macOS 26 Tahoe | v1.1.0 | [`macos-26/`](https://github.com/fleetdm/fleet/tree/main/docs/solutions/cis/macos-26) |
| Windows 10 Enterprise | v5.0.0 | [`win-10/`](https://github.com/fleetdm/fleet/tree/main/docs/solutions/cis/win-10) |
| Windows 11 Enterprise | v5.0.1 | [`win-11/`](https://github.com/fleetdm/fleet/tree/main/docs/solutions/cis/win-11) |
| Windows 11 Enterprise (Intune) | v8.1 | [`win-11-intune/`](https://github.com/fleetdm/fleet/tree/main/docs/solutions/cis/win-11-intune) |

Fleet no longer provides policies for the macOS 13 Ventura and macOS 14 Sonoma benchmarks, because Fleet no longer supports those macOS versions.

[Where possible](#limitations), each CIS Benchmark recommendation is implemented as a [policy](https://fleetdm.com/docs/rest-api/rest-api#policies) in Fleet.

These policies assess your hosts against the CIS Benchmarks. They don't remediate anything on their own, so a host fails a policy if no configuration profile or script enforces the setting. Some platform folders include configuration profiles and scripts that enforce the settings. With [automations](https://fleetdm.com/guides/automations#basic-article), you can use the policies as the basis for compliance and remediation in Fleet.

For example, this is the query for **[macOS 15] CIS - Ensure FileVault Is Enabled (MDM Required)**:

```sql
SELECT 1 WHERE 
      EXISTS (
        SELECT 1 FROM managed_policies WHERE 
            domain='com.apple.MCX' AND 
            name='dontAllowFDEDisable' AND 
            (value = 1 OR value = 'true')
        )
      AND NOT EXISTS (
        SELECT 1 FROM managed_policies WHERE 
            domain='com.apple.MCX' AND 
            name='dontAllowFDEDisable' AND 
            (value != 1 AND value != 'true')
        )
      AND EXISTS (
        SELECT 1 FROM disk_encryption WHERE 
            user_uuid IS NOT "" AND 
            filevault_status = 'on' 
        );  
```

This policy is evaluating 2 attributes:

1. Is FileVault currently enabled?
2. Is there a profile in place that prevents FileVault from being disabled?

If either of these conditions fails, the host is considered to be failing the policy.

## How to add CIS Benchmarks

Fleet stores CIS policies in [GitOps format](https://fleetdm.com/docs/configuration/yaml-files#policies) in [`docs/solutions/cis/`](https://github.com/fleetdm/fleet/tree/main/docs/solutions/cis), with one folder per platform. Each folder has a `policies/` folder with the policy YAML:

- macOS 15, macOS 26, Windows 10, and Windows 11: `policies/cis-policy-queries.yml`
- Windows 11 (Intune): `policies/bl_win11_intune.yml` (baseline), `policies/l1_win11_intune.yml` (Level 1), and `policies/l2_win11_intune.yml` (Level 2)

Each policy name starts with its platform, like `[macOS 15] CIS - ...` or `[Win 11] CIS - ...`.

To add the policies, copy the YAML file into your GitOps repository. Then reference it with `path:` in your `default.yml` file or the fleet's YAML file (fleets are Fleet Premium only).

Most platform folders use the same filename, so give each copy a unique name, like `cis-macos-15.yml`. Each `path` is relative to the YAML file that references it. For example, in `default.yml`:

```yaml
policies:
  - path: ./lib/cis-macos-15.yml
```

In a fleet's YAML file in `fleets/`:

```yaml
policies:
  - path: ../lib/cis-macos-15.yml
```

To add only some of the policies, copy the ones you want into your own YAML file. Learn more about [Fleet's YAML files](https://fleetdm.com/docs/configuration/yaml-files#policies).

Then run `fleetctl gitops` (or let your CI pipeline run it) to apply the changes.

### Add policies without GitOps

If you don't use GitOps, add the policies with `fleetctl apply`. It needs a different YAML format, so convert the file first.

1. Download the policy YAML file for your platform.
2. On macOS or Linux, convert the file:

```sh
awk '/^- /{if(n++)print "---"; print "kind: policy\nspec:"; sub(/^- /,"  ")} n' cis-policy-queries.yml > cis-policies.yml
```

3. To add only some of the policies, delete the ones you don't want from `cis-policies.yml`.
4. Add the policies to all hosts:

```sh
fleetctl apply -f cis-policies.yml
```

To add the policies to one fleet instead (Fleet Premium only), include `--policies-fleet "<fleet name>"`.

To update, repeat these steps with the new file. `fleetctl apply` doesn't delete policies, so delete the old version of any renamed policy in the Fleet UI.

## Update to newer CIS policies

Fleet updates the files in `docs/solutions/cis/` when CIS publishes new benchmark versions. Your copies don't change until you copy in the new files.

When you update, some policy names may have changed to match new CIS wording. GitOps matches policies by name:

- Policies with the same name are updated. They keep their results unless the query changed.
- Renamed policies are deleted and recreated. They have no results until hosts next check in.

To update:

1. Copy the new YAML file over your copy in your GitOps repository.
2. Run `fleetctl gitops --dry-run` to see which policies would be deleted.
3. To keep a renamed policy's results, change its name in your copy back to the old name. This only works if the query didn't change.
4. Run `fleetctl gitops` to apply the changes.

## Levels 1 and 2
CIS designates various benchmarks as Level 1 or Level 2 to describe the level of thoroughness and burden that each benchmark represents.

Each policy's level is noted in a YAML comment (for example, `# tags: compliance, CIS, CIS_Level1`). These comments are for reference only, because GitOps doesn't support `tags` in policies. For Windows 11 (Intune), Level 1 and Level 2 policies are in separate files. 

### Level 1

Items in this profile intend to:
- be practical and prudent;
- provide a clear security benefit; and
- not inhibit the utility of the technology beyond acceptable means.

### Level 2

This profile extends the "Level 1" profile. Items in this profile exhibit one or more of the following characteristics:
- are intended for environments or use cases where security is paramount or acts as defense in depth measure
- may negatively inhibit the utility or performance of the technology.

## Requirements

Following are the requirements to use the CIS Benchmarks in Fleet:

- Devices must be running [`fleetd`](https://fleetdm.com/docs/using-fleet/orbit), Fleet's lightweight agent.
- Some CIS Benchmarks explicitly involve verifying MDM-based controls, so devices must be enrolled to an MDM solution.
- On macOS, the orbit component of fleetd must have "Full Disk Access", see [Grant Full Disk Access to Osquery on macOS](https://fleetdm.com/guides/enroll-hosts#grant-full-disk-access-to-osquery-on-macos).

## Limitations

Certain benchmarks cannot be automated by a policy in Fleet. For a list of specific benchmarks which are not covered, please visit the README for each benchmark:

- [macOS 15.0 Sequoia](https://github.com/fleetdm/fleet/blob/main/docs/solutions/cis/macos-15/README.md)
- [macOS 26.0 Tahoe](https://github.com/fleetdm/fleet/blob/main/docs/solutions/cis/macos-26/README.md)
- [Windows 10 Enterprise](https://github.com/fleetdm/fleet/blob/main/docs/solutions/cis/win-10/README.md)
- [Windows 11 Enterprise](https://github.com/fleetdm/fleet/blob/main/docs/solutions/cis/win-11/README.md)
- [Windows 11 (Intune)](https://github.com/fleetdm/fleet/blob/main/docs/solutions/cis/win-11-intune/README.md)

## Performance testing
In August 2023, we completed [scale testing on 10k Windows hosts and 70k macOS hosts](https://docs.google.com/document/d/1OSpyzMkHjVhG_-EIBkLu7X3hj_XfVASGl3IXIYChpck/edit?usp=sharing). Ultimately, we validated both server and host performance at that scale.

<meta name="category" value="guides">
<meta name="authorGitHubUsername" value="lucasmrod">
<meta name="authorFullName" value="Lucas Rodriguez">
<meta name="publishedOn" value="2024-04-02">
<meta name="articleTitle" value="CIS Benchmarks">
<meta name="description" value="Read about how Fleet's implementation of CIS Benchmarks offers consensus-based cybersecurity guidance.">
