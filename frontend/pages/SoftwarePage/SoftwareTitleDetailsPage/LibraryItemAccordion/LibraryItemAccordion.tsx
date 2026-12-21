import classnames from "classnames";
import React, { useState } from "react";

import Button from "components/buttons/Button";
import CopyButton from "components/buttons/CopyButton";
import CustomLink from "components/CustomLink";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import { GraphicNames } from "components/graphics";
import Icon from "components/Icon";
import { IconNames } from "components/icons";
import TooltipTruncatedText from "components/TooltipTruncatedText";
import TooltipWrapper from "components/TooltipWrapper";
import TruncatedTextList from "components/TruncatedTextList";
import { ILabelSoftwareTitle } from "interfaces/label";
import { InstallerType, SoftwareSource } from "interfaces/software";
import {
  getAutoUpdateTooltip,
  getSelfServiceTooltip,
  isAndroidWebApp,
} from "pages/SoftwarePage/helpers";
import InstallerDetailsWidget from "pages/SoftwarePage/SoftwareTitleDetailsPage/SoftwareInstallerCard/InstallerDetailsWidget";

const baseClass = "library-item-accordion";

export type LibraryItemLabelKind = "includeAny" | "includeAll" | "excludeAny";

/** Which status badge the active row renders, if any. `undefined` (the
 * default) renders no badge. The three states are mutually exclusive by
 * construction — the type system, not prop comments, enforces this. */
export type LibraryItemBadgeState = "latest" | "pinned" | "majorVersion";

const LABEL_KIND_HEADING: Record<LibraryItemLabelKind, string> = {
  includeAny: "Include any",
  includeAll: "Include all",
  excludeAny: "Exclude any",
};

export interface ILibraryItemAccordionProps {
  /** Software title display name (or package filename for custom packages). */
  filename: string;
  version?: string | null;
  /** ISO timestamp. Rendered as "Added X ago". Omit to hide it. */
  addedAt?: string;

  /** Drives the file/store icon and the version-row treatment.
   * - "package" (default): file-pkg graphic, plain version text
   * - "app-store" without `androidPlayStoreId`: Apple App Store icon, version + "Updated every hour." tooltip
   * - "app-store" with `androidPlayStoreId`: Play Store icon, "Latest" + Play Store link tooltip (web apps hide the version entirely) */
  installerType?: InstallerType;
  /** Play Store package id (e.g. `com.android.chrome`). Presence implies an Android app. */
  androidPlayStoreId?: string;
  /** Microsoft Store ID (e.g. `9NBHCS1LX4R0`). Presence implies a Windows Store app. */
  msStoreId?: string;
  /** Fleet-maintained app — switches the version tooltip to the "Actions > Edit" hint. */
  isFma?: boolean;
  isLatestFmaVersion?: boolean;
  /** Hide the version entirely (script-only packages). */
  isScriptPackage?: boolean;
  /** Software source, threaded to the installer widget to pick the file icon
   * (e.g. `file-py` for `py_packages`). */
  source?: SoftwareSource;
  isTarballPackage?: boolean;
  /** Apple App Store app whose platform is iOS or iPadOS. Drops the
   * "policy automation" leg from the info-icon tooltip — `automatic_install`
   * is not supported for iOS or iPadOS. */
  isIosOrIpadosApp?: boolean;
  /** When false, the row is dimmed and the expand affordance is hidden. */
  isActive: boolean;

  /** Mirrors backend WRITE on the `SoftwareInstaller` entity — admin or
   * maintainer. Compute with `permissions.canWriteSoftware(user, teamId)`.
   * Gates every edit/delete affordance on the row: the label-count badge
   * (button → static span), the expanded-panel labels-click handler, the
   * inactive-row "Select Actions > Versions and pin it to deploy this version instead"
   * hover tooltip, and the trash button (hidden entirely when false). */
  canEditSoftware: boolean;

  /** Which status badge the active row renders. `"latest"` → "Latest" with a
   * refresh icon. `"pinned"` → "Pinned" with a pin icon. `"majorVersion"` →
   * "Major version" with the same pin icon, distinct label. `undefined` →
   * no badge. Inactive rows never render a badge regardless. */
  badgeState?: LibraryItemBadgeState;

  /** Labels assigned to this version (drives the label-count badge and the expanded Labels row). */
  labels?: ILabelSoftwareTitle[] | null;
  /** How `labels` are scoped — matches backend label fields. Defaults to "includeAny". */
  labelKind?: LibraryItemLabelKind;

  installed: number;
  pending: number;
  failed: number;

  /** Link targets for the install-status counts. Every count renders as a
   * link to the corresponding hosts filter — there is no plain-text fallback,
   * since the production page always builds these from the title id. */
  installedPath: string;
  pendingPath: string;
  failedPath: string;

  hashSha256?: string | null;
  /** Show the download button for this row. This should be true only when
   * `onDownloadClick` is wired to download the installer represented by this
   * row (typically the active installer). False for App Store / Play Store
   * apps, which have no installer file to download. */
  canDownload?: boolean;

  /** Click handler for whichever badge is rendered per `badgeState`. The
   * consumer can branch on `badgeState` inside the callback if it needs to
   * differentiate (e.g. exact vs major-version pin); the row itself fires the
   * same callback for all three. When undefined, the badge still renders but
   * as a non-interactive span — used for FMA rows viewed by users without
   * edit permission, so the pin state is visible without a bogus affordance. */
  onBadgeClick?: () => void;
  onLabelCountClick?: () => void;
  /** Click on the labels list in the expanded panel — opens the edit software
   * modal. Wired as a CustomLink-style underline button via TruncatedTextList. */
  onLabelsClick?: () => void;
  /** Click handler for the pencil "Edit" button in the expanded panel — opens
   * the same edit software modal reached via the label-count badge. Gated on
   * `canEditSoftware`; when omitted the button is hidden. */
  onEditClick?: () => void;
  onDownloadClick?: () => void;
  onTrashClick?: () => void;

  /** Single page-level flag mirroring `SoftwareTitleDetailsPage`'s
   * `canActivateMultiplePackages` — true for titles that can hold multiple
   * custom packages. Drives the row's self-service / auto-install icons
   * (and the absence of the Latest badge, which is FMA-only by gate). */
  canActivateMultiplePackages?: boolean;
  /** Drives the self-service icon's tooltip variant and visibility on the
   * custom-package row. Mirrors `packages[].self_service`. */
  isSelfService?: boolean;
  /** Drives the auto-install icon's visibility on the custom-package row.
   * Truthy when the package has ≥1 linked auto-install policy. Custom
   * packages don't support patch policies, so this is auto-install only. */
  hasAutoInstallPolicy?: boolean;
  /** Self-service tooltip copy varies for Android Play Store apps. Wired
   * through for completeness even though the current call sites only enable
   * the custom-package path for desktop titles. */
  isAndroidPlayStoreApp?: boolean;
  /** Click handler for the self-service icon — opens the per-package Edit
   * software modal (same target as the labels-count badge). */
  onSelfServiceClick?: () => void;
  /** Click handler for the auto-install icon — the page resolves whether to
   * navigate straight to the single linked policy or open the PoliciesModal,
   * scoped to THIS package's policies. */
  onAutoInstallClick?: () => void;

  /** Parallel of `canActivateMultiplePackages` for App Store app titles that
   * can hold multiple versions (iOS, iPadOS, Android). Drives the per-row
   * self-service and auto-update icons. */
  canActivateMultipleVersions?: boolean;
  /** Drives the auto-update icon's visibility on multi-version App Store
   * rows. Mirrors the version's `auto_update_enabled`. */
  isAutoUpdateEnabled?: boolean;
  /** Daily maintenance window shown in the auto-update icon's tooltip, in
   * the host's local time (e.g. `"00:00"` to `"04:00"`). */
  autoUpdateWindowStart?: string | null;
  autoUpdateWindowEnd?: string | null;
  /** Click handler for the auto-update icon — opens the per-version Edit
   * version modal (same target as the labels-count badge). */
  onAutoUpdateClick?: () => void;

  /** Override the row's auto-picked icon with a specific graphic. Used by
   * App Store app version rows to show a configuration-profile glyph (the
   * row represents a configuration, not an app). */
  graphicOverride?: GraphicNames;
  /** Override the row's icon with an arbitrary node (e.g. the title's
   * `SoftwareIcon`). Takes precedence over `graphicOverride`. */
  iconOverride?: React.ReactNode;

  /** Suppress the version chip's "Updated every hour." / Play Store tooltip
   * on this row. Used by App Store app version rows where the app metadata
   * header above the list already surfaces that tooltip. */
  hideVersion?: boolean;
}

const ALL_HOSTS_LABEL = "All hosts";

const LibraryItemAccordion = ({
  filename,
  version,
  addedAt,
  installerType = "package",
  androidPlayStoreId,
  msStoreId,
  isFma = false,
  isLatestFmaVersion,
  isScriptPackage = false,
  source,
  isTarballPackage = false,
  isIosOrIpadosApp = false,
  isActive,
  canEditSoftware,
  badgeState,
  labels,
  labelKind = "includeAny",
  installed,
  pending,
  failed,
  installedPath,
  pendingPath,
  failedPath,
  hashSha256,
  canDownload,
  onBadgeClick,
  onLabelCountClick,
  onLabelsClick,
  onEditClick,
  onDownloadClick,
  onTrashClick,
  canActivateMultiplePackages = false,
  isSelfService = false,
  hasAutoInstallPolicy = false,
  isAndroidPlayStoreApp = false,
  onSelfServiceClick,
  onAutoInstallClick,
  canActivateMultipleVersions = false,
  isAutoUpdateEnabled = false,
  autoUpdateWindowStart,
  autoUpdateWindowEnd,
  onAutoUpdateClick,
  graphicOverride,
  iconOverride,
  hideVersion = false,
}: ILibraryItemAccordionProps) => {
  const [expanded, setExpanded] = useState(false);

  const labelCount = labels?.length ?? 0;
  const hasLabelScope = labelCount > 0;
  const showAllHostsBadge = isActive && !hasLabelScope;

  const canExpand = isActive;
  const isExpanded = canExpand && expanded;

  const toggleExpanded = () => {
    if (!canExpand) return;
    setExpanded((prev) => !prev);
  };

  const inactiveTooltip = (
    <>
      Select <strong>Actions &gt; Versions</strong> and pin it to deploy this
      version instead.
    </>
  );

  const sortedLabelNames = (labels ?? [])
    .map((l) => l.name)
    .sort((a, b) => a.localeCompare(b));

  const renderLabelCountTooltip = () => (
    <div style={{ textAlign: "center" }}>
      <strong>{LABEL_KIND_HEADING[labelKind]}:</strong>
      <br />
      {sortedLabelNames.map((name, i) => (
        <React.Fragment key={name}>
          {name}
          {i < sortedLabelNames.length - 1 && <br />}
        </React.Fragment>
      ))}
    </div>
  );

  const handleBadgeClick = (handler?: () => void) => (
    e: React.MouseEvent | React.KeyboardEvent
  ) => {
    e.stopPropagation();
    handler?.();
  };

  // Only FMA rows receive a `badgeState`; the click handler is further gated
  // on canEditSoftware. When the handler is present, render as a Button that
  // opens the versions modal; when absent (observer viewing an FMA), render
  // as a static span so the pin state stays visible without a bogus affordance.
  const renderStatusBadge = (iconName: IconNames, label: string) => {
    if (onBadgeClick) {
      return (
        <Button
          variant="subdued"
          size="small"
          onClick={handleBadgeClick(onBadgeClick)}
          className={`${baseClass}__badge-button`}
          icon={iconName}
        >
          <span>{label}</span>
        </Button>
      );
    }
    return (
      <span
        className={`${baseClass}__badge-button ${baseClass}__badge-button--static`}
      >
        <Icon name={iconName} />
        <span>{label}</span>
      </span>
    );
  };

  // Per-row indicator icon — tooltipped, optionally wrapped in a Button when
  // a click handler is provided AND the caller's gate (e.g. permission) is
  // open. Falls back to a static Icon otherwise. Used for the self-service
  // and auto-install indicators on multi-package custom rows.
  const renderRowActionIcon = ({
    iconName,
    tooltipContent,
    ariaLabel,
    onClick,
    canClick = true,
  }: {
    iconName: IconNames;
    tooltipContent: React.ReactNode;
    ariaLabel: string;
    onClick?: () => void;
    /** When false, the icon stays static even if `onClick` is provided —
     * used to gate clickability on permission (e.g. self-service). */
    canClick?: boolean;
  }) => (
    <TooltipWrapper
      tipContent={tooltipContent}
      showArrow
      underline={false}
      position="top"
      tipOffset={8}
    >
      {onClick && canClick ? (
        <Button
          variant="subdued"
          size="small"
          onClick={handleBadgeClick(onClick)}
          className={`${baseClass}__icon-button`}
          ariaLabel={ariaLabel}
          icon={iconName}
        />
      ) : (
        <Icon name={iconName} />
      )}
    </TooltipWrapper>
  );

  // Self-service tooltip mirrors the SoftwareSummaryCard chip's copy so the
  // per-row indicator says the same thing the title-level chip would.
  const renderSelfServiceIcon = () =>
    renderRowActionIcon({
      iconName: "self-service",
      tooltipContent: getSelfServiceTooltip(
        !!isIosOrIpadosApp,
        !!isAndroidPlayStoreApp
      ),
      // Opens the row's Edit version modal; the glyph is the context cue.
      ariaLabel: "Edit version",
      onClick: onSelfServiceClick,
      canClick: canEditSoftware,
    });

  // Auto-update icon on multi-version App Store rows. Opens the Edit version
  // modal (same target as the labels-count badge). Tooltip surfaces the
  // maintenance window when both ends are set.
  const renderAutoUpdateIcon = () => {
    const tooltipContent =
      autoUpdateWindowStart && autoUpdateWindowEnd
        ? getAutoUpdateTooltip(autoUpdateWindowStart, autoUpdateWindowEnd)
        : "Auto updates on.";
    return renderRowActionIcon({
      iconName: "install-auto",
      tooltipContent,
      ariaLabel: "Edit version",
      onClick: onAutoUpdateClick,
      canClick: canEditSoftware,
    });
  };

  // Auto-install icon navigates rather than edits — its label is verb-forward
  // ("View") so it doesn't read as a state toggle. Custom packages only
  // support auto-install policies (no patch policies), so there's no patch
  // variant here.
  const renderAutoInstallIcon = () =>
    renderRowActionIcon({
      iconName: "install-auto",
      tooltipContent: <>Policy triggers install.</>,
      ariaLabel: "View auto-install policies",
      onClick: onAutoInstallClick,
    });

  const renderHeaderBadges = () => {
    if (!isActive) return null;

    return (
      <div className={`${baseClass}__badges`}>
        {/* The "Latest" badge is FMA-specific — only Fleet-maintained apps
            have a meaningful "latest available cached version" concept that
            drives the badge state. VPP / App Store / Play Store / iOS
            in-house and custom packages do not render this badge.
            Pinned / Major version variants below also stay FMA-only by
            construction (only FMA exposes version pinning). */}
        {isFma &&
          badgeState === "latest" &&
          renderStatusBadge("update", "Latest")}
        {(canActivateMultiplePackages || canActivateMultipleVersions) &&
          isSelfService &&
          renderSelfServiceIcon()}
        {canActivateMultiplePackages &&
          hasAutoInstallPolicy &&
          renderAutoInstallIcon()}
        {canActivateMultipleVersions &&
          isAutoUpdateEnabled &&
          renderAutoUpdateIcon()}
        {badgeState === "pinned" && renderStatusBadge("pin", "Pinned")}
        {badgeState === "majorVersion" &&
          renderStatusBadge("pin", "Major version")}
        {hasLabelScope && (
          <TooltipWrapper
            tipContent={renderLabelCountTooltip()}
            showArrow
            underline={false}
            position="top"
            tipOffset={8}
          >
            {canEditSoftware ? (
              <Button
                variant="subdued"
                size="small"
                onClick={handleBadgeClick(onLabelCountClick)}
                className={`${baseClass}__badge-button`}
                icon="tag"
              >
                <span>{labelCount}</span>
              </Button>
            ) : (
              <span
                className={`${baseClass}__badge-button ${baseClass}__badge-button--static`}
              >
                <Icon name="tag" />
                <span>{labelCount}</span>
              </span>
            )}
          </TooltipWrapper>
        )}
        {showAllHostsBadge &&
          (canEditSoftware ? (
            <Button
              variant="subdued"
              size="small"
              onClick={handleBadgeClick(onLabelCountClick)}
              className={`${baseClass}__badge-button`}
              icon="tag"
            >
              <span>{ALL_HOSTS_LABEL}</span>
            </Button>
          ) : (
            <span
              className={`${baseClass}__badge-button ${baseClass}__badge-button--static`}
            >
              <Icon name="tag" />
              <span>{ALL_HOSTS_LABEL}</span>
            </span>
          ))}
      </div>
    );
  };

  const renderStatusCount = (
    iconName: "success" | "pending" | "error",
    count: number,
    label: string,
    iconTooltip: React.ReactNode,
    path: string,
    trailing?: React.ReactNode
  ) => (
    <div className={`${baseClass}__status-count`}>
      {iconTooltip ? (
        <TooltipWrapper
          tipContent={iconTooltip}
          showArrow
          underline={false}
          position="top"
          tipOffset={8}
          clickable={false}
        >
          <Icon name={iconName} />
        </TooltipWrapper>
      ) : (
        <Icon name={iconName} />
      )}
      <CustomLink
        url={path}
        text={`${count} ${label}`}
        className={`${baseClass}__status-count-link`}
      />
      {trailing}
    </div>
  );

  // Script-only packages swap the "installed" label/tooltip for "ran"
  // semantics; Android Play Store apps swap pending/failed tooltip wording
  // to match MDM check-in semantics.
  const isAndroidApp = !!androidPlayStoreId;
  const installedLabel = isScriptPackage ? "ran" : "installed";

  const getStatusCountTooltip = () => {
    if (isAndroidApp) {
      return (
        <>
          Latest status from setup experience. Doesn&apos;t include apps
          installed via self service.
        </>
      );
    }

    if (isTarballPackage) {
      return <>Latest status from policy automation or manual install.</>;
    }

    // `automatic_install` is not supported for iOS or iPadOS, so drop the
    // policy-automation leg.
    if (isIosOrIpadosApp) {
      return <>Latest status from setup experience or manual install.</>;
    }

    return (
      <>
        Latest status from policy automation,
        <br />
        setup experience, or manual install.
      </>
    );
  };

  const getInstalledIconTooltip = (): React.ReactNode => {
    if (isScriptPackage) {
      return (
        <>
          The script successfully
          <br />
          ran on these hosts.
        </>
      );
    }
    if (isAndroidApp) {
      return null;
    }
    return (
      <>
        Software is installed on these hosts
        <br />
        (install script finished with exit code 0).
        <br />
        Currently, if the software is uninstalled,
        <br />
        the &quot;Installed&quot; status won&apos;t be updated.
      </>
    );
  };

  const getPendingIconTooltip = (): React.ReactNode => {
    if (isScriptPackage) {
      return (
        <>
          Fleet is running the script or will do
          <br />
          so when the host comes online.
        </>
      );
    }
    if (isAndroidApp) {
      return (
        <>
          Software will be installed or configuration will
          <br />
          be applied the next time the host checks in.
        </>
      );
    }
    return (
      <>
        Fleet is installing/uninstalling or will
        <br />
        do so when the host comes online.
      </>
    );
  };

  const getFailedIconTooltip = (): React.ReactNode => {
    if (isScriptPackage) {
      return (
        <>
          These hosts failed to run the script.
          <br />
          Click on a host to view error(s).
        </>
      );
    }
    if (isAndroidApp) {
      return <>Software failed to install or configuration failed to apply.</>;
    }
    return (
      <>
        These hosts failed to install/uninstall
        <br />
        software. Click on a host to view error(s).
      </>
    );
  };

  const installedIconTooltip = getInstalledIconTooltip();
  const pendingIconTooltip = getPendingIconTooltip();
  const failedIconTooltip = getFailedIconTooltip();
  const statusCountsTooltip = getStatusCountTooltip();

  const renderLabelsBlock = () => {
    if (!hasLabelScope) return null;

    return (
      <div className={`${baseClass}__data-row`}>
        <p className={`${baseClass}__data-heading`}>
          {LABEL_KIND_HEADING[labelKind]}
        </p>
        <TruncatedTextList
          className={`${baseClass}__data-value`}
          items={sortedLabelNames}
          onClick={canEditSoftware ? onLabelsClick : undefined}
        />
      </div>
    );
  };

  const renderHashBlock = () => {
    if (!hashSha256) return null;

    return (
      <div className={`${baseClass}__data-row`}>
        <p className={`${baseClass}__data-heading`}>Hash</p>
        <div className={`${baseClass}__hash-row`}>
          <TooltipTruncatedText
            className={`${baseClass}__hash`}
            value={hashSha256}
          />
          <CopyButton
            copyText={hashSha256}
            variant="subdued"
            ariaLabel="Copy hash to clipboard"
          />
        </div>
      </div>
    );
  };

  // Aria-labels mirror the modal titles so screen readers announce what the
  // button actually opens. Multi-package custom titles and multi-version App
  // Store titles both target one version within the title (Edit/Delete
  // version); every other shape edits/deletes the title itself (Edit/Delete
  // software). See EditSoftwareModal / DeleteSoftwareModal / EditVersionModal.
  // Android web apps hold a single version, so the row edits targets and
  // deleting it deletes the software.
  const isWebApp = isAndroidWebApp(androidPlayStoreId);
  const isPerVersionRow =
    (canActivateMultiplePackages || canActivateMultipleVersions) && !isWebApp;
  const getEditAriaLabel = () => {
    if (isWebApp) return "Edit targets";
    return isPerVersionRow ? "Edit version" : "Edit software";
  };
  const editAriaLabel = getEditAriaLabel();
  const trashAriaLabel = isPerVersionRow ? "Delete version" : "Delete software";

  const renderTrashButtonBody = (disabled: boolean) => (
    <Button
      variant="secondary"
      disabled={disabled}
      onClick={onTrashClick}
      ariaLabel={trashAriaLabel}
      className={`${baseClass}__trash-button`}
      icon="trash"
    />
  );

  // GitOps-lock the trash button for installer types whose mutations should
  // flow through YAML rather than the UI:
  //   - FMA and App Store / Play Store: can't be managed via YAML in the
  //     ordinary sense, so UI mutations would just be reverted on next run.
  //   - Custom multi-package titles: the Edit modal is already visible-but-
  //     disabled for these in GitOps mode; delete follows the same lock so
  //     the row's mutation affordances stay consistent.
  // Single-package custom titles keep the shipped behavior — deletable via
  // UI with a GitOps banner in the delete modal.
  const isAppStore = installerType === "app-store";
  const lockedByGitOpsMode = isFma || isAppStore || canActivateMultiplePackages;

  const renderTrashButton = () =>
    lockedByGitOpsMode ? (
      <GitOpsModeTooltipWrapper
        position="top"
        tipOffset={8}
        entityType="software"
        renderChildren={(gitOpsDisabled) =>
          renderTrashButtonBody(!!gitOpsDisabled)
        }
      />
    ) : (
      renderTrashButtonBody(false)
    );

  // `<div role="button">` rather than `<button>` because the badges nested
  // inside are native `<button>`s — nesting them violates the HTML spec
  // (React fires `validateDOMNesting`). Keyboard handling mirrors
  // `DataTable.tsx`'s clickable-row pattern.
  const handleHeaderKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (!canExpand) return;
    if (e.key === "Enter" || e.key === " ") {
      e.preventDefault();
      toggleExpanded();
    }
  };

  const installerDetails = (
    <InstallerDetailsWidget
      className={`${baseClass}__installer-details`}
      softwareName={filename}
      installerType={installerType}
      version={version}
      addedTimestamp={addedAt}
      isFma={isFma}
      isLatestFmaVersion={isLatestFmaVersion}
      isScriptPackage={isScriptPackage}
      source={source}
      androidPlayStoreId={androidPlayStoreId}
      msStoreId={msStoreId}
      hideInstallerType
      graphicOverride={graphicOverride}
      iconOverride={iconOverride}
      hideVersion={hideVersion}
      // Inactive rows surface a single hover tooltip (the rollback hint);
      // suppress the widget's tooltips to avoid stacking two on the same
      // target. See `InstallerDetailsWidget` for the full set silenced.
      disableTooltips={!isActive}
    />
  );

  const headerButton = (
    <div
      role="button"
      className={`${baseClass}__header`}
      onClick={toggleExpanded}
      onKeyDown={handleHeaderKeyDown}
      aria-expanded={isExpanded}
      aria-disabled={!canExpand}
      tabIndex={canExpand ? 0 : -1}
    >
      <span
        className={classnames(`${baseClass}__chevron`, {
          [`${baseClass}__chevron--open`]: isExpanded,
        })}
      >
        <Icon name="chevron-right" color="ui-fleet-black-75" />
      </span>
      {isActive ? (
        installerDetails
      ) : (
        <TooltipWrapper
          className={`${baseClass}__inactive-tooltip`}
          tipContent={inactiveTooltip}
          showArrow
          underline={false}
          position="right"
          tipOffset={8}
          disableTooltip={!canEditSoftware}
        >
          {installerDetails}
        </TooltipWrapper>
      )}
      <div className={`${baseClass}__header-right`}>{renderHeaderBadges()}</div>
    </div>
  );

  return (
    <div
      className={classnames(baseClass, {
        [`${baseClass}--inactive`]: !isActive,
        [`${baseClass}--expanded`]: isExpanded,
      })}
    >
      {headerButton}

      {isExpanded && (
        <div className={`${baseClass}__panel`}>
          <div className={`${baseClass}__status-column`}>
            <div className={`${baseClass}__status-counts`}>
              {renderStatusCount(
                "success",
                installed,
                installedLabel,
                installedIconTooltip,
                installedPath,
                <TooltipWrapper
                  className={`${baseClass}__status-counts-info`}
                  tipContent={statusCountsTooltip}
                  showArrow
                  underline={false}
                  position="top"
                  tipOffset={8}
                >
                  <Icon name="info" color="ui-fleet-black-50" />
                </TooltipWrapper>
              )}
              {renderStatusCount(
                "pending",
                pending,
                "pending",
                pendingIconTooltip,
                pendingPath
              )}
              {renderStatusCount(
                "error",
                failed,
                "failed",
                failedIconTooltip,
                failedPath
              )}
            </div>
          </div>

          <div className={`${baseClass}__details-column`}>
            {renderLabelsBlock()}
            {renderHashBlock()}
          </div>

          <div className={`${baseClass}__actions-column`}>
            {canEditSoftware && onEditClick && (
              <Button
                variant="secondary"
                onClick={onEditClick}
                ariaLabel={editAriaLabel}
                className={`${baseClass}__edit-button`}
                icon="pencil"
              />
            )}
            {canDownload && (
              <Button
                variant="secondary"
                onClick={onDownloadClick}
                ariaLabel="Download installer"
                className={`${baseClass}__download-button`}
                icon="download"
              />
            )}
            {canEditSoftware && renderTrashButton()}
          </div>
        </div>
      )}
    </div>
  );
};

export default LibraryItemAccordion;
