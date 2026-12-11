import React from "react";
import { Column, Row } from "react-table";

import HeaderCell from "components/TableContainer/DataTable/HeaderCell/HeaderCell";
import TooltipTruncatedTextCell from "components/TableContainer/DataTable/TooltipTruncatedTextCell";
import { IStringCellProps } from "interfaces/datatable_config";
import { HostAndroidCertStatus, IHostMdmData } from "interfaces/host";
import {
  FLEET_ANDROID_CA_CERTIFICATE_PROFILE_ID,
  FLEET_ANDROID_CERTIFICATE_TEMPLATE_PROFILE_ID,
  FLEET_FILEVAULT_PROFILE_DISPLAY_NAME,
  FLEET_FLEETD_CONFIG_PROFILE_DISPLAY_NAME,
  IHostMdmProfile,
  isEnrolledInMdm,
  isLinuxDiskEncryptionStatus,
  isWindowsDiskEncryptionStatus,
  MdmDDMProfileStatus,
  MdmProfileStatus,
  ProfilePlatform,
} from "interfaces/mdm";
import {
  isAppleDevice,
  LUKS_ESCROW_SUPPORTED_LINUX_PLATFORMS,
} from "interfaces/platform";
import { isDDMProfile } from "services/entities/mdm";

import {
  generateHostNameSettingIfEligible,
  generateLinuxDiskEncryptionSetting,
  generateRecoveryLockPasswordSetting,
  generateWinDiskEncryptionSetting,
  HOST_NAME_SYNTHETIC_PROFILE_UUID,
  LINUX_DISK_ENC_SYNTHETIC_PROFILE_UUID,
  REC_LOCK_SYNTHETIC_PROFILE_UUID,
  WIN_DISK_ENC_SYNTHETIC_PROFILE_UUID,
} from "../../helpers";

import OSSettingsActionsCell from "./OSSettingsActionsCell";
import OSSettingsNameCell from "./OSSettingsNameCell";
import OSSettingStatusCell from "./OSSettingStatusCell";
import { getControlDisplayOption } from "./statusDisplayConfig";

export interface IHostMdmProfileWithAddedStatus
  extends Omit<IHostMdmProfile, "status"> {
  status: OsSettingsTableStatusValue;
}

type ITableColumnConfig = Column<IHostMdmProfileWithAddedStatus>;
type ITableStringCellProps = IStringCellProps<IHostMdmProfileWithAddedStatus>;

/** Non DDM profiles can have an `action_required` as a profile status.  DDM
 * Profiles will never have this status.
 */
export type INonDDMProfileStatus = MdmProfileStatus | "action_required";

export type OsSettingsTableStatusValue =
  | MdmDDMProfileStatus
  | INonDDMProfileStatus
  | HostAndroidCertStatus
  | null;

/** Ranked off the displayed status, not the raw API value — several API
 * statuses share a display name. */
const STATUS_SORT_ORDER = [
  "---",
  "Failed",
  "Action required",
  "Enforcing",
  "Removing enforcement",
  "Verifying",
  "Verified",
];

const getStatusSortRank = (row: IHostMdmProfileWithAddedStatus) => {
  const statusText = getControlDisplayOption(row)?.statusText;
  const rank = statusText ? STATUS_SORT_ORDER.indexOf(statusText) : -1;
  // Unrecognized statuses sort last rather than first.
  return rank === -1 ? STATUS_SORT_ORDER.length : rank;
};

/** Synthesized from `os_settings`, not real profiles — the resend endpoint
 * rejects their placeholder UUIDs. */
const SYNTHETIC_PROFILE_UUIDS: string[] = [
  WIN_DISK_ENC_SYNTHETIC_PROFILE_UUID,
  LINUX_DISK_ENC_SYNTHETIC_PROFILE_UUID,
  REC_LOCK_SYNTHETIC_PROFILE_UUID,
  HOST_NAME_SYNTHETIC_PROFILE_UUID,
];

/** Which resend/rotate action a row is eligible for. Shared by the table's
 * action cell and the details modal footer. */
export const getRowActionProps = (
  row: IHostMdmProfileWithAddedStatus,
  canResendProfiles: boolean,
  canRotateRecoveryLockPassword?: boolean,
  canResendHostNameTemplate?: boolean,
  canResendFleetdWhileVerifying?: boolean
) => {
  const { platform, profile_uuid: profileUUID } = row;

  const isAppleMobileConfigProfile =
    isAppleDevice(platform) && !isDDMProfile(row);
  const isWindowsProfile = platform === "windows";
  const isAndroidCertificate =
    platform === "android" &&
    (profileUUID === FLEET_ANDROID_CERTIFICATE_TEMPLATE_PROFILE_ID ||
      profileUUID === FLEET_ANDROID_CA_CERTIFICATE_PROFILE_ID);
  const isAndroidCertificateTemplate =
    platform === "android" &&
    profileUUID === FLEET_ANDROID_CERTIFICATE_TEMPLATE_PROFILE_ID;
  // Android config profiles (unlike certificates) are delivered via AMAPI
  // policy sync rather than pushed by Fleet, so they can never be resent.
  const isAndroidConfigProfile =
    platform === "android" && !isAndroidCertificate;

  const isResendableProfile =
    !SYNTHETIC_PROFILE_UUIDS.includes(profileUUID) &&
    (isWindowsProfile ||
      isAppleMobileConfigProfile ||
      isAndroidCertificateTemplate);

  return {
    canResendProfiles: canResendProfiles && isResendableProfile,
    lacksResendPermission: !canResendProfiles && isResendableProfile,
    // With one-time enroll secrets, resending the Fleetd configuration profile
    // is how an admin gives a host a usable enroll secret, and that profile
    // sits in "verifying" until osquery's next profile refetch.
    canResendWhileVerifying:
      !!canResendFleetdWhileVerifying &&
      isAppleMobileConfigProfile &&
      row.name === FLEET_FLEETD_CONFIG_PROFILE_DISPLAY_NAME,
    canRotateRecoveryLockPassword:
      profileUUID === REC_LOCK_SYNTHETIC_PROFILE_UUID &&
      canRotateRecoveryLockPassword,
    canResendHostNameTemplate:
      profileUUID === HOST_NAME_SYNTHETIC_PROFILE_UUID &&
      canResendHostNameTemplate,
    showDisabledResendForAndroidProfile:
      canResendProfiles && isAndroidConfigProfile,
  };
};

interface IGenerateTableConfigOptions {
  canResendProfiles: boolean;
  resendRequest: (profileUUID: string) => Promise<void>;
  onProfileResent: () => void | Promise<unknown>;
  resendCertificateRequest?: (certificateTemplateId: number) => Promise<void>;
  canRotateRecoveryLockPassword?: boolean;
  rotateRecoveryLockPassword?: () => Promise<void>;
  canResendHostNameTemplate?: boolean;
  resendHostNameTemplate?: () => Promise<void>;
  canResendFleetdWhileVerifying?: boolean;
  canManageSelfServiceProfiles?: boolean;
  onInstall?: (profile: IHostMdmProfileWithAddedStatus) => Promise<void>;
  onClickUninstall?: (profile: IHostMdmProfileWithAddedStatus) => void;
  isActionRequested?: (profile: IHostMdmProfileWithAddedStatus) => boolean;
  isDeviceUser?: boolean;
}

const generateTableConfig = ({
  canResendProfiles,
  resendRequest,
  onProfileResent,
  resendCertificateRequest,
  canRotateRecoveryLockPassword,
  rotateRecoveryLockPassword,
  canResendHostNameTemplate,
  resendHostNameTemplate,
  canResendFleetdWhileVerifying,
  canManageSelfServiceProfiles,
  onInstall,
  onClickUninstall,
  isActionRequested,
  isDeviceUser,
}: IGenerateTableConfigOptions): ITableColumnConfig[] => {
  return [
    {
      Header: (cellProps) => (
        <HeaderCell value="Name" isSortedDesc={cellProps.column.isSortedDesc} />
      ),
      accessor: "name",
      sortType: "caseInsensitive",
      Cell: (cellProps: ITableStringCellProps) => {
        return (
          <OSSettingsNameCell
            profileName={cellProps.cell.value}
            scope={cellProps.row.original.scope}
            managedAccount={cellProps.row.original.managed_local_account}
            hidden={cellProps.row.original.hidden}
            isDeviceUser={isDeviceUser}
          />
        );
      },
    },
    {
      Header: (cellProps) => (
        <HeaderCell
          value="Status"
          isSortedDesc={cellProps.column.isSortedDesc}
        />
      ),
      accessor: "status",
      sortType: (
        a: Row<IHostMdmProfileWithAddedStatus>,
        b: Row<IHostMdmProfileWithAddedStatus>
      ) => getStatusSortRank(a.original) - getStatusSortRank(b.original),
      Cell: (cellProps: { row: Row<IHostMdmProfileWithAddedStatus> }) => {
        return <OSSettingStatusCell profile={cellProps.row.original} />;
      },
    },
    {
      Header: "Details",
      id: "details",
      accessor: "detail",
      disableSortBy: true,
      Cell: (cellProps: ITableStringCellProps) => {
        return (
          <TooltipTruncatedTextCell
            value={cellProps.cell.value}
            tooltipBreakOnWord
          />
        );
      },
    },
    {
      Header: isDeviceUser ? (
        "Actions"
      ) : (
        <span className="sr-only">Actions</span>
      ),
      id: "actions",
      disableSortBy: true,
      Cell: (cellProps: ITableStringCellProps) => {
        const rowActions = getRowActionProps(
          cellProps.row.original,
          canResendProfiles,
          canRotateRecoveryLockPassword,
          canResendHostNameTemplate,
          canResendFleetdWhileVerifying
        );

        return (
          <OSSettingsActionsCell
            canResendProfiles={rowActions.canResendProfiles}
            canResendWhileVerifying={rowActions.canResendWhileVerifying}
            canRotateRecoveryLockPassword={
              rowActions.canRotateRecoveryLockPassword
            }
            canResendHostNameTemplate={rowActions.canResendHostNameTemplate}
            showDisabledResendForAndroidProfile={
              rowActions.showDisabledResendForAndroidProfile
            }
            lacksResendPermission={rowActions.lacksResendPermission}
            profile={cellProps.row.original}
            resendRequest={resendRequest}
            resendCertificateRequest={resendCertificateRequest}
            rotateRecoveryLockPassword={rotateRecoveryLockPassword}
            resendHostNameTemplate={resendHostNameTemplate}
            onProfileResent={onProfileResent}
            canManageSelfServiceProfiles={canManageSelfServiceProfiles}
            onInstall={onInstall}
            onClickUninstall={onClickUninstall}
            isActionRequested={!!isActionRequested?.(cellProps.row.original)}
          />
        );
      },
    },
  ];
};

const makeWindowsRows = ({ profiles, os_settings }: IHostMdmData) => {
  const rows: IHostMdmProfileWithAddedStatus[] = [];

  if (profiles) {
    rows.push(...profiles);
  }

  if (
    os_settings?.disk_encryption?.status &&
    isWindowsDiskEncryptionStatus(os_settings.disk_encryption.status)
  ) {
    rows.push(
      generateWinDiskEncryptionSetting(
        os_settings.disk_encryption.status,
        os_settings.disk_encryption.detail
      )
    );
  }

  if (rows.length === 0 && !profiles) {
    return null;
  }

  return rows;
};

const makeLinuxRows = ({ profiles, os_settings }: IHostMdmData) => {
  const rows: IHostMdmProfileWithAddedStatus[] = [];

  if (profiles) {
    rows.push(...profiles);
  }

  if (
    os_settings?.disk_encryption?.status &&
    isLinuxDiskEncryptionStatus(os_settings.disk_encryption.status)
  ) {
    rows.push(
      generateLinuxDiskEncryptionSetting(
        os_settings.disk_encryption.status,
        os_settings.disk_encryption.detail
      )
    );
  }

  if (rows.length === 0 && !profiles) {
    return null;
  }

  return rows;
};

const makeDarwinRows = ({
  profiles,
  apple_settings,
  os_settings,
  enrollment_status,
}: IHostMdmData) => {
  let rows: IHostMdmProfileWithAddedStatus[] = profiles ?? [];

  if (apple_settings?.disk_encryption === "action_required") {
    const dERow = profiles?.find(
      (p) => p.name === FLEET_FILEVAULT_PROFILE_DISPLAY_NAME
    );
    if (dERow) {
      // a reference to the original object in rows, so successfully updates it
      dERow.status = "action_required";
    }
  }

  if (
    isEnrolledInMdm(enrollment_status) &&
    os_settings?.recovery_lock_password?.status
  ) {
    rows = [
      ...rows,
      generateRecoveryLockPasswordSetting(
        os_settings.recovery_lock_password.status,
        os_settings.recovery_lock_password.detail
      ),
    ];
  }

  const hostNameRow = generateHostNameSettingIfEligible(
    "darwin",
    enrollment_status,
    os_settings
  );
  if (hostNameRow) {
    rows = [...rows, hostNameRow];
  }

  return rows;
};

// iOS/iPadOS/tvOS hosts don't surface disk-encryption or recovery-lock rows, but
// they do get the synthetic "Host name" row when a template is enforced. They can
// also have regular configuration profiles.
const makeAppleMobileRows = (
  { profiles, os_settings, enrollment_status }: IHostMdmData,
  platform: ProfilePlatform
) => {
  const rows: IHostMdmProfileWithAddedStatus[] = profiles ? [...profiles] : [];

  const hostNameRow = generateHostNameSettingIfEligible(
    platform,
    enrollment_status,
    os_settings
  );
  if (hostNameRow) {
    rows.push(hostNameRow);
  }

  if (rows.length === 0 && !profiles) {
    return null;
  }

  return rows;
};

export const generateTableData = (
  hostMDMData: IHostMdmData,
  platform: string
) => {
  // rhel is Fedora here: the OS settings card is only shown for Fedora among rhel-like hosts
  if (
    platform === "rhel" ||
    LUKS_ESCROW_SUPPORTED_LINUX_PLATFORMS.includes(
      platform as typeof LUKS_ESCROW_SUPPORTED_LINUX_PLATFORMS[number]
    )
  ) {
    return makeLinuxRows(hostMDMData);
  }

  switch (platform) {
    case "windows":
      return makeWindowsRows(hostMDMData);
    case "darwin":
      return makeDarwinRows(hostMDMData);
    case "ios":
    case "ipados":
    case "tvos":
      return makeAppleMobileRows(hostMDMData, platform);
    case "android":
      return hostMDMData.profiles;
    default:
      return null;
  }
};

/** Drives the Controls tab's alert badge. */
export const countFailedControls = (
  rows: IHostMdmProfileWithAddedStatus[] | null | undefined
) => rows?.filter((row) => row.status === "failed").length ?? 0;

export default generateTableConfig;
