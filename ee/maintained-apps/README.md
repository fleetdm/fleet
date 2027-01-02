# Fleet-maintained apps (FMA)

> **Using Claude Code?** The `fleet-maintained-apps` skill ([.claude/skills/fleet-maintained-apps/SKILL.md](../../.claude/skills/fleet-maintained-apps/SKILL.md)) automates this workflow and bakes in the gotchas this README doesn't cover — verifying the installed app's identity with `msiinfo`/`PlistBuddy` instead of trusting winget/cask metadata, handling bootstrapper installers, parsing unquoted `UninstallString`s, version-matching quirks, and more. Just ask it to "add X as a macOS/Windows FMA."

## Adding a new app (macOS)

1. Find the app's metadata in its [Homebrew formulae](https://formulae.brew.sh/)
2. Create a new manifest file called `$YOUR_APP_NAME.json` in the `inputs/homebrew/` directory. For
   example, if you wanted to add Box Drive, create the file `inputs/homebrew/box-drive.json`. 
3. Fill out the file according to the [input schema below](#macos-input-file-schema). For our example Box Drive app, it would look like this:

   ```json
   {
      "name": "Box Drive",
      "slug": "box-drive/darwin",
      "unique_identifier": "com.box.desktop",
      "token": "box-drive",
      "installer_format": "pkg",
      "default_categories": ["Productivity"]
   }
   ```

4. Run the following command from the root of the Fleet repo to generate the app's output data:

    ```bash
   go run cmd/maintained-apps/main.go --slug="<slug-name>" --debug
   ```

5. The contributor is responsible for adding the icon to Fleet (e.g. the TypeScript and website PNG components of [#29175](https://github.com/fleetdm/fleet/pull/29175/files)). These are generated using the [generate-icons](https://github.com/fleetdm/fleet/tree/main/tools/software/icons) script. **The script automatically adds the import statement and map entry to `frontend/pages/SoftwarePage/components/icons/index.ts`**, so you don't need to manually update the index file.

6. Add a description for the app in `outputs/apps.json` file. You can use descriptions from [Homebrew formulae](https://formulae.brew.sh/). For consistency and presentation on the website, the description should follow sentence casing and the following format: `<App Name>` is a(n) (copy description from Homebrew)., making sure to end with a `.`.

7. Open a PR to the `fleet` repository with the above changes. The [#g-software Engineering Manager (EM)](https://fleetdm.com/handbook/company/product-groups#software-group) is automatically added reviewer. Also, @ mention the [Fleet-maintained apps DRI](https://fleetdm.com/handbook/company/communications#:~:text=Fleet%2Dmaintained%20apps).

8. If the app passes automated tests, it is approved and merged. The EM reviews the PR within 3 business days. The app should appear shortly in the Fleet-maintained apps section when adding new software to Fleet. The app icon will not appear in Fleet until the following release.

### macOS input file schema

| Name                    | Type | Description                                                                                                                                                                                                                                   |
|--------------------------|-----------|-----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `name`                   | string       | **Required.** User-facing name of the application.                                                                                                                                                                                                          |
| `unique_identifier`      | string       | **Required.** Platform-specific unique identifier (e.g., bundle identifier on macOS).                                                                                                                                                                       |
| `token`                  | string       | **Required** unless `formula` is set. Homebrew's unique identifier. It's the `token` field of the Homebrew API response.                                                                                                                                                                   |
| `installer_format`       | string       | **Required** unless `formula` is set. File format of the installer (`zip`, `dmg`, `pkg`), or `binary` when the download is the executable itself. Determine via the file extension in the Homebrew API `url` field or by downloading the installer if the extension isn’t present.                                                         |
| `slug`                   | string       | **Required.** Identifies the app/platform combination (e.g., `box-drive/darwin`). Used to name manifest files and reference the app in [Fleet's best practice GitOps](https://fleetdm.com/docs/configuration/yaml-files#fleet-maintained-apps). Format: `<app-name>/<platform>`, where app name is filesystem-friendly and platform is `darwin`.             |
| `default_categories`     | string       | **Required.** Default categories for self-service if none are specified. Valid values: `Browsers`, `Communication`, `Developer Tools`, `Productivity`.                                                                                                      |
| `pre_uninstall_scripts`  | string        | Command lines run **before** the generated uninstall script (e.g., for [Box](inputs/homebrew/box-drive.json)).                                                                                                                                                                  |
| `post_uninstall_scripts` | string        | Command lines run **after** the generated uninstall script (e.g., for [Box](inputs/homebrew/box-drive.json)).                                                                                                                                                                   |
| `install_script_path`    | string        | Filepath to a custom install script (`.sh`). Overrides the generated install script. Script must be placed in `inputs/homebrew/scripts/`.                                                                                                      |
| `uninstall_script_path`  | string        | Filepath to a custom uninstall script (`.sh`). Overrides the generated uninstall script. Cannot be used together with `pre_uninstall_scripts` or `post_uninstall_scripts`. Script must be placed in `inputs/homebrew/scripts/`.                 |
| `cask_path`              | string        | **Internal use only.** Path (relative to the repo root) to a local file containing the cask JSON in the same schema as `https://formulae.brew.sh/api/cask/<token>.json`. Used by Fleet to commit cask metadata for third-party taps directly into this repo under [`inputs/homebrew/custom-tap/`](inputs/homebrew/custom-tap/). Contributors shouldn't set it. See [Ingesting apps from a custom tap](#ingesting-apps-from-a-custom-tap) below. |
| `formula`                | string        | A [Homebrew formula](https://formulae.brew.sh/formula/) to use instead of a cask, for a command-line tool that has no cask. Requires `binaries`. See [Command-line tools](#command-line-tools). |
| `binaries`               | array of strings | The executables to install to `/usr/local/bin`, for a formula or a `binary` download. With this set, `unique_identifier` is the identifier of the package Fleet's install script builds. See [Command-line tools](#command-line-tools). |
| `receipt_id`             | string        | The package receipt (as listed by `pkgutil --pkgs`) that shows the app is installed, for a `pkg` that installs no `.app` bundle. A `%` makes it a `LIKE` pattern. Requires `open_process_paths`. See [Command-line tools](#command-line-tools). |
| `side_by_side_versions`  | boolean       | With `receipt_id`, set to `true` when each version installs next to the others with its own receipt (e.g., the .NET SDK). The patch policy then passes once any installed copy is current. |
| `open_process_paths`     | array of strings | With `receipt_id`, the full paths of the executables the "app is open" query matches (e.g., `["/usr/local/share/dotnet/dotnet"]`). |
| `parenthesized_build_version` | boolean | Set to `true` when the app's `CFBundleShortVersionString` includes a build number in parentheses (e.g., Adobe DNG Converter's `18.7 (2743)`) and its `CFBundleVersion` doesn't match the cask version. The patch policy then compares only the release before the parentheses. Otherwise, osquery treats outdated versions as up to date. If `CFBundleVersion` matches the cask version (e.g., Zoom's `7.2.5.90525`), compare `bundle_version` in a per-token patched query instead. |

### Command-line tools

Fleet detects a macOS app through osquery's `apps` table, which only lists `.app` bundles. A command-line tool has none, so Fleet detects it by its package receipt (osquery's `package_receipts` table) instead. There are three kinds:

- **A pkg that installs no app** (e.g., [desktoppr](inputs/homebrew/desktoppr.json), or [Microsoft .NET SDK](inputs/homebrew/microsoft-dotnet-sdk.json), which leaves a receipt for each version). Set `installer_format` to `pkg`, `receipt_id` to the receipt the pkg writes, and `open_process_paths`. Read the receipt identifiers and versions from the pkg itself (`pkgutil --expand`, then each `PackageInfo`), not from the cask's `pkgutil` entries. Use a stable string for `unique_identifier`; it doesn't have to be a receipt identifier.
- **A download that is the executable itself** (e.g., [Claude Code](inputs/homebrew/claude-code.json)). Set `installer_format` to `binary` and `binaries` to the command's name.
- **A Homebrew formula** (e.g., GitHub CLI's `gh`). Set `formula` instead of `token`, and `binaries` to the executables to install from the bottle's `bin` folder. The ingester uses the formula's oldest arm64 macOS bottle that is `:any_skip_relocation`, and stops if the formula has `dependencies` or no such bottle: those bottles only run inside Homebrew.

Nothing records a file that's copied into place, so for the last two the generated install script builds a package from the executables (`pkgbuild`), installs it to `/usr/local/bin`, and so leaves a receipt. For these apps, set `unique_identifier` to that package's identifier, `com.fleetdm.cli.<app-name>`. The uninstall script removes the package's files and its receipt.

For all three kinds, the uninstall script leaves out the cask's `zap` stanza, which would remove what the user or other versions of the tool still use. Claude Code's moves `~/.claude.json` and the user's own install in `~/.local` to the Trash, and the .NET SDK's removes every installed .NET version, `~/.dotnet`, and `~/.nuget`. A receipt ID with a `*` before its end, like the .NET SDK's `com.microsoft.dotnet.*11.0*arm64`, is matched as a glob.

The generated queries read that receipt:

- `exists`: the receipt is there.
- `patched`: no matching receipt is older than the app's version.
- `open`: no process is running from the installed path. A tool that's a script runs as its interpreter, so `open` never matches it.

Fleet's servers download a formula's bottle from Homebrew's registry, which needs a token that only Fleet versions with [this change](https://github.com/fleetdm/fleet/issues/60080) send. Older versions can't add a formula-based app, and every version reads the same catalog, so don't add one until a Fleet release has that change.

### Ingesting apps from a custom tap

> **Internal use only.** The `custom-tap/` folder is reserved for apps the Fleet team maintains directly. Don't add or change casks there in a contribution. If an app isn't in [`Homebrew/homebrew-cask`](https://github.com/Homebrew/homebrew-cask), contribute the cask upstream first, then add the app with the standard flow above.

Apps that live in a third-party Homebrew tap (not `Homebrew/homebrew-cask`) are not proxied by `https://formulae.brew.sh/api/`. To ingest them, commit both the `.rb` source and the generated `.json` into [`inputs/homebrew/custom-tap/`](inputs/homebrew/custom-tap/), laid out like a Homebrew tap:

```
custom-tap/
├── Casks/<token>.rb      # Cask DSL source
├── api/<token>.json      # Generated with regenerate.sh
└── regenerate.sh         # Rebuild api/*.json from Casks/*.rb
```

1. Write the cask DSL in `inputs/homebrew/custom-tap/Casks/<token>.rb`.
2. Run `./regenerate.sh` from inside `custom-tap/` to produce `api/<token>.json`. Requires macOS with Homebrew and `jq`.
3. In the app's input manifest (`inputs/homebrew/<token>.json`), set `cask_path` to `ee/maintained-apps/inputs/homebrew/custom-tap/api/<token>.json`. See `inputs/homebrew/druva-insync.json` for an example.

See [`inputs/homebrew/custom-tap/README.md`](inputs/homebrew/custom-tap/README.md) for the full contributor flow. Apps without `cask_path` continue to be fetched from `formulae.brew.sh`.

## Adding a new app (Windows)

1. Find the Winget `PackageIdentifier` in the relevant [winget-pkgs repo manifest](https://github.com/microsoft/winget-pkgs/tree/master/manifests).

2. Get the unique identifier that Fleet will use for matching the software with software inventory:
  - On a test Windows host, install the app manually, then run the following PowerShell script that correlates to the defined `installer_scope`:
    - Machine scope: `Get-ItemProperty 'HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\*' -ErrorAction SilentlyContinue | Where-Object {$_.DisplayName -like '*<App Name>*'} | Select-Object DisplayName, DisplayVersion, Publisher`
    - User scope: `Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\*' -ErrorAction SilentlyContinue | Where-Object {$_.DisplayName -like '*<App Name>*'} | Select-Object DisplayName, DisplayVersion, Publisher`

If the `unique_identifier` doesn't match the `DisplayName`, then Fleet will incorrectly create two software titles when the Fleet-maintained app is added and later installed. One title for the Fleet-maintained app and a separate title for the inventoried software.

3. Fill out the file according to the [input schema](#windows-input-file-schema). For example, Box Drive looks like this:

```json
{
  "name": "Box Drive",
  "slug": "box-drive/windows",
  "package_identifier": "Box.Box",
  "unique_identifier": "Box",
  "installer_arch": "x64",
  "installer_type": "msi",
  "installer_scope": "machine",
  "default_categories": ["Productivity"]
}
```


4. Run `go run cmd/maintained-apps/main.go --slug="<app-name>/windows" --debug` from the root of the
   Fleet repo to generate the app's output data, replacing `<app-name>` with your app's name, for example:

```bash
go run cmd/maintained-apps/main.go --slug="box-drive/windows" --debug
```

5. The contributor is responsible for adding the icon to Fleet (e.g. the TypeScript and website PNG components of [#29175](https://github.com/fleetdm/fleet/pull/29175/files)). These are generated using the [generate-icons](https://github.com/fleetdm/fleet/tree/main/tools/software/icons) script. **The script automatically adds the import statement and map entry to `frontend/pages/SoftwarePage/components/icons/index.ts`**, so you don't need to manually update the index file.

6. Add a description for the app in outputs/apps.json file. You can use descriptions from the wingest manifest.

7. Open a PR to the fleet repository with the above changes. The [#g-software Engineering Manager (EM)](https://fleetdm.com/handbook/company/product-groups#software-group) is automatically added reviewer. Also, @ mention the #g-software Product Designer (PD) in a comment that points them to the new icon. This way, the icon change gets a second pair of eyes.

8. If the app passes automated tests, it is approved and merged. The EM reviews the PR within 3 business days. The app should appear shortly in the Fleet-maintained apps section when adding new software to Fleet. The app icon will not appear in Fleet until the following release.

### Windows input file schema

| Name                    | Type | Description                                                                                                                                                                                                                                   |
|--------------------------|-----------|-----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `name`                   | string       | **Required.** User-facing name of the application.                                                                                                                                                                                                          |
| `unique_identifier`      | string       | **Required.** Platform-specific unique identifier. For Windows, this is the `DisplayName`.                                                                                                                                                                       |
| `package_identifier`                  | string       | **Required** unless `latest_installer_url` is set. The `PackageIdentifier` from winget. Fleet uses this to pull the correct metadata for the app.                                                                                                                                                             |
| `latest_installer_url`   | string       | Use instead of `package_identifier` when the app's winget package has stopped updating. Set it to a vendor URL that redirects to the current versioned installer, such as `https://www.tableau.com/downloads/desktop/pc64`. Prefer a link to an `.msi` when the vendor publishes one; otherwise use the `.exe`. The ingester follows the redirect, downloads the installer, and takes the version from its `ProductVersion` (and, for an `.msi`, the upgrade code), so use it only when that version matches the registry `DisplayVersion`. The ingest workflow checks the link on every run and picks up a release when the link starts redirecting to a different URL, so the vendor's redirect target must change with each release (for example, a file name that includes the version). Requires `program_publisher` and an `installer_type` of `msi` or `exe` that matches the downloaded file. |
| `slug`                   | string       | **Required.** Identifies the app/platform combination (e.g., `box-drive/windows`). Used to name manifest files and reference the app in [Fleet's best practice GitOps](https://fleetdm.com/docs/configuration/yaml-files#fleet-maintained-apps). Format: `<app-name>/<platform>`, where app name is filesystem-friendly and platform is `darwin`.             |
| `installer_arch`       | string       | **Required.** `x64`, `x86`, or `arm64` (most apps use `x64`). ARM64 builds are separate FMAs with an `-arm64` slug suffix and an `(ARM64)` name suffix, e.g. `firefox@nightly-arm64/windows`; CI validates them on the `windows-11-arm` runner. For `arm64`, the generated `exists` and `patched` queries pass on non-ARM hosts, which can't run those builds; `x64` builds run on ARM through emulation and stay unscoped. When both builds register the same DisplayName, or their MSIs share an upgrade code, they resolve to one software title, so only one of them can be added to a fleet.                                                        |
| `installer_type`       | string       | **Required.** `exe`, `msi`, `msix`, or `zip` (file type, not vendor tech like "wix")                                                        |
| `installer_scope`       | string       | **Required.** `machine` or `user` (prefer `machine` for managed installs). A portable `zip` has no installer to choose a scope, so when its winget manifest lists none, either value selects it: use `machine` and have the install script install for all users.                                                        |
| `nested_installer_type`  | string       | For `zip` installers, only select the winget installer whose `NestedInstallerType` matches this value (e.g., `wix`). Use it when the manifest lists several zips for the same architecture and scope that differ only in what they contain. Paint.NET ships an `exe` setup front end and a `wix` MSI, and only the MSI installs silently as SYSTEM. Use `portable` for a zip that holds the app's files and no installer (see [Portable apps and command-line tools](#portable-apps-and-command-line-tools)).  |
| `default_categories`     | string       | **Required.** Default categories for self-service if none are specified. Valid values: `Browsers`, `Communication`, `Developer Tools`, `Productivity`.                                                                                                      |
| `install_script_path`    | string        | Filepath to a custom install script (`.ps1`). Overrides the generated install script. Script must be placed in `inputs/winget/scripts/`. For `.msi` apps, the ingestor automatically generates install scripts. Do not add scripts unless you need to override the generated behavior. For `.exe` apps, you must provide PowerShell scripts that run the installer file directly. Fleet stores the installer and sends it to the host at install time; your script must execute it using the `INSTALLER_PATH` environment variable. The ingester replaces `$PACKAGE_VERSION` in the script with the app's version as a quoted string (`'2.43.0'`), for scripts that register the version themselves.                                                                                                |
| `uninstall_script_path`  | string        | Filepath to a custom uninstall script (`.ps1`). Overrides the generated uninstall script. Script must be placed in `inputs/winget/scripts/`. For `.msi` apps, the ingestor automatically generates uninstall scripts. Do not add scripts unless you need to override the generated behavior. For `.exe` apps, you must provide a script to uninstall the app. Scripts for `.exe` apps are vendor-specific. Use the vendor’s documented silent uninstall switch or the registered UninstallString (if available), ensuring the script runs silently and returns the installer’s exit code.                  |
| `fuzzy_match_name`       | boolean       | If the `unique_identifier` doesn't match the `DisplayName`, use `fuzzy_match_name` to specify that Fleet uses "fuzzy matching" to match the Fleet-maintained app and the inventoried software. For example, for Pritunl, the `unique_identifier` is "Pritunl" and the inventories software's `DisplayName` is "Pritunl Client". With `fuzzy_match_name` set to true, Pritunl app will be matched to the inventories software.  |
| `open_process_names`     | array of strings | Executable filenames the "app is open" (pre-install) query matches, for apps whose process isn't `<name>.exe`. For example, use `["studio64.exe"]` for Android Studio, or several names for an app with more than one executable. Fleet lowercases and escapes the names. Inspect the `Path` property returned by `Get-Process` while the app is open and use its filename, including `.exe`. The displayed `ProcessName` omits the extension.  |
| `open_process_name_prefix` | string     | Matches any process whose name starts with this prefix (e.g., `onedrive`), for apps whose process names vary. Fleet generates `LOWER(name) LIKE '<prefix>%'` and escapes `%` and `_`, so the prefix matches literally. Can't be combined with `open_process_names`.  |
| `ignore_upgrade_code`    | boolean       | Set to `true` when the vendor gives every MSI build a new `UpgradeCode` (e.g., QGIS). Fleet links a Windows Fleet-maintained app to its software title by upgrade code, so a per-build code would move the app to a new title with each update. With this set, the title is linked by `unique_identifier` instead, so give each app that sets it a distinct `unique_identifier`.  |
| `requires_client_os`     | boolean       | Set to `true` when the installer refuses to run on Windows Server SKUs (e.g., Dell Display and Peripheral Manager). Fleet's ingestion ignores this field; CI reads it to route validation to the `windows-11-arm` runner (the only GitHub-hosted client-OS Windows runner) instead of the default Windows Server x64 runner.  |

#### Portable apps and command-line tools

Some winget packages, mostly command-line tools, are a zip of the app's files with no installer (`InstallerType: zip` with `NestedInstallerType: portable`). Nothing registers them in **Add or remove programs**, which is what osquery's `programs` table reads, so Fleet couldn't detect them or their version. The app's install script does that work instead. See `inputs/winget/1password-cli.json` and its scripts for an example to copy.

- Set `installer_type` to `zip`, `nested_installer_type` to `portable`, and `installer_scope` to `machine`.
- The install script extracts the zip into a folder under `Program Files`, adds that folder to the system `PATH`, and creates a key under `HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall` with `DisplayName`, `DisplayVersion`, and `Publisher`. Set `DisplayVersion` from `$PACKAGE_VERSION` so that it's always the version the patch policy compares against. Use the `DisplayName` as the `unique_identifier`, and the `Publisher` from the winget locale manifest (or set `program_publisher`).
- Extract into a new folder next to the install folder and then swap the two. Don't extract into a temp folder and move it: a moved folder keeps the temp folder's permissions, and a folder on the system `PATH` must be writable only by administrators.
- The uninstall script removes the folder, the `PATH` entry, and the registry key. Rename the folder before deleting it, so that a file in use fails the uninstall before anything is removed.
- Fleet detects the app by its registry key, so a script must never leave the key and the files out of step. Use `-ErrorAction Stop` on the cmdlets that write them, and when a step fails, put back what was there before (the install script) or fail in a state that running the script again finishes (the uninstall script).
- Set `open_process_names` to the tool's executable (e.g., `["op.exe"]`).

With the registry entry in place, the generated `exists` and `patched` queries work as they do for any other Windows app.

#### Windows troubleshooting

- App not found in Fleet UI: ensure `apps.json` was updated by the generator and your override URL is correct
- Install fails silently: confirm your `installer_type`, `installer_arch`, and `installer_scope` match the selected winget installer; run your PowerShell script manually on a test host
- Uninstall doesn’t remove the app: prefer explicit uninstall scripts; otherwise, ensure the winget manifest exposes `ProductCode` or `UpgradeCode`
- Hash mismatch errors: if the upstream manifest is in flux, you can set `ignore_hash: true` in the input JSON (use sparingly)

#### Can I do this on macOS?

The instructions below are meant to be run on a Windows host. But, you can run most of this on a macOS host, as well:
- You can author Windows inputs and run the generator on macOS. The ingester is Go code that fetches data from winget/GitHub and works cross‑platform.
- To find the PackageName and Publisher, you can look in the locale and installer yaml files in the winget-pkgs repo.
- Validation and testing still require a Windows host (to verify programs.name and to run install/uninstall).

## Updating existing Fleet-maintained apps

Fleet-maintained apps need to be updated as frequently as possible while maintaining reliability.  This is currently a balancing act as both scenarios below result in customer workflow blocking bugs:

- App vendor updates to installers can break install/uninstall scripts
- App vendors will deprecate download links for older installers

A Github action periodically creates a PR that updates one or more apps in the catalog by:

- Bumping versions
- Regenerating install/uninstall scripts

Each app updated in the PR must be validated independently.  Only merge the PR if all apps changed meet the following criteria:

- [X] App can be downloaded using manifest URL
- [X] App installs successfully on host using manifest install script
- [X] App exists on host
- [X] App uninstalls successfully on host using manifest uninstall script

If an app does not pass test criteria:

- [Freeze the app](#freezing-an-existing-fleet-maintained-app)
- File a bug for tracking

## Editing an app's pre-install query

With patch when closed on, Fleet runs the app's `open` query before an update and installs only if it returns a result (app is closed). To override the generated query:

### macOS

In `ingesters/homebrew/ingester.go`, add a `case` for the app's `token` to the `switch input.Token` block after `GenerateOpenQuery`. Escape `%` as `%%`.

```go
case "google-chrome", "microsoft-edge", "brave-browser", "vivaldi", "opera", "arc", "comet":
	out.Queries.Open = fmt.Sprintf(
		"SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps a JOIN processes p ON (p.path = concat(a.path, '/Contents/MacOS/', a.bundle_executable) OR p.path LIKE concat('%%/', a.bundle_identifier, '.code_sign_clone/%%/Contents/MacOS/', a.bundle_executable)) WHERE a.bundle_identifier = '%s' AND a.bundle_executable != '');",
		out.UniqueIdentifier,
	)
```

Add a test in `ingesters/homebrew/ingester_test.go`.

### Windows

The default query checks for a running `<app name>.exe`.

When CI installs the app, the validator compares the query with the programs that the installer added. An app in the Start menu fails validation if the query matches none of them, or matches one that the Start menu doesn't open. If the query is right anyway, such as when a launcher starts another program and exits, add the app to `openQueryExceptions` in `cmd/maintained-apps/validate/open_query.go`.

To match other process names, set `open_process_names` in the app's input manifest. Fleet lowercases and escapes the names and generates `LOWER(name) = '...'` (one name) or `LOWER(name) IN (...)` (several):

```json
"open_process_names": ["7zfm.exe", "7zg.exe"]
```

ARM64 builds need this too, set to their x64 sibling's executables: the default would look for `<name> (ARM64).exe`.

To match every process whose name starts with a prefix, set `open_process_name_prefix` instead (the two can't be combined):

```json
"open_process_name_prefix": "onedrive"
```

To replace the whole query, set `out.Queries.Open` in `ingesters/winget/ingester.go` after `windowsOpenQuery`, in a `switch input.Slug` block (add one if it doesn't exist). Add a test in `ingesters/winget/ingester_test.go`.

```go
switch input.Slug {
case "example-app/windows":
	out.Queries.Open = `SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE LOWER(path) LIKE 'c:\program files\example app\%');`
}
```

### Publish

1. Regenerate the output and confirm `open` changed:

   ```bash
   go run cmd/maintained-apps/main.go --slug="<slug-name>" --debug
   ```

2. Open a PR.

No Fleet release needed. Fleet servers pick up the new query on the next FMA auto-update, except for apps pinned to a specific version.

## Freezing an existing Fleet-maintained app

If any app fails validation:

1. Do not merge the PR as-is.
2. Add `"frozen": true"` to the failing app's input file (e.g.,`inputs/homebrew/<app>.json`).
3. Revert its corresponding output manifest file (e.g., `outputs/<slug>.json`) to the version in the `main` branch:

   ```bash
   git checkout origin/main -- ee/maintained-apps/outputs/<slug>.json
   ```

4. Validate changes in the frozen input file by running the following.  This should output no errors and generate no changes.

   ```bash
   go run cmd/maintained-apps/main.go --slug="<slug>" --debug
   ```

5. Commit both the input change and the output file revert to the same PR.
