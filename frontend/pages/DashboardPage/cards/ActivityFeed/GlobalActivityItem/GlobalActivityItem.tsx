import { capitalize, find, lowerCase, noop, trimEnd } from "lodash";
import React from "react";

import {
  renderNotifyTitleList,
  formatNotifyTimeLabel,
  isNotifyFailure,
} from "components/ActivityDetails/NotifyBeforePatchingDetailsModal/helpers";
import ActivityItem from "components/ActivityItem";
import { ShowActivityDetailsHandler } from "components/ActivityItem/ActivityItem";
import TooltipWrapper from "components/TooltipWrapper";
import { ActivityType, IActivity } from "interfaces/activity";
import {
  DATASET_LABEL,
  HISTORICAL_DATA_CONFIG_KEYS,
  HistoricalDataConfigKey,
} from "interfaces/charts";
import { formatWeekdayList } from "interfaces/patch_deadline_settings";
import {
  AppleDisplayPlatform,
  isAndroid,
  isAppleTV,
  isIPadOrIPhone,
  isMobilePlatform,
  PLATFORM_DISPLAY_NAMES,
} from "interfaces/platform";
import {
  getInstallUninstallStatusPredicate,
  getInstallUninstallStatusPredicatePassive,
  SCRIPT_PACKAGE_SOURCES,
} from "interfaces/software";
import { API_NO_TEAM_ID } from "interfaces/team";
import { getDisplayedSoftwareName } from "pages/SoftwarePage/helpers";
import {
  formatMdmCommandNameForActivityItem,
  PREMIUM_ONLY_DETAIL_ACTIVITIES,
} from "utilities/activityHelpers";
import {
  formatScriptNameForActivityItem,
  getPerformanceImpactDescription,
} from "utilities/helpers";

const baseClass = "global-activity-item";

const ACTIVITIES_WITH_DETAILS = new Set([
  ActivityType.RanCustomMdmCommand,
  ActivityType.RanScript,
  ActivityType.AddedSoftware,
  ActivityType.EditedSoftware,
  ActivityType.DeletedSoftware,
  ActivityType.AddedAppStoreApp,
  ActivityType.EditedAppStoreApp,
  ActivityType.DeletedAppStoreApp,
  ActivityType.InstalledSoftware,
  ActivityType.UninstalledSoftware,
  ActivityType.EnabledActivityAutomations,
  ActivityType.EditedActivityAutomations,
  ActivityType.LiveQuery,
  ActivityType.InstalledAppStoreApp,
  ActivityType.UninstalledAppStoreApp,
  ActivityType.RanScriptBatch,
  ActivityType.CanceledScriptBatch,
  ActivityType.FailedEnrollmentProfileRenewal,
  ActivityType.NotifiedEndUserBeforePatching,
  ActivityType.HostEnrollmentRejected,
  ActivityType.FailedToRotateDiskEncryptionKey,
  ActivityType.FailedServiceNowSync,
  ActivityType.EditedMSEntraConditionalAccess,
]);

const getProfilesPlatformDisplayName = (
  platform: "apple" | "windows" | "android"
) => {
  switch (platform) {
    case "apple":
      return "macOS, iOS, iPadOS, and tvOS";
    case "android":
      return "Android";
    case "windows":
      return "Windows";
    default:
      // this should not happen but just in case
      return platform;
  }
};

const getProfileMessageSuffix = (
  isPremiumTier: boolean,
  platform: "apple" | "windows" | "android",
  teamName?: string | null
) => {
  const platformDisplayName = getProfilesPlatformDisplayName(platform);
  let messageSuffix = <>all {platformDisplayName} hosts</>;
  if (isPremiumTier) {
    messageSuffix = teamName ? (
      <>
        {platformDisplayName} hosts assigned to the <b>{teamName}</b> fleet
      </>
    ) : (
      <>unassigned {platformDisplayName} hosts</>
    );
  }
  return messageSuffix;
};

const getHostTeamAssignmentSuffix = (teamName?: string | null) => {
  return teamName ? (
    <>
      {" "}
      assigned to the <b>{teamName}</b> fleet
    </>
  ) : (
    <> that are unassigned</>
  );
};

const getEditedProfileMessage = (
  activity: IActivity,
  isPremiumTier: boolean,
  platform: "apple" | "windows" | "android"
) => {
  const profileName = activity.details?.profile_name;
  const suffix = getProfileMessageSuffix(
    isPremiumTier,
    platform,
    activity.details?.fleet_name
  );
  // profile_name is set only when a single profile was edited in place;
  // fleetctl/GitOps batch edits omit it
  if (profileName) {
    return (
      <>
        {" "}
        edited the configuration profile <b>{profileName}</b> for {suffix}.
      </>
    );
  }
  return <> edited configuration profiles for {suffix} via fleetctl.</>;
};

// Returns the display label for a historical-dataset config key. Known keys
// resolve via DATASET_LABEL; unknown keys fall back to a sentence-cased
// version of the raw key so future datasets render reasonably even before
// the frontend mapping ships.
const getHistoricalDatasetLabel = (dataset?: string): string => {
  if (!dataset) {
    return "a dataset";
  }
  if ((HISTORICAL_DATA_CONFIG_KEYS as readonly string[]).includes(dataset)) {
    return DATASET_LABEL[dataset as HistoricalDataConfigKey];
  }
  const spaced = dataset.replace(/[_-]+/g, " ").toLowerCase().trim();
  return spaced.length === 0
    ? dataset
    : spaced.charAt(0).toUpperCase() + spaced.slice(1);
};

const getMacOSSetupAssistantMessage = (
  action: "added" | "deleted",
  name?: string,
  teamName?: string | null
) => {
  const suffix = teamName ? (
    <>
      {" "}
      that automatically enroll to the <b>{teamName}</b> fleet
    </>
  ) : (
    <>that automatically enroll to unassigned</>
  );

  return (
    <>
      {" "}
      changed the macOS Setup Assistant ({action} <b>{name}</b>) for hosts{" "}
      {suffix}.
    </>
  );
};

const isPassiveRoleActivity = (activity: IActivity): boolean =>
  !!activity.details?.jit || activity.actor_id === activity.details?.user_id;

const eulaPlatformSuffix = (activity: IActivity) => {
  const platform = activity.details?.platform;
  return platform ? ` for ${PLATFORM_DISPLAY_NAMES[platform]} hosts` : "";
};

// macOS VPP activities carry version_name ("Default version") too; scope the
// mobile suffix so macOS copy stays unchanged. Windows MS Store app activities
// opt in via the flag: every version there is admin-named and belongs in copy.
const makeVersionSuffix = (
  platform: string | undefined,
  versionName: string | undefined,
  isAppStoreAppActivity = false
): string => {
  if (!versionName) return "";
  if (isMobilePlatform(platform || "") || isAppleTV(platform || ""))
    return ` (${versionName})`;
  if (isAppStoreAppActivity && platform === "windows")
    return ` (${versionName})`;
  return "";
};

const AI_PROVIDER_ACTIVITY_NAMES: Record<string, string> = {
  fleet: "Fleet's built-in AI",
  anthropic: "Anthropic",
  openai: "OpenAI",
};

const TAGGED_TEMPLATES = {
  liveQueryActivityTemplate: (activity: IActivity) => {
    const { targets_count: count, report_name: queryName, stats } =
      activity.details || {};

    const impactDescription = stats
      ? getPerformanceImpactDescription(stats)
      : undefined;

    const queryNameCopy = queryName ? (
      <>
        the <b>{queryName}</b> report
      </>
    ) : (
      <>a live report</>
    );

    const impactCopy =
      impactDescription && impactDescription !== "Undetermined" ? (
        <>with {impactDescription.toLowerCase()} performance impact</>
      ) : (
        <></>
      );
    const hostCountCopy =
      count !== undefined
        ? ` on ${count} ${count === 1 ? "host" : "hosts"}`
        : "";

    return (
      <>
        <span className={`${baseClass}__details-content`}>
          ran {queryNameCopy} {impactCopy} {hostCountCopy}.
        </span>
      </>
    );
  },
  editPackCtlActivityTemplate: () => {
    return "edited a pack using fleetctl.";
  },
  editPolicyCtlActivityTemplate: () => {
    return "edited policies using fleetctl.";
  },
  editQueryCtlActivityTemplate: (activity: IActivity) => {
    const count = activity.details?.specs?.length;
    return typeof count === "undefined" || count === 1
      ? "edited a report using fleetctl."
      : "edited reports using fleetctl.";
  },
  editSoftwareCtlActivityTemplate: () => {
    return "edited software using fleetctl.";
  },
  editTeamCtlActivityTemplate: (activity: IActivity) => {
    const count = activity.details?.fleets?.length;
    return count === 1 && activity.details?.fleets ? (
      <>
        edited the <b>{activity.details?.fleets[0].name}</b> fleet using
        fleetctl.
      </>
    ) : (
      `edited multiple fleets using fleetctl.`
    );
  },
  editAgentOptions: (activity: IActivity) => {
    return activity.details?.global ? (
      "edited agent options."
    ) : (
      <>
        edited agent options on <b>{activity.details?.fleet_name}</b> fleet.
      </>
    );
  },
  userAddedBySSOTempalte: () => {
    return "was added to Fleet by SSO.";
  },
  userLoggedIn: (activity: IActivity) => {
    return (
      <>
        successfully logged in
        {activity.details?.public_ip &&
          ` from public IP ${activity.details?.public_ip}`}
        .
      </>
    );
  },
  userFailedLogin: (activity: IActivity) => {
    const { email, public_ip } = activity.details || {};

    const actor = email ? (
      <>
        Somebody using <b>{email}</b>
      </>
    ) : (
      <>Somebody</>
    );

    return (
      <>
        {actor} failed to log in from public IP {public_ip}.
      </>
    );
  },
  userMFARequested: (activity: IActivity) => {
    const { email, public_ip } = activity.details || {};

    const actor = email ? (
      <>
        Somebody using <b>{email}</b>
      </>
    ) : (
      <>Somebody</>
    );

    return (
      <>
        {actor} submitted valid credentials for an MFA-enabled account and was
        sent a verification email from public IP {public_ip}.
      </>
    );
  },
  userCreated: (activity: IActivity) => {
    return activity.actor_id === activity.details?.user_id ? (
      <>activated their account.</>
    ) : (
      <>
        created a user <b> {activity.details?.user_email}</b>.
      </>
    );
  },
  userDeleted: (activity: IActivity) => {
    return (
      <>
        deleted a user <b>{activity.details?.user_email}</b>.
      </>
    );
  },
  deletedHost: (activity: IActivity) => {
    const { host_display_name, triggered_by, host_expiry_window } =
      activity.details || {};

    if (triggered_by === "expiration") {
      return (
        <>
          automatically deleted host <b>{host_display_name}</b> after{" "}
          <TooltipWrapper
            tipContent={
              <>
                The host expiry window configured in{" "}
                <strong>
                  Settings &gt; Organization settings &gt; Advanced
                </strong>
              </>
            }
          >
            {host_expiry_window} day{host_expiry_window !== 1 ? "s" : ""}
          </TooltipWrapper>{" "}
          of inactivity.
        </>
      );
    }

    return (
      <>
        deleted host <b>{host_display_name}</b>.
      </>
    );
  },
  userChangedGlobalRole: (activity: IActivity, isPremiumTier: boolean) => {
    const { user_email, role, jit } = activity.details || {};

    if (isPassiveRoleActivity(activity)) {
      return (
        <>
          was assigned the <b>{role}</b> role
          {isPremiumTier && " for all fleets"}
          {jit && " via just-in-time (JIT) provisioning"}.
        </>
      );
    }
    return (
      <>
        changed <b>{user_email}</b> to <b>{role}</b>
        {isPremiumTier && " for all fleets"}.
      </>
    );
  },
  userDeletedGlobalRole: (activity: IActivity, isPremiumTier: boolean) => {
    const { user_email, role, jit } = activity.details || {};

    if (isPassiveRoleActivity(activity)) {
      return (
        <>
          was removed as <b>{role}</b>
          {isPremiumTier && " for all fleets"}
          {jit && " via just-in-time (JIT) provisioning"}.
        </>
      );
    }
    return (
      <>
        removed <b>{user_email}</b> as <b>{role}</b>
        {isPremiumTier && " for all fleets"}.
      </>
    );
  },
  userChangedTeamRole: (activity: IActivity) => {
    const { user_email, role, fleet_name, jit } = activity.details || {};

    if (isPassiveRoleActivity(activity)) {
      return (
        <>
          was assigned the <b>{role}</b> role for the <b>{fleet_name}</b> fleet
          {jit && " via just-in-time (JIT) provisioning"}.
        </>
      );
    }
    return (
      <>
        changed <b>{user_email}</b> to <b>{role}</b> for the <b>{fleet_name}</b>{" "}
        fleet.
      </>
    );
  },
  userDeletedTeamRole: (activity: IActivity) => {
    const { user_email, fleet_name, jit } = activity.details || {};

    if (isPassiveRoleActivity(activity)) {
      return (
        <>
          was removed from the <b>{fleet_name}</b> fleet
          {jit && " via just-in-time (JIT) provisioning"}.
        </>
      );
    }
    return (
      <>
        removed <b>{user_email}</b> from the <b>{fleet_name}</b> fleet.
      </>
    );
  },
  hostEnrollmentRejected: (activity: IActivity) => {
    const { host_display_name, host_serial, reason } = activity.details || {};
    let host: React.ReactNode = "a host";
    if (host_display_name) {
      host = <b>{host_display_name}</b>;
    } else if (host_serial) {
      host = (
        <>
          a host with serial number <b>{host_serial}</b>
        </>
      );
    }
    if (reason === "end_user_authentication_required") {
      return (
        <>
          rejected an automatic enrollment for {host} because IdP authentication
          is required.
        </>
      );
    }
    return <>rejected an enrollment for {host}.</>;
  },
  fleetEnrolled: (activity: IActivity) => {
    const { host_display_name, host_serial } = activity.details || {};
    if (!host_display_name) {
      return host_serial ? (
        <>
          A host with serial number <b>{host_serial}</b> enrolled in Fleet.
        </>
      ) : (
        <>A host enrolled in Fleet.</>
      );
    }
    // Skip the serial suffix if the display name already ends with " (serial)"
    // (the "Model (Serial)" fallback format from fleet.HostDisplayName).
    const showSerial =
      !!host_serial && !host_display_name.endsWith(`(${host_serial})`);
    return (
      <>
        <b>
          {host_display_name}
          {showSerial ? ` (${host_serial})` : ""}
        </b>{" "}
        enrolled in Fleet.
      </>
    );
  },

  mdmEnrolled: (activity: IActivity) => {
    const { mdm_platform, platform = "", host_display_name, host_serial } =
      activity.details || {};

    const enrollmentTypeText = activity.details?.installed_from_dep
      ? "automatic"
      : "manual";
    // Skip the serial suffix if the display name already ends with " (serial)"
    // (the "Model (Serial)" fallback format from fleet.HostDisplayName).
    const showSerial =
      !!host_display_name &&
      !!host_serial &&
      !host_display_name.endsWith(`(${host_serial})`);
    const serialSuffix = showSerial ? ` (${host_serial})` : "";

    if (mdm_platform === "microsoft") {
      return (
        <>
          <b>{activity.actor_full_name} </b>Mobile device management (MDM) was
          turned on for{" "}
          <b>
            {host_display_name || host_serial || "a host"}
            {serialSuffix} ({enrollmentTypeText})
          </b>
          .
        </>
      );
    }

    if (isAndroid(platform) || isIPadOrIPhone(platform)) {
      return (
        <>
          <b>{host_display_name}</b> enrolled to Fleet.
        </>
      );
    }

    // note: if mdm_platform is missing, we assume this is Apple MDM for backwards
    // compatibility
    const hostDisplayText = host_display_name || host_serial;
    const hostDisplayPrefixText = host_display_name
      ? ""
      : "a host with serial number ";

    return (
      <>
        <b>{activity.actor_full_name} </b>An end user turned on MDM features for{" "}
        {hostDisplayPrefixText}
        <b>
          {hostDisplayText}
          {serialSuffix} ({enrollmentTypeText})
        </b>
        .
      </>
    );
  },

  mdmUnenrolled: (activity: IActivity) => {
    const { actor_full_name } = activity;
    const { platform = "", host_display_name } = activity.details || {};

    if (isAndroid(platform) || isIPadOrIPhone(platform)) {
      return actor_full_name ? (
        <>
          <b>{actor_full_name}</b> told Fleet to unenroll{" "}
          <b>{host_display_name}.</b>
        </>
      ) : (
        <>
          <b>{host_display_name}</b> is unenrolled from Fleet.
        </>
      );
    }

    return (
      <>
        {actor_full_name ? (
          <>
            <b>{actor_full_name}</b> told Fleet to turn off mobile device
            management (MDM) for
          </>
        ) : (
          "Mobile device management (MDM) was turned off for"
        )}{" "}
        <b>{host_display_name}</b>.
      </>
    );
  },

  editedAppleosMinVersion: (
    applePlatform: AppleDisplayPlatform,
    activity: IActivity
  ) => {
    const editedActivity =
      activity.details?.minimum_version === "" ? "removed" : "updated";

    const versionSection = activity.details?.minimum_version ? (
      <>
        to <b>{activity.details.minimum_version}</b>
      </>
    ) : null;

    const deadlineSection = activity.details?.deadline ? (
      <>(deadline: {activity.details.deadline})</>
    ) : null;

    const teamSection = activity.details?.fleet_id ? (
      <>
        the <b>{activity.details.fleet_name}</b> fleet
      </>
    ) : (
      <>unassigned</>
    );

    // "latest" isn't a minimum -- the target floats with what Apple publishes --
    // so the sentence drops "the minimum" rather than contradicting itself.
    // There's no deadline to report either: it's derived from deadline_days,
    // which the activity doesn't record.
    if (activity.details?.minimum_version === "latest") {
      return (
        <>
          {editedActivity} {applePlatform} version to <b>latest</b> on hosts
          assigned to {teamSection}.
        </>
      );
    }

    return (
      <>
        {editedActivity} the minimum {applePlatform} version {versionSection}{" "}
        {deadlineSection} on hosts assigned to {teamSection}.
      </>
    );
  },

  enabledAppleosUpdateNewHosts: (
    applePlatform: AppleDisplayPlatform,
    activity: IActivity
  ) => {
    const teamSection = activity.details?.fleet_id ? (
      <>
        the <b>{activity.details.fleet_name}</b> fleet
      </>
    ) : (
      <>unassigned</>
    );

    return (
      <>
        enabled OS updates for all new {applePlatform} hosts on {teamSection}.{" "}
        {applePlatform} hosts will upgrade to the latest version when they
        enroll.
      </>
    );
  },

  disabledAppleosUpdateNewHosts: (
    applePlatform: AppleDisplayPlatform,
    activity: IActivity
  ) => {
    const teamSection = activity.details?.fleet_id ? (
      <>
        the <b>{activity.details.fleet_name}</b> fleet
      </>
    ) : (
      <>unassigned</>
    );

    return (
      <>
        disabled updates for all new {applePlatform} hosts on {teamSection}.
      </>
    );
  },

  readHostDiskEncryptionKey: (activity: IActivity) => {
    return (
      <>
        {" "}
        viewed the disk encryption key for{" "}
        <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  retrievedHostMyDeviceURL: (activity: IActivity) => {
    return (
      <>
        {" "}
        retrieved the My device URL for{" "}
        <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  viewedHostRecoveryLockPassword: (activity: IActivity) => {
    return (
      <>
        {" "}
        viewed the Recovery Lock password for{" "}
        <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  setHostRecoveryLockPassword: (activity: IActivity) => {
    return (
      <>
        {" "}
        set a Recovery Lock password for{" "}
        <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  setHostGoogleDeviceId: (activity: IActivity) => {
    const googleEmail = activity.details?.google_email;
    return (
      <>
        {" "}
        marked <b>{activity.details?.host_display_name}</b> as company-owned in
        Google
        {googleEmail ? (
          <>
            {" "}
            when <b>{googleEmail}</b> signed in.
          </>
        ) : (
          "."
        )}
      </>
    );
  },
  deletedHostGoogleDeviceId: (activity: IActivity) => {
    return (
      <>
        {" "}
        unmarked <b>{activity.details?.host_display_name}</b> as company-owned
        in Google.
      </>
    );
  },
  rotatedHostRecoveryLockPassword: (activity: IActivity) => {
    return (
      <>
        {" "}
        triggered rotation of the Recovery Lock password for{" "}
        <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  rotatedDiskEncryptionKey: (activity: IActivity) => {
    return (
      <>
        {" "}
        triggered rotation of the disk encryption key for{" "}
        <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  failedToRotateDiskEncryptionKey: (activity: IActivity) => {
    return (
      <>
        {" "}
        failed to rotate the disk encryption key for{" "}
        <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  enabledManagedLocalAccount: (activity: IActivity) => {
    // activities created before the platform detail existed omit it, which means macOS
    const platformDisplay =
      PLATFORM_DISPLAY_NAMES[activity.details?.platform ?? "darwin"];
    return (
      <>
        {" "}
        enabled managed local accounts for{" "}
        {activity.details?.fleet_name ? (
          <>
            {platformDisplay} hosts assigned to the{" "}
            <b>{activity.details.fleet_name}</b> fleet.
          </>
        ) : (
          `unassigned ${platformDisplay} hosts.`
        )}
      </>
    );
  },
  disabledManagedLocalAccount: (activity: IActivity) => {
    // activities created before the platform detail existed omit it, which means macOS
    const platformDisplay =
      PLATFORM_DISPLAY_NAMES[activity.details?.platform ?? "darwin"];
    return (
      <>
        {" "}
        disabled managed local accounts for{" "}
        {activity.details?.fleet_name ? (
          <>
            {platformDisplay} hosts assigned to the{" "}
            <b>{activity.details.fleet_name}</b> fleet.
          </>
        ) : (
          `unassigned ${platformDisplay} hosts.`
        )}
      </>
    );
  },
  viewedManagedLocalAccount: (activity: IActivity) => {
    return (
      <>
        {" "}
        viewed the managed local account on{" "}
        <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  viewedHostUnlockPin: (activity: IActivity) => {
    return (
      <>
        {" "}
        viewed the unlock PIN for <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  createdManagedLocalAccount: (activity: IActivity) => {
    return (
      <>
        {" "}
        created a managed local account for{" "}
        <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  rotatedManagedLocalAccountPassword: (activity: IActivity) => {
    return (
      <>
        {" "}
        triggered rotation of the managed local account password for{" "}
        <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  failedToRotateManagedLocalAccountPassword: (activity: IActivity) => {
    return (
      <>
        {" "}
        failed to rotate the managed local account password for{" "}
        <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  createdAppleOSProfile: (activity: IActivity, isPremiumTier: boolean) => {
    const profileName = activity.details?.profile_name;
    return (
      <>
        {" "}
        added{" "}
        {profileName ? (
          <>
            configuration profile <b>{profileName}</b>
          </>
        ) : (
          <>a configuration profile</>
        )}{" "}
        to{" "}
        {getProfileMessageSuffix(
          isPremiumTier,
          "apple",
          activity.details?.fleet_name
        )}
        .
      </>
    );
  },
  deletedAppleOSProfile: (activity: IActivity, isPremiumTier: boolean) => {
    const profileName = activity.details?.profile_name;
    return (
      <>
        {" "}
        deleted{" "}
        {profileName ? (
          <>
            configuration profile <b>{profileName}</b>
          </>
        ) : (
          <>a configuration profile</>
        )}{" "}
        from{" "}
        {getProfileMessageSuffix(
          isPremiumTier,
          "apple",
          activity.details?.fleet_name
        )}
        .
      </>
    );
  },
  editedAppleOSProfile: (activity: IActivity, isPremiumTier: boolean) => {
    return getEditedProfileMessage(activity, isPremiumTier, "apple");
  },
  createdAndroidProfile: (activity: IActivity, isPremiumTier: boolean) => {
    const profileName = activity.details?.profile_name;
    return (
      <>
        {" "}
        added{" "}
        {profileName ? (
          <>
            configuration profile <b>{profileName}</b>
          </>
        ) : (
          <>a configuration profile</>
        )}{" "}
        to{" "}
        {getProfileMessageSuffix(
          isPremiumTier,
          "android",
          activity.details?.fleet_name
        )}
        .
      </>
    );
  },
  deletedAndroidProfile: (activity: IActivity, isPremiumTier: boolean) => {
    const profileName = activity.details?.profile_name;
    return (
      <>
        {" "}
        deleted{" "}
        {profileName ? (
          <>
            configuration profile <b>{profileName}</b>
          </>
        ) : (
          <>a configuration profile</>
        )}{" "}
        from{" "}
        {getProfileMessageSuffix(
          isPremiumTier,
          "android",
          activity.details?.fleet_name
        )}
        .
      </>
    );
  },
  editedAndroidProfile: (activity: IActivity, isPremiumTier: boolean) => {
    return getEditedProfileMessage(activity, isPremiumTier, "android");
  },
  editedAndroidCertificate: (activity: IActivity, isPremiumTier: boolean) => {
    return (
      <>
        {" "}
        edited certificate templates for{" "}
        {getProfileMessageSuffix(
          isPremiumTier,
          "android",
          activity.details?.fleet_name
        )}{" "}
        via fleetctl.
      </>
    );
  },
  resentCertificate: (activity: IActivity) => {
    return (
      <>
        {" "}
        resent {activity.details?.certificate_name} certificate for host{" "}
        <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  addedCertificateAuthority: (name = "") => {
    return name ? (
      <>
        {" "}
        added a certificate authority (<b>{name}</b>).
      </>
    ) : (
      <> added a certificate authority.</>
    );
  },
  deletedCertificateAuthority: (name = "") => {
    return name ? (
      <>
        {" "}
        deleted a certificate authority (<b>{name}</b>).
      </>
    ) : (
      <> deleted a certificate authority.</>
    );
  },
  editedCertificateAuthority: (name = "") => {
    return name ? (
      <>
        {" "}
        edited a certificate authority (<b>{name}</b>).
      </>
    ) : (
      <> edited a certificate authority.</>
    );
  },
  createdWindowsProfile: (activity: IActivity, isPremiumTier: boolean) => {
    const profileName = activity.details?.profile_name;
    return (
      <>
        {" "}
        added{" "}
        {profileName ? (
          <>
            configuration profile <b>{profileName}</b>
          </>
        ) : (
          <>a configuration profile</>
        )}{" "}
        to{" "}
        {getProfileMessageSuffix(
          isPremiumTier,
          "windows",
          activity.details?.fleet_name
        )}
        .
      </>
    );
  },
  deletedWindowsProfile: (activity: IActivity, isPremiumTier: boolean) => {
    const profileName = activity.details?.profile_name;
    return (
      <>
        {" "}
        deleted{" "}
        {profileName ? (
          <>
            configuration profile <b>{profileName}</b>
          </>
        ) : (
          <>a configuration profile</>
        )}{" "}
        from{" "}
        {getProfileMessageSuffix(
          isPremiumTier,
          "windows",
          activity.details?.fleet_name
        )}
        .
      </>
    );
  },
  editedWindowsProfile: (activity: IActivity, isPremiumTier: boolean) => {
    return getEditedProfileMessage(activity, isPremiumTier, "windows");
  },
  editedDiskEncryptionSettings: (activity: IActivity) => {
    // this activity's platform detail is "macos" | "windows" | "linux" — the
    // settings-key naming, not the osquery-style "darwin" of other activities
    const platform = activity.details?.platform as string | null | undefined;
    const displayNames: Record<string, string> = {
      macos: "macOS",
      windows: "Windows",
      linux: "Linux",
    };
    // a null platform means the activity was recorded before Fleet 4.92, when
    // one setting covered every platform. An unexpected value renders as-is.
    const platformDisplay = platform
      ? displayNames[platform] ?? platform
      : "all";
    const suffix = getHostTeamAssignmentSuffix(activity.details?.fleet_name);
    return (
      <>
        edited disk encryption settings for {platformDisplay} hosts{suffix}.
      </>
    );
  },
  enabledRecoveryLockPasswords: (activity: IActivity) => {
    const suffix = getHostTeamAssignmentSuffix(activity.details?.fleet_name);
    return <>enforced Recovery Lock passwords for hosts {suffix}.</>;
  },
  disabledRecoveryLockPasswords: (activity: IActivity) => {
    const suffix = getHostTeamAssignmentSuffix(activity.details?.fleet_name);
    return <>removed Recovery Lock password enforcement for hosts {suffix}.</>;
  },
  changedMacOSSetupAssistant: (activity: IActivity) => {
    return getMacOSSetupAssistantMessage(
      "added",
      activity.details?.name,
      activity.details?.fleet_name
    );
  },
  deletedMacOSSetupAssistant: (activity: IActivity) => {
    return getMacOSSetupAssistantMessage(
      "deleted",
      activity.details?.name,
      activity.details?.fleet_name
    );
  },
  defaultActivityTemplate: (activity: IActivity) => {
    const entityName = find(activity.details, (_, key) =>
      key.includes("_name")
    );

    const activityType = lowerCase(activity.type).replace(" saved", "");

    return !entityName || typeof entityName !== "string" ? (
      `${activityType}.`
    ) : (
      <>
        {activityType} <b>{entityName}</b>.
      </>
    );
  },
  addedMDMBootstrapPackage: (activity: IActivity) => {
    const packageName = activity.details?.bootstrap_package_name;
    return (
      <>
        {" "}
        added a bootstrap package{" "}
        {packageName ? (
          <>
            &#40;<b>{packageName}</b>&#41;{" "}
          </>
        ) : (
          ""
        )}
        for macOS hosts that automatically enroll to{" "}
        {activity.details?.fleet_name ? (
          <>
            the <b>{activity.details.fleet_name}</b> fleet
          </>
        ) : (
          `unassigned`
        )}
        .
      </>
    );
  },
  addedEndUserAgreement: (activity: IActivity) => (
    <>
      {" "}
      added an end user agreement (EULA)
      {eulaPlatformSuffix(activity)}.
    </>
  ),
  deletedEndUserAgreement: (activity: IActivity) => (
    <>
      {" "}
      deleted an end user agreement (EULA)
      {eulaPlatformSuffix(activity)}.
    </>
  ),
  deletedMDMBootstrapPackage: (activity: IActivity) => {
    const packageName = activity.details?.bootstrap_package_name;
    return (
      <>
        {" "}
        deleted a bootstrap package{" "}
        {packageName ? (
          <>
            &#40;<b>{packageName}</b>&#41;{" "}
          </>
        ) : (
          ""
        )}
        for macOS hosts that automatically enroll to{" "}
        {activity.details?.fleet_name ? (
          <>
            the <b>{activity.details.fleet_name}</b> fleet
          </>
        ) : (
          `unassigned`
        )}
        .
      </>
    );
  },
  enabledMacOSSetupEndUserAuth: (activity: IActivity) => {
    return (
      <>
        {" "}
        required end user authentication for hosts that automatically enroll to{" "}
        {activity.details?.fleet_name ? (
          <>
            the <b>{activity.details.fleet_name}</b> fleet
          </>
        ) : (
          `unassigned`
        )}
        .
      </>
    );
  },
  enabledHistoricalDataset: (activity: IActivity) => {
    const datasetLabel = getHistoricalDatasetLabel(activity.details?.dataset);
    const fleetName = activity.details?.fleet_name;
    return (
      <>
        {" "}
        enabled data collection for <b>{datasetLabel}</b>
        {fleetName ? (
          <>
            {" "}
            for the <b>{fleetName}</b> fleet
          </>
        ) : null}
        .
      </>
    );
  },
  disabledHistoricalDataset: (activity: IActivity) => {
    const datasetLabel = getHistoricalDatasetLabel(activity.details?.dataset);
    const fleetName = activity.details?.fleet_name;
    return (
      <>
        {" "}
        disabled data collection for <b>{datasetLabel}</b>
        {fleetName ? (
          <>
            {" "}
            for the <b>{fleetName}</b> fleet
          </>
        ) : null}
        .
      </>
    );
  },
  disabledMacOSSetupEndUserAuth: (activity: IActivity) => {
    return (
      <>
        {" "}
        removed end user authentication requirement for hosts that automatically
        enroll to{" "}
        {activity.details?.fleet_name ? (
          <>
            the <b>{activity.details.fleet_name}</b> fleet
          </>
        ) : (
          `unassigned`
        )}
        .
      </>
    );
  },
  transferredHosts: (activity: IActivity) => {
    const hostNames = activity.details?.host_display_names || [];
    const teamName = activity.details?.fleet_name;
    if (hostNames.length === 1) {
      return (
        <>
          {" "}
          transferred host <b>{hostNames[0]}</b> to {teamName ? `fleet ` : ""}
          <b>{teamName || `unassigned`}</b>.
        </>
      );
    }
    return (
      <>
        {" "}
        transferred {hostNames.length} hosts to {teamName ? `fleet ` : ""}
        <b>{teamName || `unassigned`}</b>.
      </>
    );
  },

  enabledWindowsMdm: () => {
    return (
      <>
        {" "}
        told Fleet to turn on MDM features for all Windows hosts (servers
        excluded).
      </>
    );
  },
  disabledWindowsMdm: () => {
    return <> told Fleet to turn off Windows MDM features.</>;
  },
  enabledGitOpsMode: () => "enabled GitOps mode in the UI.",
  disabledGitOpsMode: () => "disabled GitOps mode in the UI.",
  ssoFleetDesktop: (state: string) =>
    `${state} single sign-on (SSO) for Fleet Desktop.`,
  enabledGitOpsException: (activity: IActivity) => {
    const exception = activity.details?.exception ?? "";
    return `enabled the ${exception} exception for GitOps.`;
  },
  disabledGitOpsException: (activity: IActivity) => {
    const exception = activity.details?.exception ?? "";
    return `disabled the ${exception} exception for GitOps.`;
  },
  editedWindowsEnrollmentDefaultFleet: (activity: IActivity) => {
    return (
      <>
        {" "}
        edited the default fleet for Windows hosts to{" "}
        <b>{activity.details?.fleet_name || "Unassigned"}</b>.
      </>
    );
  },
  enabledWindowsMdmMigration: () => {
    return (
      <>
        {" "}
        told Fleet to automatically migrate Windows hosts connected to another
        MDM solution.
      </>
    );
  },
  disabledWindowsMdmMigration: () => {
    return (
      <>
        {" "}
        told Fleet to stop migrating Windows hosts connected to another MDM
        solution.
      </>
    );
  },
  ranCustomMdmCommand: (activity: IActivity) => {
    const { request_type, host_display_name } = activity.details || {};
    return (
      <>
        {" "}
        ran {formatMdmCommandNameForActivityItem(request_type)} on{" "}
        <b>{host_display_name}</b>.
      </>
    );
  },
  ranScript: (activity: IActivity) => {
    const { script_name, host_display_name, from_setup_experience } =
      activity.details || {};
    return (
      <>
        {" "}
        ran {formatScriptNameForActivityItem(script_name)} on{" "}
        <b>{host_display_name}</b>
        {from_setup_experience ? " during setup experience" : ""}.
      </>
    );
  },
  ranScriptBatch: (activity: IActivity) => {
    const { script_name, host_count } = activity.details || {};
    return (
      <>
        {" "}
        ran {formatScriptNameForActivityItem(script_name)} on {host_count} host
        {host_count !== 1 ? "s" : ""}.
      </>
    );
  },
  scheduledScriptBatch: (activity: IActivity) => {
    const { script_name, host_count } = activity.details || {};
    return (
      <>
        {" "}
        scheduled {formatScriptNameForActivityItem(script_name)} to run on{" "}
        {host_count} host{host_count !== 1 ? "s" : ""}.
      </>
    );
  },
  canceledScriptBatch: (activity: IActivity) => {
    const { script_name, host_count, canceled_count } = activity.details || {};
    const numHostsMsg =
      host_count === canceled_count ? (
        <>
          {host_count} host{host_count !== 1 ? "s" : ""}
        </>
      ) : (
        <>
          {canceled_count} of {host_count} host{host_count !== 1 ? "s" : ""}
        </>
      );
    return (
      <>
        {" "}
        canceled {formatScriptNameForActivityItem(script_name)} on {numHostsMsg}
        .
      </>
    );
  },
  addedScript: (activity: IActivity) => {
    const scriptName = activity.details?.script_name;
    return (
      <>
        {" "}
        added{" "}
        {scriptName ? (
          <>
            script <b>{scriptName}</b>{" "}
          </>
        ) : (
          "a script "
        )}
        to{" "}
        {activity.details?.fleet_name ? (
          <>
            the <b>{activity.details.fleet_name}</b> fleet
          </>
        ) : (
          `unassigned`
        )}
        .
      </>
    );
  },
  updatedScript: (activity: IActivity) => {
    const scriptName = activity.details?.script_name;
    return (
      <>
        {" "}
        edited{" "}
        {scriptName ? (
          <>
            script <b>{scriptName}</b>{" "}
          </>
        ) : (
          "a script "
        )}
        for{" "}
        {activity.details?.fleet_name ? (
          <>
            the <b>{activity.details.fleet_name}</b> fleet
          </>
        ) : (
          `unassigned`
        )}
        .
      </>
    );
  },
  deletedScript: (activity: IActivity) => {
    const scriptName = activity.details?.script_name;
    return (
      <>
        {" "}
        deleted{" "}
        {scriptName ? (
          <>
            script <b>{scriptName}</b>{" "}
          </>
        ) : (
          "a script "
        )}
        from{" "}
        {activity.details?.fleet_name ? (
          <>
            the <b>{activity.details.fleet_name}</b> fleet
          </>
        ) : (
          `unassigned`
        )}
        .
      </>
    );
  },
  editedScript: (activity: IActivity) => {
    return (
      <>
        {" "}
        edited scripts for{" "}
        {activity.details?.fleet_name ? (
          <>
            the <b>{activity.details.fleet_name}</b> fleet
          </>
        ) : (
          `unassigned`
        )}{" "}
        via fleetctl.
      </>
    );
  },
  editedWindowsUpdates: (activity: IActivity) => {
    const deadlineDays = activity.details?.deadline_days;
    const gracePeriodDays = activity.details?.grace_period_days;
    const isCleared = deadlineDays === undefined || deadlineDays === null;
    const teamText = activity.details?.fleet_name ? (
      <>
        the <b>{activity.details.fleet_name}</b> fleet
      </>
    ) : (
      `unassigned`
    );

    if (isCleared) {
      return (
        <>
          {" "}
          removed the Windows OS update options on hosts assigned to {teamText}.
        </>
      );
    }

    return (
      <>
        {" "}
        updated the Windows OS update options (
        <b>
          Deadline: {deadlineDays} days / Grace period: {gracePeriodDays} days
        </b>
        ) on hosts assigned to {teamText}.
      </>
    );
  },
  deletedMultipleSavedQuery: (activity: IActivity) => {
    let teamText;
    if (activity.details?.fleet_id === -1) {
      teamText = " globally";
    } else if (activity.details?.fleet_name) {
      teamText = (
        <>
          {" "}
          on the <b>{activity.details.fleet_name}</b> fleet
        </>
      );
    } else {
      teamText = "";
    }
    return (
      <>
        {" "}
        deleted multiple reports
        {teamText}.
      </>
    );
  },
  lockedHost: (activity: IActivity) => {
    return (
      <>
        {" "}
        locked <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  unlockedHost: (activity: IActivity) => {
    if (activity.details?.host_platform === "darwin") {
      return (
        <>
          {" "}
          viewed the six-digit unlock PIN for{" "}
          <b>{activity.details?.host_display_name}</b>.
        </>
      );
    }
    return (
      <>
        {" "}
        unlocked <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  wipedHost: (activity: IActivity) => {
    return (
      <>
        {" "}
        wiped <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  resetHost: (activity: IActivity) => {
    return (
      <>
        {" "}
        reset <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  failedWipe: (activity: IActivity) => {
    return (
      <>
        Wipe failed on <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  failedReset: (activity: IActivity) => {
    return (
      <>
        Reset failed on <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  createdDeclarationProfile: (activity: IActivity, isPremiumTier: boolean) => {
    return (
      <>
        {" "}
        added declaration (DDM) profile <b>
          {activity.details?.profile_name}
        </b>{" "}
        to{" "}
        {getProfileMessageSuffix(
          isPremiumTier,
          "apple",
          activity.details?.fleet_name
        )}
        .
      </>
    );
  },
  deletedDeclarationProfile: (activity: IActivity, isPremiumTier: boolean) => {
    return (
      <>
        {" "}
        removed declaration (DDM) profile{" "}
        <b>{activity.details?.profile_name}</b> from{" "}
        {getProfileMessageSuffix(
          isPremiumTier,
          "apple",
          activity.details?.fleet_name
        )}
        .
      </>
    );
  },
  editedDeclarationProfile: (activity: IActivity, isPremiumTier: boolean) => {
    const profileName = activity.details?.profile_name;
    const suffix = getProfileMessageSuffix(
      isPremiumTier,
      "apple",
      activity.details?.fleet_name
    );
    // profile_name is set only when a single declaration was edited in
    // place; fleetctl/GitOps batch edits omit it
    if (profileName) {
      return (
        <>
          {" "}
          edited the declaration (DDM) profile <b>{profileName}</b> for {suffix}
          .
        </>
      );
    }
    return <> edited declaration (DDM) profiles for {suffix} via fleetctl.</>;
  },

  resentConfigProfile: (activity: IActivity) => {
    const actor = activity.actor_full_name ? activity.actor_full_name : "Fleet";
    return (
      <>
        <b>{actor}</b> resent <b>{activity.details?.profile_name}</b> to{" "}
        <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  optInConfigProfile: (activity: IActivity) => {
    const verb =
      activity.type === ActivityType.InstalledOptInConfigurationProfile
        ? "installed"
        : "uninstalled";
    return (
      <>
        {activity.details?.self_service ? <b>End user</b> : ""} {verb} the
        opt-in <b>{activity.details?.profile_name}</b> profile on{" "}
        <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  resentConfigProfileBatch: (activity: IActivity) => {
    return (
      <>
        {" "}
        resent the <b>{activity.details?.profile_name}</b> configuration profile{" "}
        to {activity.details?.host_count}{" "}
        {(activity.details?.host_count ?? 0) > 1 ? "hosts." : "host."}
      </>
    );
  },
  addedSoftware: (activity: IActivity) => {
    const { software_title, software_display_name } = activity.details || {};
    const title = getDisplayedSoftwareName(
      software_title,
      software_display_name
    );
    return (
      <>
        {" "}
        added <b>{title}</b> to{" "}
        {activity.details?.fleet_name ? (
          <>
            the <b>{activity.details?.fleet_name}</b> fleet.
          </>
        ) : (
          `unassigned.`
        )}
      </>
    );
  },
  editedSoftware: (activity: IActivity) => {
    const { software_title, software_display_name } = activity.details || {};
    const title = getDisplayedSoftwareName(
      software_title,
      software_display_name
    );
    return (
      <>
        {" "}
        edited <b>{title}</b> on{" "}
        {activity.details?.fleet_name ? (
          <>
            the <b>{activity.details?.fleet_name}</b> fleet.
          </>
        ) : (
          `unassigned.`
        )}
      </>
    );
  },
  deletedSoftware: (activity: IActivity) => {
    const { software_title, software_display_name } = activity.details || {};
    const title = getDisplayedSoftwareName(
      software_title,
      software_display_name
    );
    return (
      <>
        {" "}
        deleted <b>{title}</b> from{" "}
        {activity.details?.fleet_name ? (
          <>
            the <b>{activity.details?.fleet_name}</b> fleet.
          </>
        ) : (
          `unassigned.`
        )}
      </>
    );
  },
  changedOrgLogo: (activity: IActivity) => {
    const mode = activity.details?.mode;
    const suffix =
      mode === "all" ? "for all modes" : `for ${mode || "unknown"} mode`;
    return <> updated organization logo {suffix}.</>;
  },
  deletedOrgLogo: (activity: IActivity) => {
    const mode = activity.details?.mode;
    const suffix =
      mode === "all" ? "for all modes" : `for ${mode || "unknown"} mode`;
    return <> deleted organization logo {suffix}.</>;
  },
  installedSoftware: (activity: IActivity) => {
    const { details } = activity;
    if (!details) {
      return TAGGED_TEMPLATES.defaultActivityTemplate(activity);
    }

    const {
      host_display_name: hostName,
      host_platform: hostPlatform,
      software_title,
      software_display_name,
      status,
      source,
      self_service,
      from_setup_experience,
      skipped_install,
      version_name: versionName,
    } = details;
    const title = getDisplayedSoftwareName(
      software_title,
      software_display_name
    );

    const showSoftwarePackage =
      !!details.software_package &&
      activity.type === ActivityType.InstalledSoftware;
    const isScriptPackageSource = SCRIPT_PACKAGE_SOURCES.includes(source || "");

    const isAppStoreAppActivity =
      activity.type === ActivityType.InstalledAppStoreApp ||
      activity.type === ActivityType.UninstalledAppStoreApp;
    // Install activities use host_platform (per-host); make/edit/delete use
    // platform (per-title). Both route through makeVersionSuffix for the same
    // mobile rule, extended to Windows when the activity is MS Store.
    const versionSuffix = isAppStoreAppActivity
      ? makeVersionSuffix(hostPlatform, versionName, true)
      : "";

    if (skipped_install) {
      return (
        <>
          {" "}
          skipped install of <b>{title}</b>
          {versionSuffix} on <b>{hostName}</b>.
        </>
      );
    }

    // Self-service actions: drop the actor and switch to passive voice so the
    // sentence reads "<title> was installed on <host> (self-service)." without
    // misattributing the action.
    if (self_service) {
      return (
        <>
          {" "}
          <b>{title}</b>
          {showSoftwarePackage && ` (${details.software_package})`}
          {versionSuffix}{" "}
          {getInstallUninstallStatusPredicatePassive(
            status,
            isScriptPackageSource
          )}{" "}
          on <b>{hostName}</b>
          {from_setup_experience ? " during setup experience" : ""} (self
          service).
        </>
      );
    }

    return (
      <>
        {" "}
        {getInstallUninstallStatusPredicate(status, isScriptPackageSource)}{" "}
        <b>{title}</b>
        {showSoftwarePackage && ` (${details.software_package})`}
        {versionSuffix} on <b>{hostName}</b>
        {from_setup_experience ? " during setup experience" : ""}.
      </>
    );
  },
  uninstalledSoftware: (activity: IActivity) => {
    const { details } = activity;
    if (!details) {
      return TAGGED_TEMPLATES.defaultActivityTemplate(activity);
    }

    const {
      host_display_name: hostName,
      host_platform: hostPlatform,
      software_title,
      software_display_name,
      self_service,
      version_name: versionName,
    } = details;
    const title = getDisplayedSoftwareName(
      software_title,
      software_display_name
    );
    const status =
      details.status === "failed" ? "failed_uninstall" : details.status;

    const showSoftwarePackage =
      !!details.software_package &&
      activity.type === ActivityType.InstalledSoftware;

    const versionSuffix =
      activity.type === ActivityType.UninstalledAppStoreApp
        ? makeVersionSuffix(hostPlatform, versionName, true)
        : "";

    if (self_service) {
      return (
        <>
          {" "}
          <b>{title}</b>
          {showSoftwarePackage && ` (${details.software_package})`}
          {versionSuffix} {getInstallUninstallStatusPredicatePassive(status)} on{" "}
          <b>{hostName}</b> (self service).
        </>
      );
    }

    return (
      <>
        {" "}
        {getInstallUninstallStatusPredicate(status)} software <b>{title}</b>
        {showSoftwarePackage && ` (${details.software_package})`}
        {versionSuffix} from <b>{hostName}</b>.
      </>
    );
  },
  installedAllSelfServiceSoftware: (activity: IActivity) => {
    const categoryName = activity.details?.self_service_category_name;
    if (categoryName) {
      return (
        <>
          {" "}
          <b>End user</b> selected the <b>Install all</b> option in the
          self-service <b>{categoryName}</b> category.
        </>
      );
    }
    return (
      <>
        {" "}
        <b>End user</b> installed all the software in self service.
      </>
    );
  },
  selfServiceCategory: (
    action: "added" | "edited" | "deleted",
    preposition: "to" | "in" | "from"
  ) => (activity: IActivity) => {
    const categoryName = activity.details?.self_service_category_name;
    const fleetName = activity.details?.fleet_name;
    return (
      <>
        {" "}
        {action} {categoryName ? <b>{categoryName}</b> : "a"} self-service
        category
        {fleetName ? (
          <>
            {" "}
            {preposition} the <b>{fleetName}</b> fleet
          </>
        ) : null}
        .
      </>
    );
  },
  enabledVpp: (activity: IActivity) => {
    return (
      <>
        {" "}
        enabled <b>Volume Purchasing Program (VPP)</b>
        {activity.details?.location ? (
          <>
            {" "}
            for <b>{trimEnd(activity.details?.location, ".")}</b>
          </>
        ) : (
          ""
        )}
        .
      </>
    );
  },
  disabledVpp: (activity: IActivity) => {
    return (
      <>
        {" "}
        disabled <b>Volume Purchasing Program (VPP)</b>
        {activity.details?.location ? (
          <>
            {" "}
            for <b>{trimEnd(activity.details?.location, ".")}</b>
          </>
        ) : (
          ""
        )}
        .
      </>
    );
  },
  addedAppStoreApp: (activity: IActivity) => {
    const {
      software_title,
      software_display_name,
      platform: swPlatform,
      version_name: versionName,
    } = activity.details || {};
    const title = getDisplayedSoftwareName(
      software_title,
      software_display_name
    );
    return (
      <>
        {" "}
        added <b>{title}</b>
        {makeVersionSuffix(swPlatform, versionName, true)}{" "}
        {swPlatform ? `(${PLATFORM_DISPLAY_NAMES[swPlatform]}) ` : ""}
        to{" "}
        {activity.details?.fleet_name ? (
          <>
            {" "}
            the <b>{activity.details?.fleet_name}</b> fleet.
          </>
        ) : (
          `unassigned.`
        )}
      </>
    );
  },
  editedAppStoreApp: (activity: IActivity) => {
    const {
      software_title,
      software_display_name,
      platform,
      version_name: versionName,
    } = activity.details || {};
    const title = getDisplayedSoftwareName(
      software_title,
      software_display_name
    );
    return (
      <>
        {" "}
        edited <b>{title}</b>
        {makeVersionSuffix(platform, versionName, true)}{" "}
        {platform ? `(${PLATFORM_DISPLAY_NAMES[platform]}) ` : ""}
        on{" "}
        {activity.details?.fleet_name ? (
          <>
            {" "}
            the <b>{activity.details?.fleet_name}</b> fleet.
          </>
        ) : (
          `unassigned.`
        )}
      </>
    );
  },
  deletedAppStoreApp: (activity: IActivity) => {
    const {
      software_title,
      software_display_name,
      platform,
      version_name: versionName,
    } = activity.details || {};
    const title = getDisplayedSoftwareName(
      software_title,
      software_display_name
    );
    return (
      <>
        {" "}
        deleted <b>{title}</b>
        {makeVersionSuffix(platform, versionName, true)}{" "}
        {platform ? `(${PLATFORM_DISPLAY_NAMES[platform]}) ` : ""}
        from{" "}
        {activity.details?.fleet_name ? (
          <>
            {" "}
            the <b>{activity.details?.fleet_name}</b> fleet.
          </>
        ) : (
          `unassigned.`
        )}
      </>
    );
  },
  enabledActivityAutomations: () => {
    return <> enabled activity automations.</>;
  },
  editedActivityAutomations: () => {
    return <> edited activity automations.</>;
  },
  disabledActivityAutomations: () => {
    return <> disabled activity automations.</>;
  },
  enabledAndroidMdm: () => {
    return <> turned on Android MDM.</>;
  },
  disabledAndroidMdm: () => {
    return <> turned off Android MDM.</>;
  },
  editedAccountProvisioning: () => <> edited account provisioning settings.</>,
  configuredMSEntraConditionalAccess: () => (
    <> configured Microsoft Entra conditional access.</>
  ),
  editedMSEntraConditionalAccess: () => (
    <> edited Microsoft Entra conditional access settings.</>
  ),
  deletedMSEntraConditionalAccess: () => (
    <> deleted Microsoft Entra conditional access configuration.</>
  ),
  addedConditionalAccessGoogle: () => (
    <> configured Google conditional access.</>
  ),
  editedConditionalAccessGoogle: () => (
    <> edited Google conditional access configuration.</>
  ),
  deletedConditionalAccessGoogle: () => (
    <> deleted Google conditional access configuration.</>
  ),
  addedConditionalAccessOkta: () => <> configured Okta conditional access.</>,
  deletedConditionalAccessOkta: () => (
    <> deleted Okta conditional access configuration.</>
  ),
  googleWorkspaceIntegration: (verb: string) => (activity: IActivity) => {
    const { domain } = activity.details ?? {};
    return (
      <>
        {" "}
        {verb} the Google Workspace integration
        {domain ? (
          <>
            {" "}
            for <strong>{domain}</strong>
          </>
        ) : null}
        .
      </>
    );
  },
  hostBypassedConditionalAccess: (activity: IActivity) => {
    const idpFullName = activity.details?.idp_full_name;
    const hostDisplayName = activity.details?.host_display_name;
    return (
      <>
        <strong>{idpFullName}</strong> temporarily bypassed conditional access
        for <strong>{hostDisplayName}</strong>.
      </>
    );
  },
  updatedConditionalAccessBypass: () => (
    <> edited conditional access end user experience.</>
  ),
  enabledConditionalAccessAutomations: (activity: IActivity) => {
    const teamName = activity.details?.fleet_name;
    return (
      <>
        {" "}
        enabled conditional access for{" "}
        {teamName ? (
          <>
            {" "}
            the <b>{teamName}</b> fleet
          </>
        ) : (
          `unassigned`
        )}
        .
      </>
    );
  },
  disabledConditionalAccessAutomations: (activity: IActivity) => {
    const teamName = activity.details?.fleet_name;
    return (
      <>
        {" "}
        disabled conditional access for{" "}
        {teamName ? (
          <>
            {" "}
            the <b>{teamName}</b> fleet
          </>
        ) : (
          `unassigned`
        )}
        .
      </>
    );
  },
  canceledRunScript: (activity: IActivity) => {
    const { script_name: scriptName, host_display_name: hostName } =
      activity.details || {};
    return (
      <>
        {" "}
        canceled {formatScriptNameForActivityItem(scriptName)} on{" "}
        <b>{hostName}</b>.
      </>
    );
  },
  canceledMdmCommand: (activity: IActivity) => {
    const { command_type: commandType, host_display_name: hostName } =
      activity.details || {};
    return (
      <>
        {" "}
        canceled the pending <b>{commandType}</b> command on <b>{hostName}</b>.
      </>
    );
  },
  canceledInstallSoftware: (activity: IActivity) => {
    const {
      software_title,
      software_display_name,
      host_display_name: hostName,
      host_platform: hostPlatform,
      version_name: versionName,
      from_setup_experience: fromSetupExperience,
    } = activity.details || {};
    const title = getDisplayedSoftwareName(
      software_title,
      software_display_name
    );
    const versionSuffix =
      activity.type === ActivityType.CanceledInstallAppStoreApp
        ? makeVersionSuffix(hostPlatform, versionName, true)
        : "";
    return (
      <>
        {" "}
        canceled <b>{title}</b>
        {versionSuffix} install on <b>{hostName}</b>
        {fromSetupExperience
          ? " during setup experience. End user was asked to restart"
          : ""}
        .
      </>
    );
  },
  canceledSetupExperience: (activity: IActivity) => {
    const {
      software_title,
      software_display_name,
      host_display_name: hostName,
    } = activity.details || {};
    const title = getDisplayedSoftwareName(
      software_title,
      software_display_name
    );
    return (
      <>
        {" "}
        canceled setup experience on <b>{hostName}</b> because <b>{title}</b>{" "}
        failed to install. End user was asked to restart.
      </>
    );
  },
  canceledUninstallSoftware: (activity: IActivity) => {
    const {
      software_title,
      software_display_name,
      host_display_name: hostName,
      version_name: versionName,
    } = activity.details || {};
    const title = getDisplayedSoftwareName(
      software_title,
      software_display_name
    );
    // canceled_uninstall_app_store_app is MS-Store-only, so the activity type
    // alone gates platform.
    const versionSuffix =
      activity.type === ActivityType.CanceledUninstallAppStoreApp && versionName
        ? ` (${versionName})`
        : "";
    return (
      <>
        {" "}
        canceled <b>{title}</b>
        {versionSuffix} uninstall on <b>{hostName}</b>.
      </>
    );
  },
  createdSavedQuery: (activity: IActivity) => {
    let teamText;
    if (activity.details?.fleet_id === -1) {
      teamText = " globally";
    } else if (activity.details?.fleet_name) {
      teamText = (
        <>
          {" "}
          on the <b>{activity.details.fleet_name}</b> fleet
        </>
      );
    } else {
      teamText = ""; // in case any previous activity has no team metadata but not global as well, log no team information
    }
    return (
      <>
        {" "}
        created a report <b>{activity.details?.report_name}</b>
        {teamText}.
      </>
    );
  },
  editedSavedQuery: (activity: IActivity) => {
    let teamText;
    if (activity.details?.fleet_id === -1) {
      teamText = " globally";
    } else if (activity.details?.fleet_name) {
      teamText = (
        <>
          {" "}
          on the <b>{activity.details.fleet_name}</b> fleet
        </>
      );
    } else {
      teamText = "";
    }
    return (
      <>
        {" "}
        edited the report <b>{activity.details?.report_name}</b>
        {teamText}.
      </>
    );
  },
  deletedSavedQuery: (activity: IActivity) => {
    let teamText;
    if (activity.details?.fleet_id === -1) {
      teamText = " globally";
    } else if (activity.details?.fleet_name) {
      teamText = (
        <>
          {" "}
          on the <b>{activity.details.fleet_name}</b> fleet
        </>
      );
    } else {
      teamText = "";
    }
    return (
      <>
        {" "}
        deleted the report <b>{activity.details?.report_name}</b>
        {teamText}.
      </>
    );
  },
  createdPolicy: (activity: IActivity) => {
    let teamText;
    if (activity.details?.fleet_id === -1) {
      teamText = " globally";
    } else if (activity.details?.fleet_id === 0) {
      teamText = (
        <>
          {" "}
          for <b>Unassigned</b>
        </>
      );
    } else if (activity.details?.fleet_name) {
      teamText = (
        <>
          {" "}
          on the <b>{activity.details.fleet_name}</b> fleet
        </>
      );
    } else {
      teamText = "";
    }

    return (
      <>
        {" "}
        created a policy <b>{activity.details?.policy_name}</b>
        {teamText}.
      </>
    );
  },
  editedPolicy: (activity: IActivity) => {
    let teamText;
    if (activity.details?.fleet_id === -1) {
      teamText = " globally";
    } else if (activity.details?.fleet_id === 0) {
      teamText = (
        <>
          {" "}
          for <b>Unassigned</b>
        </>
      );
    } else if (activity.details?.fleet_name) {
      teamText = (
        <>
          {" "}
          on the <b>{activity.details.fleet_name}</b> fleet
        </>
      );
    } else {
      teamText = "";
    }

    return (
      <>
        {" "}
        edited the policy <b>{activity.details?.policy_name}</b>
        {teamText}.
      </>
    );
  },
  deletedPolicy: (activity: IActivity) => {
    let teamText;
    if (activity.details?.fleet_id === -1) {
      teamText = " globally";
    } else if (activity.details?.fleet_id === 0) {
      teamText = (
        <>
          {" "}
          for <b>Unassigned</b>
        </>
      );
    } else if (activity.details?.fleet_name) {
      teamText = (
        <>
          {" "}
          on the <b>{activity.details.fleet_name}</b> fleet
        </>
      );
    } else {
      teamText = "";
    }

    return (
      <>
        {" "}
        deleted the policy <b>{activity.details?.policy_name}</b>
        {teamText}.
      </>
    );
  },
  resetPolicy: (activity: IActivity) => {
    // A host-scoped reset is described by the host; the policy's fleet scope
    // ("globally", "on the X fleet") would read as if all hosts were reset.
    if (activity.details?.host_display_name) {
      return (
        <>
          {" "}
          reset the policy <b>{activity.details.policy_name}</b> for host{" "}
          <b>{activity.details.host_display_name}</b>.
        </>
      );
    }

    let teamText;
    if (activity.details?.fleet_id === -1) {
      teamText = " globally";
    } else if (activity.details?.fleet_id === 0) {
      teamText = (
        <>
          {" "}
          for <b>Unassigned</b>
        </>
      );
    } else if (activity.details?.fleet_name) {
      teamText = (
        <>
          {" "}
          on the <b>{activity.details.fleet_name}</b> fleet
        </>
      );
    } else {
      teamText = "";
    }

    return (
      <>
        {" "}
        reset the policy <b>{activity.details?.policy_name}</b>
        {teamText}.
      </>
    );
  },
  escrowedDiskEncryptionKey: (activity: IActivity) => {
    return (
      <>
        escrowed a disk encryption key for{" "}
        <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  createdDiskEncryptionPIN: (activity: IActivity) => {
    return (
      <>
        <b>End user </b>created a disk encryption PIN for{" "}
        <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  refusedHostIdpAccountChange: (activity: IActivity) => {
    return (
      <>
        kept <b>{activity.details?.host_uuid}</b> linked to the identity
        provider account <b>{activity.details?.existing_idp_email}</b> instead
        of <b>{activity.details?.idp_email}</b>.
      </>
    );
  },
  unboundHostFromIdpAccount: (activity: IActivity) => {
    return (
      <>
        unlinked <b>{activity.details?.host_uuid}</b> from the identity provider
        account <b>{activity.details?.idp_email}</b>.
      </>
    );
  },
  boundHostToIdpAccount: (activity: IActivity) => {
    return (
      <>
        linked <b>{activity.details?.host_uuid}</b> to the identity provider
        account <b>{activity.details?.idp_email}</b>
        {activity.details?.replaced_idp_email ? (
          <>
            , replacing <b>{activity.details.replaced_idp_email}</b>
          </>
        ) : null}
        .
      </>
    );
  },
  createdLabel: (activity: IActivity) => {
    const fleetText = activity.details?.fleet_name ? (
      <>
        {" "}
        on the <b>{activity.details.fleet_name}</b> fleet
      </>
    ) : (
      ""
    );
    return (
      <>
        {" "}
        created a label <b>{activity.details?.label_name}</b>
        {fleetText}.
      </>
    );
  },
  editedLabel: (activity: IActivity) => {
    const fleetText = activity.details?.fleet_name ? (
      <>
        {" "}
        on the <b>{activity.details.fleet_name}</b> fleet
      </>
    ) : (
      ""
    );
    return (
      <>
        {" "}
        edited the label <b>{activity.details?.label_name}</b>
        {fleetText}.
      </>
    );
  },
  deletedLabel: (activity: IActivity) => {
    const fleetText = activity.details?.fleet_name ? (
      <>
        {" "}
        on the <b>{activity.details.fleet_name}</b> fleet
      </>
    ) : (
      ""
    );
    return (
      <>
        {" "}
        deleted the label <b>{activity.details?.label_name}</b>
        {fleetText}.
      </>
    );
  },
  addedLabelToHost: (activity: IActivity) => (
    <>
      {" "}
      added the label <b>{activity.details?.label_name}</b> to{" "}
      <b>{activity.details?.host_display_name}</b>.
    </>
  ),
  removedLabelFromHost: (activity: IActivity) => (
    <>
      {" "}
      removed the label <b>{activity.details?.label_name}</b> from{" "}
      <b>{activity.details?.host_display_name}</b>.
    </>
  ),

  createdCustomVariable: (activity: IActivity) => {
    const { custom_variable_name } = activity.details || {};
    return (
      <>
        created custom variable <b>{custom_variable_name}</b>.
      </>
    );
  },

  updatedCustomVariable: (activity: IActivity) => {
    const { custom_variable_name } = activity.details || {};
    return (
      <>
        updated custom variable <b>{custom_variable_name}</b>.
      </>
    );
  },

  deletedCustomVariable: (activity: IActivity) => {
    const { custom_variable_name } = activity.details || {};
    return (
      <>
        deleted custom variable <b>{custom_variable_name}</b>.
      </>
    );
  },
  createdCustomHostVital: (activity: IActivity) => {
    const { custom_host_vital_name } = activity.details || {};
    return (
      <>
        created a custom host vital <b>{custom_host_vital_name}</b>.
      </>
    );
  },
  editedCustomHostVital: (activity: IActivity) => {
    const { custom_host_vital_name } = activity.details || {};
    return (
      <>
        edited custom host vital <b>{custom_host_vital_name}</b>.
      </>
    );
  },
  changedAIProvider: (activity: IActivity) => {
    const { provider } = activity.details || {};
    return (
      <>
        changed the AI provider to{" "}
        {AI_PROVIDER_ACTIVITY_NAMES[provider ?? ""] ?? provider}.
      </>
    );
  },
  editedCustomAIProvider: () => <>edited custom AI settings.</>,
  deletedCustomHostVital: (activity: IActivity) => {
    const { custom_host_vital_name } = activity.details || {};
    return (
      <>
        deleted custom host vital <b>{custom_host_vital_name}</b>.
      </>
    );
  },
  editedSetupExperienceSoftware: (activity: IActivity) => {
    const { platform, fleet_name, fleet_id } = activity.details || {};

    let platformText = "";
    switch (platform) {
      case "darwin":
        platformText = "macOS";
        break;
      case "ios":
        platformText = "iOS";
        break;
      case "ipados":
        platformText = "iPadOS";
        break;
      case "tvos":
        platformText = "tvOS";
        break;
      default:
        platformText = capitalize(platform); // e.g. Windows, Android
    }

    return (
      <>
        {" "}
        edited setup experience software for {platformText} hosts that enroll to{" "}
        {fleet_id === API_NO_TEAM_ID ? (
          `unassigned`
        ) : (
          <>
            the <b>{fleet_name}</b> fleet
          </>
        )}
        .
      </>
    );
  },
  createdSetupExperienceScript: (activity: IActivity) => {
    const { script_name, fleet_name } = activity.details || {};
    return (
      <>
        {" "}
        added setup experience script <b>{script_name}</b> for{" "}
        {fleet_name ? (
          <>
            the <b>{fleet_name}</b> fleet
          </>
        ) : (
          `unassigned`
        )}
        .
      </>
    );
  },
  deletedSetupExperienceScript: (activity: IActivity) => {
    const { script_name, fleet_name } = activity.details || {};
    return (
      <>
        {" "}
        deleted setup experience script <b>{script_name}</b> for{" "}
        {fleet_name ? (
          <>
            the <b>{fleet_name}</b> fleet
          </>
        ) : (
          `unassigned`
        )}
        .
      </>
    );
  },
  editedHostIdpData: (activity: IActivity) => {
    const { host_display_name, host_idp_username } = activity.details || {};
    const removed = host_idp_username === "";
    return (
      <>
        {removed ? "removed" : "set"} the end user associated with{" "}
        <b>{host_display_name}</b>
        {removed ? "" : <> to {host_idp_username}</>}.
      </>
    );
  },
  createdCert: (activity: IActivity) => {
    const { name, fleet_name } = activity.details || {};
    const teamText = fleet_name ? (
      <>
        assigned to the <b>{fleet_name}</b>
      </>
    ) : (
      <>with no</>
    );

    return (
      <>
        added certificate {name ? <b>{name} </b> : ""}to Android hosts{" "}
        {teamText} fleet.
      </>
    );
  },
  deletedCert: (activity: IActivity) => {
    const { name, fleet_name } = activity.details || {};
    const teamText = fleet_name ? (
      <>
        assigned to the <b>{fleet_name}</b>
      </>
    ) : (
      <>with no</>
    );

    return (
      <>
        deleted certificate {name ? <b>{name} </b> : ""}from Android hosts{" "}
        {teamText} fleet.
      </>
    );
  },
  editedEnrollSecrets: (activity: IActivity, isPremiumTier: boolean) => {
    let { fleet_name } = activity.details || {};
    if (isPremiumTier && !fleet_name) {
      fleet_name = "Unassigned";
    }
    const postFix = fleet_name ? (
      <>
        {" "}
        for <b>{fleet_name}</b>
      </>
    ) : (
      <></>
    );
    return <>edited enroll secrets{postFix}.</>;
  },
  addedMicrosoftEntraTenant: (activity: IActivity) => {
    const tenantId = activity.details?.tenant_id;
    return (
      <> added Microsoft Entra tenant{tenantId ? ` (${tenantId})` : ""}.</>
    );
  },
  deletedMicrosoftEntraTenant: (activity: IActivity) => {
    const tenantId = activity.details?.tenant_id;
    return (
      <> deleted Microsoft Entra tenant{tenantId ? ` (${tenantId})` : ""}.</>
    );
  },
  addedMicrosoftGraphCredential: (activity: IActivity) => {
    const tenantId = activity.details?.tenant_id;
    const suffix = tenantId ? ` (${tenantId})` : "";
    return <> added Microsoft Graph credential{suffix}.</>;
  },
  editedMicrosoftGraphCredential: (activity: IActivity) => {
    const tenantId = activity.details?.tenant_id;
    const suffix = tenantId ? ` (${tenantId})` : "";
    return <> edited Microsoft Graph credential{suffix}.</>;
  },
  deletedMicrosoftGraphCredential: (activity: IActivity) => {
    const tenantId = activity.details?.tenant_id;
    const suffix = tenantId ? ` (${tenantId})` : "";
    return <> deleted Microsoft Graph credential{suffix}.</>;
  },
  addedMicrosoftEntraClientId: (activity: IActivity) => {
    const clientId = activity.details?.client_id;
    return (
      <> added Microsoft Entra client ID{clientId ? ` (${clientId})` : ""}.</>
    );
  },
  deletedMicrosoftEntraClientId: (activity: IActivity) => {
    const clientId = activity.details?.client_id;
    return (
      <> deleted Microsoft Entra client ID{clientId ? ` (${clientId})` : ""}.</>
    );
  },
  clearedPasscode: (activity: IActivity) => {
    return (
      <>
        cleared the passcode on <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  failedEnrollmentRenewalProfile: (activity: IActivity) => {
    return (
      <>
        Fleet&apos;s enrollment profile renewal failed for{" "}
        <b>{activity.details?.host_display_name}</b>.
      </>
    );
  },
  releasedDeviceFromAB: (activity: IActivity) => {
    return (
      <>
        released <b>{activity.details?.host_display_name}</b> from Apple
        Business.
      </>
    );
  },
  notifiedEndUserBeforePatching: (activity: IActivity) => {
    const { details } = activity;
    if (!details) {
      return TAGGED_TEMPLATES.defaultActivityTemplate(activity);
    }
    const {
      host_display_name: hostName,
      software_titles: legacyTitles = [],
      software,
      status,
      time_before: timeBefore,
    } = details;
    const timeLabel = formatNotifyTimeLabel(timeBefore);
    const failed = isNotifyFailure(status);
    const verb = failed ? "failed to notify" : "notified";

    // Prefer the richer `software` field on new activities; fall back to the
    // legacy flat `software_titles` for pre-override activity rows.
    const titleList = renderNotifyTitleList(software ?? legacyTitles);

    return (
      <>
        {" "}
        {verb} end user {timeLabel} before patching
        {titleList && <> {titleList}</>} on{" "}
        <strong>{hostName || "the host"}</strong>.
      </>
    );
  },
  enabledOnlyAppleBusinessEnrollment: () => {
    return <>enabled Apple Business only enrollment for Apple hosts.</>;
  },
  disabledOnlyAppleBusinessEnrollment: () => {
    return <>disabled Apple Business only enrollment for Apple hosts.</>;
  },
  enabledOnlyAndroidZeroTouchEnrollment: () => {
    return <>enabled zero-touch only enrollment for Android hosts.</>;
  },
  disabledOnlyAndroidZeroTouchEnrollment: () => {
    return <>disabled zero-touch only enrollment for Android hosts.</>;
  },
  editedPatchDeadlineSettings: (activity: IActivity) => {
    const { details } = activity;
    if (!details) {
      return TAGGED_TEMPLATES.defaultActivityTemplate(activity);
    }
    const daysLabel = formatWeekdayList(details.days ?? []);
    const time = details.time || "";
    return (
      <>
        {" "}
        edited patch deadline for{" "}
        {details.fleet_name ? (
          <>
            <b>{details.fleet_name}</b> fleet
          </>
        ) : (
          <b>Unassigned</b>
        )}{" "}
        to <b>{daysLabel}</b> at <b>{time}</b>.
      </>
    );
  },
  serviceNowIntegration: (verb: string, activity: IActivity) => {
    const url = activity.details?.url?.replace(/^https:\/\//, "");
    return (
      <>
        {" "}
        {verb} the ServiceNow integration{url ? ` (${url})` : ""}.
      </>
    );
  },
  failedServiceNowSync: () => {
    return <>failed to sync hosts to ServiceNow.</>;
  },
};

const getDetail = (activity: IActivity, isPremiumTier: boolean) => {
  switch (activity.type) {
    case ActivityType.LiveQuery: {
      return TAGGED_TEMPLATES.liveQueryActivityTemplate(activity);
    }
    case ActivityType.AppliedSpecPack: {
      return TAGGED_TEMPLATES.editPackCtlActivityTemplate();
    }
    case ActivityType.AppliedSpecPolicy: {
      return TAGGED_TEMPLATES.editPolicyCtlActivityTemplate();
    }
    case ActivityType.AppliedSpecSavedQuery: {
      return TAGGED_TEMPLATES.editQueryCtlActivityTemplate(activity);
    }
    case ActivityType.AppliedSpecSoftware: {
      return TAGGED_TEMPLATES.editSoftwareCtlActivityTemplate();
    }
    case ActivityType.AppliedSpecFleet: {
      return TAGGED_TEMPLATES.editTeamCtlActivityTemplate(activity);
    }
    case ActivityType.EditedAgentOptions: {
      return TAGGED_TEMPLATES.editAgentOptions(activity);
    }
    case ActivityType.UserAddedBySSO: {
      return TAGGED_TEMPLATES.userAddedBySSOTempalte();
    }
    case ActivityType.UserLoggedIn: {
      return TAGGED_TEMPLATES.userLoggedIn(activity);
    }
    case ActivityType.UserFailedLogin: {
      return TAGGED_TEMPLATES.userFailedLogin(activity);
    }
    case ActivityType.UserMFARequested: {
      return TAGGED_TEMPLATES.userMFARequested(activity);
    }
    case ActivityType.UserCreated: {
      return TAGGED_TEMPLATES.userCreated(activity);
    }
    case ActivityType.UserDeleted: {
      return TAGGED_TEMPLATES.userDeleted(activity);
    }
    case ActivityType.HostDeleted: {
      return TAGGED_TEMPLATES.deletedHost(activity);
    }
    case ActivityType.UserChangedGlobalRole: {
      return TAGGED_TEMPLATES.userChangedGlobalRole(activity, isPremiumTier);
    }
    case ActivityType.UserDeletedGlobalRole: {
      return TAGGED_TEMPLATES.userDeletedGlobalRole(activity, isPremiumTier);
    }
    case ActivityType.UserChangedFleetRole: {
      return TAGGED_TEMPLATES.userChangedTeamRole(activity);
    }
    case ActivityType.UserDeletedFleetRole: {
      return TAGGED_TEMPLATES.userDeletedTeamRole(activity);
    }
    case ActivityType.FleetEnrolled: {
      return TAGGED_TEMPLATES.fleetEnrolled(activity);
    }
    case ActivityType.HostEnrollmentRejected: {
      return TAGGED_TEMPLATES.hostEnrollmentRejected(activity);
    }
    case ActivityType.MdmEnrolled: {
      return TAGGED_TEMPLATES.mdmEnrolled(activity);
    }
    case ActivityType.MdmUnenrolled: {
      return TAGGED_TEMPLATES.mdmUnenrolled(activity);
    }
    case ActivityType.EditedMacosMinVersion: {
      return TAGGED_TEMPLATES.editedAppleosMinVersion("macOS", activity);
    }
    case ActivityType.EditedIosMinVersion: {
      return TAGGED_TEMPLATES.editedAppleosMinVersion("iOS", activity);
    }
    case ActivityType.EditedIpadosMinVersion: {
      return TAGGED_TEMPLATES.editedAppleosMinVersion("iPadOS", activity);
    }
    case ActivityType.EditedTvosMinVersion: {
      return TAGGED_TEMPLATES.editedAppleosMinVersion("tvOS", activity);
    }
    case ActivityType.EnabledMacosUpdateNewHosts: {
      return TAGGED_TEMPLATES.enabledAppleosUpdateNewHosts("macOS", activity);
    }
    case ActivityType.DisabledMacosUpdateNewHosts: {
      return TAGGED_TEMPLATES.disabledAppleosUpdateNewHosts("macOS", activity);
    }
    case ActivityType.ReadHostDiskEncryptionKey: {
      return TAGGED_TEMPLATES.readHostDiskEncryptionKey(activity);
    }
    case ActivityType.RetrievedHostMyDeviceURL: {
      return TAGGED_TEMPLATES.retrievedHostMyDeviceURL(activity);
    }
    case ActivityType.ReadHostRecoveryLockPassword: {
      return TAGGED_TEMPLATES.viewedHostRecoveryLockPassword(activity);
    }
    case ActivityType.SetHostRecoveryLockPassword: {
      return TAGGED_TEMPLATES.setHostRecoveryLockPassword(activity);
    }
    case ActivityType.SetHostGoogleDeviceId: {
      return TAGGED_TEMPLATES.setHostGoogleDeviceId(activity);
    }
    case ActivityType.DeletedHostGoogleDeviceId: {
      return TAGGED_TEMPLATES.deletedHostGoogleDeviceId(activity);
    }
    case ActivityType.RotatedHostRecoveryLockPassword: {
      return TAGGED_TEMPLATES.rotatedHostRecoveryLockPassword(activity);
    }
    case ActivityType.RotatedDiskEncryptionKey: {
      return TAGGED_TEMPLATES.rotatedDiskEncryptionKey(activity);
    }
    case ActivityType.FailedToRotateDiskEncryptionKey: {
      return TAGGED_TEMPLATES.failedToRotateDiskEncryptionKey(activity);
    }
    case ActivityType.EnabledManagedLocalAccount: {
      return TAGGED_TEMPLATES.enabledManagedLocalAccount(activity);
    }
    case ActivityType.DisabledManagedLocalAccount: {
      return TAGGED_TEMPLATES.disabledManagedLocalAccount(activity);
    }
    case ActivityType.ViewedManagedLocalAccount: {
      return TAGGED_TEMPLATES.viewedManagedLocalAccount(activity);
    }
    case ActivityType.ViewedHostUnlockPin: {
      return TAGGED_TEMPLATES.viewedHostUnlockPin(activity);
    }
    case ActivityType.CreatedManagedLocalAccount: {
      return TAGGED_TEMPLATES.createdManagedLocalAccount(activity);
    }
    case ActivityType.RotatedManagedLocalAccountPassword: {
      return TAGGED_TEMPLATES.rotatedManagedLocalAccountPassword(activity);
    }
    case ActivityType.FailedToRotateManagedLocalAccountPassword: {
      return TAGGED_TEMPLATES.failedToRotateManagedLocalAccountPassword(
        activity
      );
    }
    case ActivityType.CreatedAppleOSProfile: {
      return TAGGED_TEMPLATES.createdAppleOSProfile(activity, isPremiumTier);
    }
    case ActivityType.DeletedAppleOSProfile: {
      return TAGGED_TEMPLATES.deletedAppleOSProfile(activity, isPremiumTier);
    }
    case ActivityType.EditedAppleOSProfile: {
      return TAGGED_TEMPLATES.editedAppleOSProfile(activity, isPremiumTier);
    }
    case ActivityType.CreatedAndroidProfile: {
      return TAGGED_TEMPLATES.createdAndroidProfile(activity, isPremiumTier);
    }
    case ActivityType.DeletedAndroidProfile: {
      return TAGGED_TEMPLATES.deletedAndroidProfile(activity, isPremiumTier);
    }
    case ActivityType.EditedAndroidProfile: {
      return TAGGED_TEMPLATES.editedAndroidProfile(activity, isPremiumTier);
    }
    case ActivityType.EditedAndroidCertificate: {
      return TAGGED_TEMPLATES.editedAndroidCertificate(activity, isPremiumTier);
    }
    case ActivityType.ResentCertificate: {
      return TAGGED_TEMPLATES.resentCertificate(activity);
    }
    case ActivityType.AddedNdesScepProxy: {
      return TAGGED_TEMPLATES.addedCertificateAuthority("NDES");
    }
    case ActivityType.DeletedNdesScepProxy: {
      return TAGGED_TEMPLATES.deletedCertificateAuthority("NDES");
    }
    case ActivityType.EditedNdesScepProxy: {
      return TAGGED_TEMPLATES.editedCertificateAuthority("NDES");
    }
    case ActivityType.AddedCustomScepProxy:
    case ActivityType.AddedDigicert:
    case ActivityType.AddedEJBCA:
    case ActivityType.AddedHydrant:
    case ActivityType.AddedCustomESTProxy:
    case ActivityType.AddedSmallstep:
    case ActivityType.AddedGoogleCAS: {
      return TAGGED_TEMPLATES.addedCertificateAuthority(activity.details?.name);
    }
    case ActivityType.DeletedCustomScepProxy:
    case ActivityType.DeletedDigicert:
    case ActivityType.DeletedEJBCA:
    case ActivityType.DeletedHydrant:
    case ActivityType.DeletedCustomESTProxy:
    case ActivityType.DeletedSmallstep:
    case ActivityType.DeletedGoogleCAS: {
      return TAGGED_TEMPLATES.deletedCertificateAuthority(
        activity.details?.name
      );
    }
    case ActivityType.EditedCustomScepProxy:
    case ActivityType.EditedDigicert:
    case ActivityType.EditedEJBCA:
    case ActivityType.EditedHydrant:
    case ActivityType.EditedCustomESTProxy:
    case ActivityType.EditedSmallstep:
    case ActivityType.EditedGoogleCAS: {
      return TAGGED_TEMPLATES.editedCertificateAuthority(
        activity.details?.name
      );
    }
    case ActivityType.CreatedWindowsProfile: {
      return TAGGED_TEMPLATES.createdWindowsProfile(activity, isPremiumTier);
    }
    case ActivityType.DeletedWindowsProfile: {
      return TAGGED_TEMPLATES.deletedWindowsProfile(activity, isPremiumTier);
    }
    case ActivityType.EditedWindowsProfile: {
      return TAGGED_TEMPLATES.editedWindowsProfile(activity, isPremiumTier);
    }
    case ActivityType.EditedDiskEncryptionSettings: {
      return TAGGED_TEMPLATES.editedDiskEncryptionSettings(activity);
    }
    case ActivityType.EnabledRecoveryLockPasswords: {
      return TAGGED_TEMPLATES.enabledRecoveryLockPasswords(activity);
    }
    case ActivityType.DisabledRecoveryLockPasswords: {
      return TAGGED_TEMPLATES.disabledRecoveryLockPasswords(activity);
    }
    case ActivityType.AddedBootstrapPackage: {
      return TAGGED_TEMPLATES.addedMDMBootstrapPackage(activity);
    }
    case ActivityType.DeletedBootstrapPackage: {
      return TAGGED_TEMPLATES.deletedMDMBootstrapPackage(activity);
    }
    case ActivityType.AddedEndUserAgreement: {
      return TAGGED_TEMPLATES.addedEndUserAgreement(activity);
    }
    case ActivityType.DeletedEndUserAgreement: {
      return TAGGED_TEMPLATES.deletedEndUserAgreement(activity);
    }
    case ActivityType.ChangedMacOSSetupAssistant: {
      return TAGGED_TEMPLATES.changedMacOSSetupAssistant(activity);
    }
    case ActivityType.DeletedMacOSSetupAssistant: {
      return TAGGED_TEMPLATES.deletedMacOSSetupAssistant(activity);
    }
    case ActivityType.EnabledMacOSSetupEndUserAuth: {
      return TAGGED_TEMPLATES.enabledMacOSSetupEndUserAuth(activity);
    }
    case ActivityType.DisabledMacOSSetupEndUserAuth: {
      return TAGGED_TEMPLATES.disabledMacOSSetupEndUserAuth(activity);
    }
    case ActivityType.EnabledHistoricalDataset: {
      return TAGGED_TEMPLATES.enabledHistoricalDataset(activity);
    }
    case ActivityType.DisabledHistoricalDataset: {
      return TAGGED_TEMPLATES.disabledHistoricalDataset(activity);
    }
    case ActivityType.TransferredHosts: {
      return TAGGED_TEMPLATES.transferredHosts(activity);
    }
    case ActivityType.EnabledWindowsMdm: {
      return TAGGED_TEMPLATES.enabledWindowsMdm();
    }
    case ActivityType.DisabledWindowsMdm: {
      return TAGGED_TEMPLATES.disabledWindowsMdm();
    }
    case ActivityType.EnabledGitOpsMode: {
      return TAGGED_TEMPLATES.enabledGitOpsMode();
    }
    case ActivityType.DisabledGitOpsMode: {
      return TAGGED_TEMPLATES.disabledGitOpsMode();
    }
    case ActivityType.EnabledSSOFleetDesktop: {
      return TAGGED_TEMPLATES.ssoFleetDesktop("enabled");
    }
    case ActivityType.DisabledSSOFleetDesktop: {
      return TAGGED_TEMPLATES.ssoFleetDesktop("disabled");
    }
    case ActivityType.EnabledGitOpsException: {
      return TAGGED_TEMPLATES.enabledGitOpsException(activity);
    }
    case ActivityType.DisabledGitOpsException: {
      return TAGGED_TEMPLATES.disabledGitOpsException(activity);
    }
    case ActivityType.EnabledWindowsMdmMigration: {
      return TAGGED_TEMPLATES.enabledWindowsMdmMigration();
    }
    case ActivityType.DisabledWindowsMdmMigration: {
      return TAGGED_TEMPLATES.disabledWindowsMdmMigration();
    }
    case ActivityType.EditedWindowsEnrollmentDefaultFleet: {
      return TAGGED_TEMPLATES.editedWindowsEnrollmentDefaultFleet(activity);
    }
    case ActivityType.RanCustomMdmCommand: {
      return TAGGED_TEMPLATES.ranCustomMdmCommand(activity);
    }
    case ActivityType.RanScript: {
      return TAGGED_TEMPLATES.ranScript(activity);
    }
    case ActivityType.RanScriptBatch: {
      return TAGGED_TEMPLATES.ranScriptBatch(activity);
    }
    case ActivityType.ScheduledScriptBatch: {
      return TAGGED_TEMPLATES.scheduledScriptBatch(activity);
    }
    case ActivityType.CanceledScriptBatch: {
      return TAGGED_TEMPLATES.canceledScriptBatch(activity);
    }
    case ActivityType.AddedScript: {
      return TAGGED_TEMPLATES.addedScript(activity);
    }
    case ActivityType.UpdatedScript: {
      return TAGGED_TEMPLATES.updatedScript(activity);
    }
    case ActivityType.DeletedScript: {
      return TAGGED_TEMPLATES.deletedScript(activity);
    }
    case ActivityType.EditedScript: {
      return TAGGED_TEMPLATES.editedScript(activity);
    }
    case ActivityType.EditedWindowsUpdates: {
      return TAGGED_TEMPLATES.editedWindowsUpdates(activity);
    }
    case ActivityType.DeletedMultipleSavedQuery: {
      return TAGGED_TEMPLATES.deletedMultipleSavedQuery(activity);
    }
    case ActivityType.LockedHost: {
      return TAGGED_TEMPLATES.lockedHost(activity);
    }
    case ActivityType.UnlockedHost: {
      return TAGGED_TEMPLATES.unlockedHost(activity);
    }
    case ActivityType.WipedHost: {
      return TAGGED_TEMPLATES.wipedHost(activity);
    }
    case ActivityType.ResetHost: {
      return TAGGED_TEMPLATES.resetHost(activity);
    }
    case ActivityType.FailedWipe: {
      return TAGGED_TEMPLATES.failedWipe(activity);
    }
    case ActivityType.FailedReset: {
      return TAGGED_TEMPLATES.failedReset(activity);
    }
    case ActivityType.CreatedDeclarationProfile: {
      return TAGGED_TEMPLATES.createdDeclarationProfile(
        activity,
        isPremiumTier
      );
    }
    case ActivityType.DeletedDeclarationProfile: {
      return TAGGED_TEMPLATES.deletedDeclarationProfile(
        activity,
        isPremiumTier
      );
    }
    case ActivityType.EditedDeclarationProfile: {
      return TAGGED_TEMPLATES.editedDeclarationProfile(activity, isPremiumTier);
    }
    case ActivityType.ResentConfigurationProfile: {
      return TAGGED_TEMPLATES.resentConfigProfile(activity);
    }
    case ActivityType.InstalledOptInConfigurationProfile:
    case ActivityType.UninstalledOptInConfigurationProfile: {
      return TAGGED_TEMPLATES.optInConfigProfile(activity);
    }
    case ActivityType.ResentConfigurationProfileBatch: {
      return TAGGED_TEMPLATES.resentConfigProfileBatch(activity);
    }
    case ActivityType.AddedSoftware: {
      return TAGGED_TEMPLATES.addedSoftware(activity);
    }
    case ActivityType.EditedSoftware: {
      return TAGGED_TEMPLATES.editedSoftware(activity);
    }
    case ActivityType.DeletedSoftware: {
      return TAGGED_TEMPLATES.deletedSoftware(activity);
    }
    case ActivityType.ChangedOrgLogo: {
      return TAGGED_TEMPLATES.changedOrgLogo(activity);
    }
    case ActivityType.DeletedOrgLogo: {
      return TAGGED_TEMPLATES.deletedOrgLogo(activity);
    }
    case ActivityType.InstalledSoftware: {
      return TAGGED_TEMPLATES.installedSoftware(activity);
    }
    case ActivityType.InstalledAllSelfServiceSoftware: {
      return TAGGED_TEMPLATES.installedAllSelfServiceSoftware(activity);
    }
    case ActivityType.UninstalledSoftware:
    case ActivityType.UninstalledAppStoreApp: {
      return TAGGED_TEMPLATES.uninstalledSoftware(activity);
    }
    case ActivityType.AddedAppStoreApp: {
      return TAGGED_TEMPLATES.addedAppStoreApp(activity);
    }
    case ActivityType.EditedAppStoreApp: {
      return TAGGED_TEMPLATES.editedAppStoreApp(activity);
    }
    case ActivityType.DeletedAppStoreApp: {
      return TAGGED_TEMPLATES.deletedAppStoreApp(activity);
    }
    case ActivityType.AddedSelfServiceCategory: {
      return TAGGED_TEMPLATES.selfServiceCategory("added", "to")(activity);
    }
    case ActivityType.EditedSelfServiceCategory: {
      return TAGGED_TEMPLATES.selfServiceCategory("edited", "in")(activity);
    }
    case ActivityType.DeletedSelfServiceCategory: {
      return TAGGED_TEMPLATES.selfServiceCategory("deleted", "from")(activity);
    }
    case ActivityType.InstalledAppStoreApp: {
      return TAGGED_TEMPLATES.installedSoftware(activity);
    }
    case ActivityType.EnabledVpp: {
      return TAGGED_TEMPLATES.enabledVpp(activity);
    }
    case ActivityType.DisabledVpp: {
      return TAGGED_TEMPLATES.disabledVpp(activity);
    }
    case ActivityType.EnabledActivityAutomations: {
      return TAGGED_TEMPLATES.enabledActivityAutomations();
    }
    case ActivityType.EditedActivityAutomations: {
      return TAGGED_TEMPLATES.editedActivityAutomations();
    }
    case ActivityType.DisabledActivityAutomations: {
      return TAGGED_TEMPLATES.disabledActivityAutomations();
    }
    case ActivityType.EnabledAndroidMdm: {
      return TAGGED_TEMPLATES.enabledAndroidMdm();
    }
    case ActivityType.DisabledAndroidMdm: {
      return TAGGED_TEMPLATES.disabledAndroidMdm();
    }
    case ActivityType.EditedAccountProvisioning: {
      return TAGGED_TEMPLATES.editedAccountProvisioning();
    }
    case ActivityType.ConfiguredMSEntraConditionalAccess: {
      return TAGGED_TEMPLATES.configuredMSEntraConditionalAccess();
    }
    case ActivityType.EditedMSEntraConditionalAccess: {
      return TAGGED_TEMPLATES.editedMSEntraConditionalAccess();
    }
    case ActivityType.DeletedMSEntraConditionalAccess: {
      return TAGGED_TEMPLATES.deletedMSEntraConditionalAccess();
    }
    case ActivityType.AddedConditionalAccessGoogle: {
      return TAGGED_TEMPLATES.addedConditionalAccessGoogle();
    }
    case ActivityType.EditedConditionalAccessGoogle: {
      return TAGGED_TEMPLATES.editedConditionalAccessGoogle();
    }
    case ActivityType.DeletedConditionalAccessGoogle: {
      return TAGGED_TEMPLATES.deletedConditionalAccessGoogle();
    }
    case ActivityType.AddedConditionalAccessOkta: {
      return TAGGED_TEMPLATES.addedConditionalAccessOkta();
    }
    case ActivityType.DeletedConditionalAccessOkta: {
      return TAGGED_TEMPLATES.deletedConditionalAccessOkta();
    }
    case ActivityType.AddedGoogleWorkspaceIntegration: {
      return TAGGED_TEMPLATES.googleWorkspaceIntegration("added")(activity);
    }
    case ActivityType.EditedGoogleWorkspaceIntegration: {
      return TAGGED_TEMPLATES.googleWorkspaceIntegration("edited")(activity);
    }
    case ActivityType.DeletedGoogleWorkspaceIntegration: {
      return TAGGED_TEMPLATES.googleWorkspaceIntegration("deleted")(activity);
    }
    case ActivityType.UpdatedConditionalAccessBypass: {
      return TAGGED_TEMPLATES.updatedConditionalAccessBypass();
    }
    case ActivityType.EnabledConditionalAccessAutomations: {
      return TAGGED_TEMPLATES.enabledConditionalAccessAutomations(activity);
    }
    case ActivityType.HostBypassedConditionalAccess: {
      return TAGGED_TEMPLATES.hostBypassedConditionalAccess(activity);
    }
    case ActivityType.DisabledConditionalAccessAutomations: {
      return TAGGED_TEMPLATES.disabledConditionalAccessAutomations(activity);
    }
    case ActivityType.CanceledRunScript: {
      return TAGGED_TEMPLATES.canceledRunScript(activity);
    }
    case ActivityType.CanceledMdmCommand: {
      return TAGGED_TEMPLATES.canceledMdmCommand(activity);
    }
    case ActivityType.CanceledInstallSoftware:
    case ActivityType.CanceledInstallAppStoreApp: {
      return TAGGED_TEMPLATES.canceledInstallSoftware(activity);
    }
    case ActivityType.CanceledUninstallSoftware:
    case ActivityType.CanceledUninstallAppStoreApp: {
      return TAGGED_TEMPLATES.canceledUninstallSoftware(activity);
    }
    case ActivityType.CanceledSetupExperience: {
      return TAGGED_TEMPLATES.canceledSetupExperience(activity);
    }
    case ActivityType.CreatedSavedQuery: {
      return TAGGED_TEMPLATES.createdSavedQuery(activity);
    }
    case ActivityType.EditedSavedQuery: {
      return TAGGED_TEMPLATES.editedSavedQuery(activity);
    }
    case ActivityType.DeletedSavedQuery: {
      return TAGGED_TEMPLATES.deletedSavedQuery(activity);
    }
    case ActivityType.CreatedPolicy: {
      return TAGGED_TEMPLATES.createdPolicy(activity);
    }
    case ActivityType.EditedPolicy: {
      return TAGGED_TEMPLATES.editedPolicy(activity);
    }
    case ActivityType.DeletedPolicy: {
      return TAGGED_TEMPLATES.deletedPolicy(activity);
    }
    case ActivityType.ResetPolicy: {
      return TAGGED_TEMPLATES.resetPolicy(activity);
    }
    case ActivityType.CreatedLabel: {
      return TAGGED_TEMPLATES.createdLabel(activity);
    }
    case ActivityType.EditedLabel: {
      return TAGGED_TEMPLATES.editedLabel(activity);
    }
    case ActivityType.DeletedLabel: {
      return TAGGED_TEMPLATES.deletedLabel(activity);
    }
    case ActivityType.AddedLabelToHost: {
      return TAGGED_TEMPLATES.addedLabelToHost(activity);
    }
    case ActivityType.RemovedLabelFromHost: {
      return TAGGED_TEMPLATES.removedLabelFromHost(activity);
    }
    case ActivityType.EscrowedDiskEncryptionKey: {
      return TAGGED_TEMPLATES.escrowedDiskEncryptionKey(activity);
    }
    case ActivityType.CreatedDiskEncryptionPIN: {
      return TAGGED_TEMPLATES.createdDiskEncryptionPIN(activity);
    }
    case ActivityType.BoundHostToIdpAccount: {
      return TAGGED_TEMPLATES.boundHostToIdpAccount(activity);
    }
    case ActivityType.UnboundHostFromIdpAccount: {
      return TAGGED_TEMPLATES.unboundHostFromIdpAccount(activity);
    }
    case ActivityType.RefusedHostIdpAccountChange: {
      return TAGGED_TEMPLATES.refusedHostIdpAccountChange(activity);
    }
    case ActivityType.CreatedCustomVariable: {
      return TAGGED_TEMPLATES.createdCustomVariable(activity);
    }
    case ActivityType.UpdatedCustomVariable: {
      return TAGGED_TEMPLATES.updatedCustomVariable(activity);
    }
    case ActivityType.DeletedCustomVariable: {
      return TAGGED_TEMPLATES.deletedCustomVariable(activity);
    }
    case ActivityType.CreatedCustomHostVital: {
      return TAGGED_TEMPLATES.createdCustomHostVital(activity);
    }
    case ActivityType.EditedCustomHostVital: {
      return TAGGED_TEMPLATES.editedCustomHostVital(activity);
    }
    case ActivityType.DeletedCustomHostVital: {
      return TAGGED_TEMPLATES.deletedCustomHostVital(activity);
    }
    case ActivityType.ChangedAIProvider: {
      return TAGGED_TEMPLATES.changedAIProvider(activity);
    }
    case ActivityType.EditedCustomAIProvider: {
      return TAGGED_TEMPLATES.editedCustomAIProvider();
    }
    case ActivityType.EditedSetupExperienceSoftware: {
      return TAGGED_TEMPLATES.editedSetupExperienceSoftware(activity);
    }
    case ActivityType.CreatedSetupExperienceScript: {
      return TAGGED_TEMPLATES.createdSetupExperienceScript(activity);
    }
    case ActivityType.DeletedSetupExperienceScript: {
      return TAGGED_TEMPLATES.deletedSetupExperienceScript(activity);
    }
    case ActivityType.EditedHostIdpData: {
      return TAGGED_TEMPLATES.editedHostIdpData(activity);
    }
    case ActivityType.AddedCertificate: {
      return TAGGED_TEMPLATES.createdCert(activity);
    }
    case ActivityType.DeletedCertificate: {
      return TAGGED_TEMPLATES.deletedCert(activity);
    }
    case ActivityType.EditedEnrollSecrets: {
      return TAGGED_TEMPLATES.editedEnrollSecrets(activity, isPremiumTier);
    }
    case ActivityType.AddedMicrosoftEntraTenant: {
      return TAGGED_TEMPLATES.addedMicrosoftEntraTenant(activity);
    }
    case ActivityType.DeletedMicrosoftEntraTenant: {
      return TAGGED_TEMPLATES.deletedMicrosoftEntraTenant(activity);
    }
    case ActivityType.AddedMicrosoftEntraClientId: {
      return TAGGED_TEMPLATES.addedMicrosoftEntraClientId(activity);
    }
    case ActivityType.DeletedMicrosoftEntraClientId: {
      return TAGGED_TEMPLATES.deletedMicrosoftEntraClientId(activity);
    }
    case ActivityType.AddedMicrosoftGraphCredential: {
      return TAGGED_TEMPLATES.addedMicrosoftGraphCredential(activity);
    }
    case ActivityType.EditedMicrosoftGraphCredential: {
      return TAGGED_TEMPLATES.editedMicrosoftGraphCredential(activity);
    }
    case ActivityType.DeletedMicrosoftGraphCredential: {
      return TAGGED_TEMPLATES.deletedMicrosoftGraphCredential(activity);
    }
    case ActivityType.ClearedPasscode: {
      return TAGGED_TEMPLATES.clearedPasscode(activity);
    }
    case ActivityType.FailedEnrollmentProfileRenewal: {
      return TAGGED_TEMPLATES.failedEnrollmentRenewalProfile(activity);
    }
    case ActivityType.ReleasedDeviceFromAB: {
      return TAGGED_TEMPLATES.releasedDeviceFromAB(activity);
    }
    case ActivityType.NotifiedEndUserBeforePatching: {
      return TAGGED_TEMPLATES.notifiedEndUserBeforePatching(activity);
    }
    case ActivityType.EditedPatchDeadlineSettings: {
      return TAGGED_TEMPLATES.editedPatchDeadlineSettings(activity);
    }
    case ActivityType.EnabledAppleBusinessOnlyEnrollment: {
      return TAGGED_TEMPLATES.enabledOnlyAppleBusinessEnrollment();
    }
    case ActivityType.DisabledAppleBusinessOnlyEnrollment: {
      return TAGGED_TEMPLATES.disabledOnlyAppleBusinessEnrollment();
    }
    case ActivityType.EnabledAndroidZeroTouchOnlyEnrollment: {
      return TAGGED_TEMPLATES.enabledOnlyAndroidZeroTouchEnrollment();
    }
    case ActivityType.DisabledAndroidZeroTouchOnlyEnrollment: {
      return TAGGED_TEMPLATES.disabledOnlyAndroidZeroTouchEnrollment();
    }
    case ActivityType.AddedServiceNowIntegration: {
      return TAGGED_TEMPLATES.serviceNowIntegration("added", activity);
    }
    case ActivityType.EditedServiceNowIntegration: {
      return TAGGED_TEMPLATES.serviceNowIntegration("edited", activity);
    }
    case ActivityType.DeletedServiceNowIntegration: {
      return TAGGED_TEMPLATES.serviceNowIntegration("deleted", activity);
    }
    case ActivityType.FailedServiceNowSync: {
      return TAGGED_TEMPLATES.failedServiceNowSync();
    }
    default: {
      return TAGGED_TEMPLATES.defaultActivityTemplate(activity);
    }
  }
};

interface IActivityItemProps {
  activity: IActivity;
  isPremiumTier: boolean;

  /** A handler for handling clicking on the details of an activity. Not all
   * activites have more details so this is optional. An example of additional
   * details is showing the query for a live query action.
   */
  onDetailsClick?: ShowActivityDetailsHandler;
}

const GlobalActivityItem = ({
  activity,
  isPremiumTier,
  onDetailsClick = noop,
}: IActivityItemProps) => {
  const hasDetails =
    ACTIVITIES_WITH_DETAILS.has(activity.type) &&
    (isPremiumTier || !PREMIUM_ONLY_DETAIL_ACTIVITIES.has(activity.type));

  const renderActivityPrefix = () => {
    const DEFAULT_ACTOR_DISPLAY = (
      <b>{activity.fleet_initiated ? "Fleet" : activity.actor_full_name} </b>
    );

    switch (activity.type) {
      case ActivityType.UserChangedGlobalRole:
      case ActivityType.UserDeletedGlobalRole:
      case ActivityType.UserChangedFleetRole:
      case ActivityType.UserDeletedFleetRole:
        return isPassiveRoleActivity(activity) ? (
          <b>{activity.details?.user_email} </b>
        ) : (
          DEFAULT_ACTOR_DISPLAY
        );
      case ActivityType.InstalledSoftware:
      case ActivityType.UninstalledSoftware:
      case ActivityType.InstalledAppStoreApp:
      case ActivityType.UninstalledAppStoreApp:
        // Self-service activities render as a passive-voice sentence in the
        // template (e.g. "<title> was installed on <host> (self-service).")
        // without an actor prefix.
        if (activity.details?.self_service) return null;
        // Auto-update installs are Fleet-initiated even if the stored actor
        // says otherwise (e.g. legacy rows written before the fleet_initiated
        // flag was wired up).
        if (activity.details?.from_auto_update) return <b>Fleet </b>;
        // A missing actor here means the initiating admin has been deleted
        // since the install was queued (the LEFT JOIN on users returns nil).
        // Trim so whitespace-only names also count as missing. Fall back to
        // Fleet so the sentence doesn't render as a blank actor.
        if (!activity.actor_full_name?.trim()) return <b>Fleet </b>;
        return DEFAULT_ACTOR_DISPLAY;
      case ActivityType.InstalledAllSelfServiceSoftware:
        // The template carries the "End user" subject for this roll-up.
        return null;
      case ActivityType.InstalledOptInConfigurationProfile:
      case ActivityType.UninstalledOptInConfigurationProfile:
        return activity.details?.self_service ? null : DEFAULT_ACTOR_DISPLAY;
      case ActivityType.CreatedDiskEncryptionPIN:
        // The template carries the "End user" subject for this roll-up.
        return null;
      case ActivityType.UserMFARequested:
        // The template carries its own "Somebody"/"Somebody using <email>"
        // subject, so no actor-name prefix should be rendered.
        return null;
      case ActivityType.FailedWipe:
      case ActivityType.FailedReset:
      case ActivityType.FailedEnrollmentProfileRenewal:
        // The template is a full sentence reported by the host.
        return null;
      // these activities have more complicated logic to
      // determine if we display the actor name so we will handle that in the
      // template function
      case ActivityType.FleetEnrolled:
      case ActivityType.MdmUnenrolled:
      case ActivityType.MdmEnrolled:
      case ActivityType.ResentConfigurationProfile:
        return null;
      default:
        return DEFAULT_ACTOR_DISPLAY;
    }
  };

  return (
    <ActivityItem
      activity={activity}
      hideCancel
      hideShowDetails={!hasDetails}
      onShowDetails={onDetailsClick}
      className={baseClass}
    >
      {renderActivityPrefix()}
      {getDetail(activity, isPremiumTier)}
    </ActivityItem>
  );
};

export default GlobalActivityItem;
