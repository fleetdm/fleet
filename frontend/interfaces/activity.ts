import { ILabelSoftwareTitle } from "./label";
import { IVppTokenSummary } from "./mdm";
import { IOrgLogoMode } from "./org_logo";
import { Platform } from "./platform";
import { IPolicy } from "./policy";
import { IQuery } from "./query";
import { ISchedulableQueryStats } from "./schedulable_query";
import { SoftwareSource } from "./software";
import { ITeamSummary } from "./team";
import { UserRole } from "./user";

export enum ActivityType {
  CreatedPack = "created_pack",
  DeletedPack = "deleted_pack",
  EditedPack = "edited_pack",
  CreatedPolicy = "created_policy",
  DeletedPolicy = "deleted_policy",
  EditedPolicy = "edited_policy",
  ResetPolicy = "reset_policy",
  CreatedSavedQuery = "created_saved_query",
  DeletedSavedQuery = "deleted_saved_query",
  DeletedMultipleSavedQuery = "deleted_multiple_saved_query",
  EditedSavedQuery = "edited_saved_query",
  CreatedFleet = "created_fleet",
  DeletedFleet = "deleted_fleet",
  LiveQuery = "live_query",
  AppliedSpecPack = "applied_spec_pack", // fleetctl
  AppliedSpecPolicy = "applied_spec_policy", // fleetctl
  AppliedSpecSavedQuery = "applied_spec_saved_query", // fleetctl
  AppliedSpecSoftware = "applied_spec_software", // fleetctl
  AppliedSpecFleet = "applied_spec_fleet", // fleetctl
  EditedAgentOptions = "edited_agent_options",
  UserAddedBySSO = "user_added_by_sso",
  UserLoggedIn = "user_logged_in",
  UserFailedLogin = "user_failed_login",
  UserMFARequested = "user_mfa_requested",
  UserCreated = "created_user",
  UserDeleted = "deleted_user",
  HostDeleted = "deleted_host",
  UserChangedGlobalRole = "changed_user_global_role",
  UserDeletedGlobalRole = "deleted_user_global_role",
  UserChangedFleetRole = "changed_user_fleet_role",
  UserDeletedFleetRole = "deleted_user_fleet_role",
  FleetEnrolled = "fleet_enrolled",
  MdmEnrolled = "mdm_enrolled",
  MdmUnenrolled = "mdm_unenrolled",
  EditedMacosMinVersion = "edited_macos_min_version",
  EditedIosMinVersion = "edited_ios_min_version",
  EditedIpadosMinVersion = "edited_ipados_min_version",
  EditedTvosMinVersion = "edited_tvos_min_version",
  EnabledMacosUpdateNewHosts = "enabled_macos_update_new_hosts",
  DisabledMacosUpdateNewHosts = "disabled_macos_update_new_hosts",
  ReadHostDiskEncryptionKey = "read_host_disk_encryption_key",
  RetrievedHostMyDeviceURL = "retrieved_host_my_device_url",
  ReadHostRecoveryLockPassword = "read_host_recovery_lock_password",
  SetHostRecoveryLockPassword = "set_host_recovery_lock_password",
  SetHostGoogleDeviceId = "set_host_google_device_id",
  DeletedHostGoogleDeviceId = "deleted_host_google_device_id",
  RotatedHostRecoveryLockPassword = "rotated_host_recovery_lock_password",
  RotatedDiskEncryptionKey = "rotated_disk_encryption_key",
  FailedToRotateDiskEncryptionKey = "failed_to_rotate_disk_encryption_key",
  EnabledRecoveryLockPasswords = "enabled_recovery_lock_passwords",
  DisabledRecoveryLockPasswords = "disabled_recovery_lock_passwords",
  /** Note: BE not renamed (yet) from macOS even though activity is also used for iOS and iPadOS */
  CreatedAppleOSProfile = "created_macos_profile",
  /** Note: BE not renamed (yet) from macOS even though activity is also used for iOS and iPadOS */
  DeletedAppleOSProfile = "deleted_macos_profile",
  /** Note: BE not renamed (yet) from macOS even though activity is also used for iOS and iPadOS */
  EditedAppleOSProfile = "edited_macos_profile",
  AddedNdesScepProxy = "added_ndes_scep_proxy",
  DeletedNdesScepProxy = "deleted_ndes_scep_proxy",
  EditedNdesScepProxy = "edited_ndes_scep_proxy",
  AddedDigicert = "added_digicert",
  DeletedDigicert = "deleted_digicert",
  EditedDigicert = "edited_digicert",
  AddedEJBCA = "added_ejbca",
  DeletedEJBCA = "deleted_ejbca",
  EditedEJBCA = "edited_ejbca",
  AddedConditionalAccessMicrosoft = "added_conditional_access_microsoft",
  DeletedConditionalAccessMicrosoft = "deleted_conditional_access_microsoft",
  EditedConditionalAccessMicrosoft = "edited_conditional_access_microsoft",
  AddedCustomScepProxy = "added_custom_scep_proxy",
  DeletedCustomScepProxy = "deleted_custom_scep_proxy",
  EditedCustomScepProxy = "edited_custom_scep_proxy",
  AddedHydrant = "added_hydrant",
  DeletedHydrant = "deleted_hydrant",
  EditedHydrant = "edited_hydrant",
  AddedSmallstep = "added_smallstep",
  DeletedSmallstep = "deleted_smallstep",
  EditedSmallstep = "edited_smallstep",
  AddedCustomESTProxy = "added_custom_est_proxy",
  DeletedCustomESTProxy = "deleted_custom_est_proxy",
  EditedCustomESTProxy = "edited_custom_est_proxy",
  AddedGoogleCAS = "added_google_cas",
  DeletedGoogleCAS = "deleted_google_cas",
  EditedGoogleCAS = "edited_google_cas",
  CreatedWindowsProfile = "created_windows_profile",
  DeletedWindowsProfile = "deleted_windows_profile",
  EditedWindowsProfile = "edited_windows_profile",
  CreatedAndroidProfile = "created_android_profile",
  DeletedAndroidProfile = "deleted_android_profile",
  EditedAndroidProfile = "edited_android_profile",
  EditedAndroidCertificate = "edited_android_certificate",
  ResentCertificate = "resent_certificate",
  // Generated once per platform whose disk encryption settings changed.
  EditedDiskEncryptionSettings = "edited_disk_encryption_settings",
  AddedBootstrapPackage = "added_bootstrap_package",
  DeletedBootstrapPackage = "deleted_bootstrap_package",
  AddedEndUserAgreement = "added_end_user_agreement",
  DeletedEndUserAgreement = "deleted_end_user_agreement",
  ChangedMacOSSetupAssistant = "changed_macos_setup_assistant",
  DeletedMacOSSetupAssistant = "deleted_macos_setup_assistant",
  EnabledMacOSSetupEndUserAuth = "enabled_macos_setup_end_user_auth",
  DisabledMacOSSetupEndUserAuth = "disabled_macos_setup_end_user_auth",
  TransferredHosts = "transferred_hosts",
  EnabledWindowsMdm = "enabled_windows_mdm",
  DisabledWindowsMdm = "disabled_windows_mdm",
  EnabledGitOpsMode = "enabled_gitops_mode",
  DisabledGitOpsMode = "disabled_gitops_mode",
  EnabledSSOFleetDesktop = "enabled_sso_fleet_desktop",
  DisabledSSOFleetDesktop = "disabled_sso_fleet_desktop",
  EnabledGitOpsException = "enabled_gitops_exception",
  DisabledGitOpsException = "disabled_gitops_exception",
  EnabledWindowsMdmMigration = "enabled_windows_mdm_migration",
  DisabledWindowsMdmMigration = "disabled_windows_mdm_migration",
  EditedWindowsEnrollmentDefaultFleet = "edited_windows_enrollment_default_fleet",
  RanScript = "ran_script",
  RanCustomMdmCommand = "ran_custom_mdm_command",
  RanScriptBatch = "ran_script_batch",
  ScheduledScriptBatch = "scheduled_script_batch",
  CanceledScriptBatch = "canceled_script_batch",
  AddedScript = "added_script",
  UpdatedScript = "updated_script",
  DeletedScript = "deleted_script",
  EditedScript = "edited_script",
  EditedWindowsUpdates = "edited_windows_updates",
  LockedHost = "locked_host",
  UnlockedHost = "unlocked_host",
  WipedHost = "wiped_host",
  ResetHost = "reset_host",
  FailedWipe = "failed_wipe",
  FailedReset = "failed_reset",
  CreatedDeclarationProfile = "created_declaration_profile",
  DeletedDeclarationProfile = "deleted_declaration_profile",
  EditedDeclarationProfile = "edited_declaration_profile",
  ResentConfigurationProfile = "resent_configuration_profile",
  ResentConfigurationProfileBatch = "resent_configuration_profile_batch",
  InstalledOptInConfigurationProfile = "installed_opt_in_configuration_profile",
  UninstalledOptInConfigurationProfile = "uninstalled_opt_in_configuration_profile",
  AddedSoftware = "added_software",
  EditedSoftware = "edited_software",
  DeletedSoftware = "deleted_software",
  InstalledSoftware = "installed_software",
  InstalledAllSelfServiceSoftware = "installed_all_self_service_software",
  UninstalledSoftware = "uninstalled_software",
  EnabledVpp = "enabled_vpp",
  DisabledVpp = "disabled_vpp",
  AddedAppStoreApp = "added_app_store_app",
  EditedAppStoreApp = "edited_app_store_app",
  DeletedAppStoreApp = "deleted_app_store_app",
  AddedSelfServiceCategory = "added_self_service_category",
  EditedSelfServiceCategory = "edited_self_service_category",
  DeletedSelfServiceCategory = "deleted_self_service_category",
  InstalledAppStoreApp = "installed_app_store_app",
  UninstalledAppStoreApp = "uninstalled_app_store_app",
  EnabledActivityAutomations = "enabled_activity_automations",
  EditedActivityAutomations = "edited_activity_automations",
  DisabledActivityAutomations = "disabled_activity_automations",
  CanceledRunScript = "canceled_run_script",
  CanceledMdmCommand = "canceled_mdm_command",
  CanceledInstallAppStoreApp = "canceled_install_app_store_app",
  CanceledUninstallAppStoreApp = "canceled_uninstall_app_store_app",
  CanceledInstallSoftware = "canceled_install_software",
  CanceledUninstallSoftware = "canceled_uninstall_software",
  CanceledSetupExperience = "canceled_setup_experience",
  EnabledAndroidMdm = "enabled_android_mdm",
  DisabledAndroidMdm = "disabled_android_mdm",
  EditedAccountProvisioning = "edited_account_provisioning",
  ConfiguredMSEntraConditionalAccess = "added_conditional_access_integration_microsoft",
  EditedMSEntraConditionalAccess = "edited_conditional_access_integration_microsoft",
  DeletedMSEntraConditionalAccess = "deleted_conditional_access_integration_microsoft",
  AddedConditionalAccessGoogle = "added_conditional_access_integration_google",
  EditedConditionalAccessGoogle = "edited_conditional_access_integration_google",
  DeletedConditionalAccessGoogle = "deleted_conditional_access_integration_google",
  AddedConditionalAccessOkta = "added_conditional_access_okta",
  DeletedConditionalAccessOkta = "deleted_conditional_access_okta",
  HostBypassedConditionalAccess = "host_bypassed_conditional_access",
  UpdatedConditionalAccessBypass = "update_conditional_access_bypass",
  // enable/disable above feature for a team
  EnabledConditionalAccessAutomations = "enabled_conditional_access_automations",
  DisabledConditionalAccessAutomations = "disabled_conditional_access_automations",
  EscrowedDiskEncryptionKey = "escrowed_disk_encryption_key",
  CreatedDiskEncryptionPIN = "created_disk_encryption_pin",
  BoundHostToIdpAccount = "bound_host_to_idp_account",
  UnboundHostFromIdpAccount = "unbound_host_from_idp_account",
  RefusedHostIdpAccountChange = "refused_host_idp_account_change",
  CreatedCustomVariable = "created_custom_variable",
  UpdatedCustomVariable = "updated_custom_variable",
  DeletedCustomVariable = "deleted_custom_variable",
  EditedCustomHostVitalValue = "edited_custom_host_vital_value",
  EditedSetupExperienceSoftware = "edited_setup_experience_software",
  CreatedSetupExperienceScript = "created_setup_experience_script",
  DeletedSetupExperienceScript = "deleted_setup_experience_script",
  EditedHostIdpData = "edited_host_idp_data",
  AddedGoogleWorkspaceIntegration = "added_google_workspace_integration",
  EditedGoogleWorkspaceIntegration = "edited_google_workspace_integration",
  DeletedGoogleWorkspaceIntegration = "deleted_google_workspace_integration",
  AddedCertificate = "added_certificate",
  DeletedCertificate = "deleted_certificate",
  InstalledCertificate = "installed_certificate",
  EditedEnrollSecrets = "edited_enroll_secrets",
  AddedMicrosoftEntraTenant = "added_microsoft_entra_tenant",
  DeletedMicrosoftEntraTenant = "deleted_microsoft_entra_tenant",
  AddedMicrosoftEntraClientId = "added_microsoft_entra_client_id",
  DeletedMicrosoftEntraClientId = "deleted_microsoft_entra_client_id",
  AddedMicrosoftGraphCredential = "added_microsoft_graph_credential",
  EditedMicrosoftGraphCredential = "edited_microsoft_graph_credential",
  DeletedMicrosoftGraphCredential = "deleted_microsoft_graph_credential",
  ClearedPasscode = "cleared_passcode",
  EnabledManagedLocalAccount = "enabled_managed_local_account",
  DisabledManagedLocalAccount = "disabled_managed_local_account",
  ViewedManagedLocalAccount = "read_managed_local_account",
  ViewedHostUnlockPin = "viewed_host_unlock_pin",
  CreatedManagedLocalAccount = "created_managed_local_account",
  RotatedManagedLocalAccountPassword = "rotated_managed_local_account_password",
  FailedToRotateManagedLocalAccountPassword = "failed_to_rotate_managed_local_account_password",
  FailedEnrollmentProfileRenewal = "failed_enrollment_profile_renewal",
  CreatedLabel = "created_label",
  EditedLabel = "edited_label",
  DeletedLabel = "deleted_label",
  AddedLabelToHost = "added_label_to_host",
  RemovedLabelFromHost = "removed_label_from_host",
  ChangedOrgLogo = "changed_org_logo",
  DeletedOrgLogo = "deleted_org_logo",
  EnabledHistoricalDataset = "enabled_historical_dataset",
  DisabledHistoricalDataset = "disabled_historical_dataset",
  FailedAutomationWebhook = "failed_automation_webhook",
  FailedAutomationTicket = "failed_automation_ticket",
  FailedAutomationCalendarEvent = "failed_automation_calendar_event",
  FailedAutomationConditionalAccess = "failed_automation_conditional_access",
  RanAutomationWebhook = "ran_automation_webhook",
  RanAutomationTicket = "ran_automation_ticket",
  RanAutomationCalendarEvent = "ran_automation_calendar_event",
  RanAutomationConditionalAccess = "ran_automation_conditional_access",
  CreatedCustomHostVital = "created_custom_host_vital",
  EditedCustomHostVital = "edited_custom_host_vital",
  DeletedCustomHostVital = "deleted_custom_host_vital",
  ReleasedDeviceFromAB = "released_from_ab",
  NotifiedEndUserBeforePatching = "notified_end_user_before_patching",
  EditedPatchDeadlineSettings = "edited_patch_deadline_settings",
  EnabledAppleBusinessOnlyEnrollment = "enabled_apple_business_only_enrollment",
  DisabledAppleBusinessOnlyEnrollment = "disabled_apple_business_only_enrollment",
  EnabledAndroidZeroTouchOnlyEnrollment = "enabled_android_zero_touch_only_enrollment",
  DisabledAndroidZeroTouchOnlyEnrollment = "disabled_android_zero_touch_only_enrollment",
  HostEnrollmentRejected = "host_enrollment_rejected",
  AddedServiceNowIntegration = "added_servicenow_integration",
  EditedServiceNowIntegration = "edited_servicenow_integration",
  DeletedServiceNowIntegration = "deleted_servicenow_integration",
  FailedServiceNowSync = "failed_servicenow_sync",
  ChangedAIProvider = "changed_ai_provider",
  EditedCustomAIProvider = "edited_custom_ai_provider",
}

/** Reasons carried by a `host_enrollment_rejected` activity. */
export type EnrollmentRejectedReason =
  | "one_time_secret_spent"
  | "one_time_secret_identifier_mismatch"
  | "shared_secret_for_mdm_managed_host"
  | "host_identity_cert_required"
  | "end_user_authentication_required"
  | "uuid_of_another_mdm_host";

/** This is a subset of ActivityType that are shown only for the host past activities */
export type IHostPastActivityType =
  | ActivityType.RanScript
  | ActivityType.LockedHost
  | ActivityType.WipedHost
  | ActivityType.ResetHost
  | ActivityType.FailedWipe
  | ActivityType.FailedReset
  | ActivityType.MdmUnenrolled
  | ActivityType.MdmEnrolled
  | ActivityType.ReadHostDiskEncryptionKey
  | ActivityType.RetrievedHostMyDeviceURL
  | ActivityType.ReadHostRecoveryLockPassword
  | ActivityType.SetHostRecoveryLockPassword
  | ActivityType.SetHostGoogleDeviceId
  | ActivityType.DeletedHostGoogleDeviceId
  | ActivityType.RotatedHostRecoveryLockPassword
  | ActivityType.RotatedDiskEncryptionKey
  | ActivityType.FailedToRotateDiskEncryptionKey
  | ActivityType.UnlockedHost
  | ActivityType.InstalledSoftware
  | ActivityType.InstalledAllSelfServiceSoftware
  | ActivityType.UninstalledSoftware
  | ActivityType.InstalledAppStoreApp
  | ActivityType.UninstalledAppStoreApp
  | ActivityType.CanceledRunScript
  | ActivityType.CanceledMdmCommand
  | ActivityType.CanceledInstallAppStoreApp
  | ActivityType.CanceledUninstallAppStoreApp
  | ActivityType.CanceledInstallSoftware
  | ActivityType.CanceledUninstallSoftware
  | ActivityType.CanceledSetupExperience
  | ActivityType.InstalledCertificate
  | ActivityType.ResentCertificate
  | ActivityType.ClearedPasscode
  | ActivityType.ViewedManagedLocalAccount
  | ActivityType.ViewedHostUnlockPin
  | ActivityType.CreatedManagedLocalAccount
  | ActivityType.CreatedDiskEncryptionPIN
  | ActivityType.RotatedManagedLocalAccountPassword
  | ActivityType.FailedToRotateManagedLocalAccountPassword
  | ActivityType.FailedEnrollmentProfileRenewal
  | ActivityType.RanCustomMdmCommand
  | ActivityType.EditedCustomHostVitalValue
  | ActivityType.RanAutomationWebhook
  | ActivityType.RanAutomationTicket
  | ActivityType.RanAutomationCalendarEvent
  | ActivityType.RanAutomationConditionalAccess
  | ActivityType.FailedAutomationWebhook
  | ActivityType.FailedAutomationTicket
  | ActivityType.FailedAutomationCalendarEvent
  | ActivityType.FailedAutomationConditionalAccess
  | ActivityType.NotifiedEndUserBeforePatching
  | ActivityType.ReleasedDeviceFromAB
  | ActivityType.ResentConfigurationProfile
  | ActivityType.InstalledOptInConfigurationProfile
  | ActivityType.UninstalledOptInConfigurationProfile
  | ActivityType.ResetPolicy
  | ActivityType.HostEnrollmentRejected
  | ActivityType.AddedLabelToHost
  | ActivityType.RemovedLabelFromHost;

/** This is a subset of ActivityType that are shown only for the host upcoming activities */
export type IHostUpcomingActivityType =
  | ActivityType.RanScript
  | ActivityType.InstalledSoftware
  | ActivityType.UninstalledSoftware
  | ActivityType.InstalledAppStoreApp
  | ActivityType.UninstalledAppStoreApp
  | ActivityType.LockedHost
  | ActivityType.UnlockedHost;

export interface IActivity {
  created_at: string;
  id: number | string;
  actor_full_name: string;
  actor_id: number;
  actor_gravatar: string;
  actor_email?: string;
  actor_api_only: boolean;
  type: ActivityType;
  fleet_initiated: boolean;
  details?: IActivityDetails;
}

export type IHostPastActivity = Omit<IActivity, "type" | "details"> & {
  type: IHostPastActivityType;
  details: IActivityDetails;
};

export type IHostUpcomingActivity = Omit<
  IActivity,
  "id" | "type" | "details"
> & {
  uuid: string;
  type: IHostUpcomingActivityType;
  details: IActivityDetails;
};

/** `details.status` values on a `notified_end_user_before_patching` activity.
 * Distinct from the automation-runs wrapper's `"error" | "success"` union. */
export type INotifyActivityStatus = "success" | "failed";

/** One app's identity on a notify-before-patching activity. `display_name` is
 * only set when an admin picked a per-team override. */
export interface INotifySoftwareTitle {
  title: string;
  display_name?: string;
  title_id?: number;
}

export interface IActivityDetails {
  /** Useful for passing this data into an activity details modal */
  created_at?: string;
  /** Snapshot of the VPP token on App Store app activities. Null for Google Play apps. */
  vpp_token?: Omit<IVppTokenSummary, "org_name"> | null;
  app_store_id?: number;
  bootstrap_package_name?: string;
  batch_execution_id?: string;
  command_uuid?: string;
  /** The raw MDM request type of a canceled command, e.g. "DeviceLock" */
  command_type?: string;
  host_uuid?: string;
  deadline_days?: number;
  deadline?: string;
  email?: string;
  enrollment_id?: string | null; // unique identifier for MDM BYOD enrollments; null for other enrollments
  /** Which fleetd component attempted to enroll: "orbit" or "osquery". */
  enrollment_plane?: string;
  global?: boolean;
  grace_period_days?: number;
  host_display_name?: string;
  host_display_names?: string[];
  host_expiry_window?: number;
  host_id?: number;
  host_ids?: number[];
  host_count?: number;
  canceled_count?: number;
  host_platform?: string;
  host_serial?: string;
  install_at?: string;
  install_uuid?: string;
  installed_from_dep?: boolean;
  labels_exclude_any?: ILabelSoftwareTitle[];
  labels_include_any?: ILabelSoftwareTitle[];
  location?: string; // name of organization unit associated with VPP token
  mdm_platform?: "microsoft" | "apple" | "android" | "ios" | "ipados";
  minimum_version?: string;
  mode?: IOrgLogoMode;
  name?: string;
  pack_id?: number;
  pack_name?: string;
  /** One notification may cover several patch policies and appear in each of their runs tables. */
  patch_notification_uuid?: string;
  platform?: Platform; // OS platform
  policy_id?: number;
  policy_ids?: number[];
  policy_name?: string;
  pre_install_query_output?: string;
  profile_identifier?: string;
  profile_name?: string;
  /** The AI provider of a changed_ai_provider or edited_custom_ai_provider activity: "fleet", "anthropic", or "openai". */
  provider?: string;
  profile_uuid?: string;
  public_ip?: string;
  report_id?: number;
  report_ids?: number[];
  report_name?: string;
  reason?: EnrollmentRejectedReason | string;
  query?: string;
  request_type?: string;
  role?: UserRole;
  script_execution_id?: string;
  /** Notification script exit code on notify-before-patching activities; keys
   *  into COPY_BY_EXIT_CODE for the failure reason shown in the details column. */
  exit_code?: number;
  script_name?: string;
  self_service?: boolean;
  self_service_category_id?: number | null;
  self_service_category_name?: string | null;
  /** Set on any app-open skip (patch-when-closed, notify-before-patching, or
   * deadline); `status` is then `failed_install`. */
  skipped_install?: boolean;
  /** The three skip variants are mutually exclusive. All undefined on legacy
   * skip rows (pre-4.93 for patch_when_closed; pre-4.94 for the other two). */
  patch_when_closed?: boolean;
  notify_before_patching?: boolean;
  patch_deadline?: boolean;
  software_package?: string;
  software_title_id?: number;
  software_title?: string;
  /** Admin version label (e.g. "Production") on iOS/iPadOS/Android App Store app activities. */
  version_name?: string;
  /** Managed app configuration on App Store app activities. XML for iOS/iPadOS, JSON for Android. */
  configuration?: string | Record<string, unknown>;
  /** Titles covered by a single notify-before-patching notification. Legacy
   * shape; new activities also set `softwares` with per-title display names. */
  software_titles?: string[];
  /** Rich form of `software_titles` with per-team display name overrides. The
   * renderer prefers this when present and falls back to `software_titles`. */
  software?: INotifySoftwareTitle[];
  software_titles_count?: number;
  /** Custom name set per team by admin */
  software_display_name?: string;
  source?: SoftwareSource;
  specs?: IQuery[] | IPolicy[];
  stats?: ISchedulableQueryStats;
  status?: string;
  targets_count?: number;
  fleets?: ITeamSummary[];
  /** Seconds before the patch install (drives "1 hour" vs "5 minutes" copy). */
  time_before?: number;
  triggered_by?: string;
  from_setup_experience?: boolean;
  from_auto_update?: boolean;
  /**
   * Set on a failed install activity (`installed_app_store_app` /
   * `installed_software`) when Fleet failed the install before reaching the
   * device — currently, the managed app configuration references a Fleet
   * variable that can't be resolved for this host. Empty for device-reported
   * failures, which surface their reason through the MDM command error chain.
   */
  failure_reason?: string;
  user_email?: string;
  user_id?: number;
  jit?: boolean;
  webhook_url?: string;
  // Policy automation outcomes (failed_automation_*/ran_automation_* activities).
  status_code?: number;
  error_response?: string;
  /** Ticket integration that produced a ticket policy automation activity. */
  type?: "jira" | "zendesk";
  ticket_key?: string;
  ticket_id?: number;
  custom_variable_name?: string;
  custom_host_vital_id?: number;
  custom_host_vital_name?: string;
  domain?: string;
  host_idp_username?: string;
  google_device_id?: string;
  google_email?: string;
  idp_full_name?: string;
  idp_email?: string;
  replaced_idp_email?: string;
  existing_idp_email?: string;
  tenant_id?: string;
  url?: string;
  client_id?: string;
  certificate_name?: string;
  certificate_template_id?: number;
  detail?: string;
  error?: string;
  exception?: string;
  label_id?: number;
  label_name?: string;
  fleet_id?: number | null;
  fleet_name?: string | null;
  dataset?: string;
  /** `edited_patch_deadline_settings` payload — weekday names (lowercase) and
   * HH:MM 24-hour time in the host's local timezone. */
  days?: string[];
  time?: string;
  enable_ios_ipados?: boolean;
  require_additional_checks?: boolean;
}

/**
 * IActivityDetails plus the activity-envelope actor fields the
 * install-details modal needs to render the actor-driven failure copy
 * ("Fleet failed to install…" vs "<Admin> failed to install…"). Used by
 * activity-feed entry points that stash a clicked activity into modal state.
 */
export type IActivityDetailsWithActor = IActivityDetails & {
  actor_full_name?: string;
  fleet_initiated?: boolean;
  activity_created_at?: string;
};

// maps activity types to their corresponding label to use when filtering activites via the dropdown
export const ACTIVITY_TYPE_TO_FILTER_LABEL: Record<ActivityType, string> = {
  added_app_store_app: "Added App Store app", // Includes VPP and Android Playstore apps
  added_bootstrap_package: "Added bootstrap package",
  added_conditional_access_microsoft: "Added conditional access: Microsoft",
  added_custom_scep_proxy: "Added certificate authority (CA): custom SCEP",
  added_digicert: "Added certificate authority (CA): DigiCert",
  added_ejbca: "Added certificate authority (CA): EJBCA",
  added_end_user_agreement: "Added end user agreement (EULA)",
  added_microsoft_entra_tenant: "Added Microsoft Entra tenant",
  added_microsoft_entra_client_id: "Added Microsoft Entra client ID",
  added_microsoft_graph_credential: "Added Microsoft Graph credential",
  added_ndes_scep_proxy: "Added certificate authority (CA): NDES",
  added_script: "Added script",
  added_self_service_category: "Added self-service category",
  added_software: "Added software",
  applied_spec_fleet: "GitOps: edited fleets",
  applied_spec_pack: "GitOps: edited packs",
  applied_spec_policy: "GitOps: edited policies",
  applied_spec_saved_query: "GitOps: edited reports",
  applied_spec_software: "GitOps: edited software",
  canceled_install_app_store_app:
    "Canceled activity: install App Store (VPP) app",
  canceled_uninstall_app_store_app:
    "Canceled activity: uninstall App Store app",
  canceled_install_software: "Canceled activity: install software",
  canceled_run_script: "Canceled activity: run script",
  canceled_mdm_command: "Canceled activity: MDM command",
  canceled_uninstall_software: "Canceled activity: uninstall software",
  canceled_setup_experience: "Canceled setup experience",
  changed_macos_setup_assistant: "Edited macOS automatic enrollment profile",
  changed_org_logo: "Updated organization logo",
  changed_user_fleet_role: "Edited user's role: fleet",
  changed_user_global_role: "Edited user's role: global",
  created_declaration_profile: "Added declaration (DDM) profile",
  created_fleet: "Added fleet",
  created_macos_profile: "Added configuration profile: Apple",
  created_pack: "Created pack",
  created_policy: "Created policy",
  created_saved_query: "Added report",
  created_user: "Added user",
  created_windows_profile: "Added configuration profile: Windows",
  deleted_app_store_app: "Deleted App Store app", // Includes VPP and Android Playstore apps
  deleted_bootstrap_package: "Deleted bootstrap package",
  deleted_conditional_access_microsoft: "Deleted conditional access: Microsoft",
  deleted_custom_scep_proxy: "Deleted certificate authority (CA): custom SCEP",
  deleted_declaration_profile: "Deleted declaration (DDM) profile",
  deleted_digicert: "Deleted certificate authority (CA): DigiCert",
  deleted_ejbca: "Deleted certificate authority (CA): EJBCA",
  deleted_end_user_agreement: "Deleted end user agreement (EULA)",
  deleted_fleet: "Deleted fleet",
  deleted_macos_profile: "Deleted configuration profile: Apple",
  deleted_macos_setup_assistant: "Deleted macOS automatic enrollment profile",
  deleted_microsoft_entra_tenant: "Deleted Microsoft Entra tenant",
  deleted_microsoft_entra_client_id: "Deleted Microsoft Entra client ID",
  deleted_microsoft_graph_credential: "Deleted Microsoft Graph credential",
  deleted_multiple_saved_query: "Bulk deleted reports",
  deleted_ndes_scep_proxy: "Deleted certificate authority (CA): NDES",
  deleted_org_logo: "Deleted organization logo",
  deleted_pack: "Deleted pack",
  deleted_policy: "Deleted policy",
  deleted_saved_query: "Deleted report",
  deleted_script: "Deleted script",
  deleted_self_service_category: "Deleted self-service category",
  deleted_software: "Deleted software",
  deleted_user: "Deleted user",
  deleted_user_fleet_role: "Deleted user's role: fleet",
  deleted_user_global_role: "Deleted user's role: global",
  deleted_windows_profile: "Deleted configuration profile: Windows",
  disabled_activity_automations: "Disabled activity automations",
  disabled_android_mdm: "Turned off Android MDM",
  disabled_conditional_access_automations:
    "Disabled conditional access automations",
  disabled_gitops_exception: "Disabled GitOps exception",
  disabled_gitops_mode: "Disabled GitOps mode",
  disabled_macos_setup_end_user_auth:
    "Turned off end user authentication (setup experience)",
  disabled_macos_update_new_hosts: "Disabled OS updates for new macOS hosts",
  disabled_sso_fleet_desktop: "Disabled single sign-on (SSO) for Fleet Desktop",
  disabled_vpp: "Disabled Volume Purchasing Program (VPP)",
  disabled_windows_mdm: "Turned off Windows MDM",
  disabled_windows_mdm_migration: "Turned off Windows MDM migration",
  edited_activity_automations: "Edited activity automations",
  edited_agent_options: "Edited agent options",
  edited_app_store_app: "Edited App Store app", // Includes VPP and Android Playstore apps
  edited_conditional_access_microsoft: "Edited conditional access: Microsoft",
  edited_custom_scep_proxy: "Edited certificate authority (CA): custom SCEP",
  edited_declaration_profile: "Edited declaration (DDM) profiles",
  edited_digicert: "Edited certificate authority (CA): DigiCert",
  edited_disk_encryption_settings: "Edited disk encryption settings",
  edited_ejbca: "Edited certificate authority (CA): EJBCA",
  edited_ios_min_version: "OS updates: edited iOS",
  edited_ipados_min_version: "OS updates: edited iPadOS",
  edited_macos_min_version: "OS updates: edited macOS",
  edited_tvos_min_version: "OS updates: edited tvOS",
  edited_macos_profile: "Edited configuration profiles: Apple",
  edited_microsoft_graph_credential: "Edited Microsoft Graph credential",
  edited_ndes_scep_proxy: "Edited certificate authority (CA): NDES",
  edited_pack: "Edited pack",
  edited_policy: "Edited policy",
  edited_saved_query: "Edited report",
  edited_script: "Edited script",
  edited_self_service_category: "Edited self-service category",
  edited_software: "Edited software",
  edited_windows_enrollment_default_fleet:
    "Edited enrollment default fleet: Windows",
  edited_windows_profile: "Edited configuration profiles: Windows",
  edited_windows_updates: "OS updates: edited Windows",
  enabled_activity_automations: "Enabled activity automations",
  enabled_android_mdm: "Turned on Android MDM",
  enabled_conditional_access_automations:
    "Enabled conditional access automations",
  enabled_gitops_exception: "Enabled GitOps exception",
  enabled_gitops_mode: "Enabled GitOps mode",
  enabled_macos_setup_end_user_auth:
    "Turned on end user authentication (setup experience)",
  enabled_macos_update_new_hosts: "Enabled OS updates for new macOS hosts",
  enabled_sso_fleet_desktop: "Enabled single sign-on (SSO) for Fleet Desktop",
  enabled_vpp: "Enabled Volume Purchasing Program (VPP)",
  enabled_windows_mdm: "Turned on Windows MDM",
  enabled_windows_mdm_migration: "Turned on Windows MDM migration",
  fleet_enrolled: "Host enrolled",
  installed_app_store_app: "Installed App Store app",
  installed_software: "Install software",
  installed_all_self_service_software: "Installed all self-service software",
  installed_opt_in_configuration_profile:
    "Installed opt-in configuration profile",
  live_query: "Ran live report",
  locked_host: "Locked host",
  mdm_enrolled: "MDM turned on",
  mdm_unenrolled: "MDM turned off",
  ran_custom_mdm_command: "Ran custom MDM command",
  ran_script: "Ran script",
  ran_script_batch: "Bulk ran script",
  scheduled_script_batch: "Scheduled script batch",
  canceled_script_batch: "Canceled script batch",
  read_host_disk_encryption_key: "Viewed disk encryption key",
  retrieved_host_my_device_url: "Retrieved My device URL",
  read_host_recovery_lock_password: "Viewed Recovery Lock password",
  set_host_recovery_lock_password: "Set Recovery Lock password",
  set_host_google_device_id: "Marked as company-owned in Google",
  deleted_host_google_device_id: "Unmarked as company-owned in Google",
  rotated_host_recovery_lock_password:
    "Triggered Recovery Lock password rotation",
  enabled_recovery_lock_passwords: "Turned on Recovery Lock passwords",
  disabled_recovery_lock_passwords: "Turned off Recovery Lock passwords",
  resent_configuration_profile: "Resent configuration profile",
  resent_configuration_profile_batch: "Bulk resent configuration profile",
  reset_policy: "Reset policy",
  transferred_hosts: "Transferred hosts",
  uninstalled_software: "Uninstall software",
  uninstalled_app_store_app: "Uninstalled App Store app",
  uninstalled_opt_in_configuration_profile:
    "Uninstalled opt-in configuration profile",
  unlocked_host: "Unlocked host",
  updated_script: "Updated script",
  user_added_by_sso: "Added user via JIT",
  user_failed_login: "User login: failed",
  user_logged_in: "User login: success",
  user_mfa_requested: "User login: MFA email sent",
  wiped_host: "Wiped host",
  reset_host: "Reset host",
  failed_wipe: "Failed wipe",
  failed_reset: "Failed reset",
  edited_account_provisioning: "Edited account provisioning",
  added_conditional_access_integration_microsoft:
    "Added conditional access integration: Microsoft",
  [ActivityType.EditedMSEntraConditionalAccess]:
    "Edited conditional access integration: Microsoft",
  deleted_conditional_access_integration_microsoft:
    "Deleted conditional access integration: Microsoft",
  [ActivityType.AddedConditionalAccessGoogle]:
    "Added conditional access integration: Google",
  [ActivityType.EditedConditionalAccessGoogle]:
    "Edited conditional access integration: Google",
  [ActivityType.DeletedConditionalAccessGoogle]:
    "Deleted conditional access integration: Google",
  escrowed_disk_encryption_key: "Escrowed disk encryption key",
  [ActivityType.RotatedDiskEncryptionKey]:
    "Triggered disk encryption key rotation",
  [ActivityType.FailedToRotateDiskEncryptionKey]:
    "Failed to rotate disk encryption key",
  [ActivityType.CreatedDiskEncryptionPIN]: "Created disk encryption PIN",
  bound_host_to_idp_account: "Bound host to IdP account",
  unbound_host_from_idp_account: "Unbound host from IdP account",
  refused_host_idp_account_change: "Refused host IdP account change",
  created_custom_variable: "Created custom variable",
  updated_custom_variable: "Updated custom variable",
  deleted_custom_variable: "Deleted custom variable",
  [ActivityType.EditedCustomHostVitalValue]: "Edited custom host vital value",
  [ActivityType.HostDeleted]: "Host deleted",
  [ActivityType.AddedHydrant]: "Added certificate authority (CA): Hydrant",
  [ActivityType.DeletedHydrant]: "Deleted certificate authority (CA): Hydrant",
  [ActivityType.EditedHydrant]: "Edited certificate authority (CA): Hydrant",
  [ActivityType.AddedSmallstep]: "Added certificate authority (CA): Smallstep",
  [ActivityType.DeletedSmallstep]:
    "Deleted certificate authority (CA): Smallstep",
  [ActivityType.EditedSmallstep]:
    "Edited certificate authority (CA): Smallstep",
  [ActivityType.AddedCustomESTProxy]:
    "Added certificate authority (CA): custom EST",
  [ActivityType.DeletedCustomESTProxy]:
    "Deleted certificate authority (CA): custom EST",
  [ActivityType.EditedCustomESTProxy]:
    "Edited certificate authority (CA): custom EST",
  [ActivityType.AddedGoogleCAS]: "Added certificate authority (CA): Google CAS",
  [ActivityType.DeletedGoogleCAS]:
    "Deleted certificate authority (CA): Google CAS",
  [ActivityType.EditedGoogleCAS]:
    "Edited certificate authority (CA): Google CAS",
  [ActivityType.CreatedAndroidProfile]: "Added configuration profile: Android",
  [ActivityType.DeletedAndroidProfile]:
    "Deleted configuration profile: Android",
  [ActivityType.EditedAndroidProfile]:
    "GitOps: edited configuration profiles: Android",
  [ActivityType.EditedAndroidCertificate]:
    "GitOps: edited certificate templates: Android",
  [ActivityType.ResentCertificate]: "Resent certificate",
  [ActivityType.AddedConditionalAccessOkta]: "Added conditional access: Okta",
  [ActivityType.HostBypassedConditionalAccess]:
    "Host bypassed conditional access",
  [ActivityType.UpdatedConditionalAccessBypass]:
    "Updated conditional access experience",
  [ActivityType.DeletedConditionalAccessOkta]:
    "Deleted conditional access: Okta",
  [ActivityType.EditedSetupExperienceSoftware]:
    "Edited setup experience software",
  [ActivityType.CreatedSetupExperienceScript]: "Added setup experience script",
  [ActivityType.DeletedSetupExperienceScript]:
    "Deleted setup experience script",
  [ActivityType.EditedHostIdpData]: "Edited host identity provider (IdP) data",
  [ActivityType.AddedGoogleWorkspaceIntegration]:
    "Added Google Workspace integration",
  [ActivityType.EditedGoogleWorkspaceIntegration]:
    "Edited Google Workspace integration",
  [ActivityType.DeletedGoogleWorkspaceIntegration]:
    "Deleted Google Workspace integration",
  [ActivityType.AddedCertificate]: "Added certificate",
  [ActivityType.DeletedCertificate]: "Deleted certificate",
  [ActivityType.InstalledCertificate]: "Installed certificate",
  [ActivityType.EditedEnrollSecrets]: "Edited enroll secrets",
  [ActivityType.ClearedPasscode]: "Cleared passcode",
  [ActivityType.EnabledManagedLocalAccount]: "Turned on managed local account",
  [ActivityType.DisabledManagedLocalAccount]:
    "Turned off managed local account",
  [ActivityType.ViewedManagedLocalAccount]: "Viewed managed account",
  [ActivityType.ViewedHostUnlockPin]: "Viewed unlock PIN",
  [ActivityType.CreatedManagedLocalAccount]: "Created managed account",
  [ActivityType.RotatedManagedLocalAccountPassword]:
    "Triggered managed local account password rotation",
  [ActivityType.FailedToRotateManagedLocalAccountPassword]:
    "Failed to rotate managed local account password",
  [ActivityType.FailedEnrollmentProfileRenewal]:
    "Enrollment profile renewal failed",
  [ActivityType.CreatedLabel]: "Created label",
  [ActivityType.EditedLabel]: "Edited label",
  [ActivityType.DeletedLabel]: "Deleted label",
  [ActivityType.AddedLabelToHost]: "Added label to host",
  [ActivityType.RemovedLabelFromHost]: "Removed label from host",
  [ActivityType.EnabledHistoricalDataset]: "Enabled chart data collection",
  [ActivityType.DisabledHistoricalDataset]: "Disabled chart data collection",
  [ActivityType.FailedAutomationWebhook]: "Failed policy automation: webhook",
  [ActivityType.FailedAutomationTicket]: "Failed policy automation: ticket",
  [ActivityType.FailedAutomationCalendarEvent]:
    "Failed policy automation: calendar event",
  [ActivityType.FailedAutomationConditionalAccess]:
    "Failed policy automation: conditional access",
  [ActivityType.RanAutomationWebhook]: "Policy automation: webhook ran",
  [ActivityType.RanAutomationTicket]: "Policy automation: ticket created",
  [ActivityType.RanAutomationCalendarEvent]:
    "Policy automation: calendar event created",
  [ActivityType.RanAutomationConditionalAccess]:
    "Policy automation: single sign-on blocked",
  [ActivityType.CreatedCustomHostVital]: "Created custom host vital",
  [ActivityType.EditedCustomHostVital]: "Edited custom host vital",
  [ActivityType.ChangedAIProvider]: "Edited AI provider",
  [ActivityType.EditedCustomAIProvider]: "Edited AI provider: custom",
  [ActivityType.DeletedCustomHostVital]: "Deleted custom host vital",
  [ActivityType.ReleasedDeviceFromAB]: "Released host from Apple Business",
  [ActivityType.NotifiedEndUserBeforePatching]:
    "Notified end user before patching",
  [ActivityType.EditedPatchDeadlineSettings]: "Edited patch deadline",
  [ActivityType.EnabledAppleBusinessOnlyEnrollment]:
    "Enabled Apple Business only enrollment",
  [ActivityType.DisabledAppleBusinessOnlyEnrollment]:
    "Disabled Apple Business only enrollment",
  [ActivityType.EnabledAndroidZeroTouchOnlyEnrollment]:
    "Enabled zero-touch only enrollment",
  [ActivityType.DisabledAndroidZeroTouchOnlyEnrollment]:
    "Disabled zero-touch only enrollment",
  [ActivityType.HostEnrollmentRejected]: "Host enrollment failed",
  [ActivityType.AddedServiceNowIntegration]: "Added ServiceNow integration",
  [ActivityType.EditedServiceNowIntegration]: "Edited ServiceNow integration",
  [ActivityType.DeletedServiceNowIntegration]: "Deleted ServiceNow integration",
  [ActivityType.FailedServiceNowSync]: "Failed ServiceNow sync",
};
