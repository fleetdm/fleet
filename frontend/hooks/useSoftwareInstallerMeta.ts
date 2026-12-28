import { useContext, useMemo } from "react";

import { AppContext } from "context/app";
import useGitOpsMode from "hooks/useGitOpsMode";
import { isAndroid } from "interfaces/platform";
import {
  ISoftwareTitleDetails,
  ISoftwarePackage,
  IAppStoreApp,
  isSoftwarePackage,
  isAppleMdmOnlySoftwareSource,
  isMsStoreApp as isMsStoreAppRow,
  InstallerType,
} from "interfaces/software";
import { isAndroidWebApp } from "pages/SoftwarePage/helpers";
import {
  getInstallerCardInfo,
  InstallerCardInfo,
} from "pages/SoftwarePage/SoftwareTitleDetailsPage/helpers";
import { compareVersions } from "utilities/helpers";

export interface SoftwareInstallerMeta {
  installerType: InstallerType;
  /** Includes both Google Play Store apps and Google Play Store web apps */
  isAndroidPlayStoreApp: boolean;
  /** Only includes Google Play Store web apps */
  isAndroidPlayStoreWebApp: boolean;
  /** Microsoft Store (Windows) app. Shares the generic "programs" source with
   * uploaded .msi/.exe installers, so detection keys off the App Store row's
   * platform, not source. */
  isMsStoreApp: boolean;
  isFleetMaintainedApp: boolean;
  isLatestFmaVersion: boolean;
  isCustomPackage: boolean;
  isIosOrIpadosApp: boolean;
  sha256?: string;
  androidPlayStoreId?: string;
  msStoreId?: string;
  patchPolicy?: ISoftwarePackage["patch_policy"]; // Only available on FMA packages
  automaticInstallPolicies:
    | ISoftwarePackage["automatic_install_policies"]
    | IAppStoreApp["automatic_install_policies"];
  gitOpsModeEnabled: boolean;
  repoURL?: string;
  canManageSoftware: boolean;
  /** Raw ISoftwarePackage | IAppStoreApp data */
  softwareInstaller: ISoftwarePackage | IAppStoreApp;
}

export interface UseSoftwareInstallerResult {
  cardInfo: InstallerCardInfo;
  meta: SoftwareInstallerMeta;
}

/** This is used to extract software installer data
 * (FMA, VPP, Google Playstore Apps, custom packages)
 * from ISoftwareTitleDetails to be used in the UI  */
export const useSoftwareInstaller = (
  softwareTitle: ISoftwareTitleDetails
): UseSoftwareInstallerResult | undefined => {
  const appContext = useContext(AppContext);
  const { gitOpsModeEnabled, repoURL } = useGitOpsMode("software");

  return useMemo(() => {
    if (!softwareTitle.packages?.[0] && !softwareTitle.app_store_apps?.length) {
      return undefined;
    }

    const cardInfo = getInstallerCardInfo(softwareTitle);
    const { softwareInstaller, source } = cardInfo;

    const isIosOrIpadosApp = isAppleMdmOnlySoftwareSource(source);

    const installerType: InstallerType = isSoftwarePackage(softwareInstaller)
      ? "package"
      : "app-store";

    const isAndroidPlayStoreApp =
      "platform" in softwareInstaller &&
      isAndroid(softwareInstaller.platform ?? "");

    const isAndroidPlayStoreWebApp =
      isAndroidPlayStoreApp && "app_store_id" in softwareInstaller
        ? isAndroidWebApp(softwareInstaller.app_store_id)
        : false;

    // The installer meta hook sees a union of IAppStoreApp | ISoftwarePackage;
    // narrow to app-store rows first so a hypothetical future ISoftwarePackage
    // with a `platform` field doesn't false-positive.
    const isMsStoreApp =
      "app_store_id" in softwareInstaller && isMsStoreAppRow(softwareInstaller);

    const isFleetMaintainedApp =
      "fleet_maintained_app_id" in softwareInstaller &&
      !!softwareInstaller.fleet_maintained_app_id;

    const isLatestFmaVersion =
      isFleetMaintainedApp &&
      "fleet_maintained_versions" in softwareInstaller &&
      !!softwareInstaller.fleet_maintained_versions &&
      softwareInstaller.fleet_maintained_versions.every(
        (fma) =>
          // Verify that the installer version is not older than any known
          // Fleet‑maintained version by requiring compareVersions to return
          // 0 (equal) or 1 (greater) for every entry.
          compareVersions(softwareInstaller.version ?? "", fma.version ?? "") >=
          0
      );

    const fmaVersions =
      isFleetMaintainedApp && "fleet_maintained_versions" in softwareInstaller
        ? softwareInstaller.fleet_maintained_versions
        : [];

    const isCustomPackage =
      installerType === "package" && !isFleetMaintainedApp;

    const sha256 =
      ("hash_sha256" in softwareInstaller && softwareInstaller.hash_sha256) ||
      undefined;

    const androidPlayStoreId =
      isAndroidPlayStoreApp && "app_store_id" in softwareInstaller
        ? softwareInstaller?.app_store_id
        : undefined;

    const msStoreId =
      isMsStoreApp && "app_store_id" in softwareInstaller
        ? softwareInstaller.app_store_id
        : undefined;

    const {
      automatic_install_policies: automaticInstallPolicies,
    } = softwareInstaller;

    const patchPolicy =
      "patch_policy" in softwareInstaller
        ? softwareInstaller.patch_policy
        : undefined;

    const {
      isGlobalAdmin,
      isGlobalMaintainer,
      isTeamAdmin,
      isTeamMaintainer,
    } = appContext;

    const canManageSoftware = !!(
      isGlobalAdmin ||
      isGlobalMaintainer ||
      isTeamAdmin ||
      isTeamMaintainer
    );

    return {
      cardInfo,
      meta: {
        installerType,
        isAndroidPlayStoreApp,
        isAndroidPlayStoreWebApp,
        isMsStoreApp,
        isFleetMaintainedApp,
        isLatestFmaVersion,
        fmaVersions,
        isCustomPackage,
        isIosOrIpadosApp,
        sha256,
        androidPlayStoreId,
        msStoreId,
        patchPolicy,
        automaticInstallPolicies,
        gitOpsModeEnabled,
        repoURL,
        canManageSoftware,
        softwareInstaller,
      },
    };
  }, [softwareTitle, appContext, gitOpsModeEnabled, repoURL]);
};
