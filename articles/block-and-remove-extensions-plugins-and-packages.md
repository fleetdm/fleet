# Block and remove extensions, plugins, and packages

Browser extensions, IDE plugins, and packages can read data, run code, and reach the network with the user's permissions. Use Fleet to find the ones you don't trust, remove them, and stop them from coming back. Each tool works differently, so this guide shows what Fleet can do for each one and links to the guide with the steps.

## Prerequisites

- Hosts enrolled in Fleet.
- Fleet Premium, to run scripts automatically when a host fails a policy. The package and JetBrains guides use this to remove software.
- The requirements listed in each guide, like an OS version, MDM, or an extension ID.

## How it works

Fleet's software inventory lists browser extensions, IDE extensions and plugins, and packages on each host. Browsers and VS Code have settings that block extensions, which you deploy with a configuration profile or script.

For packages and JetBrains plugins, a [custom variable](https://fleetdm.com/guides/secrets-in-scripts-and-configuration-profiles) holds your list, and two policies run scripts when a host fails them. One policy puts the list back on the host if it's missing. The other removes listed software each time it's installed.

## Find what's installed

1. Open a host's page in Fleet and select the **Software** tab.
2. In the **Types** filter, select the type you want, like **Package (Homebrew)** or **IDE extension (PyCharm)**.

Each guide also includes a report to find specific software across your hosts, and lists what Fleet doesn't detect.

> **Note:** Fleet only detects npm packages installed globally, and doesn't detect Python virtual environments inside a project folder. Packages in those locations aren't removed.

## Choose a guide

| Software | Platforms | Stops installs | Already installed | Guide |
| -------- | --------- | -------------- | ----------------- | ----- |
| Chrome extensions | macOS, Windows, Linux | Yes | Blocking disables them. `installation_mode: removed` uninstalls them. | [Block Chrome extensions](https://fleetdm.com/guides/block-chrome-extensions) |
| Edge extensions | macOS, Windows, Linux | Yes | Blocking disables them. `installation_mode: removed` uninstalls them. | [Block Edge extensions](https://fleetdm.com/guides/block-edge-extensions) |
| Firefox extensions | macOS, Windows, Linux | Yes | Blocking removes them. | [Block Firefox extensions](https://fleetdm.com/guides/block-firefox-extensions) |
| Safari extensions | Supervised Macs with macOS 15 or later | Turns them off | Turns them off. They stay installed. | [Block Safari extensions](https://fleetdm.com/guides/block-safari-extensions) |
| VS Code extensions | macOS, Windows, Linux | Yes, with an allowlist | Disables extensions that aren't on the allowlist. | [Manage VS Code settings](https://fleetdm.com/guides/manage-vs-code-settings-with-fleet) |
| JetBrains plugins | macOS, Linux | No | A script removes them. | [Detect and remove JetBrains plugins](https://fleetdm.com/guides/detect-and-remove-jetbrains-plugins-on-macos-and-linux) |
| Homebrew formulae and casks | macOS | Yes | A script removes them. | [Block Homebrew packages](https://fleetdm.com/guides/block-homebrew-packages-on-macos) |
| apt packages | Ubuntu | Yes | A script removes them. | [Block apt packages](https://fleetdm.com/guides/block-apt-packages-on-ubuntu) |
| dnf packages | Fedora (dnf5) | Yes | A script removes them. | [Block dnf packages](https://fleetdm.com/guides/block-dnf-packages-on-fedora) |
| pip packages | macOS, Linux | Yes, for pip and pipx | A script removes them from users' home folders. | [Block pip packages](https://fleetdm.com/guides/block-pip-packages-on-macos-and-linux) |
| npm packages | macOS, Linux | No | A script removes global installs. | [Detect and remove npm packages](https://fleetdm.com/guides/detect-and-remove-npm-packages-on-macos-and-linux) |

> **Note:** Blocking a package is a guardrail, not a hard control. Users with admin or `sudo` rights can usually edit or remove the blocking files, or install software another way. Each package guide lists the ways around its block. If software gets around the block, the removal policy still removes it, as long as it's in a location Fleet detects.

## Roll out

1. Review what's installed on your hosts before you block anything. An allowlist, like VS Code's, blocks every extension that isn't on it, including ones your users rely on today.
2. Follow the guide on a test fleet first.
3. On a test host, select **Refetch** to run its policies now. Otherwise, policies run on the policy update interval, every hour by default.
4. Check the results with the steps in the guide's Verify section.
5. Roll out to your other fleets.

> **Note:** The removal scripts for Homebrew, apt, dnf, and pip skip a package that other installed packages need, so they don't break other software. When a script fails or skips a package, Fleet retries it, up to 3 attempts in total. After that, Fleet doesn't run the script again while the host keeps failing the policy, so software installed in the meantime isn't removed. To run the automation again right away, open the policy and select **Reset policy** under **Automation runs**.

## Further reading

- [Automatically run scripts](https://fleetdm.com/guides/policy-automation-run-script)
- [Custom variables](https://fleetdm.com/guides/secrets-in-scripts-and-configuration-profiles)
- [Manage Claude Code and Claude Desktop settings with Fleet](https://fleetdm.com/guides/manage-claude-code-and-claude-desktop-settings), to control which MCP servers your users can run

<meta name="articleTitle" value="Block and remove extensions, plugins, and packages">
<meta name="authorFullName" value="Matthew Thomas">
<meta name="authorGitHubUsername" value="adriant172">
<meta name="publishedOn" value="2026-12-08">
<meta name="category" value="guides">
<meta name="description" value="Find, remove, and block browser extensions, IDE plugins, and packages with Fleet, and choose the right guide for each tool.">
