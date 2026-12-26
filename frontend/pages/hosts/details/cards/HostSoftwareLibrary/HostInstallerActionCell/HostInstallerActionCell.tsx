/**
 * HostInstallerActionCell is only used on Host details > Software Library card.
 * Displays install/uninstall buttons for host installers.
 * HostInstallerActionButton is reused for install/uninstall buttons
 * in Fleet Desktop > Self-service but with different disabled states and tooltips.
 */

import React, { useState, useEffect, ReactNode } from "react";

import ActionsDropdown from "components/ActionsDropdown";
import Button from "components/buttons/Button";
import Icon from "components/Icon";
import { IconNames } from "components/icons";
import TooltipWrapper from "components/TooltipWrapper";
import { IDropdownOption } from "interfaces/dropdownOption";
import {
  IHostSoftwarePackage,
  IHostAppStoreApp,
  EnhancedSoftwareInstallUninstallStatus,
  IHostSoftwareWithUiStatus,
  isMsStoreApp,
  NO_VERSION_OR_HOST_DATA_SOURCES,
  SCRIPT_PACKAGE_SOURCES,
  isAppleMdmOnlySoftware,
  isAppleMdmOnlySoftwareSource,
} from "interfaces/software";

import {
  getInstallerActionButtonConfig,
  getStatusInstalledVersions,
  IButtonDisplayConfig,
} from "../../Software/helpers";

interface IActionButtonState {
  installDisabled: boolean;
  installTooltip?: React.ReactNode;
  uninstallDisabled: boolean;
  uninstallTooltip?: React.ReactNode;
  moreDisabled?: boolean;
}

export interface IGetActionButtonStateProps {
  hostScriptsEnabled: boolean;
  softwareId: number;
  status: EnhancedSoftwareInstallUninstallStatus | null;
  softwarePackage: IHostSoftwarePackage | null;
  appStoreApp: IHostAppStoreApp | null;
  hostMDMEnrolled?: boolean;
  isMyDevicePage?: boolean;
  installedVersionsDetected: boolean | null;
}

interface IHostInstallerActionButtonProps {
  baseClass: string;
  tooltip?: React.ReactNode;
  disabled: boolean;
  onClick: () => void;
  icon: IconNames;
  text: string;
  testId?: string;
}

interface IHostInstallerActionCellProps {
  software: IHostSoftwareWithUiStatus;
  /** Returns true on API success, false on API failure so the row can clear
   * its optimistic pending state. Callers that ignore the return value
   * (fire-and-forget) are still supported. */
  onClickInstallAction: (
    softwareId: number,
    isSoftwarePackage?: boolean
  ) => Promise<boolean> | void;
  onClickUninstallAction: () => Promise<boolean> | void;
  onClickOpenInstructionsAction?: () => void;
  baseClass: string;
  hostScriptsEnabled?: boolean;
  hostMDMEnrolled?: boolean;
  /** Different disabled states and tooltips compared to host details > library and fleet desktop > self-service */
  isMyDevicePage?: boolean;
}

export const getActionButtonState = ({
  hostScriptsEnabled,
  status,
  appStoreApp,
  softwarePackage,
  hostMDMEnrolled,
  isMyDevicePage,
  installedVersionsDetected,
}: IGetActionButtonStateProps): IActionButtonState => {
  // Determine platform and management method
  const platform = softwarePackage?.platform || "";
  // Microsoft Store (Windows) app_store_apps install via fleetd scripts, not
  // MDM, so they take the script-package path for gating and uninstall.
  const isMdmManagedAppStore =
    isAppleMdmOnlySoftware(platform) ||
    (!!appStoreApp && !isMsStoreApp(appStoreApp));

  // Pending states take priority
  const isPending = ["pending_install", "pending_uninstall"].includes(
    status || ""
  );

  if (isPending) {
    return {
      installDisabled: true,
      uninstallDisabled: true,
      moreDisabled: true,
    };
  }

  /** My Device page doesn’t enforce tooltips/extra restrictions
   * as these are enforced by the UI to hide when host scripts are
   * not enabled, not enrolled into MDM, etc */
  if (isMyDevicePage) {
    return {
      installDisabled: false,
      uninstallDisabled: false,
      moreDisabled: false,
    };
  }

  /** Host details > Software > Library page has additional tooltips and
   * disabled states than My Device > Self-service page */

  /** If scripts are not enabled, software actions disabled with tooltip on
   * Host details > Software > Library but doesn't show to Fleet Desktop > Self-service. */
  const requiresScripts = !isMdmManagedAppStore;
  if (requiresScripts && !hostScriptsEnabled) {
    return {
      installDisabled: true,
      uninstallDisabled: true,
      installTooltip: "To install, turn on host scripts.",
      uninstallTooltip: "To uninstall, turn on host scripts.",
      moreDisabled: !installedVersionsDetected, // Can still reach how to open if scripts are disabled but app is installed
    };
  }

  /** If MDM is not enrolled, software actions disabled with tooltip on
   * Host details > Software > Library but doesn't show Fleet Desktop > Self-service */
  if (isMdmManagedAppStore) {
    return {
      installDisabled: !hostMDMEnrolled,
      uninstallDisabled: true,
      installTooltip: !hostMDMEnrolled
        ? "To install, turn on MDM for this host."
        : undefined,
    };
  }

  // Default: actions enabled, no tooltips
  return {
    installDisabled: false,
    uninstallDisabled: false,
    moreDisabled: false,
  };
};

const getMoreActionsDropdownOptions = (
  canViewOpenInstructions: boolean,
  canUninstallSoftware: boolean,
  isUninstallDisabled: boolean,
  uninstallTooltip: ReactNode,
  uninstallText: string
) => {
  const options: IDropdownOption[] = [];

  if (canViewOpenInstructions) {
    options.unshift({
      label: "How to open",
      value: "instructions",
      disabled: false,
    });
  }

  if (canUninstallSoftware) {
    options.unshift({
      label: uninstallText,
      value: "uninstall",
      disabled: isUninstallDisabled,
      tooltipContent: uninstallTooltip,
    });
  }

  return options;
};

export const HostInstallerActionButton = ({
  baseClass,
  tooltip,
  disabled,
  onClick,
  icon,
  text,
  testId,
}: IHostInstallerActionButtonProps) => (
  <div className={`${baseClass}__item-action`}>
    <TooltipWrapper
      tipContent={tooltip}
      underline={false}
      showArrow
      position="top"
    >
      <Button
        variant="secondary"
        type="button"
        className={`${baseClass}__item-action-button`}
        onClick={onClick}
        disabled={disabled}
        size="small"
      >
        <Icon name={icon} color="ui-fleet-black-75" />
        <span data-testid={testId}>{text}</span>
      </Button>
    </TooltipWrapper>
  </div>
);

/** HostInstallerActionCell component has different disabled states
 * and tooltips for Host details > Library HostInstallerActionCell than
 * Fleet Desktop > Self-service HostInstallerActionCell */
export const HostInstallerActionCell = ({
  software,
  onClickInstallAction,
  onClickUninstallAction,
  onClickOpenInstructionsAction,
  baseClass,
  hostScriptsEnabled,
  hostMDMEnrolled,
  isMyDevicePage = false,
}: IHostInstallerActionCellProps) => {
  const { id, status, package: pkg, app_store_app, ui_status } = software;

  // buttonDisplayConfig is used to track the display text and icons of the install and uninstall button
  const [
    buttonDisplayConfig,
    setButtonDisplayConfig,
  ] = useState<IButtonDisplayConfig>({
    install: getInstallerActionButtonConfig("install", ui_status),
    uninstall: getInstallerActionButtonConfig("uninstall", ui_status),
  });

  // Local “clicked” state so the button disables immediately
  const [
    isInstallUninstallPendingLocal,
    setIsInstallUninstallPendingLocal,
  ] = useState(false);

  useEffect(() => {
    // reset local pending state when status leaves pending (API round‑trip finished)
    if (status !== "pending_install" && status !== "pending_uninstall") {
      setIsInstallUninstallPendingLocal(false);
    }

    // We update the text/icon only when we see a change to a non-pending status
    // Pending statuses keep the original text shown (e.g. "Retry" text on failed
    // install shouldn't change to "Install" text because it was clicked and went
    // pending. Once the status is no longer pending, like 'installed' the
    // text will update to "Reinstall")
    if (status !== "pending_install" && status !== "pending_uninstall") {
      setButtonDisplayConfig({
        install: getInstallerActionButtonConfig("install", ui_status),
        uninstall: getInstallerActionButtonConfig("uninstall", ui_status),
      });
    }
  }, [status, ui_status]);

  const statusInstalledVersions = getStatusInstalledVersions(software);
  const installedVersionsDetected =
    statusInstalledVersions && statusInstalledVersions.length > 0;

  const installedTgzPackageDetected =
    software.source === "tgz_packages" &&
    [
      "installed",
      "pending_uninstall",
      "uninstalling",
      "failed_uninstall",
    ].includes(ui_status);

  const ranScriptPackageDetected =
    SCRIPT_PACKAGE_SOURCES.includes(software.source) &&
    ui_status === "ran_script";

  // NO_VERSION_OR_HOST_DATA_SOURCES (tgz + script-only .ps1/.sh/.py) may be
  // uploaded without an uninstall script, so gate the Uninstall action on the
  // flag for those sources. Other package types default an uninstall script
  // from the extension.
  const sourceMayLackUninstallScript = NO_VERSION_OR_HOST_DATA_SOURCES.includes(
    software.source
  );
  const uninstallScriptAvailable =
    !sourceMayLackUninstallScript || !!pkg?.has_uninstall_script;

  const isIpaPackage = isAppleMdmOnlySoftwareSource(software.source) && !!pkg;

  const msStoreApp = isMsStoreApp(app_store_app) ? app_store_app : null;

  const canUninstallSoftware =
    (!app_store_app || !!msStoreApp) &&
    !isIpaPackage &&
    (!!pkg || !!msStoreApp) &&
    uninstallScriptAvailable &&
    // Show uninstall button even when the status is installed but the host's
    // inventory has no matching title ID with the installer.
    (installedVersionsDetected ||
      installedTgzPackageDetected ||
      ranScriptPackageDetected ||
      ui_status === "installed" ||
      ui_status === "recently_installed");

  // Instructions to open software available for macOS apps and Windows programs only
  const canViewOpenInstructions =
    ["apps", "programs"].includes(software.source) &&
    !!installedVersionsDetected;

  const {
    installDisabled,
    installTooltip,
    uninstallDisabled,
    uninstallTooltip,
    moreDisabled,
  } = getActionButtonState({
    hostScriptsEnabled: hostScriptsEnabled || false,
    softwareId: id,
    status,
    appStoreApp: app_store_app,
    hostMDMEnrolled,
    softwarePackage: pkg,
    isMyDevicePage,
    installedVersionsDetected,
  });

  // Wrap handlers to disable action button(s) immediately, important for slow
  // connections/APIs. Reset only on failure (explicit false OR rejection) so
  // success stays owned by the status→pending transition — no re-enable
  // flicker before the parent's refetch propagates.
  const handleInstallClick = async () => {
    if (installDisabled || isInstallUninstallPendingLocal) return;
    setIsInstallUninstallPendingLocal(true);
    try {
      const ok = await onClickInstallAction(
        id,
        SCRIPT_PACKAGE_SOURCES.includes(software.source)
      );
      if (ok === false) setIsInstallUninstallPendingLocal(false);
    } catch {
      setIsInstallUninstallPendingLocal(false);
    }
  };

  const handleUninstallClick = async () => {
    if (uninstallDisabled || isInstallUninstallPendingLocal) return;
    // On My Device, uninstall opens a confirmation modal instead of calling the
    // API directly. Skip the optimistic pending flag so cancelling the modal
    // doesn't leave the row's buttons stuck disabled (#50856).
    if (!isMyDevicePage) {
      setIsInstallUninstallPendingLocal(true);
    }
    try {
      const ok = await onClickUninstallAction();
      if (ok === false) setIsInstallUninstallPendingLocal(false);
    } catch {
      setIsInstallUninstallPendingLocal(false);
    }
  };

  const onSelectOption = (option: string) => {
    switch (option) {
      case "uninstall":
        handleUninstallClick();
        break;
      case "instructions":
        onClickOpenInstructionsAction && onClickOpenInstructionsAction();
        break;
      default:
    }
  };

  const renderInstallButton = () => (
    <HostInstallerActionButton
      baseClass={baseClass}
      tooltip={installTooltip}
      disabled={installDisabled || isInstallUninstallPendingLocal}
      onClick={handleInstallClick}
      icon={buttonDisplayConfig.install.icon}
      text={buttonDisplayConfig.install.text}
      testId={`${baseClass}__install-button--test`}
    />
  );

  const renderUninstallButton = () => {
    if (!canUninstallSoftware) {
      return null;
    }

    return (
      <HostInstallerActionButton
        baseClass={baseClass}
        tooltip={uninstallTooltip}
        disabled={uninstallDisabled || isInstallUninstallPendingLocal}
        onClick={handleUninstallClick}
        icon={buttonDisplayConfig.uninstall.icon}
        text={buttonDisplayConfig.uninstall.text}
        testId={`${baseClass}__uninstall-button--test`}
      />
    );
  };

  const renderSecondaryActions = () => {
    // Case: both uninstall + instructions → "More" dropdown
    if (canUninstallSoftware && canViewOpenInstructions) {
      return (
        <div className={`${baseClass}__more-actions-wrapper`}>
          <ActionsDropdown
            className={`${baseClass}__more-actions-dropdown`}
            onChange={onSelectOption}
            placeholder="More"
            options={getMoreActionsDropdownOptions(
              canViewOpenInstructions,
              canUninstallSoftware,
              uninstallDisabled || isInstallUninstallPendingLocal,
              uninstallTooltip,
              buttonDisplayConfig.uninstall.text
            )}
            variant="secondary"
            disabled={moreDisabled}
          />
        </div>
      );
    }

    // Case: uninstall only → Uninstall. button
    if (canUninstallSoftware) {
      return renderUninstallButton();
    }

    // Case: instructions only → How to open button
    if (canViewOpenInstructions && onClickOpenInstructionsAction) {
      return (
        <HostInstallerActionButton
          baseClass={baseClass}
          disabled={false}
          onClick={onClickOpenInstructionsAction}
          icon="info"
          text="How to open"
          testId={`${baseClass}__instructions-button--test`}
        />
      );
    }

    // Case: no secondary actions
    return null;
  };

  if (isMyDevicePage) {
    return (
      <div className={`${baseClass}__item-actions`}>
        {renderInstallButton()}
        {renderSecondaryActions()}
      </div>
    );
  }

  return (
    <div className={`${baseClass}__item-actions`}>
      {renderInstallButton()}
      {renderUninstallButton()}
    </div>
  );
};

export default HostInstallerActionCell;
