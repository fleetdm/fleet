/** For script-only packages (e.g. software source is sh_packages or ps1_packages)
 * we use SoftwareScriptDetailsModal
 * For iOS/iPadOS packages (e.g. .ipa packages software source is ios_apps or ipados_apps)
 * we use SoftwareIpaInstallDetailsModal with the command_uuid
 * For VPP iOS/iPadOS packages, we use VppInstallDetailsModal
 * For Android Google Play Store apps, we also use THIS modal
 * For all other apps, we use THIS modal */

import { AxiosError } from "axios";
import React, { useState } from "react";
import { useQuery } from "react-query";

import Button from "components/buttons/Button";
import CopyButton from "components/buttons/CopyButton";
import RevealButton from "components/buttons/RevealButton";
import CustomLink from "components/CustomLink";
import DataError from "components/DataError/DataError";
import DataSet from "components/DataSet";
import DeviceUserError from "components/DeviceUserError";
import IconStatusMessage from "components/IconStatusMessage";
import Modal from "components/Modal";
import ModalFooter from "components/ModalFooter";
import PremiumFeatureMessage from "components/PremiumFeatureMessage";
import Spinner from "components/Spinner/Spinner";
import Textarea from "components/Textarea";
import TooltipTruncatedText from "components/TooltipTruncatedText";
import TooltipWrapper from "components/TooltipWrapper";
import {
  IHostSoftware,
  ISoftwareInstallResult,
  ISoftwareInstallResults,
} from "interfaces/software";
import {
  compareVersions,
  getInstallerVersion,
  getStatusInstalledVersions,
} from "pages/hosts/details/cards/Software/helpers";
import InventoryVersions from "pages/hosts/details/components/InventoryVersions";
import { getDisplayedSoftwareName } from "pages/SoftwarePage/helpers";
import deviceUserAPI from "services/entities/device_user";
import softwareAPI from "services/entities/software";
import { DEFAULT_USE_QUERY_OPTIONS } from "utilities/constants";
import { timeAgo } from "utilities/date_format";

import {
  isNotifyBeforePatchingSkip,
  isPatchDeadlineSkip,
} from "../../NotifyBeforePatchingDetailsModal/helpers";
import {
  INSTALL_DETAILS_STATUS_ICONS,
  SKIPPED_INSTALL_DETAILS,
  SKIPPED_INSTALL_DETAILS_LINK_TEXT,
  SKIPPED_INSTALL_DETAILS_LINK_URL,
  SKIPPED_INSTALL_DETAILS_PREFIX,
  SKIPPED_PRE_INSTALL_OUTPUT,
  getInstallDetailsStatusPredicate,
} from "../constants";

const baseClass = "software-install-details-modal";

export type IPackageInstallDetails = {
  host_display_name?: string;
  install_uuid?: string; // not actually optional
  skipped_install?: boolean;
  activity_created_at?: string;
};

export const renderContactOption = (url?: string) => (
  <>
    {" "}
    or{" "}
    {url ? (
      <CustomLink url={url} text="contact your IT admin" newTab />
    ) : (
      "contact your IT admin"
    )}
  </>
);

interface IInstallStatusMessage {
  softwareName: string;
  installResult?: ISoftwareInstallResult;
  isMyDevicePage: boolean;
  contactUrl?: string;
  /**  Used only for overriding failed_install/failed_uninstall -> "is installed."
   - From Host -> Software: override based on inventory.
   - From Activity feed: never override (always show the failure).
   Parity with VPPInstallDetailsModal/SoftwareIpaInstallDetailsModal */
  canOverrideFailureWithInstalled?: boolean;
  skippedInstall?: boolean;
  activityCreatedAt?: string;
}

// TODO - match VppInstallDetailsModal status to this, still accounting for MDM-specific cases
// present there
export const StatusMessage = ({
  softwareName,
  installResult,
  isMyDevicePage,
  contactUrl,
  canOverrideFailureWithInstalled = false,
  skippedInstall = false,
  activityCreatedAt,
}: IInstallStatusMessage) => {
  // the case when software is installed by the user and not by Fleet
  if (!installResult) {
    return (
      <IconStatusMessage
        className={`${baseClass}__status-message`}
        iconName="success"
        message={
          <span>
            <b>{softwareName}</b> is installed.
          </span>
        }
      />
    );
  }

  const {
    host_display_name,
    software_package,
    software_title,
    software_display_name,
    status,
    created_at,
  } = installResult;
  const displayedTitle = getDisplayedSoftwareName(
    software_title,
    software_display_name
  );

  const formattedHost = host_display_name ? (
    <b>{host_display_name}</b>
  ) : (
    "the host"
  );

  const timeAgoText = timeAgo(new Date(activityCreatedAt || created_at), {
    includeSeconds: true,
    addSuffix: true,
  });
  const displayTimeStamp = ["failed_install", "installed"].includes(
    status || ""
  ) ? (
    <>
      {" "}
      {activityCreatedAt ? (
        `(${timeAgoText})`
      ) : (
        <span style={{ whiteSpace: "nowrap" }}>
          {"("}
          <TooltipWrapper
            tipContent="Time when Fleet sent install command. If the host was offline, the install finished after it came online."
            position="top"
            showArrow
          >
            {timeAgoText}
          </TooltipWrapper>
          {")"}
        </span>
      )}
    </>
  ) : (
    ""
  );

  // A patch-when-closed skip must render its own message even when the host
  // currently reports the app as installed. The skip is the load-bearing state
  // (deferred update); collapsing it into "is installed" would hide the
  // reason the row is flagged.
  if (skippedInstall && status === "failed_install") {
    // Three skip variants share the same payload shape; the pre_install_query_output
    // substring is the only reliable discriminator today. Check deadline first
    // because the notify marker is a strict substring of the deadline copy.
    const isDeadlineVariant = isPatchDeadlineSkip(
      installResult.pre_install_query_output
    );
    const isNotifyVariant = isNotifyBeforePatchingSkip(
      installResult.pre_install_query_output
    );

    // Admin-facing pages link "policy runs again" to cadence docs; the end-user
    // "My device" flow shows plain text since the doc is admin-only.
    const skippedDetails = isMyDevicePage ? (
      SKIPPED_INSTALL_DETAILS
    ) : (
      <>
        {SKIPPED_INSTALL_DETAILS_PREFIX}
        <CustomLink
          url={SKIPPED_INSTALL_DETAILS_LINK_URL}
          text={SKIPPED_INSTALL_DETAILS_LINK_TEXT}
          newTab
        />
      </>
    );

    const getSkipCopy = () => {
      if (isDeadlineVariant) {
        return "The app was open. Fleet will notify the end user 1 hour before the patch deadline.";
      }
      if (isNotifyVariant) {
        return "The app was open. Fleet notifies the end user 1 hour before the patch is forced.";
      }
      return skippedDetails;
    };

    return (
      <IconStatusMessage
        className={`${baseClass}__status-message`}
        iconName={INSTALL_DETAILS_STATUS_ICONS.skipped_install}
        iconColor="ui-fleet-black-50"
        message={
          <span>
            Fleet skipped install of <b>{displayedTitle}</b> ({software_package}
            ) on {formattedHost}
            {displayTimeStamp}. {getSkipCopy()}
          </span>
        }
      />
    );
  }

  // Treat failed_install/failed_uninstall with installed versions as installed
  // as the host still reports installed versions (4.82 #31663). Skipped installs
  // are handled above so this override never masks a patch-when-closed skip.
  const overrideFailureWithInstalled =
    canOverrideFailureWithInstalled &&
    ["failed_install", "failed_uninstall"].includes(status || "");

  if (overrideFailureWithInstalled) {
    return (
      <IconStatusMessage
        className={`${baseClass}__status-message`}
        iconName="success"
        message={
          <span>
            <b>{softwareName}</b> is installed.
          </span>
        }
      />
    );
  }

  const renderStatusCopy = () => {
    const prefix = (
      <>
        Fleet {getInstallDetailsStatusPredicate(status)} <b>{displayedTitle}</b>
      </>
    );

    const middle = isMyDevicePage ? (
      <>
        {" "}
        {displayTimeStamp}
        {status === "failed_install" && (
          <>. You can retry{renderContactOption(contactUrl)}</>
        )}
      </>
    ) : (
      <>
        {" "}
        {software_package && `(${software_package}) `}on {formattedHost}
        {status === "pending_install"
          ? " when it comes online"
          : displayTimeStamp}
      </>
    );

    return (
      <span>
        {prefix}
        {middle}
        {"."}
      </span>
    );
  };

  return (
    <IconStatusMessage
      className={`${baseClass}__status-message`}
      iconName={
        INSTALL_DETAILS_STATUS_ICONS[status || "pending_install"] ?? "pending"
      }
      message={renderStatusCopy()}
    />
  );
};

interface IModalButtonsProps {
  deviceAuthToken?: string;
  status?: string;
  hostSoftwareId?: number;
  onRetry?: (id: number) => void;
  onCancel: () => void;
}

export const ModalButtons = ({
  deviceAuthToken,
  status,
  hostSoftwareId,
  onRetry,
  onCancel,
}: IModalButtonsProps) => {
  if (deviceAuthToken && status === "failed_install") {
    const onClickRetry = () => {
      // on My Device Page, where this is relevant, both will be defined
      if (onRetry && hostSoftwareId) {
        onRetry(hostSoftwareId);
      }
      onCancel();
    };

    return (
      <ModalFooter
        primaryButtons={
          <>
            <Button variant="secondary" onClick={onCancel}>
              Cancel
            </Button>
            <Button type="submit" onClick={onClickRetry}>
              Retry
            </Button>
          </>
        }
      />
    );
  }

  return (
    <ModalFooter primaryButtons={<Button onClick={onCancel}>Close</Button>} />
  );
};

interface ISoftwareInstallDetailsProps {
  /** note that details.install_uuid is present in hostSoftware, but since it is always needed for
  this modal while hostSoftware is not, as in the case of the activity feeds, it is specifically
  necessary in the details prop */
  details: IPackageInstallDetails;
  hostSoftware?: IHostSoftware; // for inventory versions, and software name when not Fleet installed (not present on activity feeds)
  deviceAuthToken?: string; // My Device Page only
  onCancel: () => void;
  onRetry?: (id: number) => void; // My Device Page only
  contactUrl?: string; // My Device Page only
}

export const SoftwareInstallDetailsModal = ({
  details: detailsFromProps,
  onCancel,
  hostSoftware,
  deviceAuthToken,
  onRetry,
  contactUrl,
}: ISoftwareInstallDetailsProps) => {
  // will always be present
  const installUUID = detailsFromProps.install_uuid ?? "";

  const [showInstallDetails, setShowInstallDetails] = useState(false);
  const toggleInstallDetails = () => {
    setShowInstallDetails((prev) => !prev);
  };

  // Microsoft Store installs ride through app_store_app.last_install with an
  // install_uuid (script-driven); VPP uses command_uuid there (MDM-driven) and
  // has its own modal. The install_uuid presence is the discriminator.
  const isInstalledByFleet = hostSoftware
    ? !!hostSoftware.package?.last_install ||
      !!hostSoftware.app_store_app?.last_install?.install_uuid
    : true; // if no hostSoftware passed in, can assume this is the activity feed, meaning this can only refer to a Fleet-handled install

  const { data: swInstallResult, isLoading, isError, error } = useQuery<
    ISoftwareInstallResults,
    AxiosError,
    ISoftwareInstallResult
  >(
    ["softwareInstallResults", installUUID],
    () => {
      return deviceAuthToken
        ? deviceUserAPI.getSoftwareInstallResult(deviceAuthToken, installUUID)
        : softwareAPI.getSoftwareInstallResult(installUUID);
    },
    {
      enabled: !!isInstalledByFleet,
      ...DEFAULT_USE_QUERY_OPTIONS,
      staleTime: 3000,
      select: (data) => data.results,
    }
  );

  const renderInventoryVersionsSection = () => {
    if (hostSoftware?.installed_versions?.length) {
      return <InventoryVersions hostSoftware={hostSoftware} />;
    }
    return null;
  };

  const renderInstallDetailsSection = () => {
    const outputs = [
      {
        label: "Pre-install query output:",
        value:
          swInstallResult?.pre_install_query_output ||
          (detailsFromProps.skipped_install
            ? SKIPPED_PRE_INSTALL_OUTPUT
            : undefined),
      },
      {
        label: "Install script output:",
        value: swInstallResult?.output,
      },
      {
        label: "Post-install script output:",
        value: swInstallResult?.post_install_script_output,
      },
    ];

    // Only show details button if there's details to display
    const showDetailsButton =
      (!!swInstallResult?.post_install_script_output ||
        !!swInstallResult?.output ||
        !!swInstallResult?.pre_install_query_output ||
        !!detailsFromProps.skipped_install) &&
      swInstallResult?.status !== "pending_install";

    return (
      <>
        {showDetailsButton && (
          <RevealButton
            isShowing={showInstallDetails}
            showText="Details"
            hideText="Details"
            caretPosition="after"
            onClick={toggleInstallDetails}
          />
        )}
        {showInstallDetails &&
          outputs.map(
            ({ label, value }) =>
              value && (
                <Textarea key={label} label={label} variant="code">
                  {value}
                </Textarea>
              )
          )}
      </>
    );
  };

  const hostDisplayname =
    swInstallResult?.host_display_name || detailsFromProps.host_display_name;

  const installResultWithHostDisplayName = swInstallResult
    ? {
        ...swInstallResult,
        host_display_name: hostDisplayname,
      }
    : undefined;

  // Same versions getUiStatus uses, so the modal agrees with the row's status.
  const statusInstalledVersions = hostSoftware
    ? getStatusInstalledVersions(hostSoftware)
    : null;

  // True when host inventory reports at least one installed version for this app.
  const inventoryReportsInstalled = !!statusInstalledVersions?.length;

  // True when inventory has a version strictly older than the installer version
  // (i.e. ui_status is `failed_install_update_available`). In that case the row
  // reads "Failed" and must open to the failure, not an "is installed" override.
  const installerVersion = hostSoftware
    ? getInstallerVersion(hostSoftware)
    : null;
  const hasAvailableUpdate =
    !!installerVersion &&
    !!statusInstalledVersions?.some(
      (iv) => compareVersions(iv.version, installerVersion) === -1
    );

  // This modal is opened in three contexts:
  // - Admin Host -> Software: hostSoftware defined, no deviceAuthToken.
  // - End-user My device: hostSoftware defined, deviceAuthToken present.
  // - Activity feed: hostSoftware undefined.
  const openedFromHostSoftwarePage = !!hostSoftware;

  // Used only for overriding failed_install/failed_uninstall -> "is installed."
  // - Admin Host -> Software: override only when inventory is on the installer
  //   version. If an update is still available, or there's no installer
  //   version to compare (Microsoft Store apps), the row says "Failed" and the
  //   modal must mirror that; otherwise keep the installed override.
  // - My device: never override. The end user just triggered Update and needs
  //   to see the failure + Details + Retry.
  // - Activity feed: never override (always show the failure).
  const canOverrideFailureWithInstalled =
    openedFromHostSoftwarePage && !deviceAuthToken
      ? inventoryReportsInstalled && !!installerVersion && !hasAvailableUpdate
      : false;

  // Treat failed_install / failed_uninstall with installed versions as installed.
  // Skips escape the override so the Details button + SKIPPED_PRE_INSTALL_OUTPUT
  // still render on Library rows where inventory reports an older version.
  const overrideFailedMessageWithInstalledMessage =
    canOverrideFailureWithInstalled &&
    !detailsFromProps.skipped_install &&
    ["failed_install", "failed_uninstall"].includes(
      swInstallResult?.status || ""
    );

  // Hide version section from pending installs or failures that aren't overridden to installed (4.82 #31663)
  const shouldShowInventoryVersions =
    (!!hostSoftware &&
      deviceAuthToken &&
      ![
        "pending_install",
        "failed_install",
        "failed_uninstall",
        "pending",
      ].includes(swInstallResult?.status || "")) ||
    overrideFailedMessageWithInstalledMessage;

  const renderContent = () => {
    if (isInstalledByFleet) {
      if (isLoading) {
        return <Spinner />;
      }

      if (isError) {
        if (error?.status === 404) {
          return deviceAuthToken ? (
            <DeviceUserError />
          ) : (
            <DataError
              description="Couldn't get install details"
              excludeIssueLink
            />
          );
        }

        if (error?.status === 401) {
          return deviceAuthToken ? (
            <DeviceUserError />
          ) : (
            <DataError description="Close this modal and try again." />
          );
        }

        if (error?.status === 402) {
          return deviceAuthToken ? (
            <DeviceUserError />
          ) : (
            <>
              <p>Couldn&apos;t get install details.</p>
              <PremiumFeatureMessage />
            </>
          );
        }
      }

      if (!swInstallResult) {
        return deviceAuthToken ? (
          <DeviceUserError />
        ) : (
          <DataError description="No data returned." />
        );
      }

      if (
        !["installed", "pending_install", "failed_install"].includes(
          swInstallResult.status
        )
      ) {
        return (
          <DataError
            description={`Unexpected software install status ${swInstallResult.status}`}
          />
        );
      }
    }

    return (
      <div className={`${baseClass}__modal-content`}>
        <StatusMessage
          installResult={installResultWithHostDisplayName}
          softwareName={getDisplayedSoftwareName(
            hostSoftware?.name,
            hostSoftware?.display_name
          )}
          isMyDevicePage={!!deviceAuthToken}
          contactUrl={contactUrl}
          canOverrideFailureWithInstalled={canOverrideFailureWithInstalled}
          activityCreatedAt={detailsFromProps.activity_created_at}
          skippedInstall={detailsFromProps.skipped_install}
        />

        {/* Package SHA-256 hash — backend hydrates `hash_sha256` on the
            install result. Guarded so the row stays out of the DOM for
            older results and VPP/App-Store paths whose payload doesn't
            carry a package hash. */}
        {swInstallResult?.hash_sha256 && (
          <div className={`${baseClass}__hash-row`}>
            <DataSet
              title="Package SHA-256 hash:"
              value={
                <>
                  <TooltipTruncatedText
                    className={`${baseClass}__hash`}
                    value={swInstallResult.hash_sha256}
                  />
                  <CopyButton
                    copyText={swInstallResult.hash_sha256}
                    variant="subdued"
                    ariaLabel="Copy hash to clipboard"
                  />
                </>
              }
            />
          </div>
        )}

        {shouldShowInventoryVersions && renderInventoryVersionsSection()}
        {isInstalledByFleet &&
          !overrideFailedMessageWithInstalledMessage &&
          renderInstallDetailsSection()}
      </div>
    );
  };

  return (
    <Modal
      title="Install details"
      onExit={onCancel}
      onEnter={onCancel}
      className={baseClass}
    >
      {renderContent()}
      <ModalButtons
        deviceAuthToken={deviceAuthToken}
        status={swInstallResult?.status}
        hostSoftwareId={hostSoftware?.id}
        onRetry={onRetry}
        onCancel={onCancel}
      />
    </Modal>
  );
};

export default SoftwareInstallDetailsModal;
