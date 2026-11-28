import React, { useContext } from "react";

import ActionsDropdown from "components/ActionsDropdown";
import { AppContext } from "context/app";
import { RecoveryLockPasswordStatus } from "interfaces/host";
import { isEnrolledInMdm, MdmEnrollmentStatus } from "interfaces/mdm";
import permissions from "utilities/permissions";

import { HostMdmDeviceStatusUIState } from "../../helpers";

import { generateHostActionOptions } from "./helpers";

const baseClass = "host-actions-dropdown";

interface IHostActionsDropdownProps {
  hostTeamId: number | null;
  hostStatus: string;
  hostMdmEnrollmentStatus: MdmEnrollmentStatus | null;
  /** This represents the mdm managed host device status (e.g. unlocked, locked,
   * unlocking, locking, ...etc) */
  hostMdmDeviceStatus: HostMdmDeviceStatusUIState;
  isEncryptionKeyAvailable?: boolean;
  isEncryptionKeyArchived?: boolean;
  isConnectedToFleetMdm?: boolean;
  hostPlatform?: string;
  hostCpuType?: string;
  isDEPAssignedToFleet?: boolean;
  onSelect: (value: string) => void;
  hostScriptsEnabled: boolean | null;
  isRecoveryLockPasswordEnabled?: boolean;
  diskEncryptionProfileStatus?: string | null;
  recoveryLockPasswordAvailable?: boolean;
  recoveryLockPasswordStatus?: RecoveryLockPasswordStatus;
  isManagedLocalAccountEnabled?: boolean;
  managedAccountStatus?: string | null;
  managedAccountDetail?: string;
  managedAccountPasswordAvailable?: boolean;
  /**
   * BYOD permission gates from the host MDM payload. Undefined when the host's
   * stored AccessRights are not known (non-Apple-MDM or pre-#23242 hosts);
   * treat undefined as "allowed" so the dropdown matches today's behavior.
   */
  wipeAllowed?: boolean;
  lockAllowed?: boolean;
  clearPasscodeAllowed?: boolean;
  unlockPinAvailable?: boolean;
  /** The host's Windows zero-touch setup status, when it has one. */
  windowsZeroTouchStatus?: string;
}

const HostActionsDropdown = ({
  hostTeamId,
  hostStatus,
  hostMdmEnrollmentStatus,
  hostMdmDeviceStatus,
  isEncryptionKeyAvailable,
  isEncryptionKeyArchived,
  isConnectedToFleetMdm,
  isDEPAssignedToFleet = false,
  hostPlatform = "",
  hostCpuType = "",
  hostScriptsEnabled = false,
  onSelect,
  isRecoveryLockPasswordEnabled = false,
  diskEncryptionProfileStatus,
  recoveryLockPasswordAvailable = false,
  recoveryLockPasswordStatus,
  isManagedLocalAccountEnabled = false,
  managedAccountStatus,
  managedAccountDetail,
  managedAccountPasswordAvailable = false,
  wipeAllowed,
  lockAllowed,
  clearPasscodeAllowed,
  unlockPinAvailable,
  windowsZeroTouchStatus,
}: IHostActionsDropdownProps) => {
  const {
    isPremiumTier = false,
    isGlobalAdmin = false,
    isGlobalMaintainer = false,
    isGlobalTechnician = false,
    isMacMdmEnabledAndConfigured = false,
    isWindowsMdmEnabledAndConfigured = false,
    isAndroidMdmEnabledAndConfigured = false,
    currentUser,
    config: globalConfig,
  } = useContext(AppContext);

  if (!currentUser) return null;

  const isTeamAdmin = permissions.isTeamAdmin(currentUser, hostTeamId);
  const isTeamMaintainer = permissions.isTeamMaintainer(
    currentUser,
    hostTeamId
  );
  const isTeamTechnician = permissions.isTeamTechnician(
    currentUser,
    hostTeamId
  );
  const isTeamObserver = permissions.isTeamObserver(currentUser, hostTeamId);
  const isGlobalObserver = permissions.isGlobalObserver(currentUser);

  const options = generateHostActionOptions({
    hostPlatform,
    hostCpuType,
    isPremiumTier,
    isGlobalAdmin,
    isGlobalMaintainer,
    isGlobalObserver,
    isGlobalTechnician,
    isTeamAdmin,
    isTeamMaintainer,
    isTeamTechnician,
    isTeamObserver,
    isHostOnline: hostStatus === "online",
    isEnrolledInMdm: isEnrolledInMdm(hostMdmEnrollmentStatus),
    isConnectedToFleetMdm,
    isDEPAssignedToFleet,
    isMacMdmEnabledAndConfigured,
    isAppleBusinessEnabledAndConfigured:
      globalConfig?.mdm?.apple_business_enabled_and_configured ?? false,
    isWindowsMdmEnabledAndConfigured,
    isAndroidMdmEnabledAndConfigured,
    isEncryptionKeyAvailable: isEncryptionKeyAvailable ?? false,
    isEncryptionKeyArchived: isEncryptionKeyArchived ?? false,
    hostMdmDeviceStatus,
    hostScriptsEnabled,
    isPrimoMode: globalConfig?.partnerships?.enable_primo ?? false,
    hostMdmEnrollmentStatus,
    isRecoveryLockPasswordEnabled,
    diskEncryptionProfileStatus,
    recoveryLockPasswordAvailable,
    recoveryLockPasswordStatus,
    isManagedLocalAccountEnabled,
    managedAccountStatus,
    managedAccountDetail,
    managedAccountPasswordAvailable,
    wipeAllowed,
    lockAllowed,
    clearPasscodeAllowed,
    unlockPinAvailable,
    windowsZeroTouchStatus,
  });

  // No options to render. Exit early
  if (options.length === 0) return null;

  return (
    <div className={baseClass}>
      <ActionsDropdown
        className={`${baseClass}__host-actions-dropdown`}
        onChange={onSelect}
        placeholder="Actions"
        options={options}
        menuAlign="right"
        variant="primary"
      />
    </div>
  );
};

export default HostActionsDropdown;
