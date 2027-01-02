import { flatMap, isEqual } from "lodash";
import { Row } from "react-table";

import { IconNames } from "components/icons";
import {
  isBYODAccountDrivenUserEnrollment,
  isBYODManualEnrollment,
  MdmEnrollmentStatus,
} from "interfaces/mdm";
import { HostPlatform, isIPadOrIPhone, isMacOS } from "interfaces/platform";
import {
  IHostSoftware,
  IHostSoftwareUiStatus,
  IHostSoftwareWithUiStatus,
  ISoftwareInstallVersion,
  MACOS_APP_SOFTWARE_TYPE,
  NO_VERSION_OR_HOST_DATA_SOURCES,
  SCRIPT_PACKAGE_SOURCES,
} from "interfaces/software";
import {
  buildSoftwareFiltersQueryParams,
  ISoftwareFilters,
} from "pages/SoftwarePage/SoftwareInventory/SoftwareInventoryTable/helpers";
import { getNextLocationPath } from "utilities/helpers";
import { QueryParams } from "utilities/url";

import {
  getLastInstall,
  getLastUninstall,
} from "../HostSoftwareLibrary/helpers";

/** Written as `types` on a macOS host when nothing is selected, since an absent
 * `types` re-applies the "App (macOS)" default. parseSoftwareTypesParam drops it
 * as an unknown key, leaving an empty selection. */
export const CLEARED_SOFTWARE_TYPES_PARAM = "none";

interface IHostSoftwareLocationParams {
  pathname: string;
  platform: string;
  query: string;
  orderKey: string;
  orderDirection: string;
  page: number;
  fleetId?: number;
  macosApplications?: boolean;
  filters: ISoftwareFilters;
}

/** Host software Inventory URL. Every change to the table, filters or Show
 * helpers goes through here so none of them drops another's params. */
export const getHostSoftwareLocationPath = ({
  pathname,
  platform,
  query,
  orderKey,
  orderDirection,
  page,
  fleetId,
  macosApplications,
  filters,
}: IHostSoftwareLocationParams) =>
  getNextLocationPath({
    pathPrefix: pathname,
    routeTemplate: "",
    queryParams: {
      query,
      order_direction: orderDirection,
      order_key: orderKey,
      page,
      fleet_id: fleetId,
      macos_applications: macosApplications,
      ...buildSoftwareFiltersQueryParams(filters),
      ...(isMacOS(platform) &&
        !filters.types?.length && { types: CLEARED_SOFTWARE_TYPES_PARAM }),
    },
  });

/** The macOS default selection narrows nothing the user asked for, so a zero
 * count under it still means the host reported no software. */
export const isDefaultTypeSelection = (
  platform: string,
  filters: ISoftwareFilters
) =>
  isMacOS(platform) &&
  !filters.vulnerable &&
  !filters.aiTool &&
  isEqual(filters.types, [MACOS_APP_SOFTWARE_TYPE]);

// available_for_install string > boolean conversion in parseHostSoftwareQueryParams
export const getHostSoftwareFilterFromQueryParams = (
  queryParams: QueryParams
) => {
  const { available_for_install } = queryParams;

  return available_for_install ? "installableSoftware" : "allSoftware";
};

// VERSION COMPARISON UTILITIES FOR SOFTWARE VERSIONS

// Order of pre-release tags for version comparison
const PRE_RELEASE_ORDER = ["alpha", "beta", "rc", ""];

/**
 * Removes build metadata, edition markers, and distribution tags from a
 * version string so that comparisons use only the semantic core.
 * Examples:
 *   "1.0.0+build.1"           -> "1.0.0"
 *   "8.0 (build 6300)"        -> "8.0"
 *   "8.1.2 (Build 6300)"      -> "8.1.2"
 *   "Build 4200"              -> "4200"
 *   "8.0.46.CE"               -> "8.0.46"
 *   "2026.3.251250-latest"    -> "2026.3.251250"
 */
const stripBuildMetadata = (version: string): string => {
  if (typeof version !== "string") {
    return "";
  }

  // Strip leading "Build " prefix, e.g. "Build 4200" -> "4200" (Sublime Text/Merge)
  let cleaned = version.replace(/^Build\s+/i, "");

  // Drop any parenthesized "build ..." suffix, e.g. "8.0 (build 6300)" -> "8.0"
  cleaned = cleaned.replace(/\s*\(build\s+[^)]+\)\s*$/i, "");

  // Drop standard SemVer +build metadata, e.g. "1.0.0+build.1" -> "1.0.0"
  cleaned = cleaned.split("+")[0];

  // Strip trailing edition suffixes like ".CE" (MySQL Workbench Community Edition)
  cleaned = cleaned.replace(/\.CE$/i, "");

  // Strip trailing "-latest" distribution channel tag (Lens)
  cleaned = cleaned.replace(/-latest$/i, "");

  return cleaned;
};

/**
 * Splits a version string into an array of numeric and string segments.
 * Handles delimiters, pre-release tags, and normalizes case.
 */
const splitVersion = (version: string): Array<string | number> => {
  if (typeof version !== "string" || !version.trim()) {
    // Defensive: handle null, undefined, or empty version strings
    console.warn(
      `Warning: Invalid version used for version comparison: "${version}"`
    );
    return [0]; // fallback to [0] as a safe default
  }
  // Normalize delimiters and strip build metadata
  return flatMap(
    stripBuildMetadata(version).replace(/[-_]/g, ".").split("."),
    (part: string) => part.match(/\d+|[a-zA-Z]+/g) || []
  ).map((seg: string) => {
    if (/^\d+$/.test(seg)) {
      // numeric segment, convert to number
      return Number(seg);
    } else if (/^[a-zA-Z]+$/.test(seg)) {
      // expected alphabetic segment, normalize to lowercase
      return seg.toLowerCase();
    }
    // unexpected, possibly malformed
    console.warn(
      `Warning: Unexpected version segment "${seg}" found in version string "${version}"`
    );
    // fallback: return as lowercase string anyway
    return seg.toLowerCase();
  });
};

/**
 * Compares two pre-release identifiers according to PRE_RELEASE_ORDER.
 * Returns -1 if a < b, 1 if a > b, 0 if equal.
 */
const comparePreRelease = (a: string, b: string): number => {
  const idxA = PRE_RELEASE_ORDER.indexOf(a);
  const idxB = PRE_RELEASE_ORDER.indexOf(b);
  if (idxA === -1 && idxB === -1) return a.localeCompare(b);
  if (idxA === -1) return 1;
  if (idxB === -1) return -1;
  if (idxA < idxB) return -1;
  if (idxA > idxB) return 1;
  return 0;
};

/**
 * Compares two software version strings.
 * Returns:
 *   -1 if v1 < v2
 *    0 if v1 === v2
 *    1 if v1 > v2
 * Handles semantic versioning, pre-release tags, and build metadata.
 * See helpers.tests.ts for examples and edge cases.
 *
 * Note: This is more robust than /utilities/helpers.tsx compareVersions function
 * which only splits on . and is not suitable for prerelese, metadata, and non-trad schemes
 *
 * Pitfalls & Known Limitations:
 * - Designed primarily for Semantic Versioning (SemVer, e.g., "1.2.3-alpha").
 * - May produce unexpected results with **non-SemVer** versions:
 *   - Versions using formats with build metadata or unconventional separators (e.g., "1.2.3+build.1" or "2023-07-15").
 *   - Pre-release and metadata handling depends on correct and complete `PRE_RELEASE_ORDER` and `comparePreRelease` helper.
 * - Versions with **mixed types per segment** (e.g., "1.0.0-beta" vs "1.0.0-5") may not follow SemVer rules precisely.
 */
export const compareVersions = (v1: string, v2: string): number => {
  if (typeof v1 !== "string" || typeof v2 !== "string") {
    console.warn(
      "Warning: Version comparison received non-string input.",
      v1,
      v2
    );
    return 0;
  }

  const s1 = splitVersion(v1);
  const s2 = splitVersion(v2);
  const maxLen = Math.max(s1.length, s2.length);
  let result = 0;

  // Compare each version segment one by one, left-to-right, until a difference is found
  // Stop on the first difference between two versions
  Array.from({ length: maxLen }).some((_, i) => {
    const a = s1[i] ?? 0;
    const b = s2[i] ?? 0;

    if (typeof a === "number" && typeof b === "number") {
      if (a !== b) {
        result = a > b ? 1 : -1;
        return true;
      }
    } else if (typeof a === "string" && typeof b === "string") {
      // Compare pre-release tags if present
      if (PRE_RELEASE_ORDER.includes(a) || PRE_RELEASE_ORDER.includes(b)) {
        const cmp = comparePreRelease(a, b);
        if (cmp !== 0) {
          result = cmp;
          return true;
        }
      } else if (a !== b) {
        result = a > b ? 1 : -1;
        return true;
      }
    } else {
      // When comparing segments at the same position, numbers > strings (e.g., 1.0 > 1.0-beta, 1.2.3 > 1.2-rc)
      result = typeof a === "number" ? 1 : -1;
      return true;
    }
    return false;
  });

  return result;
};

// INSTALLER UTILITIES

export const getInstallerVersion = (software: IHostSoftware) => {
  if (software.package && software.package.version) {
    return software.package.version;
  }
  if (software.app_store_app && software.app_store_app.version) {
    return software.app_store_app.version;
  }
  return null;
};

// UI_STATUS UTILITIES

const getNewerDate = (dateStr1: string, dateStr2: string) => {
  return dateStr1 > dateStr2 ? dateStr1 : dateStr2;
};

const FLEETD_INSTALL_ROOT = "/opt/orbit/";

/** fleetd keeps its own copies of some apps (e.g. swiftDialog for setup
 * experience) under /opt/orbit. Updating the title never touches them, so they
 * must not drive install or update status; FMA patch policies skip them too. */
const isFleetdOwnedVersion = (version: ISoftwareInstallVersion) =>
  !!version.installed_paths?.length &&
  version.installed_paths.every((path) => path.startsWith(FLEETD_INSTALL_ROOT));

/** Installed versions that count toward install and update status. Lists of
 * inventoried versions should keep using `installed_versions`. */
export const getStatusInstalledVersions = (software: IHostSoftware) =>
  software.installed_versions?.filter((iv) => !isFleetdOwnedVersion(iv)) ??
  null;

export const getUiStatus = (
  software: IHostSoftware,
  isHostOnline: boolean,
  hostSoftwareUpdatedAt?: string | null,
  recentlyUpdatedIds?: Set<number>,
  // Self-service (end-user My device view) omits the "Patch skipped" state
  // because patch policies are an admin concept, and the end user can already
  // retry the install directly. Callers there pass true so a skip collapses
  // back into the ordinary failed_install family.
  suppressSkippedInstall = false
): IHostSoftwareUiStatus => {
  const { status, source } = software;
  const installed_versions = getStatusInstalledVersions(software);

  const lastInstallDate = getLastInstall(software)?.installed_at;
  const lastUninstallDate = getLastUninstall(software)?.uninstalled_at;
  const installerVersion = getInstallerVersion(software);
  const isScriptPackage = SCRIPT_PACKAGE_SOURCES.includes(source);
  // Some sources (e.g. tarballs, scripts) do not map to software inventory, so we will always skip
  // inventory-based checks (e.g. recently_installed/recently_uninstalled) for these software sources
  // This guard allows the switch to 'installed' or 'uninstalled' immediately after a tarball action succeeds.
  const isInventoryDetectableSource = !NO_VERSION_OR_HOST_DATA_SOURCES.includes(
    source
  );
  /** True if a recent user-initiated action (install/uninstall) was detected for this software */
  const recentUserActionDetected =
    recentlyUpdatedIds && recentlyUpdatedIds.has(software.id);

  // 0. Script Packages states — only when there's no uninstall script.
  // Script packages with an uninstall script fall through to the regular
  // install statuses so the UI shows Install/Reinstall/Uninstall/Installed
  // instead of Run/Rerun/Ran.
  if (isScriptPackage && !software.package?.has_uninstall_script) {
    if (status === "failed_install") {
      return "failed_script";
    }
    if (status === "pending_install") {
      return isHostOnline ? "running_script" : "pending_script";
    }
    // We never show recently installed/updated or waiting for inventory for script packages
    // Since version won't be retreived from inventory, we are not waiting on a refetch
    // UI status immediately changes to "Ran" status after a successful install
    if (status === "installed") {
      return "ran_script";
    }
    return "never_ran_script";
  }

  // 1. Failed install states
  // Require length > 0: empty array is truthy, so `installed_versions: []`
  // would otherwise render "Installed" for a package that was never installed
  // (matters for script packages, which never populate installed_versions).
  if (status === "failed_install") {
    // A patch-when-closed skip is stored as failed_install; surface it as its
    // own status instead of "Failed" (matches the policy status page). The
    // Self-service view opts out via suppressSkippedInstall so an end user
    // never sees the admin-oriented "Patch skipped" label.
    if (software.skipped_install && !suppressSkippedInstall) {
      return "skipped_install";
    }
    if (
      installerVersion &&
      installed_versions &&
      installed_versions.length > 0
    ) {
      if (
        installed_versions.some(
          (iv) => compareVersions(iv.version, installerVersion) === -1
        )
      ) {
        return "failed_install_update_available";
      }
      // Treat failed install as installed if versions still present as of 4.82 #31663
      // UI tooltip indicates failure info in host activity logs, but shows the "Installed" status along with the install details modal
      return "failed_install_installed";
    }
    return "failed_install";
  }

  // 2. Failed uninstall states
  if (status === "failed_uninstall") {
    if (
      installerVersion &&
      installed_versions &&
      installed_versions.length > 0
    ) {
      if (
        installed_versions.some(
          (iv) => compareVersions(iv.version, installerVersion) === -1
        )
      ) {
        return "failed_uninstall_update_available";
      }
      // Treat failed uninstall as installed if versions still present as of 4.82 #31663
      // UI tooltip indicates failure info in host activity logs, but shows the "Installed" status along with the install details modal
      return "failed_uninstall_installed";
    }
    return "failed_uninstall";
  }

  // 3. Pending install/update
  if (status === "pending_install") {
    if (
      installed_versions &&
      installed_versions.length > 0 &&
      installerVersion
    ) {
      const isUpdate = installed_versions.some(
        (iv) => compareVersions(iv.version, installerVersion) === -1
      );
      if (isUpdate) {
        return isHostOnline ? "updating" : "pending_update";
      }
    }
    return isHostOnline ? "installing" : "pending_install";
  }

  // 4. Pending uninstall
  if (status === "pending_uninstall") {
    return isHostOnline ? "uninstalling" : "pending_uninstall";
  }

  // Recently_uninstalled check comes BEFORE update_available
  if (
    status === null &&
    lastUninstallDate &&
    hostSoftwareUpdatedAt &&
    isInventoryDetectableSource // Only wait for inventory updates for sources that appear in software inventory
  ) {
    const newerDate = getNewerDate(hostSoftwareUpdatedAt, lastUninstallDate);
    if (newerDate === lastUninstallDate || recentUserActionDetected) {
      return "recently_uninstalled";
    }
  }

  // 5. Update available and recently updated
  if (
    installerVersion &&
    installed_versions &&
    installed_versions.some(
      (iv) => compareVersions(iv.version, installerVersion) === -1
    )
  ) {
    if (!lastInstallDate) {
      return "update_available";
    }
    const newerDate = hostSoftwareUpdatedAt
      ? getNewerDate(hostSoftwareUpdatedAt, lastInstallDate)
      : lastInstallDate;
    return newerDate === lastInstallDate || recentUserActionDetected
      ? "recently_updated"
      : "update_available";
  }

  // 6. Recently installed (not an update)
  if (status === "installed") {
    if (
      lastInstallDate &&
      hostSoftwareUpdatedAt &&
      isInventoryDetectableSource // Only wait for inventory updates for sources that appear in software inventory
    ) {
      const newerDate = getNewerDate(hostSoftwareUpdatedAt, lastInstallDate);
      if (newerDate === lastInstallDate || recentUserActionDetected) {
        return "recently_installed";
      }
    }
    return "installed";
  }

  // 7. Tarballs edge case
  if (source === "tgz_packages" && status === "installed") {
    return "installed";
  }

  // 8. Default to installed or uninstalled based on installed_versions
  if (installed_versions && installed_versions.length > 0) return "installed";

  return "uninstalled";
};

// Library/Self-Service Action Button Configurations
export interface IButtonDisplayConfig {
  install: {
    text: string;
    icon: IconNames;
  };
  uninstall: {
    text: string;
    icon: IconNames;
  };
}

type ButtonType = "install" | "uninstall";

interface IButtonConfig {
  text: string;
  icon: IconNames;
}

/** Display text and icon are shared across self-service and
 * host details > library action buttons */
export const getInstallerActionButtonConfig = (
  type: ButtonType,
  status: IHostSoftwareUiStatus
): IButtonConfig => {
  if (type === "install") {
    switch (status) {
      // Script statuses
      case "failed_script":
        return { text: "Retry", icon: "retry" };
      case "ran_script":
        return { text: "Rerun", icon: "retry" };
      case "running_script":
      case "pending_script":
      case "never_ran_script":
        return { text: "Run", icon: "install" };
      // Normal install statuses
      case "failed_install":
      case "failed_install_installed":
      case "failed_install_update_available":
        return { text: "Retry", icon: "retry" };
      case "installed":
      case "pending_uninstall":
      case "uninstalling":
      case "failed_uninstall":
      case "failed_uninstall_installed":
      case "recently_installed":
      case "recently_updated":
        return { text: "Reinstall", icon: "retry" };
      // skipped_install joins the update family: a patch-when-closed skip is
      // a deferred update, so the action button reads "Update" even though the
      // label column says "Patch skipped".
      case "pending_update":
      case "updating":
      case "update_available":
      case "failed_uninstall_update_available":
      case "skipped_install":
        return { text: "Update", icon: "update" };
      default:
        return { text: "Install", icon: "install" };
    }
  } else {
    // uninstall
    switch (status) {
      case "failed_uninstall":
      case "failed_uninstall_installed":
      case "failed_uninstall_update_available":
        return { text: "Retry uninstall", icon: "retry" };
      default:
        return { text: "Uninstall", icon: "trash" };
    }
  }
};

// Install status sorting utilities

const INSTALL_STATUS_SORT_ORDER: IHostSoftwareUiStatus[] = [
  "failed_install", // Failed
  "failed_script", // Failed to run (for script packages)
  "failed_uninstall", // Failed uninstall
  "failed_install_update_available", // (Shows "Failed") Failed install with update available
  "failed_uninstall_update_available", // (Shows "Update available")  Failed uninstall with update available
  "skipped_install", // Patch skipped (deferred update)
  "update_available", // // Update available
  "updating", // Updating...
  "pending_update", // Update (pending)
  "running_script", // Running... (for script packages)
  "pending_script", // Run (pending) (for script packages)
  "installing", // Installing...
  "pending_install", // Install (pending)
  "uninstalling", // Uninstalling...
  "pending_uninstall", // Uninstall (pending)
  "ran_script", // Ran (for script packages)
  "installed", // Installed
  "failed_install_installed", // (Shows "Installed") Installed with a recent failed install decected
  "failed_uninstall_installed", // (Shows "Installed") Installed with a recent failed uninstall detected
  "uninstalled", // Empty (---)
  "never_ran_script", // Empty (---) for script packages
];

/** Status column custom sortType */
export const installStatusSortType = (
  rowA: Row<IHostSoftwareWithUiStatus>,
  rowB: Row<IHostSoftwareWithUiStatus>,
  columnId: string
) => {
  // Type assertion ensures only valid status strings or undefined
  const statusA = rowA.original[columnId as keyof IHostSoftwareWithUiStatus] as
    | IHostSoftwareUiStatus
    | undefined;
  const statusB = rowB.original[columnId as keyof IHostSoftwareWithUiStatus] as
    | IHostSoftwareUiStatus
    | undefined;

  const indexA = INSTALL_STATUS_SORT_ORDER.indexOf(statusA ?? "uninstalled");
  const indexB = INSTALL_STATUS_SORT_ORDER.indexOf(statusB ?? "uninstalled");

  // If not found, put at end
  const safeIndexA = indexA === -1 ? INSTALL_STATUS_SORT_ORDER.length : indexA;
  const safeIndexB = indexB === -1 ? INSTALL_STATUS_SORT_ORDER.length : indexB;

  if (safeIndexA < safeIndexB) return -1;
  if (safeIndexA > safeIndexB) return 1;
  return 0;
};

interface IGetSoftwareSubheader {
  platform: HostPlatform;
  hostMdmEnrollmentStatus: MdmEnrollmentStatus | null;
  isMyDevicePage?: boolean;
}

/**
 * Returns a subheader string for the software page based on platform and MDM enrollment status.
 * Handles iOS-specific cases for personal and manual MDM enrollment.
 */
export const getSoftwareSubheader = ({
  platform,
  hostMdmEnrollmentStatus,
  isMyDevicePage,
}: IGetSoftwareSubheader): string => {
  if (isIPadOrIPhone(platform)) {
    if (isBYODAccountDrivenUserEnrollment(hostMdmEnrollmentStatus)) {
      return isMyDevicePage
        ? "Software installed on your work profile (Managed Apple Account)."
        : "Software installed on work profile (Managed Apple Account).";
    }
    if (
      hostMdmEnrollmentStatus === "On (manual)" ||
      isBYODManualEnrollment(hostMdmEnrollmentStatus)
    ) {
      return "Software installed by Fleet. Built-in apps (e.g. Calculator) and apps installed by the end user aren't included.";
    }
  }
  return isMyDevicePage
    ? "Software installed on your device."
    : "Software installed on this host.";
};
