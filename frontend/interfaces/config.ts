/* Config interface is a flattened version of the fleet/config API response */
import {
  IWebhookHostStatus,
  IWebhookFailingPolicies,
  IWebhookSoftwareVulnerabilities,
  IWebhookActivities,
  IWebhookHostActivities,
} from "interfaces/webhook";

import { IVulnExposureFilterDefaults } from "./charts";
import {
  IGlobalGoogleConditionalAccessIntegration,
  IGlobalIntegrations,
} from "./integration";
import { EndUserLocalAccountType } from "./mdm";

export interface ILicense {
  tier: string;
  device_count: number;
  expiration: string;
  note: string;
  organization: string;
  allow_disable_telemetry: boolean;
}

export interface IEndUserAuthentication {
  entity_id: string;
  idp_name: string;
  issuer_uri: string;
  metadata: string;
  metadata_url: string;
}

export interface IMacOsMigrationSettings {
  enable: boolean;
  mode: "voluntary" | "forced" | "";
  webhook_url: string;
}

interface ICustomSetting {
  path: string;
  labels_include_all?: string[];
  labels_exclude_any?: string[];
}

export interface IAppleDeviceUpdates {
  /** The sentinel `"latest"` enforces the newest version available, with the
   * deadline derived from `deadline_days` instead of a fixed date. */
  minimum_version: string;
  deadline: string;
  /** Only set when `minimum_version` is `"latest"`; null otherwise. */
  deadline_days: number | null;
  update_new_hosts?: boolean;
}

export interface IMdmConfig {
  /** Update this URL if you're self-hosting Fleet and you want your hosts to talk to a different URL for MDM features. (If not configured, hosts will use the base URL of the Fleet instance.) */
  apple_server_url: string;
  /** @deprecated Virtual key: true only when all per-platform disk
  encryption settings (`apple_settings`, `windows_settings`, `linux_settings`)
  are enabled. Read the per-platform fields instead. */
  enable_disk_encryption: boolean;
  /** Host name template applied to "No team" Apple hosts. Mirrors
  `enable_disk_encryption` as a global-scope Controls > OS setting. */
  name_template?: string;
  macos_recovery_lock_password_enabled: boolean;
  /** @deprecated Use `windows_settings.require_bitlocker_pin`. */
  windows_require_bitlocker_pin: boolean;
  /** `enabled_and_configured` only tells us if Apples MDM has been enabled and
  configured correctly. The naming is slightly confusing but at one point we
  only supported apple mdm, so thats why it's name the way it is. */
  enabled_and_configured: boolean;
  /**
   * @deprecated
   * Refer to needsAbmTermsRenewal from AppContext instead of config.apple_business_terms_expired.
   * https://github.com/fleetdm/fleet/pull/21043/files#r1705977965
   */
  apple_business_terms_expired: boolean;
  apple_business_enabled_and_configured: boolean;
  windows_mdm_enabled: boolean;
  enable_turn_on_windows_mdm_manually: boolean;
  windows_mdm_migration_enabled: boolean;
  android_enabled_and_configured: boolean;
  apple_require_hardware_attestation: boolean;
  end_user_authentication: IEndUserAuthentication;
  macos_updates: IAppleDeviceUpdates;
  ios_updates: IAppleDeviceUpdates;
  ipados_updates: IAppleDeviceUpdates;
  tvos_updates: IAppleDeviceUpdates;
  apple_settings: {
    configuration_profiles: null | ICustomSetting[];
    enable_disk_encryption: boolean;
    enable_escrow_disk_encryption_key?: boolean;
  };
  setup_experience: {
    macos_bootstrap_package: string | null;
    enable_end_user_authentication: boolean;
    apple_setup_assistant: string | null;
    apple_enable_release_device_manually: boolean | null;
    macos_enable_bootstrap_package_during_manual_enrollment: boolean;
    macos_enable_bootstrap_package_during_migration: boolean;
    macos_manual_agent_install: boolean | null;
    macos_require_all_software: boolean | null;
    windows_require_all_software: boolean | null;
    lock_end_user_info: boolean | null;
    macos_managed_local_account_enabled?: boolean;
    macos_end_user_local_account_type?: EndUserLocalAccountType;
    windows_managed_local_account_enabled?: boolean;
  };
  windows_settings?: {
    enable_disk_encryption?: boolean;
    require_bitlocker_pin?: boolean;
  };
  linux_settings?: {
    enable_escrow_disk_encryption_key?: boolean;
  };
  macos_migration: IMacOsMigrationSettings;
  windows_updates: {
    deadline_days: number | null;
    grace_period_days: number | null;
  };
  windows_entra_tenant_ids: string[] | null;
  windows_entra_client_ids: string[] | null;
  microsoft_graph_credential_invalid: boolean;
  windows_automatic_enrollment?: IWindowsAutomaticEnrollment | null;
  apple_account_provisioning?: IAppleAccountProvisioning;
  only_allow_apple_business_enrollment: boolean;
  only_allow_android_zero_touch_enrollment: boolean;
  enable_profile_validation: boolean;
}

/** Settings for new user-driven Windows MDM enrollments (Premium only). */
export interface IWindowsAutomaticEnrollment {
  /** Name of the fleet new MDM-enrolled Windows hosts are assigned to; "" means Unassigned. */
  default_fleet: string;
}

// Note: IDeviceGlobalConfig is misnamed on the backend because in some cases it returns team config
// values if the device is assigned to a team, e.g., features.enable_software_inventory reflects the
// team config, if applicable, rather than the global config.
export interface IDeviceGlobalConfig {
  mdm: {
    enabled_and_configured: boolean;
    macos_require_all_software: boolean | null;
    only_allow_apple_business_enrollment: boolean;
  };
  features: Pick<
    IConfigFeatures,
    | "enable_software_inventory"
    | "enable_conditional_access"
    | "enable_conditional_access_bypass"
  >;
}

export interface IFleetDesktopSettings {
  transparency_url: string;
  alternative_browser_host: string;
  sso_enabled: boolean;
}

export interface IConfigFeatures {
  enable_host_users: boolean;
  enable_software_inventory: boolean;
  enable_conditional_access: boolean;
  enable_conditional_access_bypass: boolean;
  historical_data: {
    uptime: boolean;
    vulnerabilities: boolean;
  };
  // GitOps-managed default filter state for the Vulnerability exposure chart.
  // Optional/sparse: absent fields fall back to the chart's built-in defaults.
  vulnerability_exposure_historical_reporting?: IVulnExposureFilterDefaults;
}

export interface IConfigServerSettings {
  server_url: string;
  live_reporting_disabled: boolean;
  enable_analytics: boolean;
  deferred_save_host: boolean;
  discard_reports_data: boolean;
  ai_features_disabled: boolean;
  mcp_disabled: boolean;
  ai_sessions_disabled: boolean;
}

export interface IConfig {
  org_info: {
    org_name: string;
    org_logo_url_dark_mode: string;
    org_logo_url_light_mode: string;
    contact_url: string;
  };
  sandbox_enabled: boolean;
  server_settings: IConfigServerSettings;
  smtp_settings?: {
    enable_smtp: boolean;
    configured?: boolean;
    sender_address: string;
    server: string;
    port?: number;
    authentication_type: string;
    user_name: string;
    password: string;
    enable_ssl_tls: boolean;
    authentication_method: string;
    domain: string;
    verify_ssl_certs: boolean;
    enable_start_tls: boolean;
  };
  sso_settings?: {
    entity_id: string;
    issuer_uri: string;
    idp_image_url: string;
    metadata: string;
    metadata_url: string;
    idp_name: string;
    enable_sso: boolean;
    enable_sso_idp_login: boolean;
    enable_jit_provisioning: boolean;
    enable_jit_role_sync: boolean;
    sso_server_url?: string;
  };
  // configuration details for conditional access. For enabled/disabled status per team, see
  // subfields under `integrations`
  conditional_access?: {
    // Microsoft Entra
    microsoft_entra_tenant_id: string;
    microsoft_entra_connection_configured: boolean;
    // Okta
    okta_idp_id: string;
    okta_assertion_consumer_service_url: string;
    okta_audience_uri: string;
    okta_certificate: string;
    // Bypass setting
    bypass_disabled?: boolean;
    /** Read-only. Settings are in `integrations.google_conditional_access`. */
    google?: IConditionalAccessGoogleStatus;
  };
  host_expiry_settings: {
    host_expiry_enabled: boolean;
    host_expiry_window?: number;
  };
  activity_expiry_settings: {
    activity_expiry_enabled: boolean;
    activity_expiry_window?: number;
    preserve_host_activities_on_reenrollment: boolean;
  };
  features: IConfigFeatures;
  agent_options: unknown; // Can pass empty object
  update_interval: {
    osquery_detail: number;
    osquery_policy: number;
  };
  license: ILicense;
  fleet_desktop: IFleetDesktopSettings;
  vulnerabilities: {
    databases_path: string;
    periodicity: number;
    cpe_database_url: string;
    cve_feed_prefix_url: string;
    current_instance_checks: string;
    disable_data_sync: boolean;
    recent_vulnerability_max_age: number;
  };
  webhook_settings: IWebhookSettings;
  integrations: IGlobalIntegrations;
  logging: ILoggingConfig;
  email?: {
    backend: string;
    config: {
      region: string;
      source_arn: string;
      sender_domain: string;
    };
  };
  mdm: IMdmConfig;
  gitops: IGitOpsModeConfig;
  partnerships?: IFleetPartnerships;
  /** Read-only, sourced from the fleet server configuration. Omitted when
   * nothing in it is enabled. */
  auth?: IAuthSettings;
  /** Read-only, sourced from the fleet server configuration: the integrations whose credentials come from an outbound_identity profile, by binding name (google_workspace, google_conditional_access). Omitted when none is bound. */
  outbound_identity?: Record<string, IOutboundIdentityBinding>;
  max_software_package_size: number;
  staged_upload_available: boolean;
}

export interface IOutboundIdentityBinding {
  managed_in_server_config: boolean;
  profile: string;
  type: string;
  /** Who Fleet acts as, such as a Google service account. Global admins only. */
  principal?: string;
}

interface IFleetPartnerships {
  enable_primo: boolean;
}

interface IAuthSettings {
  mdm_apple_one_time_enroll_secrets?: boolean;
  mdm_windows_one_time_enroll_secrets?: boolean;
  mdm_android_one_time_enroll_secrets?: boolean;
}

export interface IAppleAccountProvisioning {
  oauth_idp_token_url: string;
  oauth_idp_client_id: string;
  oauth_idp_client_secret: string;
}

export interface IWebhookSettings {
  failing_policies_webhook: IWebhookFailingPolicies;
  host_status_webhook: IWebhookHostStatus | null;
  vulnerabilities_webhook: IWebhookSoftwareVulnerabilities;
  activities_webhook: IWebhookActivities;
  host_activities_webhook?: IWebhookHostActivities | null;
}

export type IAutomationsConfig = Pick<
  IConfig,
  "webhook_settings" | "integrations"
>;

export type LogDestination =
  | "filesystem"
  | "firehose"
  | "kinesis"
  | "lambda"
  | "pubsub"
  | "kafka"
  | "nats"
  | "splunk"
  | "stdout"
  | "webhook"
  | "";

export interface ILoggingConfig {
  debug: boolean;
  json: boolean;
  result: {
    plugin: LogDestination;
    config?: {
      status_log_file: string;
      result_log_file: string;
      enable_log_rotation: boolean;
      enable_log_compression: boolean;
      status_url?: string;
      result_url?: string;
    };
  };
  status?: {
    plugin: string;
    config: {
      status_log_file: string;
      result_log_file: string;
      enable_log_rotation: boolean;
      enable_log_compression: boolean;
    };
  };
  audit?: {
    plugin: string;
    config: any;
  };
}

export const CONFIG_DEFAULT_RECENT_VULNERABILITY_MAX_AGE_IN_DAYS = 30;

export interface IUserSettings {
  hidden_host_columns: string[];
}
export interface IGitOpsExceptions {
  labels: boolean;
  software: boolean;
  secrets: boolean;
}

export interface IGitOpsModeConfig {
  gitops_mode_enabled: boolean;
  repository_url: string;
  exceptions: IGitOpsExceptions;
}

export type ConditionalAccessGoogleState =
  | ""
  | "pending"
  | "delegation_failed"
  | "registration_failed"
  | "connected"
  | "deleted";

export interface IConditionalAccessGoogleStatus {
  service_account_key_configured: boolean;
  /** The credential comes from the server configuration (outbound_identity). */
  managed_in_server_config?: boolean;
  /** Empty while the integration is off. */
  state: ConditionalAccessGoogleState;
  error_message: string | null;
}

/** Check if Okta conditional access is configured (all 4 fields must be present) */
export const isOktaConditionalAccessConfigured = (
  config: IConfig | null | undefined
): boolean => {
  const ca = config?.conditional_access;
  return !!(
    ca?.okta_idp_id &&
    ca?.okta_assertion_consumer_service_url &&
    ca?.okta_audience_uri &&
    ca?.okta_certificate
  );
};

/** Check if Microsoft Entra conditional access is configured */
export const isEntraConditionalAccessConfigured = (
  config: IConfig | null | undefined
): boolean => {
  return (
    config?.conditional_access?.microsoft_entra_connection_configured ?? false
  );
};

/** Check if the Google conditional access settings are saved. The connection
 * state is in `conditional_access.google`. Not part of
 * `isConditionalAccessConfigured`: Google doesn't use per-fleet policy
 * automations. */
export const isGoogleConditionalAccessConfigured = (
  config: IConfig | null | undefined
): boolean => {
  return !!config?.integrations?.google_conditional_access?.customer_id;
};

/** `saved` is the connect or edit response, or null after a delete. Spares
 * reading the config back, which a replica that hasn't caught up can answer. */
export const withGoogleConditionalAccess = (
  config: IConfig,
  saved:
    | (IGlobalGoogleConditionalAccessIntegration &
        IConditionalAccessGoogleStatus)
    | null
): IConfig => {
  return {
    ...config,
    integrations: {
      ...config.integrations,
      google_conditional_access: saved && {
        customer_id: saved.customer_id,
        admin_email: saved.admin_email,
      },
    },
    conditional_access: config.conditional_access && {
      ...config.conditional_access,
      google: {
        service_account_key_configured:
          saved?.service_account_key_configured ?? false,
        managed_in_server_config: saved?.managed_in_server_config ?? false,
        state: saved?.state ?? "",
        error_message: saved?.error_message ?? null,
      },
    },
  };
};

/** Check if any conditional access provider is configured (Okta or Entra) */
export const isConditionalAccessConfigured = (
  config: IConfig | null | undefined
): boolean => {
  return (
    isOktaConditionalAccessConfigured(config) ||
    isEntraConditionalAccessConfigured(config)
  );
};
