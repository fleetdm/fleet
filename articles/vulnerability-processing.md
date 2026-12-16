# Vulnerability processing

Vulnerability processing in Fleet detects vulnerabilities (CVEs) for the software installed on your hosts.

To see what software is covered, check out the [Coverage section](#coverage).

<div purpose="embedded-content">
   <iframe src="https://www.youtube.com/embed/amJFecMWyvI" allowfullscreen></iframe>
</div>

## Coverage

Fleet detects vulnerabilities for these software types:

| Type                | macOS                                      | Windows                                          | Linux                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           | Android | iOS/iPadOS |
| ------------------- | ------------------------------------------ | ------------------------------------------------ |-----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|---------|------------|
| Apps                | ✅                                         | ✅                                               | ✅ On Linux, apps are installed as "Packages". | ❌ | ❌ |
| Operating system (OS) | ✅                                         | ✅                                            | ✅ Vulnerabilities in the Linux kernel. Learn more in [Linux coverage](#linux-coverage).                                                                                                                                                                                                                                                                                                     | ✅ Matched against the [Android security patch level](https://www.xda-developers.com/how-android-security-patch-updates-work/) (e.g. "2026-05-01"). | ❌ |
| Browser plugins     | Chrome extensions, Firefox extensions      | Chrome extensions, Firefox extensions            | Chrome extensions, Firefox extensions                                                                                                                                                                                                                                                                                                                                                                                                                                                                           | ❌ | ❌ |
| Packages            | Python, Homebrew, npm  | Python, Atom, Chocolatey, npm | Python, npm, deb, rpm, and pacman. Learn more in [Linux coverage](#linux-coverage). | ❌ | ❌ |
| IDE extensions      | VS Code, [VS Code forks](https://fleetdm.com/tables/vscode_extensions) (i.e. Grok Build), and [JetBrains IDEs](https://fleetdm.com/tables/jetbrains_plugins) (i.e. IntelliJ IDEA) | VS Code, [VS Code forks](https://fleetdm.com/tables/vscode_extensions) (i.e. Grok Build), and [JetBrains IDEs](https://fleetdm.com/tables/jetbrains_plugins) (i.e. IntelliJ IDEA) | VS Code, [VS Code forks](https://fleetdm.com/tables/vscode_extensions) (i.e. Grok Build), and [JetBrains IDEs](https://fleetdm.com/tables/jetbrains_plugins) (i.e. IntelliJ IDEA)                                                                                                                                                                                                                                                                                                                                   | ❌ | ❌ |

> If you find that Fleet is incorrectly marking software as vulnerable (false positive) or missing a vulnerability (false negative), please file a [bug](https://github.com/fleetdm/fleet/issues/new?template=bug-report.md). When false positives are fixed, it may take two hours for the false positives to disappear after upgrading Fleet. You can speed up this cleanup by running the vulnerabilities job manually.

### Linux coverage

Linux vulnerability coverage depends on the distribution (flavor).

| Type | Ubuntu | Red Hat Enterprise Linux (RHEL) and CentOS | Fedora† | Amazon Linux | Debian | Arch Linux and Omarchy | openSUSE |
| ---- | ------ | ------------- | ------ | ------------ | ------ | -------------------- | -------- |
| Kernel (OS) | ✅ | ✅ | ✅ | ✅ | ✅* | ❌ | ❌ |
| Browser plugins | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |
| Packages | ✅ | ✅ | ✅ | ✅ | ❌ | ✅* | ✅* |
| Cross-platform packages (Python, npm) | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |
| IDE extensions | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |

\* Software is matched against the NVD by version alone, which can produce false positives because the NVD doesn't account for distribution-specific backported security fixes.

† Fedora has no OVAL feed of its own. Fleet scans Fedora packages against RHEL OVAL definitions, [mapped by version](https://github.com/fleetdm/fleet/blob/main/server/vulnerabilities/oval/parsed/utils.go): Fedora 12–18 to RHEL 6, 19–27 to RHEL 7, 28–33 to RHEL 8, and 34–40 to RHEL 9. Fedora 41 and above aren't mapped explicitly and fall back to RHEL 9. Fedora and RHEL package versions differ, so Fedora results are approximate and may miss vulnerabilities or include false positives. A fix is [coming soon](https://github.com/fleetdm/fleet/issues/42407).

### Details

- Kernel (OS) vulnerabilities are detected against any installed kernel, even if it isn't the running kernel. For Ubuntu and RHEL, the kernel is detected using OSV by default. Custom Ubuntu kernels with unknown variants fall back to the NVD. If `vulnerabilities.osv_for_vulnerabilities` is off, known Ubuntu kernel variants (e.g. `-generic`, `-aws`, `-azure`) are detected using OVAL, and RHEL 7–9 kernels are detected using goval-dictionary.
- Debian is not covered by an advisory feed, so its `deb` system packages aren't scanned. Only the Debian kernel (`linux-image-*`) is matched against the NVD, which may report false positives because Debian backports security fixes.
- Arch Linux and Omarchy have no kernel (OS) vulnerability detection. `pacman` packages are matched against the NVD by version, which can produce false positives.
- Packages for Ubuntu and RHEL are detected using [OSV](https://osv.dev/) by default, or using OVAL definitions if `vulnerabilities.osv_for_vulnerabilities` is off.
- Packages for CentOS and Fedora are detected using [OVAL definitions](https://github.com/fleetdm/nvd/blob/master/oval_sources.json), except for vulnerabilities involving configuration files.
- Amazon Linux packages are detected using Amazon's [ALAS advisories](https://alas.aws.amazon.com/) via [goval-dictionary](https://github.com/vulsio/goval-dictionary) instead of OVAL, because Amazon backports fixes independently of RHEL.

## Sources

Fleet combines multiple sources to get accurate and up-to-date CVE information.

| Source | macOS | Windows | Linux | Android |
| ------ | ----- | ------- | ----- | ------- |
| [National Vulnerability Database (NVD)](https://nvd.nist.gov/developers/vulnerabilities) | CVE feeds | CVE feeds | CVE feeds; fallback for custom Ubuntu kernels, Debian kernel, Arch Linux packages, and other distributions | N/A |
| [VulnCheck](https://vulncheck.com/) | Enriched NVD CPE data | Enriched NVD CPE data | Enriched NVD CPE data | N/A |
| [Mac Office release notes](https://learn.microsoft.com/en-us/officeupdates/release-notes-office-for-mac) | Office for Mac vulnerabilities | N/A | N/A | N/A |
| [Microsoft MSRC Security Bulletins](https://msrc.microsoft.com/update-guide) | N/A | Windows OS vulnerabilities | N/A | N/A |
| [OVAL definitions](https://github.com/fleetdm/nvd/blob/master/oval_sources.json) | N/A | N/A | CentOS and Fedora packages, and Ubuntu and RHEL packages when OSV is off | N/A |
| [Amazon Linux Security Advisories (ALAS)](https://alas.aws.amazon.com/) via [goval-dictionary](https://github.com/vulsio/goval-dictionary) | N/A | N/A | Amazon Linux packages, and RHEL 7–9 kernel vulnerabilities when OSV is off | N/A |
| [Open Source Vulnerabilities (OSV)](https://osv.dev/) | N/A | N/A | Ubuntu and RHEL packages and kernels | Android OS vulnerabilities |


> **Note:** Fleet Premium includes CVSSv3 scores from NVD CVE feeds. Primary scores are preferred to Secondary scores if both are available, and v3.1 scores of the same type are preferred to v3.0.

## Limitations

Currently, only software names with all ASCII characters are supported. Vulnerabilities won't be detected for software with names featuring non-ASCII characters, such as Cyrillic, or software that has been renamed from its default name (e.g. "Chrome 2" instead of "Google Chrome"). For some software, Fleet uses [custom rules](https://github.com/fleetdm/fleet/blob/main/server/vulnerabilities/nvd/cpe_translations.json) to mitigate these issues on an app-by-app basis.

Vulnerabilities that only impact software on specific operating systems may not be properly identified. Fleet does not take the hosts' operating system into account; CPEs are matched in isolation, only examining the software version.

Vulnerabilities that only impact specific software configurations are still reported. For example, Fleet will mark the [curl Homebrew package](https://formulae.brew.sh/formula/curl) with [CVE-2023-28320](https://nvd.nist.gov/vuln/detail/CVE-2023-28320) even if curl is not forced to use synchronous resolvers.

On macOS, Fleet reports vulnerabilities in the built-in Python. This version is managed exclusively by Apple, isn't intended for user workloads, and can't be patched, upgraded, or removed without breaking macOS system services. These vulnerabilities can be safely ignored.

Fleet doesn't detect vulnerabilities for older Microsoft Office versions on Windows, such as Office 2013. Fleet's Windows Office data source, Microsoft's [Microsoft 365 Apps security updates](https://learn.microsoft.com/en-us/officeupdates/microsoft365-apps-security-updates), has no entries for these versions. Microsoft's MSRC CVRF API does list them, but Fleet only uses MSRC for Windows OS vulnerabilities, and software inventory doesn't collect a patch level (component file versions or installed Office MSI patches). Office programs and components still appear in software inventory with no vulnerabilities listed. Learn more in [#50719](https://github.com/fleetdm/fleet/issues/50719).

Fleet doesn't scan Adobe plugins for vulnerabilities. No vulnerability data source maps an Adobe CEP or UXP extension to a CVE. Adobe files CVEs against the host application, such as Photoshop or Acrobat, keyed to that application's version. Fleet detects those vulnerabilities through the application itself. Adobe plugins still appear in software inventory with no vulnerabilities listed.

## Advanced

Fleet runs vulnerability downloading and processing via an internal scheduled cron job. [Learn more](https://github.com/fleetdm/fleet/blob/main/docs/Contributing/vulnerability-management/vulnerability-processing.md). This internal mechanism is useful for frictionless deployments and is well-suited for most use cases. However, it is desirable to manage vulnerability processing externally in larger deployments where there can be dozens of Fleet server replicas sitting behind a load balancer.

The reasons for this are as follows:

- Lower resource requirements across the entire Fleet server deployment (as vulnerability processing requires considerably more resources than just running the Fleet server alone)
- More control over scheduling constraints (only process during windows of low utilization, etc.)

It is possible to limit vulnerability processing to a single [dedicated host](https://fleetdm.com/docs/deploying/configuration#current-instance-checks), by setting `disable_schedule` to `true`, but still running one Fleet server as `false`, but the drawback here is still having to dedicate resources for this single host 24/7. The Fleet binary has a command that handles the same vulnerability processing, but will exit (successfully with 0) on completion. Using this sub-command, we can delegate vulnerability processing to external systems such as:

- [ECS](https://docs.aws.amazon.com/AmazonECS/latest/developerguide/scheduling_tasks.html)
- [K8S](https://kubernetes.io/docs/tasks/job/automated-tasks-with-cron-jobs/)
- [GCP](https://cloud.google.com/run/docs/triggering/using-scheduler#create_job)
- [Plain old cron](https://en.wikipedia.org/wiki/Cron)

To opt into this functionality, be sure to configure your Fleet server deployment with

```bash
FLEET_VULNERABILITIES_DISABLE_SCHEDULE=true
```

This will **disable** the internal scheduling mechanism for vulnerability processing. You can still trigger an ad-hoc vulnerability scan using `fleetctl trigger --name=vulnerabilities`. The dedicated vulnerability processing server will pick up the request within 60 seconds.

Then externally run vulnerability processing with the same environment variables/configuration files passed to the server command:

```text
fleet vuln_processing
```

<meta name="category" value="guides">
<meta name="authorGitHubUsername" value="noahtalerman">
<meta name="authorFullName" value="Noah Talerman">
<meta name="publishedOn" value="2024-07-12">
<meta name="articleTitle" value="Vulnerability processing">
<meta name="description" value="Find out how Fleet detects vulnerabilities and what software it covers.">
