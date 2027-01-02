# GitOps

In Fleet, you can manage your devices as code.  This section of the docs is a reference for how to do that.

Quick start: [install fleetctl](https://fleetdm.com/guides/fleetctl#installing-fleetctl) and run `fleetctl new` to generate a starter repository. [Learn how](https://github.com/fleetdm/fleet/blob/main/cmd/fleetctl/fleetctl/templates/new/README.md). 

> Want to get hands-on?  We run [free GitOps workshops globally](https://fleetdm.com/gitops-workshop) where you can get certified.

## custom_host_vitals

[Custom host vitals](https://fleetdm.com/guides/custom-host-vitals) are global and can only be specified inline in your `default.yml` file. They cannot be specified in `fleets/fleet-name.yml` or `fleets/unassigned.yml`.

- `name` specifies the vital's name. Must be unique across all custom host vitals.

Each vital is assigned an ID by Fleet when it's created, which isn't set in YAML. Find it in the Custom host vitals table in the Fleet UI to reference the vital as `$FLEET_HOST_VITAL_<id>` in scripts and configuration profiles, or as `custom_host_vital_id` in a [Host vitals label](#labels)'s `criteria`.

> `custom_host_vitals` is an optional key, but unlike `labels`, omitting it entirely deletes every existing custom host vital. To keep existing vitals, list them.
>
> Removing an entry deletes that vital on the next GitOps run. A run fails if the vital is still referenced by a script, configuration profile, or Host vitals label. Remove the reference first.

### Example

`default.yml`

```yaml
custom_host_vitals:
  - name: Asset tag
  - name: Function
  - name: ITAM device ID
```

## labels

Labels can be specified in your `default.yml` and `fleets/fleet-name.yml` files using inline configuration or references to separate files in your `lib/` folder. Labels cannot be specified in `fleets/unassigned.yml`.

Labels support `path:` (single file) and `paths:` (glob pattern) references. See [`path:` vs `paths:`](#path-vs-paths-glob-patterns) for details. Filenames must not contain `*`, `?`, `[`, or `{` when using `path:`.

- `name` specifies the label's name. A fleet label's name must be unique within that fleet and can't match a global label's name. A global label's name can't match any global or fleet label's name. Different fleets can have labels with the same name. Must be 255 characters or fewer.
    + Changing a label's `name` in GitOps will delete and re-create the label, temporarily clearing its membership. To avoid this, update the label name in the UI before making the change in YAML. 
- `description` specifies the label's description. Must be 255 characters or fewer.
- `platform` specifies platforms for the label to target. Provides an additional filter. Choices for platform are `darwin`, `windows`, and `linux`. The `linux` option targets hosts on any Linux distribution. All platforms are included by default and this option is represented by an empty string. Only supported if `label_membership_type` is `dynamic`.
- `label_membership_type` specifies label type which determines how hosts are added to the label. Choices for type are `dynamic` , `manual`, and `host_vitals` (default: `dynamic`).
- `query` is the query in SQL syntax used to filter the hosts. Only supported if `label_membership_type` is `dynamic`.
- `hosts` is a list of host identifiers (`id`, `hardware_serial`, or `uuid`). The label will apply to any host with a matching identifier. Only supported if `label_membership_type` is `manual`. If omitted, existing host membership is preserved (no changes). If provided but empty, all hosts are removed from the label.
- `criteria` is the criteria for adding hosts to a host vitals label. Hosts with `vital` data matching the specified `value` will be added to the label. To match on a [custom host vital](https://fleetdm.com/guides/custom-host-vitals), set `vital` to `custom_host_vital` and also specify `custom_host_vital_id`. See [criteria](https://fleetdm.com/docs/rest-api/rest-api#criteria) documentation for details.

Only one of `query`, `hosts`, or `criteria` can be specified. If none are specified, a manual label with no hosts will be created.

> `labels` is an optional key. Its behavior depends on the labels exception in **Settings** > **Integrations** > **Change management**.
>
> When the labels exception is disabled, labels are managed in git. If `labels` is included in `default.yml`, existing global labels not listed will be deleted. If included in `fleets/fleet-name.yml`, the fleet's existing labels not listed will be deleted. Omitting the `labels` key also deletes that file's existing labels. The Fleet UI prevents creating and editing labels while [GitOps mode](https://fleetdm.com/learn-more-about/ui-gitops-mode) is enabled.
>
> When the labels exception is enabled, labels are managed outside of git. `fleetctl gitops` leaves existing labels intact, and fails if a YAML file includes a `labels` key. The Fleet UI allows creating and editing labels, even while GitOps mode is enabled. Learn more in the [GitOps mode guide](https://fleetdm.com/guides/gitops-mode).
>
> Any labels referenced in other sections (like [policies](https://fleetdm.com/docs/configuration/yaml-files#policies), [reports](https://fleetdm.com/docs/configuration/yaml-files#reports) or [software](https://fleetdm.com/docs/configuration/yaml-files#software)) _must_ be specified in the `labels` section. In `default.yml` and `fleets/unassigned.yml`, you can reference global labels. In `fleets/fleet-name.yml`, you can reference that fleet's labels and global labels.

### Example

#### Inline

`default.yml`

```yaml
labels:
  - name: Arm64
    platform: darwin
    description: macOS hosts on the Arm64 architecture
    query: "SELECT 1 FROM system_info WHERE cpu_type LIKE 'arm64%' OR cpu_type LIKE 'aarch64%'"
    label_membership_type: dynamic
  - name: C-Suite
    description: Hosts belonging to the C-Suite
    label_membership_type: manual
    hosts:
      - "IR7M6ZGQJM"
      - "JMFWY8VZ09"
  - name: Engineering department
    description: Hosts used by engineers
    label_membership_type: host_vitals
    criteria:
      vital: end_user_idp_department
      value: Engineering
  - name: Point of sale terminals
    description: Hosts whose "Function" custom host vital is set to "Point of sale"
    label_membership_type: host_vitals
    criteria:
      vital: custom_host_vital
      custom_host_vital_id: 2
      value: Point of sale
```

#### Separate file

`lib/labels-name.labels.yml`

```yaml
- name: Arm64
  description: Hosts on the Arm64 architecture
  query: SELECT 1 FROM system_info WHERE cpu_type LIKE "arm64%" OR cpu_type LIKE "aarch64%"
  label_membership_type: dynamic
- name: C-Suite
  description: Hosts belonging to the C-Suite
  label_membership_type: manual
  hosts:
    - "IR7M6ZGQJM"
    - "JMFWY8VZ09"
- name: Engineering department
  description: Hosts used by engineers
  label_membership_type: host_vitals
  criteria:
    vital: end_user_idp_department
    value: Engineering
```

`default.yml`

```yaml
labels:
  - path: ./lib/labels-name.labels.yml
  - paths: ./lib/labels/*.yml
```


## policies

Policies can be specified inline in your `default.yml`, `fleets/fleet-name.yml`, or `fleets/unassigned.yml` files. They can also be specified in separate files in your `lib/` folder.

Policies support `path:` (single file) and `paths:` (glob pattern) references. See [`path:` vs `paths:`](#path-vs-paths-glob-patterns) for details. Filenames must not contain `*`, `?`, `[`, or `{` when using `path:`.

### Options

For available options, see the parameters for the [Create policy](https://fleetdm.com/docs/rest-api/rest-api#create-policy) API endpoint.

#### Patch policy

_Available in Fleet Premium_

You can create a patch policy by setting `type` to `patch` and specifying `fleet_maintained_app_slug`.

A patch policy's `query` automatically updates. Hosts will fail this policy if they're not running the latest version found in [the app's metadata](https://github.com/fleetdm/fleet/tree/main/ee/maintained-apps/outputs). If `version` is set for `fleet_maintained_apps`, that version is included in the query.

To patch the app when this policy fails, set one of these options to `true`. Only one can be `true`. If none are set, the policy only reports hosts that aren't running the latest version, and Fleet doesn't patch the app. This is different from the API, where Fleet uses `force_patch` if `automation_type` is `"software"` and no option is set.

- `force_patch`: Fleet patches the app when this policy fails, whether or not the app is open.
- `patch_when_closed`: Fleet silently patches the app when this policy fails and the app isn't open.
- `notify_before_patching`: Fleet checks if the app is open, and if yes shows a notification listing the apps that will be updated, waits 1 hour, then installs the patch. A reminder is shown 5 minutes before the install. This option is only available on macOS, and requires the Fleet Desktop app (available as a Fleet-maintained app).
- `patch_deadline`: Fleet patches the app at a scheduled time. If the app isn't open, Fleet patches it right away. If the app is open, Fleet waits for the next deadline in the fleet's [`patch_deadline_settings`](#patch-deadline-settings). 1 hour before the deadline, Fleet shows the end user a notification listing the apps that will close and update. A reminder is shown 5 minutes before the install. If the notification can't be shown (for example, the host is offline or the screen is locked), Fleet shows it as soon as it can and installs 1 hour later. This option is only available on macOS, and requires the Fleet Desktop app (available as a Fleet-maintained app).

Fleet adds a read-only pre-install query that checks if the app is open when `patch_when_closed`, `notify_before_patching`, or `patch_deadline` is set to `true`. Also, `continuous_automations_enabled` is automatically set to `true` when one of these options is enabled. The Fleet-managed pre-install query is ignored for self-service, host details page, and setup experience installs.

#### Automations

Each policy can have one automation. If a policy turns on more than one of `install_software`, `run_script`, `resend_configuration_profile`, `calendar_events_enabled`, `conditional_access_enabled`, or `webhooks_and_tickets_enabled`, `fleetctl gitops` fails with an error.

##### Install software

_Available in Fleet Premium_

To trigger software install, when policy fails, specify one of:
  - `install_software.package_path` is the path to a [custom package YAML file](#packages) with a list of one package. If the file has multiple packages, use `install_software.hash_sha256` instead, or split the multi-package file into single-package files.
  - `install_software.fleet_maintained_app_slug` is a [Fleet-maintained app slug](https://fleetdm.com/docs/configuration/yaml-files#fleet-maintained-apps).
  - `install_software.hash_sha256` is [SHA256 hash](https://fleetdm.com/docs/configuration/yaml-files#hash) of a custom package.
  - `install_software.app_store_id` is the ID of the Apple App Store, Google Play, or Microsoft Store app.

##### Run script

_Available in Fleet Premium_

To trigger script run, when policy fails, specify:

- `run_script.path` is a path to a script YAML.

##### Resend configuration profile

_Available in Fleet Premium_

To trigger a configuration profile resend when a policy fails, specify:

- `resend_configuration_profile` is the name of the configuration profile to resend. The profile must already be added to the same fleet's **Controls > OS settings > Configuration profiles** section.

> When the configuration profile automation is added or changed, the policy's status will reset for associated hosts. This allows the resend to trigger on hosts that had previously failed the policy.

##### Webhook or ticket

To send failing hosts to a webhook or create a ticket when a policy fails, specify:

- `webhooks_and_tickets_enabled: true` (default: `false`). Fleet uses the [`failing_policies_webhook`](#failing-policies-webhook), Jira, or Zendesk destination configured for the policy's fleet (or "All fleets" for global policies).

##### Example

##### Inline

`default.yml`, `fleets/fleet-name.yml`, or `fleets/unassigned.yml`

```yaml
policies:
  - name: macOS - Enable FileVault
    description: This policy checks if FileVault (disk encryption) is enabled.
    resolution: As an IT admin, turn on disk encryption in Fleet.
    query: "SELECT 1 FROM filevault_status WHERE status = 'FileVault is On.';"
    platform: darwin
    critical: false
    webhooks_and_tickets_enabled: true
    hidden: false
    labels_include_any:
      - Engineering
      - Customer Support
```

##### Separate file

`lib/policies-name.policies.yml`

```yaml
- name: macOS - Enable FileVault
  description: This policy checks if FileVault (disk encryption) is enabled.
  resolution: As an IT admin, turn on disk encryption in Fleet.
  query: "SELECT 1 FROM filevault_status WHERE status = 'FileVault is On.';"
  platform: darwin
  critical: false
  hidden: false
  resend_configuration_profile: "Passcode requirements"
- name: Windows - Antivirus is healthy
  description: This policy checks that Windows Security Center reports antivirus protection as healthy.
  resolution: Turn on Microsoft Defender Antivirus or another antivirus app, and keep it up to date.
  query: "SELECT 1 FROM windows_security_center WHERE antivirus = 'Good';"
  platform: windows
  critical: false
  conditional_access_enabled: true
- name: macOS - Disable guest account
  description: This policy checks if the guest account is disabled.
  resolution: As an IT admin, deploy a macOS, login window profile with the DisableGuestAccount option set to true.
  query: "SELECT 1 FROM managed_policies WHERE domain='com.apple.mcx' AND username = '' AND name='DisableGuestAccount' AND CAST(value AS INT) = 1;"
  platform: darwin
  critical: false
  run_script:
    path: ./disable-guest-account.sh
- name: macOS - Firefox installed
  platform: darwin
  description: This policy checks that Firefox is installed.
  resolution: Install Firefox app if not installed.
  query: "SELECT 1 FROM apps WHERE bundle_identifier = 'org.mozilla.firefox'"
  continuous_automations_enabled: true
  install_software:
    package_path: ./firefox.package.yml
- name: macOS - Logic Pro installed
  platform: darwin
  description: This policy checks that Logic Pro is installed
  resolution: Install Logic Pro App Store app if not installed
  query: "SELECT 1 FROM apps WHERE bundle_identifier = 'com.apple.logic10'"
  install_software:
    app_store_id: "1487937127" # (for App Store apps)
- name: macOS - Zoom installed
  platform: darwin
  description: This policy checks that Zoom is installed
  resolution: Install Logic Pro App Store app if not installed
  query: "SELECT 1 FROM apps WHERE bundle_identifier = 'us.zoom.xos'"
  install_software:
    fleet_maintained_app_slug: zoom/darwin
    package_path: ./linux-firefox.deb.package.yml
    # app_store_id: "1487937127" (for App Store apps)
- name: Zoom up to date
  description: Outdated software might introduce security vulnerabilities or compatibility issues.
  resolution: Install the latest version from self-service.
  type: patch
  fleet_maintained_app_slug: zoom/darwin
  continuous_automations_enabled: true
  patch_when_closed: true
- name: Slack
  description: Outdated software might introduce security vulnerabilities or compatibility issues.
  resolution: Install the latest version from self-service.
  type: patch
  fleet_maintained_app_slug: slack/darwin
  continuous_automations_enabled: true
  force_patch: true
- name: 1Password up to date
  description: Outdated software might introduce security vulnerabilities or compatibility issues.
  resolution: Install the latest version from self-service.
  type: patch
  fleet_maintained_app_slug: 1password/darwin
  notify_before_patching: true
- name: Google Chrome up to date
  description: Outdated software might introduce security vulnerabilities or compatibility issues.
  resolution: Install the latest version from self-service.
  type: patch
  fleet_maintained_app_slug: google-chrome/darwin
  patch_deadline: true
```

`default.yml` (for policies that neither install software nor run scripts), `fleets/fleet-name.yml`, or `fleet/unassigned.yml`

```yaml
policies:
  - path: ../lib/policies-name.policies.yml
  - paths: ../lib/*.policies.yml
```

> Currently, the `run_script` and `install_software` policy automations can only be configured for a fleet (`fleets/fleet-name.yml`) or "Unassigned" (`fleets/unassigned.yml`). The automations can only be added to policies in which the script (or software) is defined in the same fleet (or "Unassigned"). `calendar_events_enabled` can only be configured for policies on a fleet.

> Currently, the `resend_configuration_profile` policy automation can only be configured for a fleet (`fleets/fleet-name.yml`) or "Unassigned" (`fleets/unassigned.yml`). The profile must be defined in the same fleet's controls section.

> If using `labels_include_any`/`labels_exclude_any` for targeting, these keys are specified on the individual policies. Specifying at the top level of `policies` will _not_ apply the labels to each policy.


## reports

Reports can be specified inline in your `default.yml` file or `fleets/fleet-name.yml` files. They can also be specified in separate files in your `lib/` folder.

Reports support `path:` (single file) and `paths:` (glob pattern) references. See [`path:` vs `paths:`](#path-vs-paths-glob-patterns) for details. Filenames must not contain `*`, `?`, `[`, or `{` when using `path:`.

### Options

For possible options, see the parameters for the [Create report API endpoint](https://fleetdm.com/docs/rest-api/rest-api#create-report).

### Example

#### Inline

`default.yml` or `fleets/fleet-name.yml`

```yaml
reports:
  - name: Collect failed login attempts
    description: Lists the users at least one failed login attempt and timestamp of failed login. Number of failed login attempts reset to zero after a user successfully logs in.
    query: SELECT users.username, account_policy_data.failed_login_count, account_policy_data.failed_login_timestamp FROM users INNER JOIN account_policy_data using (uid) WHERE account_policy_data.failed_login_count > 0;
    platform: darwin,linux,windows
    interval: 300
    observer_can_run: false
    automations_enabled: false
    labels_include_any:
      - Engineering
      - Customer Support
```

#### Separate file

`lib/reports-name.reports.yml`

```yaml
- name: Collect failed login attempts
  description: Lists the users at least one failed login attempt and timestamp of failed login. Number of failed login attempts reset to zero after a user successfully logs in.
  query: SELECT users.username, account_policy_data.failed_login_count, account_policy_data.failed_login_timestamp FROM users INNER JOIN account_policy_data using (uid) WHERE account_policy_data.failed_login_count > 0;
  platform: darwin,linux,windows
  interval: 300
  observer_can_run: false
  automations_enabled: false
- name: Collect USB devices
  description: Collects the USB devices that are currently connected to macOS and Linux hosts.
  query: SELECT model, vendor FROM usb_devices;
  platform: darwin,linux
  interval: 300
  observer_can_run: true
  automations_enabled: false
```

`default.yml` or `fleets/fleet-name.yml`

```yaml
reports:
  - path: ../lib/reports-name.reports.yml
    labels_include_any:
      - Engineering
      - Customer Support
  - paths: ../lib/*.reports.yml
```

## agent_options

Agent options can be specified inline in your `default.yml` file or `fleets/fleet-name.yml` files. They can also be specified in separate files in your `lib/` folder.

See "[Agent configuration](https://fleetdm.com/docs/configuration/agent-configuration)" to find all possible options.

### Example

#### Inline

`default.yml` or `fleets/fleet-name.yml`

```yaml
agent_options:
  config:
    decorators:
      load:
        - SELECT uuid AS host_uuid FROM system_info;
        - SELECT hostname AS hostname FROM system_info;
    options:
      disable_distributed: false
      distributed_interval: 10
      distributed_plugin: tls
      distributed_tls_max_attempts: 3
      logger_tls_endpoint: /api/osquery/log
      logger_tls_period: 10
      pack_delimiter: /
```

#### Separate file

`lib/agent-options.yml`

```yaml
config:
  decorators:
    load:
      - SELECT uuid AS host_uuid FROM system_info;
      - SELECT hostname AS hostname FROM system_info;
  options:
    disable_distributed: false
    distributed_interval: 10
    distributed_plugin: tls
    distributed_tls_max_attempts: 3
    logger_tls_endpoint: /api/osquery/log
    logger_tls_period: 10
    pack_delimiter: /
```

`default.yml` or `fleets/fleet-name.yml`

> We want `-` for policies and reports because it’s an array. Agent Options we do not use `-` for `path`.

```yaml
agent_options:
  path: ../lib/agent-options.yml
```

## controls

The `controls` section allows you to configure scripts and device management (MDM) features in Fleet.

- `scripts` is a list of paths to macOS, Windows, or Linux scripts. Supports `path:` (single file) and `paths:` (glob pattern, filtered to `.sh`, `.py`, and `.ps1` files only). Filenames must not contain `*`, `?`, `[`, or `{` when using `path:`. See [`path:` vs `paths:`](#path-vs-paths-glob-patterns) for details.
- `windows_mdm_enabled` specifies whether or not to turn on Windows MDM features (default: `false`). Can only be configured for "All fleets" (`default.yml`).
- `windows_entra_tenant_ids` is a list of Microsoft Entra tenant IDs to enable automatic (Autopilot) and manual enrollment by end users (**Settings** > **Accounts** > **Access work or school** on Windows). Not needed to enroll hosts with Fleet's agent (fleetd). Can only be configured for "All fleets" (`default.yml`). Find your **Tenant ID**, on [**Microsoft Entra ID** > **Home**](https://entra.microsoft.com/#home).
- `windows_entra_client_ids` is a list of Microsoft Entra application (client) IDs for the applications used to enroll Windows hosts via Microsoft Entra. Set this when you set up Entra enrollment: Microsoft Entra issues v2 access tokens whose audience is the application's client ID, so Fleet needs the client ID to authorize enrollment. Can only be configured for "All fleets" (`default.yml`). Find your **Application (client) ID** on [**Microsoft Entra ID** > **App registrations**](https://entra.microsoft.com/#view/Microsoft_AAD_RegisteredApps/ApplicationsListBlade) > your MDM application > **Overview**.
- `enable_turn_on_windows_mdm_manually` specifies whether or not to require end users to sign in using **Settings > Access work or school** (default: `false`). If `false`, MDM is automatically turned on for all Windows hosts that aren't connected to any MDM solution. Either method results in an MDM status of "On (manual)". To get a status of "On (company-owned)", use [Windows Autopilot](https://fleetdm.com/guides/windows-mdm-setup#windows-autopilot). Can only be configured for "All fleets" (`default.yml`). _Available in Fleet Premium._
- `windows_mdm_migration_enabled` specifies whether or not to automatically migrate Windows hosts connected to another MDM solution. If `false`, MDM is only turned on after hosts are unenrolled from your old MDM solution. `enable_turn_on_windows_mdm_manually` must be set to `false`. (default: `false`). Can only be configured for "All fleets" (`default.yml`). _Available in Fleet Premium._
- `apple_require_hardware_attestation` specifies whether or not to require Apple hosts with supported hardware (Apple Silicon Macs, iPhones and iPads with an A11 Bionic or later chip running iOS/iPadOS 16 or later, and Apple TV 4K (2nd generation) or later) to complete a device attestation challenge verifying that the hardware serial matches a known host record from AB as part of DEP enrollment (default: `false`). Hosts without supported hardware (for example, Intel Macs) enroll with SCEP and aren't attested, unless `only_allow_apple_business_enrollment` is also `true`. In that case, they can't enroll. Can only be configured for "All fleets" (default.yml). _Available in Fleet Premium._
- `only_allow_apple_business_enrollment` specifies whether or not to allow only Apple hosts that are assigned to Fleet in Apple Business (AB) to turn on MDM, through Automated Device Enrollment (ADE) (default: `false`). When `true`, manual enrollment, over-the-air (OTA) enrollment, and account-driven user enrollment (BYOD) are blocked. Fleet also stops renewing MDM certificates for enrolled hosts that aren't in AB, so those hosts lose MDM when their certificate expires. If `apple_require_hardware_attestation` is also `true`, new enrollment is ACME-only: hosts without supported hardware can't enroll (SCEP isn't used as a fallback), and enrolled hosts without supported hardware also stop renewing. Can only be configured for "All fleets" (`default.yml`). _Available in Fleet Premium._
- `only_allow_android_zero_touch_enrollment` specifies whether or not to only allow Android hosts to enroll through [zero-touch enrollment](https://fleetdm.com/guides/android-zero-touch-enrollment) (default: `false`). When `true`, fully managed enrollment with a QR code and work profile (BYOD) enrollment are blocked. Hosts that are already enrolled aren't affected. Applies to all fleets. Can be configured in `default.yml` or `fleets/unassigned.yml`, but not in a specific fleet's file. _Available in Fleet Premium._
- `macos_recovery_lock_password_enabled` specifies whether or not to enforce Recovery Lock password on eligible macOS hosts (default: `false`). _Available in Fleet Premium._
- `enable_profile_validation` specifies whether or not to check that recognized settings in Apple and Windows configuration profiles have values of the expected type when profiles are added or edited (default: `true`). Settings and payload types Fleet doesn't recognize are always allowed. Set to `false` to skip this check. Can only be configured for "All fleets" (`default.yml`).
- `name_template` sets a naming convention for macOS, iOS, iPadOS, and tvOS hosts. Fleet resolves the template per host, renames the host on the device via an MDM command, and updates the host's name in Fleet. Supports the built-in host identity variables (`$FLEET_VAR_HOST_HARDWARE_SERIAL`, `$FLEET_VAR_HOST_UUID`, `$FLEET_VAR_HOST_PLATFORM`), the IdP end-user variables (`$FLEET_VAR_HOST_END_USER_IDP_USERNAME`, `_USERNAME_LOCAL_PART`, `_GROUPS`, `_DEPARTMENT`, `_FULL_NAME`), custom (`$FLEET_SECRET_*`) variables, and [custom host vitals](https://fleetdm.com/guides/custom-host-vitals) (`$FLEET_HOST_VITAL_<id>`); certificate authority variables aren't supported. A referenced custom variable or custom host vital must already exist. Supported for fleets and for hosts that aren't in a fleet ("Unassigned"): set it in a fleet's YAML, or in `fleets/unassigned.yml`/`default.yml` controls to apply it to "Unassigned" hosts. Removing the key clears the template but doesn't rename any host. If a host is renamed on the device, or the device rejects the rename, Fleet tries again automatically, up to 3 times, before marking the host as failed. Fleet detects a rename the next time the host reports its name (about every hour). On macOS, this requires fleetd to be installed and running. _Available in Fleet Premium._


> `enable_disk_encryption` at this level is deprecated. Please use per-platform (`apple_settings`, `windows_settings`, `linux_settings`) instead.
> `windows_require_bitlocker_pin` at this level is deprecated. Please use `windows_settings.require_bitlocker_pin` instead.


#### Example

```yaml
controls:
  scripts:
    - path: ../lib/macos-script.sh
    - path: ../lib/windows-script.ps1
    - path: ../lib/linux-script.sh
    - paths: ../lib/scripts/*.sh  # Glob pattern (filtered to .sh, .py, and .ps1 only)
  windows_mdm_enabled: true
  windows_entra_tenant_ids:
    - 4e342a0d-ec1a-4353-bdeb-785542e0a8fb
  windows_entra_client_ids:
    - 8c8e3fd4-9b2c-4d3e-8f10-2233445566aa
  enable_turn_on_windows_mdm_manually: false
  windows_mdm_migration_enabled: true
  apple_require_hardware_attestation: false
  only_allow_apple_business_enrollment: false
  only_allow_android_zero_touch_enrollment: false
  enable_profile_validation: true
  macos_recovery_lock_password_enabled: true
  name_template: "iPad $FLEET_VAR_HOST_HARDWARE_SERIAL"
  android_enabled_and_configured: true
  macos_updates:
    # Custom version
    minimum_version: "15.4.1"
    deadline: "2025-07-01"
    # OR — Latest version (based on host hardware)
    minimum_version: "latest"
    deadline_days: 14
    update_new_hosts: true
  ios_updates:
    # Custom version
    minimum_version: "18.1"
    deadline: "2024-12-31"
    # OR — Latest version (based on host hardware)
    minimum_version: "latest"
    deadline_days: 14
  ipados_updates:
    # Custom version
    minimum_version: "18.1"
    deadline: "2024-12-31"
    # OR — Latest version (based on host hardware)
    minimum_version: "latest"
    deadline_days: 14
  tvos_updates:
    # Custom version
    minimum_version: "26.1"
    deadline: "2026-12-31"
    # OR — Latest version (based on host hardware)
    minimum_version: "latest"
    deadline_days: 14
  windows_updates:
    deadline_days: 5
    grace_period_days: 2
  apple_settings:
    enable_disk_encryption: true
    enable_escrow_disk_encryption_key: true
    configuration_profiles:
      - paths: ../lib/macos/profiles/*.mobileconfig
        self_service: true
      - paths: ../lib/macos/profiles/*.mobileconfig2
        self_service: false
        hidden: true
      - path: ../lib/macos/profiles/my-declaration.json
        name: Passcode Settings
        description: Enforces passcode requirements for macOS hosts
      - paths: ../lib/macos/profiles/ddm.json
        labels_include_any:
          - Engineering
        activation: ../lib/macos/activations/activation.json
    assets:
      - path: ../lib/macos/assets/my-asset.json
  windows_settings:
    configuration_profiles:
      - paths: ../lib/windows/profiles/*.xml
        labels_include_any:
          - Engineering
      - path: ../lib/windows/profiles/background-task.xml
        hidden: true
      - path: ../lib/windows/profiles/win-firewall.xml
        name: Windows Firewall
        description: Configures firewall rules
    enable_disk_encryption: true
    require_bitlocker_pin: true
  linux_settings:
    enable_escrow_disk_encryption_key: true
  android_settings:
    configuration_profiles:
      - path: ../lib/android-profile.json
    certificates:
      - name: wifi-certificate
        certificate_authority_name: EST_WIFI
        subject_name: CN=$FLEET_VAR_HOST_END_USER_IDP_USERNAME, OU=$FLEET_VAR_HOST_UUID, ST=$FLEET_VAR_HOST_HARDWARE_SERIAL
        subject_alternative_name: "DNS=example.com, UPN=$FLEET_VAR_HOST_END_USER_IDP_USERNAME"
  setup_experience:
    macos_bootstrap_package: https://example.org/bootstrap_package.pkg
    macos_enable_bootstrap_package_during_manual_enrollment: false
    macos_enable_bootstrap_package_during_migration: false
    enable_end_user_authentication: true
    apple_enable_release_device_manually: true
    apple_setup_assistant: ../lib/dep-profile.json
    macos_script: ../lib/macos-setup-script.sh
    macos_managed_local_account_enabled: true
    macos_end_user_local_account_type: "admin"
    windows_managed_local_account_enabled: true
  macos_migration:
    enable: true
    mode: voluntary
    webhook_url: https://example.org/webhook_handler
  apple_account_provisioning:
    oauth_idp_token_url: https://fleet-example.okta.com/oauth2/v1/token
    oauth_idp_client_id: Ooa12345abcdeFGHI678
    oauth_idp_client_secret: a1b2c3d4e5
```

### macos_updates

_Available in Fleet Premium._

- `minimum_version` specifies the minimum required macOS version. Accepts a specific version number (e.g., `"15.4.1"`) or `"latest"` (latest macOS version available for the host's hardware). Must be paired with `deadline` when set to a version number, or `deadline_days` when set to an automatic option. (default: `""`).
- `deadline` specifies the deadline in `YYYY-MM-DD` format. The exact deadline is set to noon local time. Required when `minimum_version` is a specific version number. Cannot be used when `minimum_version` is set to `"latest"`. (default: `""`).
- `deadline_days` specifies the number of days after Apple releases an update before hosts are required to install it. Required when `minimum_version` is set to "latest". Cannot be used when `minimum_version` is a specific version number. (default: `null`).
- `update_new_hosts` - macOS hosts that automatically enroll (ADE) are updated to [Apple's latest version](https://fleetdm.com/guides/enforce-os-updates) during macOS Setup Assistant. Doesn't require `minimum_version` or `deadline`. If `minimum_version` is a version number, only hosts below it are updated. For backwards compatibility, if not specified, and `deadline` and `minimum_version` are set, `update_new_hosts` is set to `true`. Otherwise, `update_new_hosts` defaults to `false`.

### ios_updates

_Available in Fleet Premium._

- `minimum_version` specifies the minimum required iOS version. Accepts a specific version number (e.g., `"15.4.1"`) or `"latest"` (latest iOS version available for the host's hardware). Must be paired with `deadline` when set to a version number, or `deadline_days` when set to an automatic option. (default: `""`).
- `deadline` specifies the deadline in `YYYY-MM-DD` format. The exact deadline is set to noon local time. Required when `minimum_version` is a specific version number. Cannot be used when `minimum_version` is set to `"latest"`. (default: `""`).
- `deadline_days` specifies the number of days after Apple releases an update before hosts are required to install it. Required when `minimum_version` is set to "latest". Cannot be used when `minimum_version` is a specific version number. (default: `null`).

### ipados_updates

_Available in Fleet Premium._

- `minimum_version` specifies the minimum required iPadOS version. Accepts a specific version number (e.g., `"15.4.1"`) `"latest"` (latest iPadOS version available for the host's hardware). Must be paired with `deadline` when set to a version number, or `deadline_days` when set to an automatic option. (default: `""`).
- `deadline` specifies the deadline in `YYYY-MM-DD` format. The exact deadline is set to noon local time. Required when `minimum_version` is a specific version number. Cannot be used when `minimum_version` is set to `"latest"`. (default: `""`).
- `deadline_days` specifies the number of days after Apple releases an update before hosts are required to install it. Required when `minimum_version` is set to "latest". Cannot be used when `minimum_version` is a specific version number. (default: `null`).

### tvos_updates

Enforcement requires tvOS 18.4 or later. Apple TVs running an earlier version of tvOS aren't prompted to update.

- `minimum_version` specifies the minimum required tvOS version. Accepts a specific version number (e.g., `"26.1"`) or `"latest"` (latest tvOS version available for the host's hardware). Must be paired with `deadline` when set to a version number, or `deadline_days` when set to an automatic option. (default: `""`).
- `deadline` specifies the deadline in `YYYY-MM-DD` format. The exact deadline is set to noon local time. Required when `minimum_version` is a specific version number. Cannot be used when `minimum_version` is set to `"latest"`. (default: `""`).
- `deadline_days` specifies the number of days after Apple releases an update before hosts are required to install it. Required when `minimum_version` is set to "latest". Cannot be used when `minimum_version` is a specific version number. (default: `null`).

### windows_updates

_Available in Fleet Premium._

- `deadline_days` specifies the number of days before Windows installs updates (default: `null`)
- `grace_period_days` specifies the number of days before Windows restarts to install updates (default: `null`)

### apple_settings

- `configuration_profiles` is a list of macOS, iOS, iPadOS, and tvOS configuration profiles (.mobileconfig/.json) or declaration profiles (.json). See notes on [referencing and targeting configuration profiles](#referencing-and-targeting-configuration-profiles).
  - In addition to configuration profiles, you can upload **assets** which are `.json` files containing an Apple asset declaration (`com.apple.asset`). Assets follow the same `path:` / `paths:` syntax as profiles but should be stored in a separate `assets/` folder (e.g. `../lib/macos/assets/my-asset.json`).
  - `name` specifies the display name for the profile. If not specified, the name is derived from the profile file.
  - `description` specifies an optional description for the profile.
- `enable_disk_encryption` specifies whether or not to enforce disk encryption on macOS hosts (default: `false`). _Available in Fleet Premium._
- `enable_escrow_disk_encryption_key` specifies whether Fleet escrows the Filevault recovery key for macOS hosts (default: `false`). When set to `true`, for keys to be escrowed, `enable_disk_encryption` must be set to `true` or Filevault must be enabled by another means(such as a custom Filevault profile, or manually by users). _Available in Fleet Premium._

### windows_settings

- `configuration_profiles` is a list of Windows configuration profiles (.xml). See notes on [referencing and targeting configuration profiles](#referencing-and-targeting-configuration-profiles).
  - `name` specifies the display name for the profile. If not specified, the name is derived from the profile file.
  - `description` specifies an optional description for the profile.
- `enable_disk_encryption` specifies whether or not to enforce disk encryption on Windows hosts (default: `false`). _Available in Fleet Premium._
- `require_bitlocker_pin` specifies whether or not to require end users on Windows hosts to set a BitLocker PIN. When set, this PIN is required to unlock Windows hosts during startup. `windows_settings.enable_disk_encryption` must be set to `true`. (default: `false`). _Available in Fleet Premium._

### linux_settings

- `enable_escrow_disk_encryption_key` specifies whether Fleet escrows the disk encryption key for Linux hosts with an encrypted disk (default: false). When set to true, Fleet Desktop prompts the user to enter their current encryption passphrase, generates a new passphrase, adds it as a LUKS keyslot, and securely stores it in Fleet. _Available in Fleet Premium._

> `activation` is a path to a JSON file containing custom activation criteria for declaration (DDM) profiles. Only supported for Apple declaration profiles (.json with DDM format). If not specified, no custom activation is applied.

> PayloadScope set to "User" in a DDM declaration's top-level JSON is required for user-scoped payloads, see [Custom OS settings](https://fleetdm.com/guides/custom-os-settings#macos) for details.`

Use `self_service` to specify whether end users can manually install from **Fleet Desktop > Controls**. When set to true, profile will not be deployed automatically and is opt-in. Only supported for `.mobileconfig` profiles. Labels still decide which hosts can see the profile.

Use `hidden` to specify whether to hide the profile from the end user by default on **Fleet Desktop > Controls**. End users can toggle "Show hidden profiles" in the UI to view all profiles on the host, but these profiles do not require the end user to take any action. `self_service` must be set to `false` (force install of profile) to use this option. Supported for `.mobileconfig`, declaration (`.json`), and Windows (`.xml`) profiles.

### android_settings

- `android_settings.configuration_profiles` is a list of Android configuration profiles (.json).
- `name` specifies the display name for the profile. If not specified, the name is derived from the profile file.
- `description` specifies an optional description for the profile.

Each entry can use either `path:` or `paths:`. Filenames must not contain `*`, `?`, `[`, or `{` when using `path:`. See [`path:` vs `paths:`](#path-vs-paths-glob-patterns) for glob pattern support.

Use `labels_include_all` to target hosts that have all labels, `labels_include_any` to target hosts that have any label, or `labels_exclude_any` to target hosts that don't have any of the labels. Only one of `labels_include_all` or `labels_include_any` can be specified. `labels_exclude_any` can be used on its own or combined with either one to exclude hosts from the included set. A label can't appear in both an include and an exclude list. If none are specified, all hosts are targeted.

Use `hidden` to mark a profile that doesn't require any action from the end user. Hidden profiles show a hidden indicator on **Host details > Controls**. `self_service` isn't supported for Android profiles.

#### android_settings.certificates

- `name` is the name of the certificate. Name can be used as a certificate alias to reference in configuration profiles (custom settings).
- `certificate_authority_name` is the name of the [certificate authority (CA)](#certificate-authorities) to issue the certificate from. Currently, only a custom SCEP CA is supported.
- `subject_name` is the certificate's subject name (SN). Separate subject fields with a comma (`,`). For example: "/CN=john@example.com/O=Acme Inc.".
- `subject_alternative_name` is the certificate's subject alternative name (SAN). Separate SAN fields with a comma (`,`). Each field is a key-value pair. Supported keys (case-insensitive) are:
  - `DNS` for a DNS hostname (e.g. `DNS=wifi.example.com`).
  - `EMAIL` for an email address / RFC 822 name (e.g. `EMAIL=john@example.com`).
  - `UPN` for a Microsoft User Principal Name (e.g. `UPN=john@corp.example.com`), commonly used for Active Directory / Intune Wi-Fi authentication.
  - `IP` for an IPv4 or IPv6 address (e.g. `IP=10.0.0.1` or `IP=2001:db8::1`).
  - `URI` for a URI (e.g. `URI=spiffe://example.com/workload/wifi`).

  Example: `"DNS=wifi.example.com, UPN=$FLEET_VAR_HOST_END_USER_IDP_USERNAME"`.

You can use [Fleet's host variables](https://fleetdm.com/guides/fleet-variables) in `subject_name` and `subject_alternative_name` to make the certificate unique to each host.

### apple_account_provisioning

_Available in Fleet Premium._

The `apple_account_provisioning` section can only be configured for "All fleets" (`default.yml`) and only supports macOS hosts today

  - `oauth_idp_token_url` is the token URL for your Oauth ROPG(Resource Owner Password Grant) IdP. For Okta it is normally of the form https://your-okta-domain.okta.com/oauth2/v1/token
  - `oauth_idp_client_id` is the client ID of your Oauth ROPG application within your IdP. In Okta this can be found under your application's Client Credentials
  - `oauth_idp_client_secret` is the client secret of your Oauth ROPG application within your IdP

### setup_experience

_Available in Fleet Premium._

The `setup_experience` section lets you control the out-of-the-box [setup experience](https://fleetdm.com/guides/setup-experience).

- `macos_bootstrap_package` is the URL to a bootstrap package. Fleet will download the bootstrap package. Applies to macOS only (default: `""`).
- `macos_enable_bootstrap_package_during_manual_enrollment` specifies whether the bootstrap package is also installed on macOS hosts that turn on MDM manually, rather than automatically via Apple Business. This includes re-enrollment. Requires `bootstrap_package`. Applies to macOS only (default: `false`).
- `macos_enable_bootstrap_package_during_migration` specifies whether the bootstrap package is installed on macOS hosts assigned to Fleet in Apple Business that migrate from another MDM, including re-enrollment via `sudo profiles renew`. Requires `bootstrap_package`. Applies to macOS only (default: `false`).
- `macos_manual_agent_install` specifies whether Fleet's agent (fleetd) will be installed as part of setup experience. When `true`, fleetd also isn't installed on hosts that turn on MDM manually if the bootstrap package is installed during manual enrollment. Applies to macOS only (default: `false`)
- `enable_end_user_authentication` specifies whether or not to require IdP authentication when the user first sets up their host. Applies to macOS, Windows, Linux, iOS/iPadOS, and Android. Apple TVs (tvOS) always enroll without end user authentication, even when this is `true`, because tvOS can't complete it during Setup Assistant.
- `macos_require_all_software` specifies whether to cancel setup on a macOS host if any software installs fail.
- `windows_require_all_software` specifies whether to cancel setup on a Windows host if any software installs fail. When `true`, the host is blocked at the Windows Enrollment Status Page and the end user must reset the device to try again. When `false`, the Enrollment Status Page lists the software that failed and the end user can continue to the desktop and install it later via self-service.
- `lock_end_user_info` specifies whether or not to enable end user to edit the local account Account Name and Full Name in macOS Setup Assistant. (default: `true`)
- `apple_enable_release_device_manually` when enabled, you're responsible for sending the [`DeviceConfigured` command](https://developer.apple.com/documentation/devicemanagement/device-configured-command). End users will be stuck in Setup Assistant until this command is sent. Applies to Apple (macOS, iOS, iPadOS, tvOS) hosts that automatically enroll via Apple Business (AB).
- `apple_setup_assistant` is a path to a custom [automatic enrollment (ADE) profile](https://support.apple.com/guide/deployment/automated-device-enrollment-management-dep73069dd57/web) (.json). Applies to macOS, iOS/iPadOS, and tvOS hosts.
- `macos_script` is the path to a custom setup script to run after the host is first set up. Applies to macOS only.
- `macos_managed_local_account_enabled` specifies whether to create a hidden managed local admin account (`_fleetadmin`) on macOS hosts during automatic enrollment (ADE). Applies to macOS only (default: `false`).
- `macos_end_user_local_account_type` specifies the end user's local account type on macOS hosts. Options: `"admin"`, `"standard"`, or `"none"`. `"standard"` and `"none"` require `macos_managed_local_account_enabled` to be `true`. Applies to macOS only (default: `"admin"`). To force a standard user account on Windows, use the [Autopilot profile](https://fleetdm.com/guides/windows-mdm-setup#force-a-standard-user-account).
- `windows_managed_local_account_enabled` specifies whether to create a hidden managed local admin account (`_fleetadmin`) on Windows hosts. Applies to all Windows hosts with MDM turned on, including hosts enrolled before the setting was turned on (default: `false`).

> To run a script during macOS setup, add a script-only package (.sh file) to `software.packages` with `setup_experience_platform: darwin`. With `setup_experience: true`, a .sh package runs during Linux setup instead. See [software](https://fleetdm.com/docs/configuration/yaml-files#software).

#### Example

`fleets/fleet-name.yml`, or `fleets/unassigned.yml`

```yaml
setup_experience:
  macos_bootstrap_package: "https://your-storage/package.pkg"
  macos_enable_bootstrap_package_during_manual_enrollment: false
  macos_enable_bootstrap_package_during_migration: false
  macos_manual_agent_install: false
  enable_end_user_authentication: true
  lock_end_user_info: true
  apple_enable_release_device_manually: false
  apple_setup_assistant: "./setup_assistant.json"
```

### macos_migration

_Available in Fleet Premium._

The `macos_migration` section lets you control the [end user migration workflow](https://fleetdm.com/docs/using-fleet/mdm-migration-guide#end-user-workflow) for macOS hosts that enrolled to your old MDM solution.

- `enable` specifies whether or not to enable end user migration workflow (default: `false`)
- `mode` specifies whether the end user initiates migration (`voluntary`) or they're nudged every 15-20 minutes to migrate (`forced`) (default: `""`).
- `webhook_url` is the URL that Fleet sends a webhook to when the end user selects **Start**. Receive this webhook using your automation tool (ex. Tines) to unenroll your end users from your old MDM solution.

Can only be configured for "All fleets" (`default.yml`).

### Referencing and targeting configuration profiles

Each entry can use either `path:` or `paths:`:

- **`path:`** references a single file. Filenames must not contain `*`, `?`, `[`, or `{`.
- **`paths:`** accepts a [glob pattern](#path-vs-paths-glob-patterns) to match multiple files (e.g. `../lib/windows/profiles/*.xml`). Labels and other options specified on a `paths:` entry apply to all matched files.

Use `labels_include_all` to target hosts that have all labels, `labels_include_any` to target hosts that have any label, or `labels_exclude_any` to target hosts that don't have any of the labels. Only one of `labels_include_all` or `labels_include_any` can be specified. `labels_exclude_any` can be used on its own or combined with either one to exclude hosts from the included set. A label can't appear in both an include and an exclude list. If none are specified, all hosts are targeted.

## software

The `software` section allows you to configure packages, store apps (Apple App Store, Google Play Store, and Microsoft Store), and Fleet-maintained apps that you want to install on your hosts.

- `packages` is a list of paths to custom packages (.pkg, .ipa, .msi, .exe, .deb, .rpm, .tar.gz, .sh, .py, or .ps1).
- `app_store_apps` is a list of Apple App Store, Google Play Store, or Microsoft Store apps.
- `fleet_maintained_apps` is a list of Fleet-maintained apps.
- `patch_deadline_settings` sets when Fleet patches apps that have `patch_deadline` enabled. See [patch_deadline_settings](#patch-deadline-settings).

Currently, you can specify `install_software` in the [`policies` YAML](#policies) to automatically install software when a host fails a policy.

A software title can have more than one package (see [packages](#packages)) or more than one App Store app version (see [app_store_apps](#app-store-apps)) on the same fleet. It can't mix types: if you specify Google Chrome for macOS once in `packages` and once in `fleet_maintained_apps`, only one of them will be added to Fleet.

The same custom package at different versions can upload side by side.
This means, if you specify a Google Chrome at the same version for macOS twice in `packages` or once in `packages` and once in `fleet_maintained_apps`, only one of them will be added to Fleet. Google Chrome at two different versions (i.e. Google Chrome v1.0 and v2.0) will upload together and both will be available in Fleet.

Currently, when a `.ipa` file built for iOS is added in `packages`, Fleet adds software for both iOS and iPadOS, along with all specified settings (e.g. `self_service`). A `.ipa` file built for tvOS adds software for tvOS only. If software for one platform is deleted in the UI, it will come back when GitOps is re-run.

Script-only packages (.sh, .ps1, .py) also support $FLEET_SECRET_* variables. Fleet replaces them with their values when the install script is sent to the host.

#### Example

`fleets/fleet-name.yml`, or `fleets/unassigned.yml`

```yaml
software:
  patch_deadline_settings:
    days:
      - monday
      - wednesday
      - friday
    time: "11:00"
  packages:
    - path: ../lib/software-name.package.yml
      categories:
        - "🌎 Browsers"
      self_service: true
      setup_experience: true
    - path: ../lib/onboarding-script.sh.package.yml
      setup_experience_platform: darwin, linux
    - path: ../lib/software-name2.package.yml
  app_store_apps:
    - app_store_id: "6443476492"
      platform: ios
      setup_experience: true
      versions:
        - name: Production
          labels_exclude_any:
            - IT team
          self_service: true
          categories:
            - "🔐 Security"
          auto_update_enabled: true
          auto_update_window_start: "00:00"
          auto_update_window_end: "04:00"
          configuration:
            path: ../lib/software/ios-cloudflare-one-agent-config-production.xml
        - name: Test
          labels_include_any:
            - IT team
          configuration:
            path: ../lib/software/ios-cloudflare-one-agent-config-test.xml
    - app_store_id: "com.cloudflare.cloudflareoneagent"
      platform: android
      setup_experience: true
      versions:
        - name: Production
          self_service: true
          labels_exclude_any:
            - IT team
          configuration:
            path: ../lib/software/android-cloudflare-one-agent-config-production.json
        - name: Test
          self_service: true
          labels_include_any:
            - IT team
          configuration:
            path: ../lib/software/android-cloudflare-one-agent-config-test.json
  fleet_maintained_apps:
    - slug: slack/darwin
      version: "4.47.65"
      install_script:
        path: ../lib/software/slack-install-script.sh
      uninstall_script:
        path: ../lib/software/slack-uninstall-script.sh
      post_install_script:
        path: ../lib/software/slack-config-script.sh
      self_service: true
      setup_experience: true
      labels_include_any:
        - Design
        - Sales
      categories:
        - "👬 Communication"
        - "💻 Productivity"
    - slug: parallels/darwin
      version: "^26"
      self_service: true
      labels_include_any:
        - Engineering
```

#### self_service, labels, categories, setup_experience, and display_name

- `self_service` specifies whether end users can install from **Fleet Desktop > Self-service** (default: `false`) on macOS or [self-service web app](https://fleetdm.com/learn-more-about/deploy-self-service-to-ios) on iOS/iPadOS. Self-service isn't available for tvOS, so a tvOS `.ipa` can't be combined with `self_service: true`.
- `labels_include_all` targets hosts that **have all** of the specified labels. `labels_include_any` targets hosts that **have any** of the specified labels. `labels_exclude_any` targets hosts that **have none** of the specified labels. Only one of these fields can be set. If none are set, all hosts are targeted.
- `categories` is a list of self-service category names. Categories group self-service software on your end users' **Fleet Desktop > My device** page so that end users can filter by category and install all software in a category at once. They can be created and modified via GitOps.
  - Category names support emojis and can be up to 255 characters long. The uniqueness checks ignore emojis, so `"🌎 Browsers"` and `"🔍 Browsers"` are treated as the same name.
  - For Fleet-maintained apps, if `categories` is omitted, apps get their [default categories](https://github.com/fleetdm/fleet/tree/main/ee/maintained-apps/outputs). If `categories` is empty, default categories are removed. If custom categories are specified, apps don't get their default categories unless they're specified explicitly. 
- `setup_experience` installs the software when hosts enroll (default: `false`). On Windows and Linux hosts, if the software has associated policies, Fleet checks them first and skips the install when the host passes all of them. Learn more in the [setup experience guide](https://fleetdm.com/guides/setup-experience).
- `setup_experience_platform` specifies which platform to target for the `.sh` and `.py` script-only packages and `.ipa` packages in setup experience. For `.sh` packages, options are `darwin` and `linux`. For `.ipa` packages built for iOS, options are `ios` and `ipados`. For `.ipa` packages built for tvOS, the only option is `tvos`. For `.py` packages, options are `darwin`, `linux`, and `windows`. If not specified and `setup_experience` is `true`, Linux is the default platform for `.sh`, `ios` is the default for an iOS `.ipa`, and `tvos` is the default for a tvOS `.ipa`.
- `display_name` is a custom name that will be displayed in the UI. If not set, the default depends on the software type:
  - `packages`: the name [extracted from the package](https://fleetdm.com/guides/deploy-software-packages#package-metadata-extraction) is used. For script-only packages, the filename is used.
  - `fleet_maintained_apps`: the Fleet-maintained app name is used.
  - `app_store_apps`: the App Store, Google Play, or Microsoft Store app name is used.

In all cases, once Fleet collects software inventory, the inventory name is used instead.

### patch_deadline_settings

_Available in Fleet Premium_

`patch_deadline_settings` sets when Fleet patches Fleet-maintained apps that have a [patch policy](#patch-policy) with `patch_deadline` set to `true`. Fleet shows the end user a notification 1 hour before the deadline.

- `days` is a list of days of the week when the deadline applies. Options are `monday`, `tuesday`, `wednesday`, `thursday`, `friday`, `saturday`, and `sunday`. Required.
- `time` is the deadline, formatted as `HH:MM` in the host's local time (e.g. `"11:00"`). Fleet doesn't patch a host until it has collected the host's timezone. Must be wrapped in quotes so it is processed as a string. Required.

If `patch_deadline_settings` is omitted, Fleet uses the default: Tuesday at `"17:00"`.

### packages

- `url` specifies the URL at which the software is located. Fleet will download the software and upload it to S3 (up to 3 attempts). If you don't want to host the package, add it to Fleet first and then copy the `hash_sha256`.
- `hash_sha256` specifies the SHA256 hash of the package file. If provided, and a package with that hash was already added to Fleet, the download will be skipped. This speeds up GitOps runs. If a package with that hash doesn't exist in Fleet, Fleet will download the package from the `url` and add the package if the hash matches. Fleet will error if the hash doesn't match. You can specify `hash_sha256` without `url` if the package was already added to Fleet via the UI or the API.
- `always_download` disables conditional HTTP downloads using ETag headers. By default (`false`), Fleet stores the ETag from the download response and sends it as `If-None-Match` on subsequent GitOps runs. If the server returns 304 Not Modified, the download is skipped entirely. Set to `true` to force Fleet to re-download the package on every GitOps run. Cannot be used together with `hash_sha256` (hash-pinned packages are already cached by hash). Not all servers support ETags correctly; if your download URL returns unreliable ETags, set `always_download: true`.
- `pre_install_query.path` is the SQL query Fleet runs before installing the software. Software will be installed only if the [query returns results](https://fleetdm.com/tables).
- `install_script.path` specifies the command Fleet will run on hosts to install software. The [default script](https://github.com/fleetdm/fleet/tree/main/pkg/file/scripts) is dependent on the software type (i.e. .pkg). Not supported for `.sh`, `.py`, and `.ps1` files.
- `uninstall_script.path` is the script Fleet will run on hosts to uninstall software. The [default script](https://github.com/fleetdm/fleet/tree/main/pkg/file/scripts) is dependent on the software type (i.e. .pkg).
- `post_install_script.path` is the script Fleet will run on hosts after the software install. There is no default.
- `icon.path` is a relative path to the PNG icon that will be displayed in Fleet and on **Fleet Desktop > Self-service** instead of the default icon built into Fleet. It must be a square PNG with dimensions between 120x120 px and 1024x1024 px, and 100 KB or smaller. Custom icons will only override the icon for the software title and fleet where they are added.

#### Example

##### Multiple versions of the same software

You can add multiple packages for the same software in a package YAML file. This enables staged rollouts and support of architecture-specific installers.

`self_service`, `categories`, and labels are defined per version. `setup_experience` is defined on the fleet-level.

If multiple versions target the same host, Fleet will deploy the one that was added first.

> In GitOps, the first package added is the first one in the package YAML file's list on the initial run that adds the title's packages. Reordering the list on a later run doesn't change the order.
>
> You can preview the order of the packages in the UI. The first package in the list is always a fallback in case multiple packages are scoped to the same host.

`fleets/fleet-name.yml`, or `fleets/unassigned.yml`

```yaml
software:
  packages:
    - path: ../lib/software/santa.package.yml
```

`lib/software/santa.package.yml`

```yaml
- url: https://github.com/northpolesec/santa/releases/download/2026.2/santa-2026.2.pkg
  install_script:
    path: santa-install-script.sh
  self_service: true
  labels_exclude_any:
    - IT test fleet
- url: https://github.com/northpolesec/santa/releases/download/2026.4/santa-2026.4.pkg
  install_script:
    path: santa-install-script.sh
  self_service: true
  categories:
    - "💻 Productivity"
  labels_include_all:
    - IT test fleet
```

##### URL

`lib/software-name.package.yml`:

```yaml
- url: https://dl.tailscale.com/stable/tailscale-setup-1.72.0.exe
  install_script:
    path: ../lib/software/tailscale-install-script.ps1
  uninstall_script:
    path: ../lib/software/tailscale-uninstall-script.ps1
  post_install_script:
    path: ../lib/software/tailscale-config-script.ps1
```

##### Hash

You can view the hash for existing software in the software detail page in the Fleet UI. It is also returned after uploading a new software item via the API.

```yaml
# Mozilla Firefox (Firefox 136.0.1.pkg) version 136.0.1
- hash_sha256: fd22528a87f3cfdb81aca981953aa5c8d7084581b9209bb69abf69c09a0afaaf
```

##### Conditional downloads

By default, Fleet uses conditional HTTP downloads to avoid re-downloading unchanged packages. On the first GitOps run, Fleet downloads the package normally and stores the server's ETag. On subsequent runs, Fleet sends a conditional GET request. If the server confirms the content hasn't changed (304 Not Modified), the download is skipped.

If your server doesn't support ETags reliably, you can disable this behavior with `always_download: true`:

```yaml
- url: https://dl.tailscale.com/stable/tailscale-setup-1.72.0.exe
  always_download: true
```

> Note: Conditional download is currently unsupported for .ipa files.

##### Script-only

Script-only packages (`.sh`, `.py`, and `.ps1` files) are referenced directly inline in the fleet's YAML file. The file contents become the install script. Script packages do not support `install_script` or automatic install (`install_software` in policies).

`self_service`, `categories`, `labels`, `icon`, `pre_install_query`, `post_install_script`, and `uninstall_script` are specified inline in the fleet's YAML file. There's no default uninstall script for script packages.

```yaml
software:
  packages:
    - path: ../lib/linux/scripts/vpn-setup.sh
      display_name: VPN setup
      icon:
         path: ../lib/icons/vpn-setup.png
      self_service: true
      categories:
        - "🛟 Support"
      labels_include_any:
      - Engineering
      - Customer Support
      pre_install_query:
        path: ../lib/linux/queries/vpn-not-installed.yml
      post_install_script:
        path: ../lib/linux/scripts/vpn-post-install.sh
      uninstall_script:
        path: ../lib/linux/scripts/vpn-uninstall.sh
```

### app_store_apps

App Store apps support `path:` (single file) and `paths:` (glob pattern) references, so you can define an app once in a separate file and reference it from multiple fleets. See [`path:` vs `paths:`](#path-vs-paths-glob-patterns) for details. Filenames must not contain `*`, `?`, `[`, or `{` when using `path:`.

- `app_store_id` is the ID of the Apple App Store, Google Play Store, or Microsoft Store app. You can find this ID at the end of the app's URL. For example, "Bear - Markdown Notes" URL is [https://apps.apple.com/us/app/bear-markdown-notes/id1016366447](https://apps.apple.com/us/app/bear-markdown-notes/id1016366447) making the `app_store_id` is "1016366447". Similarly, the URL for "Google Chrome" on Android is [https://play.google.com/store/apps/details?id=com.android.chrome](https://play.google.com/store/apps/details?id=com.android.chrome), so the `app_store_id` is "com.android.chrome."
  + For Apple App Store apps, make sure to include only the ID itself, and not the `id` prefix shown in the URL. The ID must be wrapped in quotes as shown in the example so that it is processed as a string.
  + For Microsoft Store apps, the URL for "ChatGPT" is [https://apps.microsoft.com/detail/9PLM9XGG6VKS](https://apps.microsoft.com/detail/9PLM9XGG6VKS), so the `app_store_id` is "9PLM9XGG6VKS".
- `platform` is the platform of the app (`darwin`, `ios`, `ipados`, `tvos`, `android`, or `windows`). Required for Microsoft Store apps (`windows`). If not specified, and `app_store_id` is Apple App Store ID, one app for each of the Apple App Store app's supported platforms is added. For example, adding [Bear](https://apps.apple.com/us/app/bear-markdown-notes/id1016366447) (supported on iOS and iPadOS) adds both the iOS and iPadOS apps to your software that's available to install in Fleet. If `self_service` is `true`, the tvOS app isn't added. Self-service isn't available for tvOS apps, so `platform: tvos` can't be combined with `self_service: true`.

- `icon.path` is a relative path to the PNG icon that will be displayed in Fleet and on **Fleet Desktop > Self-service** instead of the default icon the icon sourced from Apple. It must be a square PNG with dimensions between 120x120 px and 1024x1024 px, and 100 KB or smaller. Custom icons will only override the icon for the software title and fleet where they are added.
- `display_name` is the name displayed in the Fleet UI. It applies to every version of the app. If omitted, Fleet uses the app's name from the App Store or Google Play.
- `setup_experience` installs the app when hosts enroll (default: `false`). It's defined for the app, not per version. Currently, custom targets (labels) don't apply during setup experience, so first added version will be always installed.
- `versions` is a list of one or more versions (instances) of the app. Fleet always installs the latest version available in the App Store or Google Play. Each version carries its own settings, which lets you give different groups of hosts a different configuration (e.g. a different VPN configuration per IdP group) without creating a separate fleet.
  - `name` identifies the version in Fleet (e.g. `Production`). It must be unique for the app on the fleet.
  - Each version defines its own `self_service`, `categories`, labels (`labels_include_any`, `labels_include_all`, `labels_exclude_any`), `auto_update_enabled`, `auto_update_window_start`, `auto_update_window_end`, and `configuration`. Microsoft Store apps (`windows`) also define `install_script`, `uninstall_script`, `pre_install_query`, and `post_install_script` for each version. See [self_service, labels, categories, setup_experience, and display_name](#self-service-labels-categories-setup-experience-and-display-name) for the shared fields.
  - Up to 10 versions are supported per app.
  - If a host is in scope for more than one version, Fleet installs the one that was added first. Best practice is to scope every version if you add more than one, to prevent conflicts. A version with no labels is in scope on all hosts in the fleet, so if it's added first it's always the one applied.
- `configuration.path` is a relative path to the version's managed app configuration. For iOS, iPadOS, and tvOS apps it is in XML format, and for Google Play Store apps it is in JSON format. Currently only supported for iOS, iPadOS, tvOS, and Android.
  - You can add an empty configuration if you want the same app installed on different hosts with and without a configuration. In that case the file referenced by `path` should only have `<dict></dict>` for iOS, iPadOS, and tvOS, or `{managedConfiguration: {}}` for Android.
  + Android: all fields from [Android application policy](https://developers.google.com/android/management/reference/rest/v1/enterprises.policies#ApplicationPolicy) are supported except `packageName` and `installType`.
  + iOS, iPadOS, and tvOS: the file is a `<dict>` whose only key is `Command`. `Command` supports `ManagementFlags`, `Configuration`, and `Attributes`. Put the app's managed configuration under `Configuration`. Use `Attributes` for install options like `VPNUUID` (per-app VPN). Fleet rejects any other key inside `Command`. The older format, without `Command`, still works but is deprecated. Learn more about [iOS and iPadOS managed configuration](https://fleetdm.com/learn-more-about/ios-software-managed-configuration).
  - Configuration keys vary by app. Refer to the app vendor's documentation for available managed configuration options. For example, see [Zoom's Android managed configuration](https://support.zoom.com/hc/en/article?id=zm_kb&sysparm_article=KB0064790), [Zoom's iOS managed configuration](https://support.zoom.com/hc/en/article?id=zm_kb&sysparm_article=KB0064102), or [GlobalProtect's Android configuration](https://docs.paloaltonetworks.com/globalprotect/10-1/globalprotect-admin/mobile-endpoint-management/manage-the-globalprotect-app-using-other-third-party-mdms/configure-the-globalprotect-app-for-android).
- `install_script.path` is the script Fleet runs on hosts to install the app. Only supported for Microsoft Store apps (`windows`). If omitted, Fleet uses the default install script. Fleet replaces `$MICROSOFT_STORE_ID` with the app's Microsoft Store ID and `$PACKAGE_ID` with its package family name.
- `uninstall_script.path` is the script Fleet runs on hosts to uninstall the app. Only supported for Microsoft Store apps (`windows`). If omitted, Fleet uses the default uninstall script.
- `pre_install_query.path` is the SQL query Fleet runs before installing the app. The app is installed only if the [query returns results](https://fleetdm.com/tables). Only supported for Microsoft Store apps (`windows`).
- `post_install_script.path` is the script that, if supplied, Fleet runs on hosts after the app installs. Only supported for Microsoft Store apps (`windows`).
- `auto_update_enabled` enables automatic updates for the app (default: `false`). Only supported for iOS, iPadOS, and tvOS App Store (VPP) apps.
- `auto_update_window_start` is the start of the daily maintenance window during which Fleet will apply automatic updates, formatted as `HH:MM` in the host's local time (e.g. `"00:00"`). Required when `auto_update_enabled` is `true`. Must be wrapped in quotes so it is processed as a string.
- `auto_update_window_end` is the end of the daily maintenance window, formatted as `HH:MM` in the host's local time (e.g. `"04:00"`). Required when `auto_update_enabled` is `true`. If the end time is earlier than the start time, the window wraps to the next day (e.g. `"22:00"` to `"02:00"`). Must be wrapped in quotes so it is processed as a string.
- `location` is the name of the organization unit in Apple Business for the VPP token that the Apple App Store app is added from (optional). Only needed if the fleet has more than one VPP token and you want to add the app from a VPP token other than the fleet's first-added VPP token. The VPP token must be assigned to the fleet in [`volume_purchasing_program`](#volume-purchasing-program). Not supported for Android apps.

To add the same App Store app for multiple platforms, specify the `app_store_id` multiple times, along with the `platform` you want. If you don't specify a platform, one app for each available platform will be added (macOS, iOS, iPadOS, and tvOS).

Fleet installs Microsoft Store apps for all users on the Windows host. Only MSIX apps are supported. Apps that use their own installer (MSI or EXE) can't be added.

#### Multiple VPP tokens

If a fleet has more than one VPP token, Fleet uses the first-added VPP token for Apple App Store apps without a `location`. The first-added VPP token is the one that was uploaded to Fleet first, out of the VPP tokens assigned to the fleet (including a VPP token assigned to "All fleets"). If the app isn't available in that VPP token, GitOps fails. Specify `location` to add it from a different VPP token.

Each Apple App Store app can be added to a fleet from only one VPP token per platform. Fleet uses that VPP token to assign licenses.

If an app is already added to the fleet and `location` isn't specified, Fleet keeps the app's current VPP token. This way, adding a new VPP token to a fleet, or removing one, doesn't change the VPP token of apps that are already added. If you specify a `location` that's different from the app's current VPP token, GitOps fails. To move an app to a different VPP token, remove the app from your YAML, run GitOps, and then add the app back with the new `location`.

To keep the first-added VPP token, renew it instead of deleting it and uploading a new one. A VPP token that's deleted and uploaded again counts as the most recently added VPP token.

```yaml
software:
  app_store_apps:
    - app_store_id: "546505307" # Added from the fleet's first-added VPP token
      platform: ios
    - app_store_id: "1091189122" # Added from the second VPP token
      platform: ios
      location: Acme Japan
```

When you update an Android app's configuration via GitOps, the app's settings are applied without reinstalling the app. The install status will show as "Pending" until the configuration is applied.

With the default server configuration, GitOps supports over 200 Google Play Store apps per fleet. If `FLEET_LIVE_QUERY_REST_PERIOD` is set to `30s` or less, GitOps can time out with fewer apps.

#### Example

##### Multiple versions of the same app

You can add more than one version of the same App Store app to a fleet. Each version has its own name, settings, and managed app configuration.

If a host is in scope for more than one version, Fleet will install the one that was added first.

> In GitOps, the first version added is the first one in the app's `versions` list on the initial run that adds the app. Reordering the list on a later run doesn't change the order.
>
> You can preview the order of the versions in the UI. The first version in the list is always a fallback in case a host is in scope for more than one version.

Currently, labels aren't evaluated during the setup experience on iOS and iPadOS hosts. Best practice is to first add the version that applies to the majority of hosts, because the first added will be applied during the setup experience. For example, add your production VPN configuration first, and the test configuration second. Once the host enrolls and labels are evaluated, the second version will be applied to scoped hosts.

`fleets/fleet-name.yml`, or `fleets/unassigned.yml`

```yaml
software:
  app_store_apps:
    - app_store_id: "6443476492"
      platform: ios
      versions:
        - name: Production
          labels_exclude_any:
            - Test
          configuration:
            path: ../lib/software/ios-cloudflare-one-agent-config-production.xml
        - name: Test
          labels_include_any:
            - Test
          configuration:
            path: ../lib/software/ios-cloudflare-one-agent-config-test.xml
    - path: ../lib/software/zoom.app-store-app.yml
```

`lib/software/zoom.app-store-app.yml`

```yaml
- app_store_id: "6443476492"
  platform: ios
  versions:
    - name: Production
      categories:
        - "👬 Communication"
      labels_exclude_any:
        - Test
      configuration:
        path: ios-cloudflare-one-agent-config-production.xml
    - name: Test
      categories:
        - "👬 Communication"
      labels_include_any:
        - Test
      configuration:
        path: ios-cloudflare-one-agent-config-test.xml
```

`lib/software/chatgpt.app-store-app.yml`

```yaml
- app_store_id: "9PLM9XGG6VKS"
  platform: windows
  versions:
    - name: Default version
      self_service: true
      post_install_script:
        path: chatgpt-post-install-script.ps1
```

### fleet_maintained_apps

Fleet-maintained apps support `path:` (single file) and `paths:` (glob pattern) references, so you can define an app once in a separate file and reference it from multiple fleets. See [`path:` vs `paths:`](#path-vs-paths-glob-patterns) for details. Filenames must not contain `*`, `?`, `[`, or `{` when using `path:`.

- `fleet_maintained_apps` is a list of Fleet-maintained apps. Provide the `slug` field to include a Fleet-maintained app on a fleet. To find the `slug`, head to **Software > Add software** and select a Fleet-maintained app, then select **Show details**. You can also see the [list of app slugs on GitHub](https://github.com/fleetdm/fleet/blob/main/ee/maintained-apps/outputs/apps.json).

By default, Fleet-maintained apps will be updated to the latest version published by Fleet when GitOps runs.

The fields below are all optional.

- `self_service` specifies whether end users can install from **Fleet Desktop > Self-service**.
- `pre_install_query.path` is the SQL query Fleet runs before installing the software. Software will be installed only if the [query returns results](https://fleetdm.com/tables).  If a [patch policy](#patch-policy) has `patch_when_closed`, `notify_before_patching`, or `patch_deadline` set to `true`, Fleet manages this query and rejects this field.
- `post_install_script.path` is the script that, if supplied, Fleet will run on hosts after the software installs.
- `icon.path` is a relative path to the PNG icon that will be displayed in Fleet and on **Fleet Desktop > Self-service** instead of the default icon the icon sourced from Apple. It must be a square PNG with dimensions between 120x120 px and 1024x1024 px, and 100 KB or smaller. Custom icons will only override the icon for the software title and fleet where they are added.
- `⁠version` specifies the app version. Available versions are listed in the Fleet UI under **Actions > Versions**. If omitted, Fleet automatically downloads the latest version found in [Fleet's catalog](https://fleetdm.com/software-catalog). The `version` must be wrapped in quotes (e.g. "147.0.1") so that it is processed as a string.
  - To pin to the major version, use a caret (`^`) constraint. You can specify only the major version, without the minor and patch versions. For example, `"⁠^147"` means that Fleet will continuously download the latest version until the app updates to 148.0.
- `display_name` is the package name that will be displayed in the UI. If not set, `name` will be used instead.

If the fields below are omitted, they default to values specified in [the app's metadata on GitHub](https://github.com/fleetdm/fleet/tree/main/ee/maintained-apps/outputs).

- `install_script.path` specifies the command Fleet will run on hosts to install software.
- `uninstall_script.path` is the script Fleet will run on hosts to uninstall software.
- `categories` is an array of categories, see [categories](#self-service-labels-categories-and-setup-experience).

#### Separate file

`fleets/fleet-name.yml`, or `fleets/unassigned.yml`

```yaml
software:
  fleet_maintained_apps:
    - path: ../lib/software/communication-apps.fma.yml
    - paths: "../lib/software/fma/*.yml"
```

A `path:`/`paths:` file can define more than one app, so related apps can be grouped together:

`lib/software/communication-apps.fma.yml`

```yaml
- slug: slack/darwin
  version: "4.47.65"
  self_service: true
  categories:
    - "👬 Communication"
- slug: zoom/darwin
  self_service: true
  categories:
    - "👬 Communication"
```

## org_settings and settings

Currently, managing users is only supported using Fleet's UI or [API](https://fleetdm.com/docs/rest-api/rest-api). Ticket destinations (Jira and Zendesk) for "All fleets" are managed in [`integrations`](#integrations). For specific fleets or "Unassigned" hosts, use the API.

### features

The `features` section of the configuration YAML lets you turn on/off Fleet features.
- `additional_queries` adds extra host details. This information will be updated at the same time as other host details and is returned by the API when host objects are returned (default: empty).
- `enable_host_users` specifies whether or not Fleet collects user data from hosts (default: `true`).
- `enable_software_inventory` specifies whether or not Fleet collects software inventory from hosts (default: `true`).
- `historical_data` controls per-dataset collection of the data that drive the dashboard charts. Each sub-key defaults to `true`:
  - `uptime` — host activity samples that drive the **Hosts active** dashboard chart.
  - `vulnerabilities` — per-host software vulnerability data that drive the **Vulnerability exposure** dashboard chart. _Available in Fleet Premium._ Fleet Free doesn't collect this data, because the chart that reads it requires Fleet Premium.
- `vulnerability_exposure_historical_reporting` lets you define and persist the default filters for the **Vulnerability exposure** dashboard chart (risk registry) when the page loads. These filter display only and don't change which data Fleet collects. A user can still adjust the filters in the UI, but these changes aren't saved. `historical_data.vulnerabilities` must be enabled.
  - `software_filters` is the list of software categories to show. Valid values: `os` (operating system), `browsers` (Google Chrome, Safari, Mozilla Firefox, Brave, and Opera), `office` (Word, Excel, PowerPoint, and Outlook), and `adobe` (Acrobat, Flash, and Shockwave Player) (default: all categories).
  - `cvss_min` / `cvss_max` filters vulnerabilities by severity (CVSS version 3.x base score, range 0 to 10). Omitting a bound leaves that side unfiltered, which isn't the same as setting it to `0` or `10`: vulnerabilities that Fleet has no CVSS score for are shown only when neither bound is set.
  - `epss_min` / `epss_max` filters vulnerabilities by probability of exploit ([EPSS](https://www.first.org/epss/)) score (range 0 to 100).
  - `has_known_exploit`, when `true`, only includes software that has vulnerabilities which have been actively exploited in the wild ([CISA KEV](https://www.cisa.gov/known-exploited-vulnerabilities-catalog)) (default: `false`).
  - `exclude_vulnerabilities` is a list of specific CVEs to exclude.
 
A dataset is collected for a given host only when the sub-key is `true` at both the global level (`org_settings.features.historical_data`) and the host's fleet level (`settings.features.historical_data`). Setting a sub-key to `false` at either level disables collection for the affected hosts. Flipping the global sub-key off disables it for every fleet, regardless of per-fleet settings.

Can be configured for "All fleets" (`org_settings`) and specific fleets (`settings`).

#### Example

```yaml
org_settings:
  features:
    additional_queries:
      time: SELECT * FROM time
      macs: SELECT mac FROM interface_details
    enable_host_users: true
    enable_software_inventory: true
    historical_data:
      uptime: true
      vulnerabilities: false
    vulnerability_exposure_historical_reporting:
      software_filters:
        - os
        - browsers
        - office
        - adobe
      has_known_exploit: true
      cvss_min: 9
      cvss_max: 10
      epss_min: 0
      epss_max: 100
      exclude_vulnerabilities:
        - CVE-2025-50897
        - CVE-2025-76306
```

### fleet_desktop

The `fleet_desktop` section lets you customize the Fleet Desktop experience.
- `transparency_url` directs end users to a custom URL when they select **About Fleet** in the Fleet Desktop dropdown (default: [https://fleetdm.com/transparency](https://fleetdm.com/transparency)).
- `alternative_browser_host` is a custom hostname that my hosts will access Fleet Desktop from.
- `sso_enabled` determines whether to require IdP authentication in addition to the Fleet Desktop token to access the device page.

> `sso_enabled` doesn't enforce SSO while a host (macOS, Windows, or Linux) is completing [setup experience](https://fleetdm.com/guides/setup-experience). To require SSO during setup, use [setup_experience.enable_end_user_authentication](https://fleetdm.com/docs/configuration/yaml-files#setup-experience).

Can only be configured for "All fleets" (`org_settings`).

#### Example

```yaml
org_settings:
  fleet_desktop:
    transparency_url: https://example.org/transparency
    alternative_browser_host: fleet-desktop.example.com
    sso_enabled: false
```

### gitops

The `gitops` section allows configuring [GitOps mode](https://fleetdm.com/learn-more-about/ui-gitops-mode) in the Fleet UI. When GitOps mode is enabled, many UI features become read-only to ensure that configuration changes are made only via GitOps.

- `gitops_mode_enabled` (default: `false`) — _Available in Fleet Premium._ When `true`, Fleet's UI shows GitOps-managed sections as read-only with a tooltip pointing to the repository URL.
- `repository_url` (default: `""`) — the URL of the GitOps repository that manages this Fleet. Must be a valid `http://` or `https://` URL. Required when `gitops_mode_enabled: true`.

Can only be configured for "All fleets" (`org_settings`).

> GitOps mode exceptions for labels, software, and enroll secrets can't be set in YAML. This prevents GitOps from turning off an exception and deleting what you manage in the UI. Configure them in the Fleet UI under **Settings** > **Integrations** > **Change management**. Learn more in the [GitOps mode guide](https://fleetdm.com/guides/gitops-mode).

#### Example

```yaml
org_settings:
  gitops:
    gitops_mode_enabled: true
    repository_url: https://github.com/example/fleet-config
```

### host_expiry_settings

The `host_expiry_settings` section lets you define if and when hosts should be automatically deleted from Fleet if they have not checked in.
- `host_expiry_enabled` (default: `false`)
- `host_expiry_window` if a host has not communicated with Fleet in the specified number of days, it will be removed. Must be > `0` when host expiry is enabled (default: `0`).

Can be configured for "All fleets" (`org_settings`) and specific fleets (`settings`).

`host_expiry_window` does nothing unless `host_expiry_enabled` is `true` in `org_settings` or on the fleet.

Setting `host_expiry_enabled: false` on a fleet tells that fleet to use the `org_settings` value. It doesn't exempt the fleet. To apply host expiry to only some fleets, leave it off in `org_settings` and turn it on for those fleets.

Fleet measures the window from the host's last check-in, not from **Last fetched**. Host expiry skips hosts assigned to Fleet in Apple Business or Windows Autopilot. If hosts aren't expiring as expected, see [Why aren't my hosts being deleted after the host expiry window?](https://fleetdm.com/docs/get-started/faq#why-arent-my-hosts-being-deleted-after-the-host-expiry-window) in the FAQ.

#### Example

```yaml
org_settings:
  host_expiry_settings:
    host_expiry_enabled: true
    host_expiry_window: 10
```

### activity_expiry_settings

The `activity_expiry_settings` section lets you define how to handle activities.
- `activity_expiry_enabled` when enabled, allows automatic cleanup of activities (and associated live query data) older than the specified number of days. Activities linked to a host are preserved until the host is deleted.
- `activity_expiry_window` the number of days to retain activity records, if activity expiry is enabled.
- `preserve_host_activities_on_reenrollment` when enabled, preserves host activities after a wipe and re-enrollment. Supported for company-owned (AB) Apple hosts and Android hosts. **Delete activities > Max activity age** still applies. Fleet still clears software install and script statuses and other host data. Learn more about [what Fleet clears when a host re-enrolls](https://fleetdm.com/guides/delete-and-re-enroll-hosts#preserve-host-activities). (Default: `false` on new Fleet instances. Fleet sets it to `true` when you upgrade an existing instance, so that prior behavior is preserved.)

#### Example

```yaml
org_settings:
  activity_expiry_settings:
    activity_expiry_enabled: true
    activity_expiry_window: 30
    preserve_host_activities_on_reenrollment: true
```

### org_info

- `org_name` is the name of your organization (default: `""`)
- `org_logo_path_dark_mode` is a path to an image file for your organization's logo (default: Fleet logo). Only one of `org_logo_path_dark_mode` or `org_logo_url_dark_mode` may be specified. 
- `org_logo_path_light_mode` is a path to an image file for your organization's logo (default: Fleet logo). Only one of `org_logo_path_light_mode` or `org_logo_url_light_mode` may be specified.
- `org_logo_url_dark_mode` is a public URL of the logo for your organization (default: Fleet logo). Only one of `org_logo_path_dark_mode` or `org_logo_url_dark_mode` may be specified.
- `org_logo_url_light_mode` is a public URL of the logo for your organization that can be used with light backgrounds (default: Fleet logo). Only one of `org_logo_path_light_mode` or `org_logo_url_light_mode` may be specified.
- `contact_url` is a URL or [file URI](https://en.wikipedia.org/wiki/File_URI_scheme) that appears in error messages presented to end users (default: `"https://fleetdm.com/company/contact"`)

Can only be configured for "All fleets" (`org_settings`).

To get the best results for your logos (`org_logo_url_dark_mode`/`org_logo_path_dark_mode` and `org_logo_url_light_mode`/`org_logo_path_light_mode`), use the following sizes:
- For square logos, use a PNG, JPEG/JPG, WebP or SVGs that's 256x256 pixels (px).
- For rectangular logos (wordmark), use a PNG, JPEG/JPG, WebP or SVGs that's 516x256 pixels (px).

#### Example

```yaml
org_settings:
  org_info:
    org_name: Fleet
    org_logo_url_dark_mode: https://example.com/logo.png
    org_logo_url_light_mode: https://example.com/logo-light.png
    contact_url: https://fleetdm.com/company/contact
```

### secrets

The `secrets` section defines the valid secrets that hosts can use to enroll to Fleet. Supply one of these secrets when generating the fleetd agent you'll use to [enroll hosts](https://fleetdm.com/docs/using-fleet/enroll-hosts).

Can be configured for "All fleets" (`org_settings`) and specific fleets (`settings`).

#### Example

```yaml
org_settings:
  secrets:
  - secret: $ENROLL_SECRET
```

### server_settings

- `ai_features_disabled` disables AI features that generate policy descriptions, policy resolutions, and configuration profiles. (default: `false`)
- `ai_sessions_disabled` stops Fleet from collecting AI coding agent sessions from hosts. Sessions already collected are kept until they expire, 30 days after they were last active. Available in Fleet Premium. (default: `false`)
- `enable_analytics` specifies whether or not to enable Fleet's [usage statistics](https://fleetdm.com/docs/using-fleet/usage-statistics). (default: `true`)
- `live_reporting_disabled` disables the ability to run live reports (ad hoc reports executed via the UI or fleetctl). (default: `false`)
- `mcp_disabled` turns off Fleet's built-in [MCP server](https://fleetdm.com/guides/fleet-mcp), so AI tools can't connect to it. (default: `false`) _Available in Fleet Premium._
- `discard_reports_data` disables storing results for all reports and deletes existing stored data. If set to `true`, data is still sent to the configured log destination if `automations_enabled`. (default: `false`)
- `report_cap` sets the maximum number of results to store per report before the report is clipped. If the number of hosts is higher than this cap, Fleet uses the number of hosts instead, so a report that returns one result per host is never clipped. This cap doesn't change the per-host limit: Fleet doesn't store a host's results if the host returns more than 1,000 rows. If increasing this cap, we recommend enabling reports for one query at a time and monitoring your infrastructure. (default: `1000`)
- `server_url` is the base URL of the Fleet instance. If this URL changes and Apple (macOS, iOS, iPadOS, tvOS) hosts already have MDM turned on, the end users will have to turn MDM off and back on to use MDM features. (default: provided during Fleet setup)


Can only be configured for "All fleets" (`org_settings`).

#### Example

```yaml
org_settings:
  server_settings:
    ai_features_disabled: false
    ai_sessions_disabled: false
    enable_analytics: true
    live_reporting_disabled: false
    mcp_disabled: false
    discard_reports_data: false
    server_url: https://instance.fleet.com
```


### sso_settings

The `sso_settings` section lets you define [single sign-on (SSO)](https://fleetdm.com/docs/deploying/configuration#configuring-single-sign-on-sso) settings.

- `enable_sso` (default: `false`)
- `idp_name` is the human-friendly name for the identity provider that will provide single sign-on authentication (default: `""`).
- `idp_image_url` is an optional link to an image such as a logo for the identity provider. (default: `""`).
- `entity_id` is the entity ID: a Uniform Resource Identifier (URI) that you use to identify Fleet when configuring the identity provider. It must exactly match the Entity ID field used in identity provider configuration (default: `""`).
- `metadata` is the metadata (in XML format) provided by the identity provider. (default: `""`)
- `metadata_url` is the URL that references the identity provider metadata. Only one of  `metadata` or `metadata_url` is required (default: `""`).
- `enable_jit_provisioning` specifies whether or not to enable [just-in-time user provisioning](https://fleetdm.com/docs/deploy/single-sign-on-sso#just-in-time-jit-user-provisioning) (default: `false`). _Available in Fleet Premium._
- `enable_sso_idp_login` specifies whether or not to allow single sign-on login initiated by identity provider (default: `false`).
- `sso_server_url` is used if the URL your Fleet users (admins, maintainers, observers) use to login to Fleet via SSO is different than the base URL of your Fleet instance. If not configured, login via SSO will use the base URL of the Fleet instance.

Can only be configured for "All fleets" (`org_settings`).

#### Example

```yaml
org_settings:
  sso_settings:
    enable_sso: true
    idp_name: Okta
    idp_image_url: https://www.okta.com/favicon.ico
    entity_id: https://example.okta.com
    metadata: $SSO_METADATA
    enable_jit_provisioning: true
    enable_sso_idp_login: true
    sso_server_url: https://admin.example.com # Optional, SSO will only work from this URL
```

### integrations

The `integrations` section lets you configure your Google Calendar, Conditional access (enabling/disabling for hosts in "Unassigned"), Jira, Zendesk, and the identity checks applied to the [Request certificate](https://fleetdm.com/docs/rest-api/rest-api#request-certificate) API. After configuration, you can enable [automations](https://fleetdm.com/docs/using-fleet/automations) like calendar event and ticket creation for failing policies. To create tickets for failing policies, set `enable_failing_policies` to `true` on one Jira or Zendesk integration, then set [`webhooks_and_tickets_enabled`](#webhook-or-ticket) to `true` on each policy. Only one of the failing policies webhook, Jira, or Zendesk can be on at a time.

This section also lets you connect Google Workspace to sync identity provider (IdP) host vitals directly from your directory.

Can be configured for "All fleets" (`org_settings`) and specific fleets (`settings`).

#### Example

`default.yml`

```yaml
org_settings:
  integrations:
    conditional_access_enabled: true
    google_calendar:
      - api_key_json: $GOOGLE_CALENDAR_API_KEY_JSON
        domain: fleetdm.com
    google_workspace:
      - api_key_json: $GOOGLE_WORKSPACE_API_KEY_JSON
        domain: fleetdm.com
        impersonated_user_email: admin@example.com
    google_conditional_access:
      customer_id: C01234abc
      admin_email: fleet-admin@example.com
      api_key_json: $GOOGLE_CONDITIONAL_ACCESS_API_KEY_JSON
    jira:
      - url: https://example.atlassian.net
        username: user1
        api_token: $JIRA_API_TOKEN
        project_key: PJ1
    zendesk:
      - url: https://example.zendesk.com
        email: user1@example.com
        api_token: $ZENDESK_API_TOKEN
        group_id: 1234
    certificates_idp_introspection_urls:
      - https://company.okta.com/oauth2/v1/introspect
    certificates_idp_client_ids:
      - 0oa1b2c3d4e5f6g7h8i9
    certificates_disable_host_end_user_binding: false
```

`/fleets/fleet-name.yml`

At the fleet level, there is the additional option to enable conditional access, which blocks third party app sign-ins on hosts failing policies. (Available in Fleet Premium. Must have Okta or Microsoft Entra connected.)

`conditional_access_enabled` only applies to the [Okta](https://fleetdm.com/guides/okta-conditional-access-integration) and [Microsoft Entra](https://fleetdm.com/guides/entra-conditional-access-integration) integrations. Google conditional access (`google_conditional_access`) doesn't use it.

```yaml
integrations:
  conditional_access_enabled: true
```

#### google_calendar

For "All fleets" (`org_settings`):

- `api_key_json` is the contents of the JSON file downloaded when you create your Google Workspace service account API key (default: `""`).
- `domain` is the primary domain used to identify your end user's work calendar (default: `""`).

For specific fleets (`settings`):

- `enable_calendar_events` to enable calendar events for a fleet (default: `false`).
- `webhook_url` is the webhook URL triggered during a user's calendar event (default: `""`).

#### google_workspace

_Available in Fleet Premium._

Connecting Google Workspace populates identity provider (IdP) host vitals directly from your directory. While Google Workspace is configured, SCIM provisioning (Okta, Entra ID, etc.) is ignored; configure one or the other, not both.

- `api_key_json` is the contents of the JSON file downloaded when you create your Google Workspace service account API key. The service account must have domain-wide delegation enabled (default: `""`).
- `domain` is your Google Workspace primary domain (default: `""`).
- `impersonated_user_email` is a Google Workspace admin the service account impersonates via domain-wide delegation (default: `""`).

Can be configured for "All fleets" (`org_settings`).

#### google_conditional_access

_Available in Fleet Premium._

Turning on Google conditional access marks company-owned iOS, iPadOS, and Android hosts as managed in Google, so Google Context-Aware Access can block sign-in from hosts that aren't managed by Fleet. Learn more in the [Conditional access: Google](https://fleetdm.com/guides/google-conditional-access-integration) guide.

- `customer_id` is your Google customer ID (for example, `C01234abc`). Find it in the Google Admin console under **Account > Account settings** (default: `""`).
- `admin_email` is the email of the Google Workspace admin Fleet uses to mark hosts as managed (default: `""`).
- `api_key_json` is the contents of the JSON file downloaded when you create your service account key. The service account must have domain-wide delegation for the `https://www.googleapis.com/auth/cloud-identity.devices` and `https://www.googleapis.com/auth/cloud-identity.devices.readonly` scopes. If you leave it out, Fleet keeps the key that's already uploaded (default: `""`).

Fleet checks the key with Google when it changes, including in a dry run (`fleetctl gitops --dry-run`).

If the connection fails, the run fails with the reason. What later runs with the same settings do depends on the cause:

- **Google refused the key, admin email, or delegation when Fleet checked it:** Each run fails until you fix it.
- **Fleet couldn't reach Google:** Each run fails until Google is reachable.
- **Fleet couldn't reach fleetdm.com, fleetdm.com couldn't reach Google, or fleetdm.com refused your Fleet server URL:** Each run tries again and passes. Check the **Google** card in Fleet. Failing the run instead is [coming soon](https://github.com/fleetdm/fleet/issues/61309).
- **fleetdm.com stopped answering during the connection:** The next run checks once whether it finished. If it didn't, later runs pass but don't try again. Select **Edit** and **Save** on the **Google** card.
- **fleetdm.com refused the connection for another reason, including "Google didn't accept this service account for the customer ID.":** Runs don't try again. Fix the cause, then select **Edit** and **Save** on the **Google** card. Trying again when the server's clock was wrong or the attempt expired is [coming soon](https://github.com/fleetdm/fleet/issues/61309).

To turn off Google conditional access, remove `google_conditional_access`. This deletes the key, so you need to set `api_key_json` to turn it back on. If Fleet can't reach fleetdm.com, the run fails and nothing changes. It doesn't unmark hosts in Google. Learn how to [disable Google conditional access](https://fleetdm.com/guides/google-conditional-access-integration#disable).

Can be configured for "All fleets" (`org_settings`).

#### jira

- `url` is the URL of your Jira (default: `""`)
- `username` is the username of your Jira account (default: `""`).
- `api_token` is the Jira API token (default: `""`). Atlassian API tokens [expire after one year at most](https://support.atlassian.com/atlassian-account/docs/manage-api-tokens-for-your-atlassian-account/), so you'll have to create a new token and update this integration every year.
- `project_key` is the project key location in your Jira project's URL. For example, in "jira.example.com/projects/EXMPL," "EXMPL" is the project key (default: `""`).
- `enable_failing_policies` creates Jira tickets for policies with [`webhooks_and_tickets_enabled`](#webhook-or-ticket) set to `true` (default: `false`).

Can be configured for "All fleets" (`org_settings`). Use API to configure Jira for specific fleets or "Unassigned" hosts.

#### zendesk

- `url` is the URL of your Zendesk (default: `""`)
- `email` is the email address of your Zendesk account (default: `""`).
- `api_token` is the Zendesk API token (default: `""`). Zendesk is [removing API tokens](https://support.zendesk.com/hc/en-us/articles/10840968198042-Announcing-the-removal-of-API-tokens-as-an-authentication-method-for-API-requests). Zendesk accounts created on or after July 28, 2026 can't use API tokens, and no Zendesk account can create a new token after October 27, 2026. Fleet only uses the token when it creates a ticket, and Zendesk turns off tokens that aren't used for 30 days. On April 30, 2027, Zendesk turns off all API tokens and Fleet can no longer create Zendesk tickets. Support for Zendesk OAuth clients is [coming soon](https://github.com/fleetdm/fleet/issues/62253).
- `group_id`is found by selecting **Admin > People > Groups** in Zendesk. Find your group and select it. The group ID will appear in the search field.
- `enable_failing_policies` creates Zendesk tickets for policies with [`webhooks_and_tickets_enabled`](#webhook-or-ticket) set to `true` (default: `false`).

Can be configured for "All fleets" (`org_settings`). Use API to configure Zendesk for specific fleets or "Unassigned" hosts.

#### certificates_idp_introspection_urls, certificates_idp_client_ids, and certificates_disable_host_end_user_binding

These settings control identity verification on the [Request certificate](https://fleetdm.com/docs/rest-api/rest-api#request-certificate) API. Can only be configured for "All fleets" (`org_settings`).

- `certificates_idp_introspection_urls` (Fleet Premium): allowlist of OAuth 2.0 token introspection URLs accepted in `idp_oauth_url`. Entries must be absolute `https` URLs without embedded credentials and are matched exactly. While empty, requests that include IdP credentials are rejected. Once it has entries, `idp_oauth_url`, `idp_token`, and `idp_client_id` are required on every request (default: `[]`).
- `certificates_idp_client_ids` (Fleet Premium): optional allowlist of OAuth client IDs accepted in `idp_client_id`. Requires `certificates_idp_introspection_urls` to have entries (default: `[]`).
- `certificates_disable_host_end_user_binding`: by default, requests authenticated with an HTTP signature must carry a CSR whose email and UPN match the end user Fleet has recorded for the host, and hosts with no recorded end user are rejected. Set to `true` to turn this check off (default: `false`).

Omitting these keys from your YAML resets them to their defaults, which clears both allowlists. To restore the behavior of earlier Fleet versions while you migrate, set the [`server.allow_request_certificate_any_idp`](https://fleetdm.com/docs/configuration/fleet-server-configuration#server-allow-request-certificate-any-idp) server setting.

### certificate_authorities

_Available in Fleet Premium._

This section lets you configure your [certificate authorities (CA)](https://fleetdm.com/guides/connect-end-user-to-wifi-with-certificate) to help your end users connect to Wi-Fi and VPN.

#### Example

`default.yml`

```yaml
org_settings:
  certificate_authorities:
    digicert:
      - name: DIGICERT_WIFI
        url: https://one.digicert.com
        api_token: $DIGICERT_API_TOKEN
        profile_id: 926dbcdd-41c4-4fe5-96c3-b6a7f0da81d8
        certificate_common_name: $FLEET_VAR_HOST_END_USER_IDP_USERNAME_LOCAL_PART@example.com
        certificate_user_principal_names:
          - $FLEET_VAR_HOST_END_USER_IDP_USERNAME
        certificate_seat_id: $FLEET_VAR_HOST_HARDWARE_SERIAL
    ndes_scep_proxy:
      url: https://example.com/certsrv/mscep/mscep.dll
      admin_url: https://example.com/certsrv/mscep_admin/
      username: Administrator@example.com
      password: myPassword
    custom_scep_proxy:
      - name: SCEP_VPN
        url: https://example.com/scep
        challenge: $SCEP_VPN_CHALLENGE
    custom_est_proxy:
      - name: SECTIGO_WIFI
        url: https://example.com/.well-known/est/abc123
        username: $SECTIGO_USERNAME_PASSWORD
        password: $SECTIGO_WIFI_PASSWORD
    hydrant:
    - name: EST_WIFI
      url: https://example.com/est
      username: $EST_PROXY_USERNAME
      password: $EST_PROXY_PASSWORD
    hydrant:
      - name: HYDRANT_WIFI
        url: https://example.hydrantid.com/.well-known/est/abc123
        client_id: $HYDRANT_CLIENT_ID
        client_secret: $HYDRANT_CLIENT_SECRET
    smallstep:
      - name: SMALLSTEP_WIFI
        url: https://example.scep.smallstep.com/p/agents/integration-fleet
        challenge_url: https://example.scep.smallstep.com/xr9f4db7-83f1-48ab-8982-8b6870d4fl85/challenge
        username: $SMALLSTEP_USERNAME
        password: $SMALLSTEP_PASSWORD
    ejbca:
      - name: EJBCA_WIFI
        url: https://ejbca.example.com:8443
        client_p12: $EJBCA_CLIENT_P12
        password: $EJBCA_CLIENT_P12_PASSWORD
        trust_ca_bundle: $EJBCA_TRUST_CA_BUNDLE
        certificate_authority_name: ManagementCA
        certificate_profile_name: ENDUSER
        end_entity_profile_name: WIFI_DEVICES
        certificate_common_name: $FLEET_VAR_HOST_HARDWARE_SERIAL
        username_template: $FLEET_VAR_HOST_HARDWARE_SERIAL
        certificate_user_principal_names:
          - $FLEET_VAR_HOST_END_USER_IDP_USERNAME
```

#### digicert

- `name` is the name of certificate authority that will be used in variables in configuration profiles. Only letters, numbers, and underscores are allowed. Must be unique across all certificate authorities (case-insensitive).
- `url` is the URL to DigiCert One instance (default: `https://one.digicert.com`).
- `api_token` is the token used to authenticate requests to DigiCert.
- `profile_id` is the ID of certificate profile in DigiCert.
- `certificate_common_name` is the certificate's CN. Accepts these Fleet variables: `$FLEET_VAR_HOST_UUID`, `$FLEET_VAR_HOST_HARDWARE_SERIAL`, `$FLEET_VAR_HOST_PLATFORM`, `$FLEET_VAR_HOST_END_USER_IDP_USERNAME`, `$FLEET_VAR_HOST_END_USER_IDP_USERNAME_LOCAL_PART`, `$FLEET_VAR_HOST_END_USER_IDP_FULL_NAME`, `$FLEET_VAR_HOST_END_USER_IDP_GROUPS`, `$FLEET_VAR_HOST_END_USER_IDP_DEPARTMENT`, and `$FLEET_VAR_HOST_END_USER_IDP_EXTERNAL_ID`. Available on Apple hosts only.
- `certificate_user_principal_names` is the certificate's user principal names (UPN) attribute in Subject Alternative Name (SAN). Accepts the same Fleet variables as `certificate_common_name`.
- `certificate_seat_id` is the ID of the DigiCert's seat. Seats are license units in DigiCert. Accepts the same Fleet variables as `certificate_common_name`.

When `certificate_common_name`, `certificate_user_principal_names`, or `certificate_seat_id` is edited, certificates are reissued to every host with a configuration profile that uses this CA, across all fleets. Editing only other fields, like `url` or `api_token`, doesn't reissue certificates. Certificates are also reissued when a host's IdP variable value changes.

Can only be configured for "All fleets" (`org_settings`).

#### ndes_scep_proxy

Used to connect both Microsoft NDES and Okta CAs, since Okta uses NDES under the hood.

- `url` is the URL of the NDES SCEP endpoint (default: `""`).
- `admin_url` is the URL of the NDES admin endpoint (default: `""`).
- `username` is the username of the NDES admin endpoint (default: `""`).
- `password` is the password of the NDES admin endpoint (default: `""`).

Can only be configured for "All fleets" (`org_settings`).

#### custom_scep_proxy

- `name` is the name of certificate authority that will be used in variables in configuration profiles. Only letters, numbers, and underscores are allowed. Must be unique across all certificate authorities (case-insensitive).
- `url` is the URL of the Simple Certificate Enrollment Protocol (SCEP) server.
- `challenge` is the static challenge password used to authenticate requests to SCEP server.

#### custom_est_proxy

- `name` is the name of the certificate authority that will be used in variables in configuration profiles. Only letters, numbers, and underscores are allowed. Must be unique across all certificate authorities (case-insensitive).
- `url` is the EST (Enrollment Over Secure Transport) endpoint's URL.
- `username` is the username used to authenticate with the EST endpoint.
- `password` is the password used to authenticate with the EST endpoint.

#### hydrant

_Available in Fleet Premium._

- `name` is the name of the certificate authority that will be used in variables in configuration profiles. Only letters, numbers, and underscores are allowed. Must be unique across all certificate authorities (case-insensitive).
- `url` is the EST (Enrollment Over Secure Transport) endpoint provided by Hydrant.
- `client_id` is the client ID provided by Hydrant.
- `client_secret` is the client secret provided by Hydrant.

#### smallstep

- `name` is the name of the certificate authority that will be used in variables in configuration profiles. Only letters, numbers, and underscores are allowed. Must be unique across all certificate authorities (case-insensitive).
- `url` is the **SCEP URL** from Smallstep.
- `challenge_url` is the **Webhook URL** from Smallstep.
- `username` is the **Challenge Basic Authentication Username** from Smallstep.
- `password` is the **Challenge Basic Authentication Password** from Smallstep.

#### ejbca

- `name` is the name of certificate authority that will be used in variables in configuration profiles. Only letters, numbers, and underscores are allowed. Must be unique across all certificate authorities (case-insensitive), and can't be `NDES`.
- `url` is the URL of your EJBCA instance (for example, `https://ejbca.example.com:8443`). It must be an `https` URL without a username or password.
- `client_p12` is the base64-encoded PKCS#12 (`.p12`) file with the client certificate and private key that Fleet uses to authenticate to EJBCA with mutual TLS. To get the value, run `base64 -i client.p12`, and store the output in an environment variable.
- `password` is the password of the PKCS#12 file.
- `trust_ca_bundle` is the PEM-encoded CA certificates that sign the HTTPS certificate of your EJBCA instance: the root CA and any intermediate CAs (optional). The order doesn't matter. If it's empty, Fleet trusts public CAs.
- `certificate_authority_name` is the name of the CA in EJBCA that issues the certificates.
- `certificate_profile_name` is the name of the certificate profile in EJBCA.
- `end_entity_profile_name` is the name of the end entity profile in EJBCA.
- `certificate_common_name` is the certificate's CN. Accepts the same Fleet variables as `digicert`. Available on Apple hosts only.
- `username_template` is the username of the end entity that EJBCA creates for each host (optional). Accepts the same Fleet variables as `certificate_common_name`. Defaults to `certificate_common_name`.
- `certificate_user_principal_names` is the certificate's user principal names (UPN) attribute in Subject Alternative Name (SAN) (optional). Only one item is allowed. Accepts the same Fleet variables as `certificate_common_name`.

When GitOps adds or changes an EJBCA CA, Fleet checks the connection to EJBCA, so the client certificate must be valid and EJBCA must know the CA. Fleet doesn't return the client certificate or its password, so `fleetctl generate-gitops` adds placeholders for `client_p12` and `password` that you have to fill in.

When `certificate_authority_name`, `certificate_profile_name`, `end_entity_profile_name`, `certificate_common_name`, `username_template`, or `certificate_user_principal_names` is edited, certificates are reissued to every host with a configuration profile that uses this CA, across all fleets. Editing only other fields, like `url` or `trust_ca_bundle`, doesn't reissue certificates. Certificates are also reissued when a host's IdP variable value changes.

Can only be configured for "All fleets" (`org_settings`).

### microsoft_graph_credentials

_Available in Fleet Premium._

This section lets you connect Fleet to the Microsoft Graph API so that [Windows Autopilot](https://fleetdm.com/guides/windows-mdm-setup#windows-autopilot) devices appear in Fleet as pending hosts before they enroll.

The app registration needs the `DeviceManagementServiceConfig.Read.All` application permission, with admin consent granted for your tenant. Fleet currently supports one credential.

#### Example

`default.yml`

```yaml
org_settings:
  microsoft_graph_credentials:
    - tenant_id: 4e342a0d-ec1a-4353-bdeb-785542e0a8fb
      client_id: 122349c0-9b2c-4d3e-8f10-aabbccddeeff
      client_secret: $MICROSOFT_GRAPH_CLIENT_SECRET
```

- `tenant_id` is the Microsoft Entra tenant ID. Find your **Tenant ID** on [**Microsoft Entra ID** > **Home**](https://entra.microsoft.com/#home).
- `client_id` is the Microsoft Entra application (client) ID. Find your **Application (client) ID** on [**Microsoft Entra ID** > **App registrations**](https://entra.microsoft.com/#view/Microsoft_AAD_RegisteredApps/ApplicationsListBlade) > your MDM application > **Overview**.
- `client_secret` is the client secret for the app registration. Required when you add a credential, and when you change an existing credential's `tenant_id` or `client_id`. Omit it to keep the secret Fleet already stores. Find your **Client secret** on [**Microsoft Entra ID** > **App registrations**](https://entra.microsoft.com/#view/Microsoft_AAD_RegisteredApps/ApplicationsListBlade) > your MDM application > **Certificates & secrets**.

Fleet verifies each credential against Microsoft Graph before saving it, so GitOps fails with an error if the credential is wrong. Re-applying an unchanged credential makes no request to Microsoft and changes nothing in Fleet.

This section is declarative. Removing a credential from the list deletes it, and omitting `microsoft_graph_credentials` entirely deletes any credentials Fleet has stored.

Can only be configured for "All fleets" (`org_settings`).

### webhook_settings

The `webhook_settings` section lets you define webhook settings for failing policy, vulnerability, and host status [automations](https://fleetdm.com/docs/using-fleet/automations).

- `interval` is how often policy webhooks/tickets and host status webhooks are triggered, formatted as number + unit of measurement (e.g. `"90m"`). Can be specified in seconds (`"s"`), minutes (`"m"`), or hours (`"h"`). (Default: `"24h"`)

#### activities_webhook

- `enable_activities_webhook` (default: `false`)
- `destination_url` is the URL to `POST` to when an activity is generated (default: `""`)

Can only be configured for "All fleets" (`org_settings`). To send webhooks for a specific fleet's host activities, see [host_activities_webhook](#host-activities-webhook).

### Example

```yaml
org_settings:
  webhook_settings:
    activities_webhook:
      enable_activities_webhook: true
      destination_url: https://example.org/webhook_handler
```

#### host_activities_webhook

_Available in Fleet Premium._

- `enable_host_activities_webhook` (default: `false`)
- `destination_url` is the URL to `POST` to when an activity linked to one of the fleet's hosts is generated (default: `""`)

Can be configured for specific fleets (`settings`) or "Unassigned" (`settings` in `unassigned.yml`). The webhook payload has the same format as [activities_webhook](#activities-webhook). MDM command results (shown via **Show MDM commands** on the host details page) are not returned via the activities API, and currently don't trigger this webhook. If `webhook_settings` is specified for "Unassigned" hosts and `host_activities_webhook` is omitted, the webhook is turned off.

### Example

```yaml
name: Workstations
settings:
  webhook_settings:
    host_activities_webhook:
      enable_host_activities_webhook: true
      destination_url: https://example.org/webhook_handler
```

#### failing_policies_webhook

> These settings can also be configured per-fleet when nested under `settings`.

- `enable_failing_policies_webhook` (default: `false`)
- `destination_url` is the URL to `POST` to when the condition for the webhook triggers (default: `""`).
- `host_batch_size` is the maximum number of host identifiers to send in one webhook request. A value of `0` means all host identifiers with a failing policy will be sent in a single request.

To choose which policies trigger the webhook, set [`webhooks_and_tickets_enabled`](#webhook-or-ticket) on each policy.

#### Example

```yaml
org_settings:
  webhook_settings:
    failing_policies_webhook:
      enable_failing_policies_webhook: true
      destination_url: https://example.org/webhook_handler
      host_batch_size: 0
```

#### host_status_webhook

- `enable_host_status_webhook` (default: `false`)
- `destination_url` is the URL to `POST` to when the condition for the webhook triggers (default: `""`).
- `days_count` is the number of days that hosts need to be offline to count as part of the percentage (default: `0`).
- `host_percentage` is the percentage of hosts that need to be offline to trigger the webhook. (default: `0`).

Can be configured for "All fleets" (`org_settings`) and specific fleets (`settings`).

#### Example

```yaml
org_settings:
  webhook_settings:
    host_status_webhook:
      enable_host_status_webhook: true
      destination_url: https://example.org/webhook_handler
      days_count: 7
      host_percentage: 25
```

#### vulnerabilities_webhook

- `enable_vulnerabilities_webhook` (default: `false`)
- `destination_url` is the URL to `POST` to when the condition for the webhook triggers (default: `""`).
- `host_batch_size` is the maximum number of host identifiers to send in one webhook request. A value of `0` means all host identifiers with a detected vulnerability will be sent in a single request.

Can only be configured for "All fleets" (`org_settings`).

#### Example

```yaml
org_settings:
  webhook_settings:
    vulnerabilities_webhook:
      enable_vulnerabilities_webhook: true
      destination_url: https://example.org/webhook_handler
      host_batch_size: 0
```

### mdm

#### apple_business

_Available in Fleet Premium._

After [adding an Apple Business (AB) token via the UI](https://fleetdm.com/guides/macos-mdm-setup#apple-business-manager), the `apple_business` section lets you determine which fleet Apple hosts are assigned to in Fleet when they appear in Apple Business.

- `organization_name` is the organization name associated with the Apple Business account.
- `macos_fleet` is the fleet where macOS hosts are automatically added when they appear in Apple Business. If not specified, defaults to "Unassigned".
- `ios_fleet` is the the fleet where iOS hosts are automatically added when they appear in Apple Business. If not specified, defaults to "Unassigned".
- `ipados_fleet` is the fleet where iPadOS hosts are automatically added when they appear in Apple Business. If not specified, defaults to "Unassigned".
- `tvos_fleet` is the fleet where tvOS hosts (Apple TVs) are automatically added when they appear in Apple Business. If not specified, defaults to "Unassigned".
- `byod_fleet` is the fleet where BYOD hosts are automatically added when they are enrolled by an end user. If not specified, defaults to "Unassigned".
- `default` marks the AB token Fleet uses to verify Managed Apple Account sign-in on hosts that aren't in Apple Business. Only one AB token can be the default. If you have one AB token, it's always the default and you can leave this out.

Can only be configured for "All fleets" (`org_settings`).

#### Example

```yaml
org_settings:
  mdm:
    apple_business:
    - organization_name: Fleet Device Management Inc.
      macos_fleet: 💻 Workstations
      ios_fleet: 📱🏢 Company-owned iPhones
      ipados_fleet: 🔳🏢 Company-owned iPads
      tvos_fleet: 📺 Conference room Apple TVs
      byod_fleet: 📱 BYOD iPhones
      default: true
```

#### windows_automatic_enrollment

_Available in Fleet Premium._

The `windows_automatic_enrollment` section lets you control the default fleet that new MDM enrolled Windows hosts get placed in.

- `default_fleet` specifies the name of the fleet that new MDM enrolled Windows hosts will automatically be added to (default: `""`).

#### Example

```yaml
org_settings:
  mdm:
    windows_automatic_enrollment:
      default_fleet: Windows Workstations
```

#### volume_purchasing_program

_Available in Fleet Premium._

After you've uploaded a [Volume Purchasing Program](https://fleetdm.com/guides/macos-mdm-setup#volume-purchasing-program-vpp) (VPP) token, the  `volume_purchasing_program` section lets you configure the fleets in Fleet that have access to that VPP token's App Store apps. Currently, adding a VPP token is only available using Fleet's UI.
- `location` is the name of the organization unit in the Apple Business account. Apple previously called this "location." Fleet will rename it to "organization unit" in the next major version.
- `fleets` is a list of fleet names. If you choose specific fleets, App Store apps in this VPP account will only be available to install on hosts in these fleets. If not specified, App Store apps will not be available to install on any fleet. To apply it to all fleets, use `- All fleets`. A VPP token can't be assigned to `All fleets` and specific fleets at the same time.

A fleet can have more than one VPP token. A VPP token assigned to `All fleets` is available in every fleet, including fleets created later, in addition to any other VPP tokens assigned to those fleets. Learn how Fleet chooses the VPP token for each app in [multiple VPP tokens](#multiple-vpp-tokens).

When you remove a VPP token from a fleet, App Store apps that were added to that fleet from that VPP token are deleted from the fleet.

Can only be configured for "All fleets" (`org_settings`).

#### Example

```yaml
org_settings:
  mdm:
    volume_purchasing_program:
    - location: Fleet Device Management Inc.
      fleets:
      - 💻 Workstations
      - 💻🐣 Workstations (canary)
      - 📱🏢 Company-owned iPhones
      - 🔳🏢 Company-owned iPads
```

#### end_user_authentication

The `end_user_authentication` section lets you define the identity provider (IdP) settings used for [IdP authentication](https://fleetdm.com/guides/setup-experience#end-user-authentication) during Automated Device Enrollment (ADE).

Once the IdP settings are configured, you can use the [`controls.setup_experience.enable_end_user_authentication`](#setup-experience) key to control the end user experience during ADE.

- `idp_name` is the human-friendly name for the identity provider that will provide single sign-on authentication (default: `""`).
- `entity_id` is the entity ID: a Uniform Resource Identifier (URI) that you use to identify Fleet when configuring the identity provider. It must exactly match the Entity ID field used in identity provider configuration (default: `""`).
- `metadata` is the metadata (in XML format) provided by the identity provider. (default: `""`)
- `metadata_url` is the URL that references the identity provider metadata. Only one of  `metadata` or `metadata_url` is required (default: `""`).

Can only be configured for "All fleets" (`org_settings`):

#### Example

```
org_settings:
  mdm:
    end_user_authentication:
      entity_id: https://example.okta.com
      idp_name: Okta
      metadata: $END_USER_SSO_METADATA
      metadata_url: ""
```

##### end_user_license_agreement

You can require an end user to agree to an end user license agreement (EULA) before they can use their new Mac. `end_user_authentication` must be configured, and `controls.enable_end_user_authentication` must be set to `true`.

- `end_user_license_agreement` is the path to the PDF document.

Can only be configured for "All fleets" (`org_settings`).

##### Example

```yaml
org_settings:
  mdm:
    end_user_license_agreement: ./lib/eula.pdf
```

##### windows_eula

You can require an end user to agree to terms and conditions before they can use their new Windows host.

- `windows_eula` is the path to the markdown file.

> Requires Fleet Premium and Windows MDM turned on. Otherwise, GitOps skips this key.
> Removing the key deletes the Windows agreement.

Can only be configured for "All fleets" (`org_settings`).

##### Example

```yaml
org_settings:
  mdm:
    windows_eula: ./lib/windows-terms.md
```

##### apple_server_url

Update this URL if you're self-hosting Fleet and you want your hosts to talk to this URL for MDM features. (If not configured, hosts will use the base URL of the Fleet instance.)

If this URL changes and hosts already have MDM turned on, the end users will have to turn MDM off and back on to use MDM features.

Can only be configured for "All fleets" (`org_settings`).

##### Example

```yaml
org_settings:
  mdm:
    apple_server_url: https://instance.fleet.com
```

#### yara_rules

The `yara_rules` section lets you define [YARA rules](https://virustotal.github.io/yara/) that will be served by Fleet's [authenticated
YARA rule](https://fleetdm.com/guides/remote-yara-rules) functionality.

Can only be configured for "All fleets" (`org_settings`). To target rules to specific fleets, target the reports referencing the rules to the desired fleets.

##### Example

```yaml
org_settings:
  yara_rules:
    - path: ./lib/rule1.yar
    - path: ./lib/rule2.yar
```


#### smtp_settings

If you're self hosting Fleet, the `smtp_settings` section lets you configure an e-mail (SMTP) server. This enables Fleet to send user invite and password reset emails.

If you're using Fleet's managed-cloud offering, an SMTP server is already setup for you.

For possible options, see the parameters for the [smtp_settings object in the API](https://fleetdm.com/docs/rest-api/rest-api#smtp-settings).

If `password` is blank or left out, Fleet keeps the current SMTP password. To delete the password, remove `smtp_settings` from your YAML. This resets all SMTP settings to their defaults.

Can only be configured for "All fleets" (`org_settings`).

##### Example

```yaml
org_settings:
  smtp_settings:
    enable_smtp: true
    sender_address: organization@example.com
    server: localhost
    port: 1025
    authentication_type: none
```

Can only be configured for "All fleets" (`org_settings`).

## Tips

To rename a fleet, change `name` in its YAML file and keep the filename the same. Fleet matches a fleet to its YAML file by filename, so the fleet keeps its hosts and settings. If you change the filename and `name` in the same run, the fleet will be deleted and its hosts will lose their settings because they become "Unassigned". To change both, do it in two separate runs.

Any settings not defined in your YAML files will be reset to the default values or deleted (e.g. software packages).

For the GitOps API token, create a dedicated API-only user with `fleetctl user create --api-only`. These users can modify configurations via GitOps but can’t access the Fleet UI. Assign the GitOps role and set the appropriate global or fleet scope in the UI.

`scripts`, `configuration_profiles`, `labels`, `policies`, and `reports` support both `path` (singular) and `paths` (plural).

- `path` references a single file path.
- `paths` accepts a wildcard ([glob pattern](https://code.visualstudio.com/docs/editor/glob-patterns)) to match multiple files at once (e.g. `../lib/windows/profiles/*.xml`).

Paths are always relative to the file you’re editing. You can't specify both `path` and `paths` on the same entry. Filenames containing `*`, `?`, `[`, or `{` can't be referenced using `path`. If your filenames contain these characters (e.g. a Windows configuration profile named `[AllowSpotlightCollection].xml`), either rename the files, or use `paths` with a wildcard pattern like `*.xml`.

<meta name="title" value="GitOps">
<meta name="description" value="Reference documentation for Fleet's GitOps workflow. See examples and configuration options.">
<meta name="pageOrderInSection" value="1500">
<meta name="keywordsForDocsearch" value="configuration as code, org settings, ci/cd, version control, declarative configuration">
