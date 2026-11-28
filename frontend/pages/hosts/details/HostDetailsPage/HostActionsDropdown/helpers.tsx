import { cloneDeep } from "lodash";
import React from "react";

import { IDropdownOption } from "interfaces/dropdownOption";
import { RecoveryLockPasswordStatus } from "interfaces/host";
import {
  isAndroidBYO,
  isAndroidCOBO,
  isAutomaticDeviceEnrollment,
  isPersonalEnrollment,
  MdmEnrollmentStatus,
} from "interfaces/mdm";
import {
  isLinuxLike,
  isAppleDevice,
  isMacOS,
  isMobilePlatform,
  isAndroid,
  isIPadOrIPhone,
  isWindows,
} from "interfaces/platform";
import { isScriptSupportedPlatform } from "interfaces/script";

import {
  HostMdmDeviceStatusUIState,
  isDeviceStatusUpdating,
} from "../../helpers";

const DEFAULT_OPTIONS = [
  {
    label: "Transfer",
    value: "transfer",
    disabled: false,
    premiumOnly: true,
  },
  {
    label: "Live report",
    value: "query",
    disabled: false,
  },
  {
    label: "Run script",
    value: "runScript",
    disabled: false,
  },
  {
    label: "Show disk encryption key",
    value: "diskEncryption",
    disabled: false,
  },
  {
    label: "Show Recovery Lock password",
    value: "recoveryLockPassword",
    disabled: false,
  },
  {
    label: "Show managed account",
    value: "managedAccount",
    disabled: false,
  },
  {
    label: "Release from Apple Business",
    value: "releaseFromAB",
    disabled: false,
  },
  {
    label: "Cancel sign-in screen setup",
    value: "cancelWindowsZeroTouch",
    disabled: false,
  },
  {
    label: "Turn off MDM",
    value: "mdmOff",
    disabled: false,
  },
  {
    label: "Lock",
    value: "lock",
    disabled: false,
  },
  {
    label: "View unlock PIN",
    value: "viewUnlockPin",
    disabled: false,
  },
  {
    label: "Wipe",
    value: "wipe",
    disabled: false,
  },
  {
    label: "Reset",
    value: "reset",
    disabled: false,
  },
  {
    label: "Unlock",
    value: "unlock",
    disabled: false,
  },
  {
    label: "Clear passcode",
    value: "clearPasscode",
    disabled: false,
  },
  {
    label: "Delete",
    disabled: false,
    value: "delete",
  },
] as const;

interface IHostActionConfigOptions {
  hostPlatform: string;
  hostCpuType: string;
  isPremiumTier: boolean;
  isGlobalAdmin: boolean;
  isGlobalMaintainer: boolean;
  isGlobalObserver: boolean;
  isGlobalTechnician: boolean;
  isTeamAdmin: boolean;
  isTeamMaintainer: boolean;
  isTeamTechnician: boolean;
  isTeamObserver: boolean;
  isHostOnline: boolean;
  isEnrolledInMdm: boolean;
  isConnectedToFleetMdm?: boolean;
  isDEPAssignedToFleet: boolean;
  isMacMdmEnabledAndConfigured: boolean;
  isAppleBusinessEnabledAndConfigured: boolean;
  isWindowsMdmEnabledAndConfigured: boolean;
  isAndroidMdmEnabledAndConfigured: boolean;
  isEncryptionKeyAvailable: boolean;
  isEncryptionKeyArchived: boolean;
  hostMdmDeviceStatus: HostMdmDeviceStatusUIState;
  hostScriptsEnabled: boolean | null;
  isPrimoMode: boolean;
  hostMdmEnrollmentStatus: MdmEnrollmentStatus | null;
  isRecoveryLockPasswordEnabled: boolean;
  diskEncryptionProfileStatus: string | null | undefined;
  recoveryLockPasswordAvailable: boolean;
  recoveryLockPasswordStatus: RecoveryLockPasswordStatus | undefined;
  isManagedLocalAccountEnabled: boolean;
  managedAccountStatus: string | null | undefined;
  managedAccountDetail: string | undefined;
  managedAccountPasswordAvailable: boolean;
  /**
   * BYOD permission gates (issue #23242). Undefined when the host's stored
   * AccessRights are not yet known; treat undefined as "allowed" to preserve
   * pre-feature behavior.
   */
  wipeAllowed?: boolean;
  lockAllowed?: boolean;
  clearPasscodeAllowed?: boolean;
  unlockPinAvailable?: boolean;
  windowsZeroTouchStatus?: string;
}

const canTransferTeam = (config: IHostActionConfigOptions) => {
  const {
    isPremiumTier,
    isGlobalAdmin,
    isGlobalMaintainer,
    isGlobalTechnician,
    isPrimoMode,
  } = config;
  return (
    isPremiumTier &&
    (isGlobalAdmin || isGlobalMaintainer || isGlobalTechnician) &&
    !isPrimoMode
  );
};

const canTurnOffMdm = (config: IHostActionConfigOptions) => {
  const {
    hostPlatform,
    hostMdmEnrollmentStatus,
    isGlobalAdmin,
    isGlobalMaintainer,
    isTeamAdmin,
    isTeamMaintainer,
    isEnrolledInMdm,
    isConnectedToFleetMdm,
    isMacMdmEnabledAndConfigured,
    isAndroidMdmEnabledAndConfigured,
  } = config;
  // Android: Unenroll is BYO-only per Figma (#41683). COBO admins use Wipe instead.
  const isAndroidWithUnenroll =
    isAndroid(hostPlatform) &&
    isAndroidMdmEnabledAndConfigured &&
    isAndroidBYO(hostMdmEnrollmentStatus);

  return (
    (isAndroidWithUnenroll ||
      (isAppleDevice(hostPlatform) && isMacMdmEnabledAndConfigured)) &&
    isEnrolledInMdm &&
    isConnectedToFleetMdm &&
    (isGlobalAdmin || isGlobalMaintainer || isTeamAdmin || isTeamMaintainer)
  );
};

const canQueryHost = ({ hostPlatform }: IHostActionConfigOptions) => {
  // cannot query iOS, iPadOS, or Android hosts
  return !isMobilePlatform(hostPlatform);
};

const canLockHost = ({
  isPremiumTier,
  hostPlatform,
  isMacMdmEnabledAndConfigured,
  isAndroidMdmEnabledAndConfigured,
  isEnrolledInMdm,
  isConnectedToFleetMdm,
  isGlobalAdmin,
  isGlobalMaintainer,
  isTeamAdmin,
  isTeamMaintainer,
  hostMdmEnrollmentStatus,
}: IHostActionConfigOptions) => {
  // apple device hosts can be locked if they are enrolled in MDM and the MDM is enabled
  const isLockableMacOSDevice =
    hostPlatform === "darwin" &&
    isConnectedToFleetMdm &&
    isMacMdmEnabledAndConfigured &&
    isEnrolledInMdm;

  // ios and ipad devices can be locked if they are company owned enrollment in MDM,
  // meaning they have to be enrolled via automated device enrollment (ADE)
  const isLockableIosOrIpadDevice =
    isIPadOrIPhone(hostPlatform) &&
    isAutomaticDeviceEnrollment(hostMdmEnrollmentStatus) &&
    isConnectedToFleetMdm &&
    isMacMdmEnabledAndConfigured &&
    isEnrolledInMdm;

  // Android hosts (both BYO and COBO) can be locked when MDM is on.
  const isLockableAndroidDevice =
    isAndroid(hostPlatform) &&
    isAndroidMdmEnabledAndConfigured &&
    isConnectedToFleetMdm &&
    isEnrolledInMdm;

  return (
    isPremiumTier &&
    (hostPlatform === "windows" ||
      isLinuxLike(hostPlatform) ||
      isLockableMacOSDevice ||
      isLockableIosOrIpadDevice ||
      isLockableAndroidDevice) &&
    (isGlobalAdmin || isGlobalMaintainer || isTeamAdmin || isTeamMaintainer)
  );
};

const canWipeHost = ({
  isPremiumTier,
  isGlobalAdmin,
  isGlobalMaintainer,
  isTeamAdmin,
  isTeamMaintainer,
  isConnectedToFleetMdm,
  isEnrolledInMdm,
  isMacMdmEnabledAndConfigured,
  isWindowsMdmEnabledAndConfigured,
  isAndroidMdmEnabledAndConfigured,
  hostPlatform,
  hostMdmEnrollmentStatus,
}: IHostActionConfigOptions) => {
  const hostMdmEnabled =
    (isAppleDevice(hostPlatform) && isMacMdmEnabledAndConfigured) ||
    (hostPlatform === "windows" && isWindowsMdmEnabledAndConfigured);

  // Windows and Apple devices (i.e. macOS, iOS, iPadOS, windows) have the same
  // conditions and can be wiped if they are enrolled in MDM and the MDM is enabled.
  const canWipeWindowsOrAppleOS =
    hostMdmEnabled && isConnectedToFleetMdm && isEnrolledInMdm;

  // Personal (BYOD) iOS and iPadOS hosts cannot be wiped.
  const isPersonalIosOrIpadosDevice =
    isIPadOrIPhone(hostPlatform) &&
    isPersonalEnrollment(hostMdmEnrollmentStatus);

  // Android: Wipe is COBO-only. COBO maps to enrollment_status="On (automatic)" today (matching
  // the generated-column rule enrolled=1 AND installed_from_dep=1 AND is_personal_enrollment=0).
  // Explicit allow-list via isAndroidCOBO so unrelated statuses ("On (manual)", "Pending", "Off")
  // aren't accidentally permitted.
  const canWipeAndroid =
    isAndroid(hostPlatform) &&
    isAndroidMdmEnabledAndConfigured &&
    isConnectedToFleetMdm &&
    isEnrolledInMdm &&
    isAndroidCOBO(hostMdmEnrollmentStatus);

  // Wipe is a Fleet Premium feature for macOS, Windows, Linux and iOS/iPadOS, but is available on Fleet Free for
  // Android (COBO) hosts. canWipeAndroid is already gated to Android COBO, so OR-ing it with isPremiumTier keeps the
  // other platforms Premium-only.
  return (
    (isPremiumTier || canWipeAndroid) &&
    !isPersonalIosOrIpadosDevice &&
    (isLinuxLike(hostPlatform) || canWipeWindowsOrAppleOS || canWipeAndroid) &&
    (isGlobalAdmin || isGlobalMaintainer || isTeamAdmin || isTeamMaintainer)
  );
};

// Reset (erase but keep provisioning packages) is Windows-only for now; otherwise it follows the Wipe rules.
const canResetHost = (config: IHostActionConfigOptions) =>
  isWindows(config.hostPlatform) && canWipeHost(config);

const canUnlock = ({
  isPremiumTier,
  isGlobalAdmin,
  isGlobalMaintainer,
  isTeamAdmin,
  isTeamMaintainer,
  isConnectedToFleetMdm,
  isEnrolledInMdm,
  isMacMdmEnabledAndConfigured,
  hostPlatform,
  hostMdmDeviceStatus,
}: IHostActionConfigOptions) => {
  // apple device hosts can be unlocked if they are enrolled in the Fleet MDM and the
  // MDM is enabled and configured.
  const canUnlockApple =
    isAppleDevice(hostPlatform) &&
    isConnectedToFleetMdm &&
    isMacMdmEnabledAndConfigured &&
    isEnrolledInMdm;

  // "unlocking" for a macos devices host means that somebody saw the unlock pin, but we
  // shouldn't prevent users from trying to see the pin again so we still want to show
  // the unlock option when macos hosts are unlocking. This is not the same for
  // ios/ipad devices.
  const isValidState =
    (hostMdmDeviceStatus === "unlocking" && isMacOS(hostPlatform)) ||
    hostMdmDeviceStatus === "locked";

  return (
    isPremiumTier &&
    !isAndroid(hostPlatform) &&
    isValidState &&
    (isGlobalAdmin || isGlobalMaintainer || isTeamAdmin || isTeamMaintainer) &&
    (canUnlockApple || hostPlatform === "windows" || isLinuxLike(hostPlatform))
  );
};

const canDeleteHost = (config: IHostActionConfigOptions) => {
  const {
    isPremiumTier,
    isGlobalAdmin,
    isGlobalMaintainer,
    isGlobalTechnician,
    isTeamAdmin,
    isTeamMaintainer,
    isTeamTechnician,
  } = config;
  return (
    isGlobalAdmin ||
    isGlobalMaintainer ||
    isTeamAdmin ||
    isTeamMaintainer ||
    // Technician is a Premium-only role, but its sessions outlive a downgrade to Free.
    (isPremiumTier && (isGlobalTechnician || isTeamTechnician))
  );
};

const canShowDiskEncryption = (config: IHostActionConfigOptions) => {
  const {
    isPremiumTier,
    isConnectedToFleetMdm,
    isEncryptionKeyAvailable,
    isEncryptionKeyArchived,
    hostPlatform,
  } = config;
  if (!isPremiumTier) {
    return false;
  }
  if (isMobilePlatform(hostPlatform)) {
    return false;
  }
  // For Apple devices, the encryption key is only available when connected to Fleet MDM
  if (isAppleDevice(hostPlatform) && !isConnectedToFleetMdm) {
    return false;
  }
  // Fleet never serves a Linux host's archived key: the current key is only
  // removed once its LUKS slot is proven gone, so the archived one is dead.
  if (isLinuxLike(hostPlatform)) {
    return isEncryptionKeyAvailable;
  }
  return isEncryptionKeyAvailable || isEncryptionKeyArchived;
};

const canShowRecoveryLockPassword = (config: IHostActionConfigOptions) => {
  const {
    isPremiumTier,
    isConnectedToFleetMdm,
    hostPlatform,
    hostCpuType,
    isRecoveryLockPasswordEnabled,
    recoveryLockPasswordAvailable,
  } = config;
  if (!isPremiumTier) {
    return false;
  }
  if (hostPlatform !== "darwin") {
    return false;
  }
  // permissive by default - only remove option if we know the host's cpu type and it is not arm64
  if (hostCpuType !== "" && !hostCpuType.includes("arm64")) {
    return false;
  }
  if (!isConnectedToFleetMdm) {
    return false;
  }
  // A password may exist on a host whose current team has the setting
  // disabled (e.g., the host was locked under a different team's policy).
  // Don't hide an existing password just because the team setting flipped.
  return isRecoveryLockPasswordEnabled || recoveryLockPasswordAvailable;
};

const canShowManagedAccount = (config: IHostActionConfigOptions) => {
  const {
    isPremiumTier,
    isConnectedToFleetMdm,
    hostPlatform,
    hostMdmEnrollmentStatus,
    isManagedLocalAccountEnabled,
  } = config;
  if (!isPremiumTier) return false;
  if (hostPlatform !== "darwin" && hostPlatform !== "windows") return false;
  if (!isConnectedToFleetMdm) return false;
  // Automatic device enrollment is an Apple ADE concept. On Windows the account is created by fleetd after any MDM
  // enrollment, so the managedAccountStatus fallback below is what tells us a row exists for this host.
  if (
    hostPlatform === "darwin" &&
    !isAutomaticDeviceEnrollment(hostMdmEnrollmentStatus)
  ) {
    return false;
  }
  if (!isManagedLocalAccountEnabled && !config.managedAccountStatus) {
    return false;
  }
  // Not role-gated: the backend authorizes this action for any user who can
  // read the host (including observers), matching the other "show secret"
  // actions above (disk encryption key, Recovery Lock password). Restricting
  // it to admins/maintainers here hid the action from observers even though
  // the API returns the managed account password to them.
  return true;
};

/** Lets the end user past the Windows sign-in screen without the IdP, while zero-touch setup hasn't finished. */
const canCancelWindowsZeroTouch = (config: IHostActionConfigOptions) => {
  const {
    isPremiumTier,
    hostPlatform,
    windowsZeroTouchStatus,
    isGlobalAdmin,
    isGlobalMaintainer,
    isTeamAdmin,
    isTeamMaintainer,
  } = config;
  return (
    isPremiumTier &&
    hostPlatform === "windows" &&
    (windowsZeroTouchStatus === "awaiting_sign_in" ||
      windowsZeroTouchStatus === "released") &&
    (isGlobalAdmin || isGlobalMaintainer || isTeamAdmin || isTeamMaintainer)
  );
};

const canReleaseFromAB = (config: IHostActionConfigOptions) => {
  const {
    isPremiumTier,
    hostMdmEnrollmentStatus,
    isAppleBusinessEnabledAndConfigured,
    isGlobalAdmin,
    isTeamAdmin,
    hostPlatform,
  } = config;

  if (!isPremiumTier) {
    return false;
  }

  if (!isAppleBusinessEnabledAndConfigured) {
    return false;
  }

  if (!isAppleDevice(hostPlatform)) {
    return false;
  }

  if (
    !isAutomaticDeviceEnrollment(hostMdmEnrollmentStatus) &&
    hostMdmEnrollmentStatus !== "Pending"
  ) {
    return false;
  }

  if (!config.isDEPAssignedToFleet) {
    return false;
  }

  const hasRequiredRole = isGlobalAdmin || isTeamAdmin;

  if (!hasRequiredRole) {
    return false;
  }

  return true;
};

const canViewUnlockPin = (config: IHostActionConfigOptions) =>
  config.isPremiumTier &&
  isAndroid(config.hostPlatform) &&
  !!config.unlockPinAvailable &&
  // Same rule as Clear passcode: hide while a Lock, Unenroll, Wipe or Clear
  // passcode is pending, since the stored PIN may not be the one the device accepts yet.
  config.hostMdmDeviceStatus === "unlocked" &&
  (config.isGlobalAdmin ||
    config.isGlobalMaintainer ||
    config.isTeamAdmin ||
    config.isTeamMaintainer);

const canClearPasscode = (config: IHostActionConfigOptions) => {
  if (!config.isPremiumTier) {
    return false;
  }

  const isAdminOrMaintainer =
    config.isGlobalAdmin ||
    config.isGlobalMaintainer ||
    config.isTeamAdmin ||
    config.isTeamMaintainer;

  if (isAndroid(config.hostPlatform)) {
    // Android clear passcode stays admin/maintainer-only.
    if (!isAdminOrMaintainer) {
      return false;
    }

    return (
      config.isAndroidMdmEnabledAndConfigured &&
      config.isEnrolledInMdm &&
      !!config.isConnectedToFleetMdm
    );
  }

  // iOS / iPadOS — technicians can also clear passcodes.
  if (
    !isAdminOrMaintainer &&
    !config.isGlobalTechnician &&
    !config.isTeamTechnician
  ) {
    return false;
  }

  if (!isIPadOrIPhone(config.hostPlatform)) {
    return false;
  }

  if (!config.isEnrolledInMdm) {
    return false;
  }

  if (!config.isConnectedToFleetMdm) {
    return false;
  }

  if (!config.isMacMdmEnabledAndConfigured) {
    return false;
  }

  if (
    config.hostMdmEnrollmentStatus !== "On (company-owned)" &&
    config.hostMdmEnrollmentStatus !== "On (automatic)" &&
    config.hostMdmEnrollmentStatus !== "On (manual)"
  ) {
    return false;
  }

  return true;
};

const canRunScript = ({
  hostPlatform,
  isGlobalAdmin,
  isGlobalMaintainer,
  isGlobalTechnician,
  isTeamAdmin,
  isTeamMaintainer,
  isTeamTechnician,
}: IHostActionConfigOptions) => {
  // Scripts globally disabled, shown as disabled by modifyOptions

  return (
    (isGlobalAdmin ||
      isGlobalMaintainer ||
      isGlobalTechnician ||
      isTeamAdmin ||
      isTeamMaintainer ||
      isTeamTechnician) &&
    isScriptSupportedPlatform(hostPlatform)
  );
};

const removeUnavailableOptions = (
  options: IDropdownOption[],
  config: IHostActionConfigOptions
) => {
  if (!canTransferTeam(config)) {
    options = options.filter((option) => option.value !== "transfer");
  }

  if (!canQueryHost(config)) {
    options = options.filter((option) => option.value !== "query");
  }

  if (!canShowDiskEncryption(config)) {
    options = options.filter((option) => option.value !== "diskEncryption");
  }

  if (!canShowRecoveryLockPassword(config)) {
    options = options.filter(
      (option) => option.value !== "recoveryLockPassword"
    );
  }

  if (!canShowManagedAccount(config)) {
    options = options.filter((option) => option.value !== "managedAccount");
  }

  if (!canReleaseFromAB(config)) {
    options = options.filter((option) => option.value !== "releaseFromAB");
  }

  if (!canCancelWindowsZeroTouch(config)) {
    options = options.filter(
      (option) => option.value !== "cancelWindowsZeroTouch"
    );
  }

  if (!canClearPasscode(config)) {
    options = options.filter((option) => option.value !== "clearPasscode");
  }

  if (!canViewUnlockPin(config)) {
    options = options.filter((option) => option.value !== "viewUnlockPin");
  }

  if (!canTurnOffMdm(config)) {
    options = options.filter((option) => option.value !== "mdmOff");
  }

  if (!canDeleteHost(config)) {
    options = options.filter((option) => option.value !== "delete");
  }

  if (!canRunScript(config)) {
    options = options.filter((option) => option.value !== "runScript");
  }

  // Unlock takes Lock's place while the host is locked.
  if (!canLockHost(config) || canUnlock(config)) {
    options = options.filter((option) => option.value !== "lock");
  }

  if (!canWipeHost(config)) {
    options = options.filter((option) => option.value !== "wipe");
  }

  if (!canResetHost(config)) {
    options = options.filter((option) => option.value !== "reset");
  }

  if (!canUnlock(config)) {
    options = options.filter((option) => option.value !== "unlock");
  }

  // TODO: refactor to filter in one pass using predefined filters specified for each of the
  // DEFAULT_OPTIONS. Note that as currently, structured the default is to include all options.
  // This is a bit confusing since we remove options instead of add options

  return options;
};

// Shown disabled rather than hidden while the host is locked, wiped, or has a
// pending MDM command, so admins know they're only temporarily unavailable.
const PENDING_GATED_OPTIONS: (string | number)[] = [
  "mdmOff",
  "lock",
  "wipe",
  "reset",
  "clearPasscode",
];

// A wipe replaces a pending reset, or goes out if an acknowledged reset is interrupted.
const canWipeOverReset = (
  hostPlatform: IHostActionConfigOptions["hostPlatform"],
  hostMdmDeviceStatus: HostMdmDeviceStatusUIState
) =>
  hostPlatform === "windows" &&
  (hostMdmDeviceStatus === "resetting" || hostMdmDeviceStatus === "reset");

const DEVICE_STATUS_TOOLTIP_TEXT: Record<HostMdmDeviceStatusUIState, string> = {
  unlocked: "unlocked",
  locked: "locked",
  unlocking: "unlocking",
  locking: "locking",
  wiped: "wiped",
  wiping: "wiping",
  clearing_passcode: "clearing passcode",
  // Lost Mode with a location request pending; the host itself is locked.
  locating: "locked",
  unenrolling: "unenrolling",
  resetting: "resetting",
  reset: "reset",
  // A wipe waits behind the reset; the host shows as reset.
  reset_wipe_pending: "reset",
};

const getDeviceStatusTooltip = (
  label: string,
  hostMdmDeviceStatus: HostMdmDeviceStatusUIState
) =>
  `${label} is unavailable while host is ${
    DEVICE_STATUS_TOOLTIP_TEXT[hostMdmDeviceStatus] ?? hostMdmDeviceStatus
  }.`;

// Tooltip copy for the BYOD-disabled state per issue #23242. Shown when the
// host's stored AccessRights bitmask omits the relevant bit.
const BYOD_DISABLED_TOOLTIPS: Record<string, JSX.Element> = {
  wipe: (
    <>
      Wipe permissions
      <br />
      are disabled for this host.
    </>
  ),
  lock: (
    <>
      Lock permissions
      <br />
      are disabled for this host.
    </>
  ),
  clearPasscode: (
    <>
      Clear passcode permissions
      <br />
      are disabled for this host.
    </>
  ),
};

// Available tooltips for disabled options
export const getDropdownOptionTooltipContent = (
  value: string | number,
  isHostOnline?: boolean,
  byodDisabled?: boolean,
  hostMdmDeviceStatus?: HostMdmDeviceStatusUIState
) => {
  if (
    byodDisabled &&
    typeof value === "string" &&
    BYOD_DISABLED_TOOLTIPS[value]
  ) {
    return BYOD_DISABLED_TOOLTIPS[value];
  }

  const tooltipAction: Record<string, string> = {
    runScript: "run scripts on",
    wipe: "wipe",
    lock: "lock",
    unlock: "unlock",
  };
  if (tooltipAction[value]) {
    return (
      <>
        To {tooltipAction[value]} this host, deploy the
        <br />
        fleetd agent with --enable-scripts and
        <br />
        refetch host vitals
      </>
    );
  }
  if (!isHostOnline && value === "query") {
    return <>You can&apos;t run a live report on an offline host.</>;
  }
  if (
    value === "query" &&
    hostMdmDeviceStatus &&
    hostMdmDeviceStatus !== "unlocked"
  ) {
    return getDeviceStatusTooltip("Live report", hostMdmDeviceStatus);
  }
  return undefined;
};

/** for ios, ipad, and android we want to display different text for mdmOff.
 * The functionality is the same, but the action is called unenroll on those platforms.
 */
const formatTurnOffOptionLabel = (
  options: IDropdownOption[],
  hostPlatform: string
) => {
  const option = options.find((opt) => opt.value === "mdmOff");
  if (option && (isIPadOrIPhone(hostPlatform) || isAndroid(hostPlatform))) {
    option.label = "Unenroll";
  }
};

const modifyOptions = (
  options: IDropdownOption[],
  {
    isHostOnline,
    hostMdmDeviceStatus,
    hostScriptsEnabled,
    hostPlatform,
    diskEncryptionProfileStatus,
    recoveryLockPasswordAvailable,
    recoveryLockPasswordStatus,
    managedAccountStatus,
    managedAccountDetail,
    managedAccountPasswordAvailable,
    wipeAllowed,
    lockAllowed,
    clearPasscodeAllowed,
  }: IHostActionConfigOptions
) => {
  const disableOptions = (optionsToDisable: IDropdownOption[]) => {
    optionsToDisable.forEach((option) => {
      option.disabled = true;
      option.tooltipContent = getDropdownOptionTooltipContent(
        option.value,
        isHostOnline,
        false,
        hostMdmDeviceStatus
      );
    });
  };

  // BYOD-disabled options get a different tooltip. Each action maps to its
  // own *Allowed flag; only treat the boolean false as disabled (undefined =
  // unknown rights, leave the action enabled).
  const byodDisableOptions = (optionsToDisable: IDropdownOption[]) => {
    optionsToDisable.forEach((option) => {
      option.disabled = true;
      option.tooltipContent = getDropdownOptionTooltipContent(
        option.value,
        isHostOnline,
        true
      );
    });
  };

  let optionsToDisable: IDropdownOption[] = [];
  // When the host is offline, always disable Query, but allow Unenroll for iOS/iPadOS and Android.
  if (!isHostOnline) {
    optionsToDisable = optionsToDisable.concat(
      options.filter((option) => option.value === "query")
    );
  }

  // While device status is updating, or device is locked/wiped, disable Query
  if (
    isDeviceStatusUpdating(hostMdmDeviceStatus) ||
    hostMdmDeviceStatus === "locked" ||
    hostMdmDeviceStatus === "wiped" ||
    hostMdmDeviceStatus === "reset" ||
    hostMdmDeviceStatus === "reset_wipe_pending"
  ) {
    optionsToDisable = optionsToDisable.concat(
      options.filter((option) => option.value === "query")
    );
  }

  // null intentionally excluded from this condition:
  // scripts_enabled === null means this agent is not an orbit agent, or this agent is version
  // <=1.23.0 which is not collecting the scripts enabled info
  // in each of these cases, we maintain these options
  if (hostScriptsEnabled === false) {
    optionsToDisable = optionsToDisable.concat(
      options.filter((option) => option.value === "runScript")
    );
    if (isLinuxLike(hostPlatform)) {
      optionsToDisable = optionsToDisable.concat(
        options.filter(
          (option) =>
            option.value === "lock" ||
            option.value === "unlock" ||
            option.value === "wipe"
        )
      );
    }
    if (hostPlatform === "windows") {
      optionsToDisable = optionsToDisable.concat(
        options.filter(
          (option) => option.value === "lock" || option.value === "unlock"
        )
      );
    }
  }
  if (
    diskEncryptionProfileStatus === "pending" ||
    diskEncryptionProfileStatus === "failed"
  ) {
    const diskEncOption = options.find(
      (option) => option.value === "diskEncryption"
    );
    if (diskEncOption) {
      diskEncOption.disabled = true;
      diskEncOption.tooltipContent = (
        <>
          Disk encryption key is unavailable
          <br />
          while pending or has failed.
        </>
      );
    }
  }

  if (!recoveryLockPasswordAvailable) {
    const rlpOption = options.find(
      (option) => option.value === "recoveryLockPassword"
    );
    if (rlpOption) {
      rlpOption.disabled = true;
      if (recoveryLockPasswordStatus === "failed") {
        rlpOption.tooltipContent = (
          <>
            Failed to retrieve Recovery Lock password.
            <br />
            Head to <b>Controls</b> to see the error and retry.
          </>
        );
      } else {
        rlpOption.tooltipContent = (
          <>
            Recovery Lock password isn&apos;t available yet.
            <br />
            The command to retrieve it is pending.
          </>
        );
      }
    }
  }

  // Gate on password_available rather than status === "verified" — a row whose
  // status is "pending" because of a recent view (or a deferred rotation
  // waiting on UUID capture) still has a viewable password. Mirrors the
  // backend gate in GetHostManagedAccountPassword.
  if (!managedAccountPasswordAvailable) {
    const managedAccountOption = options.find(
      (option) => option.value === "managedAccount"
    );
    if (managedAccountOption) {
      managedAccountOption.disabled = true;
      if (managedAccountStatus === "pending") {
        // No password yet. On macOS the AccountConfiguration command hasn't been acked; on Windows fleetd hasn't escrowed a password yet.
        managedAccountOption.tooltipContent = (
          <>
            The managed account is still being
            <br />
            created.
          </>
        );
      } else if (managedAccountStatus === "failed") {
        // The reason the host reported is the actionable part, so prefer it over generic copy.
        managedAccountOption.tooltipContent = managedAccountDetail ? (
          <span className="host-actions-dropdown__managed-account-error">
            {managedAccountDetail}
          </span>
        ) : (
          <>
            The managed account failed to be
            <br />
            created. It will retry at the next enrollment.
          </>
        );
      } else if (hostPlatform === "windows") {
        // Unlike macOS, the Windows setting is declarative: fleetd provisions already-enrolled hosts too, so this is a "not yet" rather than a "never".
        managedAccountOption.tooltipContent = (
          <>
            The managed account hasn&apos;t been
            <br />
            created on this host yet.
          </>
        );
      } else {
        // status is null/undefined — no record exists for this host
        managedAccountOption.tooltipContent = (
          <>
            This host will receive a managed account
            <br />
            at the next enrollment. Already enrolled
            <br />
            hosts don&apos;t get a managed account.
          </>
        );
      }
    }
  }

  disableOptions(optionsToDisable);
  formatTurnOffOptionLabel(options, hostPlatform);

  // Runs after the generic disables so the device status explanation wins over
  // e.g. the scripts-disabled tooltip.
  if (hostMdmDeviceStatus && hostMdmDeviceStatus !== "unlocked") {
    options
      .filter((option) => PENDING_GATED_OPTIONS.includes(option.value))
      .filter(
        (option) =>
          option.value !== "wipe" ||
          !canWipeOverReset(hostPlatform, hostMdmDeviceStatus)
      )
      .forEach((option) => {
        option.disabled = true;
        option.tooltipContent = getDeviceStatusTooltip(
          String(option.label),
          hostMdmDeviceStatus
        );
      });
  }

  // BYOD permissions are a lasting restriction, so their tooltip wins.
  if (wipeAllowed === false) {
    byodDisableOptions(options.filter((option) => option.value === "wipe"));
  }
  if (lockAllowed === false) {
    byodDisableOptions(options.filter((option) => option.value === "lock"));
  }
  if (clearPasscodeAllowed === false) {
    byodDisableOptions(
      options.filter((option) => option.value === "clearPasscode")
    );
  }

  return options;
};

/**
 * Generates the host actions options depending on the configuration. There are
 * many variations of the options that are shown/not shown or disabled/enabled
 * which are all controlled by the configurations options argument.
 */
export const generateHostActionOptions = (config: IHostActionConfigOptions) => {
  // deep clone to always start with a fresh copy of the default options.
  let options: IDropdownOption[] = cloneDeep([...DEFAULT_OPTIONS]);
  options = removeUnavailableOptions(options, config);

  if (options.length === 0) return options;

  options = modifyOptions(options, config);

  return options;
};
