/** software/titles/:id > First section */

import React, { useContext, useEffect, useMemo, useState } from "react";
import { InjectedRouter } from "react-router";

import Card from "components/Card";
import Chip from "components/Chip";
import { AppContext } from "context/app";
import { useSoftwareInstaller } from "hooks/useSoftwareInstallerMeta";
import {
  formatSoftwareType,
  isAndroidSoftwareSource,
  isAppleMdmOnlySoftwareSource,
  ISoftwareTitleDetails,
} from "interfaces/software";
import SoftwareDetailsSummary from "pages/SoftwarePage/components/cards/SoftwareDetailsSummary";
import {
  getAutoUpdateTooltip,
  getDisplayedSoftwareName,
  getSelfServiceTooltip,
  isAndroidWebApp,
  mergePolicies,
} from "pages/SoftwarePage/helpers";
import PATHS from "router/paths";
import { pluralize } from "utilities/strings/stringUtils";
import { getPathWithQueryParams } from "utilities/url";

import DeployModal from "../DeployModal";
import EditAutoUpdateConfigModal from "../EditAutoUpdateConfigModal";
import EditConfigurationModal from "../EditConfigurationModal";
import EditIconModal from "../EditIconModal";
import EditSoftwareModal from "../EditSoftwareModal";
import PoliciesModal from "../PoliciesModal";

interface ISoftwareSummaryCard {
  softwareTitle: ISoftwareTitleDetails;
  softwareId: number;
  teamId?: number;
  router: InjectedRouter;
  refetchSoftwareTitle: () => void;
  /** Opens the page-owned Versions modal; the Actions item is gated here by
   * `canManageVersions`. */
  onClickVersions: () => void;
  /** Bumped after an Edit appearance save so every icon of this title
   * (summary and the web app Library row) refetches. Owned by the page. */
  iconUploadedAt: string;
  setIconUploadedAt: (timestamp: string) => void;
  /** Canonical "this title can hold multiple custom packages" flag. When
   * true the card hides its Self-service / Auto install / Patch chips
   * (Library accordion rows show per-package icons instead) and collapses
   * the Actions dropdown into a single pencil-icon Edit-appearance button. */
  canActivateMultiplePackages?: boolean;
  /** Parallel of `canActivateMultiplePackages` for multi-version iOS/iPadOS/
   * Android App Store app titles. When true: hides title-level chips whose
   * state is now per-version (Self service, Auto update), swaps the Versions
   * data value to the admin-added version count, and collapses the Actions
   * dropdown into a single pencil-icon Edit (appearance) button. */
  canActivateMultipleVersions?: boolean;
}

const baseClass = "software-summary-card";

const getPolicyChipTooltip = (
  isPatchPolicyOnly: boolean,
  isSinglePolicy: boolean
) => {
  if (isPatchPolicyOnly) {
    return <>Policy fails if the host is on an older version.</>;
  }
  return isSinglePolicy ? (
    <>Policy triggers install.</>
  ) : (
    <>Policies trigger install.</>
  );
};

const SoftwareSummaryCard = ({
  softwareTitle,
  softwareId,
  teamId,
  router,
  refetchSoftwareTitle,
  onClickVersions,
  iconUploadedAt,
  setIconUploadedAt,
  canActivateMultiplePackages = false,
  canActivateMultipleVersions = false,
}: ISoftwareSummaryCard) => {
  const { isPremiumTier } = useContext(AppContext);
  const installerResult = useSoftwareInstaller(softwareTitle);

  const [showEditIconModal, setShowEditIconModal] = useState(false);
  const [showEditSoftwareModal, setShowEditSoftwareModal] = useState(false);
  const [showDeployModal, setShowDeployModal] = useState(false);
  const [showEditConfigurationModal, setShowEditConfigurationModal] = useState(
    false
  );
  const [
    showEditAutoUpdateConfigModal,
    setShowEditAutoUpdateConfigModal,
  ] = useState(false);
  const [showPoliciesModal, setShowPoliciesModal] = useState(false);

  // Team-scoped fields on the response (chips, dropdown, installer modals)
  // come from whichever team the backend picks on nil teamID — hide them
  // under "All fleets" rather than mislabel one team's state as an aggregate.
  const hasValidTeamId = typeof teamId === "number" && teamId >= 0;

  // Command palette lets the user switch fleets while a modal is open. The
  // modal unmounts because `softwareInstallerOnTeam` flips false on scope
  // change, but its `show*Modal` state persists and would remount the modal
  // on the next specific-fleet scope. Reset on team change so it can't.
  useEffect(() => {
    setShowEditIconModal(false);
    setShowEditSoftwareModal(false);
    setShowDeployModal(false);
    setShowEditConfigurationModal(false);
    setShowEditAutoUpdateConfigModal(false);
    setShowPoliciesModal(false);
  }, [teamId]);

  const softwareDisplayName = getDisplayedSoftwareName(
    softwareTitle.name,
    softwareTitle.display_name,
    softwareTitle.bundle_identifier
  );

  // Pre-compute meta-derived values via optional chaining so the hooks below
  // can run unconditionally (React requires stable hook order across renders).
  const installerType = installerResult?.meta.installerType;
  const isFleetMaintainedApp = !!installerResult?.meta.isFleetMaintainedApp;
  const isAndroidPlayStoreApp = !!installerResult?.meta.isAndroidPlayStoreApp;
  const isMsStoreApp = !!installerResult?.meta.isMsStoreApp;
  const isCustomPackage = !!installerResult?.meta.isCustomPackage;
  const isIosOrIpadosApp = !!installerResult?.meta.isIosOrIpadosApp;
  const canManageSoftware = !!installerResult?.meta.canManageSoftware;

  // Depend on the optional-chained sources directly so the memo's cache hits
  // when both are nullish — `?? []` would mint a fresh array literal each
  // render and bust the cache (and cascade into `headerPills` below).
  const packageAutoInstallPolicies =
    softwareTitle.packages?.[0]?.automatic_install_policies;
  const firstAppStoreApp = softwareTitle.app_store_apps?.[0];
  const appStoreAutoInstallPolicies =
    firstAppStoreApp?.automatic_install_policies;
  const patchPolicy = softwareTitle.packages?.[0]?.patch_policy;
  const mergedPolicies = useMemo(
    () =>
      mergePolicies({
        automaticInstallPolicies:
          packageAutoInstallPolicies ?? appStoreAutoInstallPolicies,
        patchPolicy,
      }),
    [packageAutoInstallPolicies, appStoreAutoInstallPolicies, patchPolicy]
  );
  const isSelfService =
    !!softwareTitle.packages?.[0]?.self_service ||
    !!firstAppStoreApp?.self_service;
  // Show the Auto install pill whenever the title has any linked policy —
  // patch-only policies live under `packages[0].patch_policy` (not in
  // `automatic_install_policies`), so we key off the merged set.
  const hasLinkedPolicies = mergedPolicies.length > 0;
  // If every linked policy is patch-only, surface a "Patch policy" pill
  // instead of "Auto install". When at least one policy is dynamic, the
  // Auto install pill wins (it's the stronger statement).
  const isPatchPolicyOnly =
    hasLinkedPolicies && mergedPolicies.every((p) => !p.type.has("dynamic"));

  // VPP / App Store distinguishes by installer source (app-store vs package),
  // not by the host OS — VPP apps can be macOS too, and an iOS/iPadOS title can
  // ship as a custom package.
  const isAppleVpp =
    installerType === "app-store" && !isAndroidPlayStoreApp && !isMsStoreApp;
  // Multi-package custom titles pluralize the kind chip — a title with two
  // .pkg installers reads "Custom packages", not "Custom package". Falls back
  // to singular for single-package titles (and back-compat responses where
  // `packages` is still null — `pluralize(0)` also returns the plural form,
  // but those titles never reach the custom-package branch of `find` below).
  const customPackageCount = softwareTitle.packages?.length ?? 1;
  const customPackageChipLabel = pluralize(
    customPackageCount,
    "Custom package"
  );
  // Order matters: `.find` returns the first truthy row. FMA is checked first
  // because a Fleet-maintained app uploaded as a custom package still counts
  // as FMA; Apple VPP precedes Play Store so cross-platform store titles label
  // by their dominant source; Custom package is the catch-all fallback.
  // Hidden on "All fleets": the kind derives from the backend's arbitrary-team
  // installer pick, so it's not a reliable aggregate fact either.
  const installerKindLabel = hasValidTeamId
    ? ([
        [isFleetMaintainedApp, "Fleet-maintained"],
        [isAppleVpp, "App Store (VPP)"],
        [isMsStoreApp, "Microsoft Store"],
        [isCustomPackage, customPackageChipLabel],
      ] as const).find(([flag]) => flag)?.[1]
    : undefined;

  // Titles that can hold multiple custom packages move Self-service and
  // Auto-install/Patch indicators down to per-row icons on the Library
  // accordion. The title-level chips would be misleading when one package
  // is self-service and another isn't. FMA and iOS in-house .ipa keep the
  // chips since they're single-package — the flag is owned by the page.
  // Self-service / Auto install / Patch / Auto updates are per-team config.
  // On "All fleets" the backend returns state from an arbitrary team, so hide
  // the chips rather than mislabel it as an all-fleets fact.
  const showSelfServiceChip =
    hasValidTeamId &&
    isSelfService &&
    !canActivateMultiplePackages &&
    !canActivateMultipleVersions;
  const showAutoInstallChip =
    hasValidTeamId && hasLinkedPolicies && !canActivateMultiplePackages;
  // Gates on `app_store_apps` directly since `isAppleVpp` flips false when
  // a co-existing custom package hides the VPP installer. Suppressed on
  // multi-version titles because auto-update is a per-version setting there.
  const hasAppStoreApp = !!softwareTitle.app_store_apps?.length;
  const showAutoUpdateChip =
    hasValidTeamId &&
    hasAppStoreApp &&
    isIosOrIpadosApp &&
    !canActivateMultipleVersions &&
    !!softwareTitle.auto_update_enabled &&
    !!softwareTitle.auto_update_window_start &&
    !!softwareTitle.auto_update_window_end;
  const canEditAutoUpdateConfig =
    hasAppStoreApp && isIosOrIpadosApp && canManageSoftware;

  const showHeaderPills =
    !!installerKindLabel ||
    showSelfServiceChip ||
    showAutoInstallChip ||
    showAutoUpdateChip;

  const headerPills = useMemo(() => {
    if (!showHeaderPills) {
      return undefined;
    }
    return (
      <>
        {installerKindLabel && <Chip text={installerKindLabel} />}
        {showSelfServiceChip && (
          <Chip
            icon="self-service"
            text="Self service"
            tooltip={getSelfServiceTooltip(
              isAppleMdmOnlySoftwareSource(softwareTitle.source),
              isAndroidSoftwareSource(softwareTitle.source)
            )}
            tooltipTextBalanced={false}
          />
        )}
        {showAutoInstallChip && (
          <Chip
            icon={isPatchPolicyOnly ? undefined : "install-auto"}
            text={isPatchPolicyOnly ? "Patch policy" : "Auto install"}
            onClick={() => {
              // Single-policy case: jump straight to the policy. The modal
              // would just show a one-item list with that same link.
              if (mergedPolicies.length === 1) {
                router.push(
                  getPathWithQueryParams(
                    PATHS.POLICY_DETAILS(mergedPolicies[0].id),
                    { fleet_id: teamId }
                  )
                );
                return;
              }
              setShowPoliciesModal(true);
            }}
            tooltip={getPolicyChipTooltip(
              isPatchPolicyOnly,
              mergedPolicies.length === 1
            )}
          />
        )}
        {showAutoUpdateChip && (
          <Chip
            icon="install-auto"
            text="Auto updates"
            onClick={
              canEditAutoUpdateConfig
                ? () => setShowEditAutoUpdateConfigModal(true)
                : undefined
            }
            tooltip={getAutoUpdateTooltip(
              softwareTitle.auto_update_window_start ?? "",
              softwareTitle.auto_update_window_end ?? ""
            )}
          />
        )}
      </>
    );
  }, [
    showHeaderPills,
    installerKindLabel,
    showSelfServiceChip,
    showAutoInstallChip,
    isPatchPolicyOnly,
    mergedPolicies,
    softwareTitle.source,
    showAutoUpdateChip,
    canEditAutoUpdateConfig,
    softwareTitle.auto_update_window_start,
    softwareTitle.auto_update_window_end,
    router,
    teamId,
  ]);

  const policiesModal = showPoliciesModal && (
    <PoliciesModal
      policies={mergedPolicies}
      teamId={teamId}
      onExit={() => setShowPoliciesModal(false)}
    />
  );

  // Android web apps can only ever have one version, so Versions is hidden
  // and Type reads "Web app".
  const isWebApp = isAndroidWebApp(firstAppStoreApp?.app_store_id);
  const softwareType = isWebApp
    ? "Web app (Android)"
    : formatSoftwareType(softwareTitle);

  // Multi-version App Store titles show the admin-added version count (the
  // number of versions on the title's `app_store_apps` array) rather than
  // the inventory version count.
  const getVersionsCount = () => {
    if (isWebApp) return undefined;
    if (canActivateMultipleVersions) {
      return softwareTitle.app_store_apps?.length ?? 0;
    }
    return softwareTitle.versions?.length ?? 0;
  };
  const versionsCount = getVersionsCount();

  if (!installerResult) {
    return (
      <>
        <Card className={baseClass}>
          <SoftwareDetailsSummary
            displayName={softwareDisplayName}
            type={softwareType}
            publisher={softwareTitle.vendor}
            versions={versionsCount}
            hostCount={softwareTitle.hosts_count}
            countsUpdatedAt={softwareTitle.counts_updated_at}
            queryParams={{ software_title_id: softwareId, fleet_id: teamId }}
            name={softwareTitle.name}
            source={softwareTitle.source}
            iconUrl={softwareTitle.icon_url}
            iconUploadedAt={iconUploadedAt}
            headerPills={headerPills}
          />
        </Card>
        {policiesModal}
      </>
    );
  }

  const {
    softwareInstaller,
    isAndroidPlayStoreWebApp,
    androidPlayStoreId,
  } = installerResult.meta;

  const fleetMaintainedAppSlug =
    isPremiumTier &&
    isFleetMaintainedApp &&
    "fleet_maintained_app_slug" in softwareInstaller
      ? softwareInstaller.fleet_maintained_app_slug
      : undefined;
  const appStoreId =
    isPremiumTier && isAppleVpp && "app_store_id" in softwareInstaller
      ? softwareInstaller.app_store_id
      : undefined;
  const googlePlayId =
    isPremiumTier && !isAndroidPlayStoreWebApp ? androidPlayStoreId : undefined;
  const msStoreId =
    isPremiumTier && isMsStoreApp ? installerResult?.meta.msStoreId : undefined;

  const canEditAppearance = canManageSoftware;
  const canEditSoftware = canManageSoftware && !isAndroidPlayStoreApp;
  /** Permission to manage software + Google Playstore app (not a web app) or iOS/iPadOS app */
  const canEditConfiguration =
    canManageSoftware &&
    ((isAndroidPlayStoreApp && !isAndroidPlayStoreWebApp) || isIosOrIpadosApp);
  const canDeploySoftware =
    canManageSoftware && isFleetMaintainedApp && !!isPremiumTier;
  /** Versions / pin is a Premium-only Fleet-maintained app feature */
  const canManageVersions =
    canManageSoftware && isFleetMaintainedApp && !!isPremiumTier;
  const softwareInstallerOnTeam = hasValidTeamId && softwareInstaller;

  const onClickEditAppearance = () => setShowEditIconModal(true);
  const onClickEditSoftware = () => setShowEditSoftwareModal(true);
  const onClickDeploy = () => setShowDeployModal(true);
  const onClickEditConfiguration = () => setShowEditConfigurationModal(true);
  const onClickEditAutoUpdateConfig = () =>
    setShowEditAutoUpdateConfigModal(true);

  // Collapse the Actions dropdown into a single pencil-icon Edit (appearance)
  // button when per-X controls move to the Library accordion rows: custom
  // multi-package titles have per-package controls, multi-version App Store
  // titles (iOS/iPadOS/Android) have per-version controls.
  const useSingleEditAppearanceButton =
    canActivateMultiplePackages || canActivateMultipleVersions;

  return (
    <>
      <Card className={baseClass}>
        <SoftwareDetailsSummary
          displayName={softwareDisplayName}
          type={softwareType}
          publisher={softwareTitle.vendor}
          versions={versionsCount}
          hostCount={softwareTitle.hosts_count}
          countsUpdatedAt={softwareTitle.counts_updated_at}
          queryParams={{
            software_title_id: softwareId,
            fleet_id: teamId,
          }}
          name={softwareTitle.name}
          source={softwareTitle.source}
          iconUrl={softwareTitle.icon_url}
          iconUploadedAt={iconUploadedAt}
          canManageSoftware={canManageSoftware && hasValidTeamId}
          onClickEditAppearance={
            canEditAppearance ? onClickEditAppearance : undefined
          }
          onClickEditSoftware={
            // Multi-package AND multi-version titles move per-installer /
            // per-version editing to the Library accordion row; the page-
            // level Edit button collapses to a single pencil-icon Edit
            // (appearance) button below. Single-slot types (FMA, macOS VPP,
            // iOS in-house .ipa) keep the Actions dropdown.
            canEditSoftware && !useSingleEditAppearanceButton
              ? onClickEditSoftware
              : undefined
          }
          useSingleEditAppearanceButton={useSingleEditAppearanceButton}
          onClickDeploy={canDeploySoftware ? onClickDeploy : undefined}
          onClickVersions={canManageVersions ? onClickVersions : undefined}
          onClickEditConfiguration={
            canEditConfiguration ? onClickEditConfiguration : undefined
          }
          onClickEditAutoUpdateConfig={
            canEditAutoUpdateConfig ? onClickEditAutoUpdateConfig : undefined
          }
          headerPills={headerPills}
          fleetMaintainedAppSlug={fleetMaintainedAppSlug}
          appStoreId={appStoreId}
          vppToken={
            isPremiumTier && isAppleVpp
              ? firstAppStoreApp?.vpp_token ?? undefined
              : undefined
          }
          googlePlayId={googlePlayId}
          msStoreId={msStoreId}
        />
      </Card>
      {showEditIconModal && softwareInstallerOnTeam && (
        <EditIconModal
          softwareId={softwareId}
          teamIdForApi={teamId}
          software={softwareInstaller}
          onExit={() => setShowEditIconModal(false)}
          refetchSoftwareTitle={refetchSoftwareTitle}
          iconUploadedAt={iconUploadedAt}
          setIconUploadedAt={setIconUploadedAt}
          installerType={installerResult.meta.installerType}
          previewInfo={{
            name: softwareDisplayName,
            titleName: softwareTitle.name,
            type: softwareType,
            publisher: softwareTitle.vendor,
            source: softwareTitle.source,
            currentIconUrl: softwareTitle.icon_url,
            versions: softwareTitle.versions?.length ?? 0,
            countsUpdatedAt: softwareTitle.counts_updated_at,
            selfServiceVersion: softwareInstaller.version,
          }}
        />
      )}
      {showEditSoftwareModal && softwareInstallerOnTeam && (
        <EditSoftwareModal
          softwareId={softwareId}
          teamId={teamId}
          softwareInstaller={softwareInstaller}
          onExit={() => setShowEditSoftwareModal(false)}
          refetchSoftwareTitle={refetchSoftwareTitle}
          installerType={installerResult.meta.installerType}
          isFleetMaintainedApp={isFleetMaintainedApp}
          isIosOrIpadosApp={isIosOrIpadosApp}
          name={softwareTitle.name}
          displayName={softwareDisplayName}
          source={softwareTitle.source}
          iconUrl={softwareTitle.icon_url}
          preInstallQueryLocked={
            softwareTitle.packages?.[0]?.patch_policy?.patch_when_closed
          }
        />
      )}
      {showDeployModal && softwareInstallerOnTeam && (
        <DeployModal
          softwareTitle={softwareTitle}
          teamId={teamId}
          onSuccess={refetchSoftwareTitle}
          onExit={() => setShowDeployModal(false)}
        />
      )}
      {showEditConfigurationModal && softwareInstallerOnTeam && (
        <EditConfigurationModal
          softwareInstaller={softwareInstaller}
          softwareId={softwareId}
          teamId={teamId}
          isApplePlatform={isIosOrIpadosApp}
          refetchSoftwareTitle={refetchSoftwareTitle}
          onExit={() => setShowEditConfigurationModal(false)}
        />
      )}
      {showEditAutoUpdateConfigModal && softwareInstallerOnTeam && (
        <EditAutoUpdateConfigModal
          softwareTitle={softwareTitle}
          teamId={teamId}
          refetchSoftwareTitle={refetchSoftwareTitle}
          onExit={() => setShowEditAutoUpdateConfigModal(false)}
        />
      )}
      {policiesModal}
    </>
  );
};

export default SoftwareSummaryCard;
