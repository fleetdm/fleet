# Fleet Desktop (Windows)

Fleet Desktop is a native Windows application that provides end users with a self-service portal for [Fleet](https://fleetdm.com). It integrates with Fleet's [orbit](https://fleetdm.com/docs/get-started/anatomy#orbit) agent (fleetd) to give users direct access to device management features without needing to open a browser.

This is the Windows companion to the [macOS version](../fleet-desktop-macos/) and follows the same principles and use cases. It was originally developed in [allenhouchins/fleet-desktop-win](https://github.com/allenhouchins/fleet-desktop-win).

> **Heads up — two things named "Fleet Desktop":** Fleet's agent already ships a tray component called Fleet Desktop (built from `orbit/cmd/desktop`). This is a separate, standalone native app distributed as its own `.msi`, installed to `C:\Program Files\Fleet Desktop\`. [Learn more](https://fleetdm.com/guides/fleet-desktop).

## Features

- **Native Windows app** built with .NET 10 + WPF, for **x64 and ARM64** Windows
- **WebView2** embedded browser (Chromium/Edge-based, modern and secure)
- **Self-service portal** embedded in a native window
- **Automatic token refresh** handles hourly token rotation transparently
- **Loading screen** with Fleet logo while the portal loads
- **Light/dark mode** respects the user's system appearance
- **`fleet://` URL scheme** for deep linking to Self-service, Policies, Software, triggering refetches, and one-click "Update all" / "Install all" flows
- **Taskbar overlay badge** showing the count of failing policies shown to the end user (policies hidden by the IT admin are ignored; Windows equivalent of the macOS Dock badge)
- **End-user notification toasts** — `FleetDesktop.exe notify --url …` shows Fleet's patch notification page as a toast with the same exit-code contract as the macOS app (see [Notifications](#notifications))
- **Window position and size** are remembered between launches
- **fleetd required** — both the app and installer require Fleet's orbit agent to be installed and enrolled
- **Authenticode-signed MSI installer** for secure enterprise distribution

## Requirements

- Windows 10 (version 1809 / build 17763) or newer — x64 or ARM64
- [Microsoft Edge WebView2 Runtime](https://developer.microsoft.com/microsoft-edge/webview2/) (pre-installed on Windows 11 and recent Windows 10 builds; when it's missing, the installer downloads and installs it)
- Fleet's orbit agent (fleetd) installed and enrolled
- `C:\Program Files\Orbit\bin\orbit\orbit.exe` (created by fleetd's MSI)
- `C:\Program Files\Orbit\identifier` (created by orbit on enrollment, rotates hourly)

## Installation

### From download.fleetdm.com

1. Download `fleet_desktop-v<version>-x64.msi` (or `-arm64.msi` for Windows on ARM) from `https://download.fleetdm.com/fleet-desktop-windows/v<version>/` (see [Releasing](#releasing))
2. Double-click the `.msi` file to run the installer
3. Follow the installation wizard

The installer requires fleetd to be installed first: it checks for `C:\Program Files\Orbit\bin\orbit\orbit.exe` before proceeding. If that file is missing, the installer aborts with an error. The app is placed in `C:\Program Files\Fleet Desktop\`, with a Start Menu shortcut for all users. On upgrades, the installer closes Fleet Desktop before installing; it isn't reopened until the user opens it again. On Windows on ARM, either MSI installs over the other, so a device can move between the x64 and arm64 packages.

When the Microsoft Edge WebView2 Runtime is missing (Windows Server, some Windows 10 LTSC images), the installer runs Microsoft's Evergreen bootstrapper, which downloads and installs the self-updating runtime. If that fails, for example on an offline device, Fleet Desktop still installs and explains at launch that the runtime is missing.

### Via Fleet (Software)

Upload the `.msi` to Fleet as a software installer. Fleet Desktop will appear in the software catalog for deployment.

### Via Intune

The MSI can be wrapped as a Win32 app and deployed via Intune. The installer's MDM-equivalent check (orbit must be installed) ensures fleetd is deployed first.

## How it works

Closing the window (X or Alt+F4) quits the app, like quitting it on macOS. Notifications don't need it running: `notify` starts its own process. The app also exits at sign-out, shutdown and upgrades. The taskbar badge shows only while the window is open.

1. **Reads the Fleet URL** from the `Fleet osquery` Windows service's registry configuration, written by fleetd's MSI (see [Configuration sources](#configuration-sources))
2. **Reads the device token** from `<root-dir>\identifier` — `<root-dir>` comes from the same service configuration, defaulting to `C:\Program Files\Orbit\`
3. **Opens the self-service portal** at `{FleetURL}/device/{token}/self-service` in an embedded WebView2 window

### Token rotation

The device token in `C:\Program Files\Orbit\identifier` rotates every hour. Fleet Desktop handles this automatically:

- A background timer checks the identifier file every 60 seconds
- On HTTP 401/403 errors or error-page detection, the app immediately checks for a new token and retries (up to 3 attempts with 5-second delays)
- A refresh reloads the page the user is on with the new token. During a sign-in it waits until the sign-in finishes or times out
- After a sign-in, the app returns to the page the sign-in started from, so `fleet://` links also work when a sign-in is required. Fleet itself always returns to the device page's default tab

### Notifications

Fleet's end-user patch notifications are shown by the same binary, as a borderless toast anchored bottom-right of the screen the cursor is on:

```powershell
& "C:\Program Files\Fleet Desktop\FleetDesktop.exe" notify --url "https://fleet.example.com/device/<token>/notifications/<uuid>"
```

The process returns as soon as the toast is on screen; a detached child process owns the window until the page dismisses it, the user presses **Ctrl+Shift+X** (a fallback for when the page's own dismiss doesn't work), or 10 minutes pass. The exit code is the contract Fleet records — the values are identical to the macOS app's:

| Exit code | Meaning |
|-----------|---------|
| `0` | Displayed |
| `2` | Usage error (bad or missing `--url`; it must be `https://` with a host) |
| `30` | The page did not load (network failure, or nothing rendered within 30s) |
| `31` | The page returned an HTTP error, or rendered Fleet's error copy (expired device token) |
| `40` | No user is logged in at the console |
| `41` | The screen is locked |
| `42` | No display is attached |
| `50` | Another notification is already displayed |
| `70` | Internal error |

fleetd runs scripts as `SYSTEM` in session 0, where nothing drawn is visible, so when `notify` finds itself there it launches the toast in the console user's session itself (the Windows counterpart of the macOS script's `launchctl asuser`). A caller can check for support before invoking it: the MSI writes `HKLM\Software\FleetDM\FleetDesktop\Capabilities\notify = 1` (the counterpart of `FleetDesktopCapabilities` in the macOS `Info.plist`) and `HKLM\Software\FleetDM\FleetDesktop\InstallDir`.

The page talks to the toast through the same bridge as on macOS — `window.webkit.messageHandlers.fleetDesktop.postMessage({ v: 1, action, payload })` — which the toast provides on WebView2 as a shim, so Fleet's notification page needs no platform-specific code. Messages are accepted only from the main frame of the origin (scheme, host and port) the toast was opened with. Actions: `ready`, `primary`, `dismiss`, `error`, `resize`, `log`.

Collecting the exit code from PowerShell needs care, because the app is a GUI-subsystem executable: the call operator (`& $exe notify ...`) doesn't wait for it at all unless its output is piped. Don't use `Start-Process -Wait`: it runs the app in a job that doesn't allow breakaway, so as `SYSTEM` (how fleetd runs scripts) the toast can't be started in the user's session and `notify` exits with `70`, and in the user's own session it waits for every descendant, including the detached child that owns the toast, so it only returns once the toast closes. Start it through `System.Diagnostics.Process` and call `WaitForExit()` (see `dev-notify.ps1`), or pipe its output (`& $exe notify --url $url | Out-Null; exit $LASTEXITCODE`), which returns as soon as the parent exits because the child's stdio is not inherited. `dev-notify.ps1` shows a toast for a URL and prints the exit code; `dev-notify-smoke.ps1` asserts the exit-code contract for every path that exits before a window appears, and runs in CI.

The toast logs to `%LOCALAPPDATA%\FleetDesktop\Logs\notify.log` (the SYSTEM profile's, for the parent half when run by fleetd). The notification URL is never logged, since it carries the device token.

### Security

- The Fleet server URL must use HTTPS — the app refuses to start with a cleartext `http://` URL rather than send the device token over the wire unencrypted
- Device tokens are validated (alphanumerics plus `-`/`_` only) so path separators and URL metacharacters can never reach a constructed URL, and are URL-encoded on top of that
- During an SSO flow the window may move between HTTPS hosts, because a sign-in can span several identity-provider hosts and WebView2 can't tell a link click from a form or script that continues the sign-in. Links that open a new window go to the default browser unless they're on the current identity-provider host, and flows expire after 10 minutes
- During an SSO flow, navigations to a known authenticator app scheme (`com-okta-authenticator`, used by Okta Verify for FastPass) are handed to that app; any other custom scheme ends the flow
- The transparency link's redirect is resolved by the app and only an absolute destination is opened in the default browser, so the device token never reaches the browser
- Navigations to the Fleet host are only allowed over HTTPS on the configured port; a cleartext or other-port hop would carry the device token
- External links restricted to `https`, `http`, and `mailto` schemes
- The `notify` toast is confined to the origin it was opened with, accepts bridge messages only from that origin's main frame, and opens `window.open` / link clicks in the default browser
- The `FLEET_URL` environment-variable override is compiled out of Release builds — a user-writable env var can't redirect the device token to another host
- The app's native libraries are installed next to the EXE under `Program Files` rather than extracted to the user's `%TEMP%` at launch, so nothing is loaded from a user-writable directory
- WebView2 uses a per-launch user data folder with password autosave and autofill disabled (no cookies or cache persist between sessions); stale folders from earlier launches are swept on startup. The main window closes WebView2's web-message channel (it never uses it), and the toast enables it only for its origin-checked bridge
- The single-instance named pipe is scoped to the current user's SID and restricted with `PipeOptions.CurrentUserOnly`, so other local users can't connect to or squat it, and it accepts at most 8 KB per message
- The `notify` child process is started with raw `CreateProcess` so that exactly one handle (the handshake pipe) is inherited — fleetd reads script output until EOF, and a child holding the caller's stdout open would make the script look hung
- Mutable state protected by a lock for thread safety
- The fleet:// URL scheme handler is registered machine-wide via the MSI

## Development

### Project structure

```
apps/fleet-desktop-windows/
├── FleetDesktop/
│   ├── FleetDesktop.csproj      # .NET 10 WPF project
│   ├── App.xaml / App.xaml.cs   # Application entry: CLI routing, single-instance
│   ├── AssemblyInfo.cs          # P/Invoke DLL search path (System32 only)
│   ├── Cli.cs                   # Argument parsing, exit codes
│   ├── MainWindow.xaml(.cs)     # WebView2 host, loading and error overlays
│   ├── NavigationPolicy.cs      # Where the main window may navigate, SSO flow (unit tested)
│   ├── FleetService.cs          # Config, badge polling, fleet:// handling
│   ├── FleetLink.cs             # fleet:// parsing, links queued during startup (unit tested)
│   ├── PostLoadScript.cs        # Button-click script for fleet:// links, kept across a sign-in (unit tested)
│   ├── DeviceToken.cs           # Device token and retry budget (unit tested)
│   ├── DesktopSummary.cs        # Badge count from the desktop endpoint (unit tested)
│   ├── FleetUrls.cs             # URL, token and origin rules (unit tested)
│   ├── OrbitServiceConfig.cs    # Fleet URL / root dir from the orbit service (unit tested)
│   ├── NotifyCommand.cs         # `notify`: session hop, toast lock
│   ├── Handshake.cs             # `notify` parent/child line protocol (unit tested)
│   ├── NotifyLog.cs             # notify.log writer
│   ├── ToastWindow.xaml(.cs)    # Borderless notification toast + JS bridge
│   ├── ToastPolicy.cs           # Toast origin, navigation, bridge messages, load results (unit tested)
│   ├── ToastOutcome.cs          # How a toast ended, and its exit code (unit tested)
│   ├── FleetErrorPage.cs        # Shared detection of Fleet's error page
│   ├── SingleInstance.cs        # Mutex + named pipe URL dispatch
│   ├── PipeMessage.cs           # Pipe name and bounded message read (unit tested)
│   ├── TaskbarBadge.cs          # Overlay icon rendering
│   ├── WindowsTheme.cs          # Dark-mode title bar / overlay
│   ├── WindowPlacement.cs       # Remembered window bounds (HKCU)
│   ├── WebViewProfiles.cs       # Per-launch WebView2 profile folders
│   ├── NativeMethods.cs         # Win32 interop
│   ├── app.manifest             # Per-monitor DPI, supportedOS
│   └── Assets/
│       ├── app.ico
│       └── fleet-logo.png
├── FleetDesktop.Tests/          # xUnit tests (net10.0, compiles the pure sources directly)
│   └── coverage.config          # Code coverage settings
├── Installer/
│   ├── FleetDesktop.Installer.wixproj   # WiX v5 SDK project
│   ├── Product.wxs              # MSI definition
│   └── License.rtf
├── changes/                     # Changelog entries for the next release
├── .editorconfig                # Formatting and analyzer settings
├── Directory.Build.props        # Analysis level, warnings as errors in CI, NuGet lock files
├── global.json                  # Pinned .NET SDK
├── PSScriptAnalyzerSettings.psd1  # PowerShell lint settings
├── CHANGELOG.md                 # Release notes
├── build.ps1                    # Build script (-Runtime win-x64|win-arm64, publish EXE, build MSI)
├── dev-notify.ps1               # Show a toast for a URL, print the exit code
├── dev-notify-smoke.ps1         # Assert the notify exit-code contract (runs in CI)
└── test-msi.ps1                 # Install/repair/uninstall test of an MSI (runs in CI)
```

### Building locally

You need:

- Windows 10/11 (64-bit)
- The [.NET 10 SDK](https://dotnet.microsoft.com/download) version pinned in `global.json`
- The build automatically restores the WiX toolset via NuGet — no separate install needed

```powershell
# Build the x64 MSI (Release configuration)
.\build.ps1

# Build the ARM64 MSI
.\build.ps1 -Runtime win-arm64

# EXE only — skip the MSI step
.\build.ps1 -SkipMsi

# MSI only — package the existing publish dir without republishing
.\build.ps1 -MsiOnly

# Debug build
.\build.ps1 -Configuration Debug
```

The MSI build downloads Microsoft's WebView2 bootstrapper and refuses it unless Microsoft signed it, so it needs network access. The output MSI lands at `Installer\bin\<x64|arm64>\Release\fleet_desktop-v<version>-<x64|arm64>.msi`. The publish output is a single-file EXE plus the native DLLs it loads (WPF's and `WebView2Loader.dll`); the installer harvests the whole publish directory. Local builds are unsigned; signing happens only in CI.

Run the unit tests (they target plain `net10.0`, so they also run on macOS and Linux):

```powershell
dotnet test --project FleetDesktop.Tests
```

The tests cover the logic that doesn't need WPF or WebView2: navigation and SSO rules, toast rules, fleet:// links, the token retry budget, the `notify` handshake, and config parsing. That logic lives in its own files, which the test project compiles directly, so keep WPF, WebView2 and registry calls out of them. To measure coverage as CI does:

```powershell
dotnet test --project FleetDesktop.Tests --coverage --coverage-settings FleetDesktop.Tests/coverage.config --coverage-output-format cobertura
```

`test-msi.ps1 -MsiPath <msi>` installs, repairs and uninstalls an MSI and checks the result. On Windows on ARM, add `-OtherArchMsiPath <msi>` to also check that the two architectures' MSIs replace each other. It creates a stub `orbit.exe`, so run it elevated on a disposable machine.

To run the app without building an MSI:

```powershell
dotnet run --project FleetDesktop\FleetDesktop.csproj
```

The first run will fail unless fleetd is installed locally — that's expected. To develop without fleetd, set both env vars to point at a fake URL and a directory holding a fake `identifier` file:

```powershell
$env:FLEET_URL = "https://fleet.example.com"
$env:ORBIT_ROOT_DIR = "C:\dev\fake-orbit"
# create fake-orbit\identifier with any non-empty string
dotnet run --project FleetDesktop\FleetDesktop.csproj
```

### Checks

The build runs the .NET analyzers at `AnalysisLevel` `10.0-recommended`, plus CA5392, which requires every P/Invoke to load its DLL from System32 only (see `Directory.Build.props` and `.editorconfig`). CI treats their warnings as errors, and also checks:

```powershell
dotnet format FleetDesktop/FleetDesktop.csproj --verify-no-changes
dotnet format FleetDesktop.Tests/FleetDesktop.Tests.csproj --verify-no-changes
Invoke-ScriptAnalyzer -Path . -Recurse -Settings ./PSScriptAnalyzerSettings.psd1
```

Drop `--verify-no-changes` to apply the formatting. NuGet restores are locked to the committed `packages.lock.json` files in CI. After changing a package reference or the SDK in `global.json`, run `dotnet restore --force-evaluate` on each project (with `-p:EnableWindowsTargeting=true` on macOS or Linux) and commit the updated lock files. The SDK is pinned exactly because the app bundles the runtime that comes with it, and the lock files record SDK-supplied packages.

### Environment variables

| Variable | Default | Description |
|----------|---------|-------------|
| `FLEET_URL` | _(read from service registry)_ | Override the Fleet server URL. **Debug builds only** — the override is compiled out of Release builds so a user-writable env var can't redirect the device token |
| `ORBIT_ROOT_DIR` | _(read from service registry, falls back to `C:\Program Files\Orbit`)_ | Override the directory `identifier` is read from |

### Configuration sources

| Source | Purpose |
|--------|---------|
| `HKLM\SYSTEM\CurrentControlSet\Services\Fleet osquery\Environment` (`ORBIT_FLEET_URL`) | Fleet server URL, written by fleetd MSIs built with Fleet v4.93.0 or later. Checked first. |
| `HKLM\SYSTEM\CurrentControlSet\Services\Fleet osquery\Environment` (`ORBIT_ROOT_DIR`) | Orbit root directory, used to locate `identifier`. Checked first. |
| `HKLM\SYSTEM\CurrentControlSet\Services\Fleet osquery\ImagePath` (`--fleet-url`, `--root-dir`) | Same values as service arguments, written by fleetd MSIs built with earlier Fleet versions. Used when `Environment` doesn't have them. |
| `<root-dir>\identifier` | Device authentication token (rotates hourly) |

A scheme-less value such as `fleet.example.com:8080` is treated as HTTPS, matching orbit. If no URL is found, or it isn't a valid HTTPS URL, the app displays an error naming the source it looked in and quits.

> **Note:** Fleet Desktop requires fleetd to be installed and enrolled. The MSI refuses to install if `C:\Program Files\Orbit\bin\orbit\orbit.exe` is missing.

### URL scheme

The MSI registers the `fleet://` URL scheme machine-wide. Other tools and scripts can open specific pages:

| URL | Action |
|-----|--------|
| `fleet://self-service` | Opens the Self-service tab |
| `fleet://software` | Opens the Software tab |
| `fleet://policies` | Opens the Policies tab |
| `fleet://refetch` | Triggers a device refetch and opens the app |
| `fleet://update_all` | Opens Self-service and clicks its "Update all" button |
| `fleet://install_all?category_id=3` | Opens Self-service filtered to that category and clicks its "Install all" button — Fleet's confirmation modal still requires the user to confirm |
| `fleet://install_all` | Opens Self-service only. Fleet shows "Install all" only when a category is selected, so one click can't queue the whole catalog; without `category_id` there's no button to click |
| `fleet://anything-else` | Brings the app to the foreground |

The dash forms `fleet://update-all` and `fleet://install-all` are also accepted.

Example usage from a script:

```powershell
Start-Process "fleet://self-service"
Start-Process "fleet://refetch"
```

### Command-line flags

| Flag | Purpose |
|------|---------|
| `fleet://<host>` | Open directly to the given page. (Set automatically by Windows when handling a URL scheme.) |
| `notify --url <https url>` | Show an end-user notification toast; see [Notifications](#notifications). |
| `help` / `--help` | Print usage. |

## CI/CD

[`.github/workflows/fleet-desktop-windows-build.yml`](../../.github/workflows/fleet-desktop-windows-build.yml) runs on pull requests touching `apps/fleet-desktop-windows/**`, on push to `main`, and via manual dispatch. Every run:

1. Checks formatting (`dotnet format`) and lints the PowerShell scripts (PSScriptAnalyzer)
2. Runs the unit tests with coverage and, on pushes and pull requests, uploads it to Codecov under the `fleet-desktop-windows` flag. Coverage counts only the files the tests compile, not the whole app.
3. For each architecture (x64 and ARM64), builds the app and an unsigned MSI (`build.ps1`), uploaded as `fleet-desktop-windows-unsigned-msi-<x64|arm64>`
4. Runs `dev-notify-smoke.ps1` against the x64 build to assert the `notify` exit-code contract
5. Runs `test-msi.ps1` against the x64 MSI, and against the arm64 MSI on a Windows on ARM runner, where it also checks that each architecture's MSI replaces the other's

C# is also scanned by CodeQL on pull requests that change `.cs` files, and Dependabot opens security updates for the NuGet packages.

Only manual runs on `main` and the release workflow sign. Pushes to `main` and pull requests build unsigned MSIs and never reach the signing secrets. To get a signed build for QA, run **Build Fleet Desktop (Windows)** from the Actions tab on `main`. For each architecture, a signing run:

1. Signs the EXE with Fleet's DigiCert KeyLocker certificate via [`code-sign-windows.yml`](../../.github/workflows/code-sign-windows.yml)
2. Builds the MSI from the publish directory with the signed EXE in place (`build.ps1 -MsiOnly`)
3. Signs the MSI the same way, attests its build provenance, and uploads it as the `fleet-desktop-windows-msi-<x64|arm64>` workflow artifact

The EXE is signed before packaging so the installed `FleetDesktop.exe` is signed too, not just the MSI.

## Releasing

[`.github/workflows/release-fleet-desktop-windows.yml`](../../.github/workflows/release-fleet-desktop-windows.yml) publishes a tagged, signed build to `https://download.fleetdm.com/fleet-desktop-windows/v<version>/`. Releases are immutable — a version that already exists on download.fleetdm.com cannot be overwritten. No GitHub Release is created; the git tag is the release marker.

1. Bump `<Version>` (and `<FileVersion>` / `<AssemblyVersion>`) in `FleetDesktop/FleetDesktop.csproj` and `assemblyIdentity` in `FleetDesktop/app.manifest`, move the entries in `changes/` into `CHANGELOG.md`, and merge to `main`. Before a release, update `global.json` to the [latest .NET 10 SDK](https://dotnet.microsoft.com/download/dotnet/10.0) and refresh the lock files (see [Checks](#checks)): the MSI ships that SDK's runtime, so this is how runtime security fixes reach users.
2. Tag the commit and push the tag:
   ```bash
   git tag fleet-desktop-windows-v<version>
   git push origin fleet-desktop-windows-v<version>
   ```
3. In the Actions tab, run **Release Fleet Desktop (Windows)**, selecting the tag in the "Use workflow from" dropdown.

The workflow fails before building if the selected ref isn't a `fleet-desktop-windows-v*` tag on `main`, if the tag version doesn't match the csproj `<Version>`, or if that version is already uploaded. It builds via the CI workflow above, uploads both MSIs (`fleet_desktop-v<version>-x64.msi`, `fleet_desktop-v<version>-arm64.msi`) plus a `meta.json` (`version`, and per architecture `fleet_desktop_msi_<arch>_url` and `fleet_desktop_msi_<arch>_sha256`), then downloads each MSI back from the public URL and verifies its SHA256 before succeeding. The checksums and URLs are written to the run summary.

It also copies that `meta.json` to `https://download.fleetdm.com/fleet-desktop-windows/latest/meta.json`, unless `latest` already lists a newer version. The Fleet-maintained app catalog reads `latest/meta.json`. It's the only object a release overwrites, and it's uploaded after the MSIs.

The `testing` input uploads to `download-testing.fleetdm.com` instead of production — use it for the first run after changing the workflow.

### If a release stops partway

The upload writes the MSIs, then `v<version>/meta.json`, then `latest/meta.json`. If a run fails or is cancelled during the upload, `v<version>/` can be left with only some of those files, and every rerun stops at the "already uploaded" check. What to do depends on how far it got. Read `latest/meta.json` with `rclone cat r2:<bucket>/fleet-desktop-windows/latest/meta.json` rather than from its public URL, which the CDN can keep serving from cache. `<bucket>` is `download`, or `download-testing` for a testing run.

- **`latest/meta.json` still lists the previous version:** the catalog never saw the new one. Someone with write access to the bucket deletes `fleet-desktop-windows/v<version>/` (check its contents first with `rclone lsf r2:<bucket>/fleet-desktop-windows/v<version>/`), then runs the workflow again. Anyone who downloaded a file by its direct URL in the meantime keeps that copy.
- **`latest/meta.json` lists the new version:** the upload finished and only the download check after it failed, usually because the CDN was slow. Rerun the failed job from the run page. Don't delete anything, since the catalog may already point at this version.

## License

Licensed under the MIT Expat license via the repository [root LICENSE](../../LICENSE).
