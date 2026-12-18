/**
 * TODO: Major restructure of directories
 * 1. Create /software parent directory similar to /hosts, /queries, /policies...
 * 2. software/SoftwarePage should be its own subdirectory that is only for the main software nav
 * 3. Separate this file into /software/helpers and software/SoftwarePage/helpers
 * 4. software/SoftwarePage will include its child tabs: /SoftwareTitles /SoftwareOS and /SoftwareVulnerabilities
 * 5. Create software/components for components shared across software pages such as SoftwareVppForm and FleetAppDetailsForm
 */

import { Ace } from "ace-builds";
import React from "react";

import CustomLink from "components/CustomLink";
import { notify } from "components/ToastNotification";
import { IFormErrors } from "hooks/useFormValidation";
import { IDropdownOption } from "interfaces/dropdownOption";
import { getErrorReason, hasStatusKey } from "interfaces/errors";
import {
  IHostSoftware,
  ISoftwarePackage,
  IAppStoreApp,
  IAppStoreAppVersion,
  ISoftwareTitle,
  ISoftwareInstallPolicyUI,
  SCRIPT_PACKAGE_SOURCES,
  SoftwareInstallPolicyTypeSet,
} from "interfaces/software";
import { ensurePeriod } from "pages/SoftwarePage/SoftwareAddPage/helpers";
import { LEARN_MORE_ABOUT_BASE_LINK } from "utilities/constants";
import {
  formatFleet5RemovalMessage,
  internationalTimeOnlyFormat,
} from "utilities/helpers";

/**
 * helper function to generate error message for secret variables based
 * on the error reason.
 */
// eslint-disable-next-line import/prefer-default-export
export const generateSecretErrMsg = (err: unknown) => {
  const reason = getErrorReason(err);

  let errorType = "";
  if (getErrorReason(err, { nameEquals: "install script" })) {
    errorType = "install script";
  } else if (getErrorReason(err, { nameEquals: "post-install script" })) {
    errorType = "post-install script";
  } else if (getErrorReason(err, { nameEquals: "uninstall script" })) {
    errorType = "uninstall script";
  } else if (getErrorReason(err, { nameEquals: "profile" })) {
    errorType = "profile";
  }

  if (errorType === "profile") {
    // for profiles we can get two different error messages. One contains a colon
    // and the other doesn't. We need to handle both cases.
    const message = reason.split(":").pop() ?? "";

    return message
      .replace(/Secret variables?/i, "Variable")
      .replace("missing from database", "doesn't exist.");
  }

  // all other specific error types
  if (errorType) {
    return reason
      .replace(/Secret variables?/i, `Variable used in ${errorType} `)
      .replace("missing from database", "doesn't exist.");
  }

  // no special error type. return generic secret error message
  return reason
    .replace(/Secret variables?/i, "Variable")
    .replace("missing from database", "doesn't exist.");
};

/** Corresponds to automatic_install_policies  */
export type InstallType = "manual" | "automatic";

export const getInstallType = (
  softwarePackage: ISoftwarePackage
): InstallType => {
  return softwarePackage.automatic_install_policies ? "automatic" : "manual";
};

// Used in EditSoftwareModal and PackageForm
export const getTargetType = (
  softwareInstaller?: ISoftwarePackage | IAppStoreApp | IAppStoreAppVersion
) => {
  if (!softwareInstaller) return "All hosts";

  return !softwareInstaller.labels_include_any &&
    !softwareInstaller.labels_include_all &&
    !softwareInstaller.labels_exclude_any
    ? "All hosts"
    : "Custom";
};

// Used in EditSoftwareModal and PackageForm
export const getCustomTarget = (
  softwareInstaller?: ISoftwarePackage | IAppStoreApp | IAppStoreAppVersion
) => {
  if (!softwareInstaller) return "labelsIncludeAny";

  if (softwareInstaller.labels_include_any) return "labelsIncludeAny";
  if (softwareInstaller.labels_include_all) return "labelsIncludeAll";
  return "labelsExcludeAny";
};

// Used in EditSoftwareModal and PackageForm
export const generateSelectedLabels = (
  softwareInstaller?: ISoftwarePackage | IAppStoreApp | IAppStoreAppVersion
) => {
  if (
    !softwareInstaller ||
    (!softwareInstaller.labels_include_any &&
      !softwareInstaller.labels_include_all &&
      !softwareInstaller.labels_exclude_any)
  ) {
    return {};
  }

  let customTypeKey:
    | "labels_include_any"
    | "labels_include_all"
    | "labels_exclude_any";
  if (softwareInstaller.labels_include_any) {
    customTypeKey = "labels_include_any";
  } else if (softwareInstaller.labels_include_all) {
    customTypeKey = "labels_include_all";
  } else {
    customTypeKey = "labels_exclude_any";
  }

  return (
    softwareInstaller[customTypeKey]?.reduce<Record<string, boolean>>(
      (acc, label) => {
        acc[label.name] = true;
        return acc;
      },
      {}
    ) ?? {}
  );
};

// Used in FleetAppDetailsForm and PackageForm
export const generateHelpText = (
  automaticInstall: boolean,
  customTarget: string
) => {
  if (customTarget === "labelsIncludeAny") {
    return !automaticInstall ? (
      <>
        Software will only be available for install on hosts that{" "}
        <b>have any</b> of these labels:
      </>
    ) : (
      <>
        Software will only be installed on hosts that <b>have any</b> of these
        labels:
      </>
    );
  }

  if (customTarget === "labelsIncludeAll") {
    return !automaticInstall ? (
      <>
        Software will only be available for install on hosts that{" "}
        <b>have all</b> of these labels:
      </>
    ) : (
      <>
        Software will only be installed on hosts that <b>have all</b> of these
        labels:
      </>
    );
  }

  // labelsExcludeAny
  return !automaticInstall ? (
    <>
      Software will only be available for install on hosts that{" "}
      <b>don&apos;t have any</b> of these labels:
    </>
  ) : (
    <>
      Software will only be installed on hosts that <b>don&apos;t have any</b>{" "}
      of these labels:{" "}
    </>
  );
};

// Used in FleetAppDetailsForm and PackageForm
export const CUSTOM_TARGET_OPTIONS: IDropdownOption[] = [
  {
    value: "labelsIncludeAny",
    label: "Include any",
    helpText: (
      <>
        Software will only be available for install on hosts that{" "}
        <strong>have any</strong> of these labels.
      </>
    ),
    disabled: false,
  },
  {
    value: "labelsIncludeAll",
    label: "Include all",
    helpText: (
      <>
        Software will only be available for install on hosts that{" "}
        <strong>have all</strong> of these labels.
      </>
    ),
    disabled: false,
  },
  {
    value: "labelsExcludeAny",
    label: "Exclude any",
    helpText: (
      <>
        Software will only be available for install on hosts that{" "}
        <strong>don&apos;t have any</strong> of these labels.
      </>
    ),
    disabled: false,
  },
];

/** Tooltip copy for the auto-update row icon. Shared so every surface
 * rendering an auto-update affordance reads the same. Returns null when the
 * window is incomplete so callers can skip rendering a tooltip at all. */
export const getAutoUpdateTooltip = (
  start: string,
  end: string
): string | null => {
  if (!start || !end) return null;
  return `Auto updates between ${internationalTimeOnlyFormat(
    start
  )} and ${internationalTimeOnlyFormat(end)} (host local time).`;
};

export const getSelfServiceTooltip = (
  isIosOrIpadosApp: boolean,
  isAndroidPlayStoreApp: boolean
) => {
  if (isAndroidPlayStoreApp) {
    return (
      <>
        End users can install from the <strong>Play Store</strong> in their work
        profile.
      </>
    );
  }
  if (isIosOrIpadosApp)
    return (
      <>
        End users can install from{" "}
        <CustomLink
          newTab
          text="self service"
          variant="tooltip-link"
          url={`${LEARN_MORE_ABOUT_BASE_LINK}/deploy-self-service-to-ios`}
        />
      </>
    );

  return (
    <>
      End users can install from <strong>Fleet Desktop</strong> &gt;{" "}
      <CustomLink
        newTab
        text="Self service"
        variant="tooltip-link"
        url={`${LEARN_MORE_ABOUT_BASE_LINK}/self-service-software`}
      />
    </>
  );
};

export const getAutoUpdatesTooltip = (startTime: string, endTime: string) => {
  return (
    <>
      When a new version is available, targeted hosts will begin updating
      between {internationalTimeOnlyFormat(startTime)} and{" "}
      {internationalTimeOnlyFormat(endTime)} (host local time).
    </>
  );
};

export const getAutomaticInstallPoliciesCount = (
  softwareTitle: ISoftwareTitle | IHostSoftware
): number => {
  const packages =
    "packages" in softwareTitle
      ? softwareTitle.packages
      : [softwareTitle.package];
  if (packages?.[0]) {
    return packages.reduce(
      (count, pkg) => count + (pkg?.automatic_install_policies?.length || 0),
      0
    );
  }
  if (
    "app_store_apps" in softwareTitle &&
    softwareTitle.app_store_apps?.length
  ) {
    return (
      softwareTitle.app_store_apps[0].automatic_install_policies?.length || 0
    );
  }
  if ("app_store_app" in softwareTitle && softwareTitle.app_store_app) {
    return softwareTitle.app_store_app.automatic_install_policies?.length || 0;
  }
  return 0;
};

// Helper to check safe image src
// Used in SoftwareDetailsSummary in the EditIconModal
export const isSafeImagePreviewUrl = (url?: string | null) => {
  if (typeof url !== "string" || !url) return false;
  try {
    const parsed = new URL(url, window.location.origin);
    // Allow only blob:, data: (for images), or https/http
    if (
      parsed.protocol === "blob:" ||
      parsed.protocol === "data:" ||
      parsed.protocol === "https:" ||
      parsed.protocol === "http:"
    ) {
      // Optionally, for data: URLs, ensure it's an image mime
      if (parsed.protocol === "data:" && !/^data:image\/png/.test(url)) {
        return false;
      }
      return true;
    }
    return false;
  } catch {
    return false;
  }
};

// TODO: When software directories are restructured, move this to /software/helpers.tsx
// TODO: Naming conversion should be server-side in future iteration to be compatible with server-side sort
/** Map of known awkward software titles to more human-readable names */
const WELL_KNOWN_SOFTWARE_TITLES: Record<string, string> = {
  "microsoft.companyportal": "Company Portal",
};

/** Whether a string renders as anything at all. Excludes whitespace and the
 * Unicode format (Cf) and control (Cc) categories, which String.trim() leaves
 * in place. Cf + Cc is also the set utf8mb4_unicode_ci ignores. */
const hasVisibleChars = (value?: string | null): value is string =>
  !!value && /[^\s\p{Cc}\p{Cf}]/u.test(value);

/** Prioritizes display_name over name and converts awkward software titles
 * listed in WELL_KNOWN_SOFTWARE_TITLES to more human readable names */
export const getDisplayedSoftwareName = (
  name?: string | null,
  display_name?: string | null,
  bundle_identifier?: string | null
): string => {
  // 1. End-user custom name always wins.
  if (hasVisibleChars(display_name)) {
    return display_name;
  }

  if (hasVisibleChars(name)) {
    // 2. Normalize known titles only from the raw name.
    const key = name.toLowerCase();
    if (WELL_KNOWN_SOFTWARE_TITLES[key]) {
      return WELL_KNOWN_SOFTWARE_TITLES[key];
    }
    return name;
  }

  // 3. An app with no readable name is still identifiable by its bundle ID.
  if (hasVisibleChars(bundle_identifier)) {
    return bundle_identifier;
  }

  return "Software";
};

export const getSoftwareListName = (title: ISoftwareTitle): string => {
  const name = getDisplayedSoftwareName(
    title.name,
    title.display_name,
    title.bundle_identifier
  );
  const filename = SCRIPT_PACKAGE_SOURCES.includes(title.source)
    ? title.packages?.[0]?.name
    : null;
  return filename && filename !== name ? `${name} (${filename})` : name;
};

export const isAndroidWebApp = (androidPlayStoreId?: string) =>
  !!androidPlayStoreId &&
  androidPlayStoreId.startsWith("com.google.enterprise.webapp");
export interface MergePoliciesParams {
  automaticInstallPolicies:
    | ISoftwarePackage["automatic_install_policies"]
    | null
    | undefined;
  patchPolicy: ISoftwarePackage["patch_policy"] | null | undefined;
}

export const mergePolicies = ({
  automaticInstallPolicies,
  patchPolicy,
}: MergePoliciesParams): ISoftwareInstallPolicyUI[] => {
  // Each entry's `type` Set is rebuilt rather than mutated, so two calls on the
  // same input return independent results — safe to memoize or freeze.
  const byId = new Map<number, ISoftwareInstallPolicyUI>();

  (automaticInstallPolicies ?? []).forEach((installPolicy) => {
    byId.set(installPolicy.id, {
      ...installPolicy,
      type: new Set(["dynamic"]),
    });
  });

  if (patchPolicy) {
    const existing = byId.get(patchPolicy.id);
    const typeSet: SoftwareInstallPolicyTypeSet = existing
      ? new Set([...existing.type, "patch"])
      : new Set(["patch"]);
    byId.set(patchPolicy.id, {
      id: patchPolicy.id,
      name: patchPolicy.name,
      type: typeSet,
    });
  }

  return Array.from(byId.values());
};

export const GITOPS_ID_TOOLTIP = (
  <>
    Used to manage apps in GitOps.{" "}
    <CustomLink
      newTab
      url={`${LEARN_MORE_ABOUT_BASE_LINK}/gitops`}
      text="Learn more"
      variant="tooltip-link"
    />
  </>
);

export const HHMM_RE = /^([01]\d|2[0-3]):([0-5]\d)$/;
const MINUTES_IN_DAY = 24 * 60;

/** Wrap-aware duration between two HH:MM times. `end < start` wraps to the
 * next day (overnight window), so 23:30 to 00:15 returns 45. Returns `null`
 * if either input isn't valid HH:MM; same-time inputs return 0. */
export const getAutoUpdateWindowDurationMinutes = (
  start: string,
  end: string
): number | null => {
  if (!HHMM_RE.test(start) || !HHMM_RE.test(end)) return null;
  const [sh, sm] = start.split(":").map(Number);
  const [eh, em] = end.split(":").map(Number);
  const startTotal = sh * 60 + sm;
  const endTotal = eh * 60 + em;
  return endTotal >= startTotal
    ? endTotal - startTotal
    : endTotal - startTotal + MINUTES_IN_DAY;
};

/** Flattens a `labelTargets` map (name -> selected?) into the array shape the
 * `labels_include_any` / `labels_include_all` / `labels_exclude_any` API
 * fields expect. Order follows `Object.entries` insertion order. */
export const buildSelectedLabelsArray = (
  labelTargets: Record<string, boolean>
): string[] =>
  Object.entries(labelTargets)
    .filter(([, selected]) => selected)
    .map(([name]) => name);

/** Variables that are valid in configuration profiles but NOT in managed
 * configuration (iOS/iPadOS App Store app configuration, Android managed
 * configuration). */
const PROFILE_ONLY_VARIABLE_PATTERNS = [
  /^NDES_SCEP_(CHALLENGE|PROXY_URL)$/,
  /^CUSTOM_SCEP_(CHALLENGE|PROXY_URL)_/,
  /^SCEP_RENEWAL_ID$/,
  /^DIGICERT_(DATA|PASSWORD)_/,
  /^SCEP_WINDOWS_CERTIFICATE_ID$/,
  /^SMALLSTEP_SCEP_(CHALLENGE|PROXY_URL)_/,
];

const isProfileOnlyVariable = (varNameWithoutPrefix: string): boolean =>
  PROFILE_ONLY_VARIABLE_PATTERNS.some((p) => p.test(varNameWithoutPrefix));

const rewriteUnsupportedFleetVarReason = (
  reason: string,
  prefix: string
): string | null => {
  const match = reason.match(/\$FLEET_VAR_(\w+)/);
  if (!match) return null;
  const [fullVarName, varNameWithoutPrefix] = match;
  if (isProfileOnlyVariable(varNameWithoutPrefix)) {
    return `${prefix} Variable "${fullVarName}" isn't supported in managed configuration. It can only be used in configuration profiles.`;
  }
  return `${prefix} Variable "${fullVarName}" doesn't exist.`;
};

const rewriteMissingFleetSecretReason = (
  reason: string,
  prefix: string
): string | null => {
  const regex = /"\$FLEET_SECRET_\w+"/g;
  const varNames: string[] = [];
  let m = regex.exec(reason);
  while (m) {
    varNames.push(m[0].replace(/"/g, ""));
    m = regex.exec(reason);
  }
  if (varNames.length === 0) return null;
  const plural = varNames.length > 1 ? "s" : "";
  const verb = varNames.length > 1 ? "don't" : "doesn't";
  const quoted = varNames.map((v) => `"${v}"`).join(", ");
  return `${prefix} Variable${plural} ${quoted} ${verb} exist.`;
};

/** Rewrites the backend's raw `$FLEET_VAR_` / `$FLEET_SECRET_` error reasons
 * into user-facing copy. Returns `null` when the reason isn't a variable
 * error, so callers can fall back to the raw reason or their own default. The
 * BE validates FLEET_VAR variables one at a time and returns on the first
 * unsupported one; FLEET_SECRET errors can carry multiple names. */
export const rewriteVariableErrorReason = (
  reason: string,
  prefix: string
): React.ReactNode => {
  const fleet5Removal = formatFleet5RemovalMessage(reason);
  if (fleet5Removal) {
    return (
      <>
        {prefix} {fleet5Removal}
      </>
    );
  }
  if (
    reason.includes("unsupported variable") &&
    reason.includes("$FLEET_VAR_")
  ) {
    return rewriteUnsupportedFleetVarReason(reason, prefix);
  }
  if (
    reason.includes("missing from database") &&
    reason.includes("$FLEET_SECRET_")
  ) {
    return rewriteMissingFleetSecretReason(reason, prefix);
  }
  return null;
};

/** True for a 5xx. Its reason is internal, so callers show their generic
 * "Please try again." message instead. */
export const isServerFailure = (e: unknown): boolean =>
  hasStatusKey(e) && e.status >= 500;

export const IOS_CONFIG_LEARN_MORE_URL = `${LEARN_MORE_ABOUT_BASE_LINK}/ios-software-managed-configuration`;

/** Empty iOS/iPadOS configuration. Saving it unchanged means no
 * configuration. */
export const IOS_CONFIG_SCAFFOLD =
  "<dict>\n  <key>Command</key>\n  <dict>\n    \n  </dict>\n</dict>";

/** Editor `onLoad`: when the editor opens on `IOS_CONFIG_SCAFFOLD`, puts the
 * cursor on the blank line inside the inner `<dict>`. */
export const placeCursorInIosConfigScaffold = (editor: Ace.Editor) => {
  if (editor.getValue() === IOS_CONFIG_SCAFFOLD) {
    editor.moveCursorTo(3, 4);
    editor.clearSelection();
  }
};

/** Validates an iOS/iPadOS configuration in the browser. Returns an error
 * message, or null if valid. A `<plist>` wrapping a `<dict>` is valid. */
export const validateXml = (value: string): string | null => {
  if (!value) {
    return null;
  }

  const doc = new DOMParser().parseFromString(value, "application/xml");
  if (doc.querySelector("parsererror")) {
    return "Enter valid XML";
  }

  const root = doc.documentElement;
  if (
    root.tagName === "dict" ||
    (root.tagName === "plist" && root.firstElementChild?.tagName === "dict")
  ) {
    return null;
  }
  return "Enter a configuration with a <dict> root";
};

/** Handles a configuration error from saving a version or an in-house app's
 * configuration, and returns true if it did. Shows exactly one toast that
 * starts with `prefix` ("Couldn't update configuration." or "Couldn't add.").
 * - Fleet variable errors, any platform: toast without Learn more.
 * - iOS/iPadOS 422 named "configuration": `setConfigError` gets "Enter a valid
 *   configuration" and the toast gives the server's reason with Learn more.
 *   Android shares the error name, but its other errors keep their own
 *   handling. */
export const routeConfigurationError = (
  e: unknown,
  prefix: string,
  isIosOrIpados: boolean,
  setConfigError: (msg: string) => void
): boolean => {
  const configReason =
    isIosOrIpados && hasStatusKey(e) && e.status === 422
      ? getErrorReason(e, { nameEquals: "configuration" })
      : "";
  const reason = getErrorReason(e);
  const variableMsg = reason
    ? rewriteVariableErrorReason(reason, prefix)
    : null;
  if (!configReason && !variableMsg) {
    return false;
  }

  if (configReason) {
    setConfigError("Enter a valid configuration");
  }
  notify.error(
    variableMsg || (
      <>
        {prefix} {ensurePeriod(configReason)}{" "}
        <CustomLink
          url={IOS_CONFIG_LEARN_MORE_URL}
          text="Learn more"
          variant="flash-message-link"
          newTab
        />
      </>
    ),
    { response: e }
  );
  return true;
};

/** Routes a submit error from the Add/Edit version modals that
 * `routeConfigurationError` didn't handle: the backend's
 * duplicate-version-name conflict goes to the Name field; anything else
 * surfaces the server's reason in the toast (e.g. an unknown Android
 * managed-config key), falling back to the generic message when the server
 * returned no reason or failed. */
export const routeVersionNameError = (
  e: unknown,
  setServerErrors: (errs: IFormErrors | null) => void,
  fallbackMsg: string
): void => {
  const reason = getErrorReason(e);
  if (reason?.toLowerCase().includes("a version named")) {
    setServerErrors({ name: reason });
    return;
  }
  notify.error((!isServerFailure(e) && reason) || fallbackMsg, {
    response: e,
  });
};

/** Fans a `labelTargets` map into the three `labels_*` API fields. `onInactive`
 * controls what the two non-active fields get: `"noChange"` (undefined, so the
 * backend treats them as unchanged) for Add, or `"clear"` (empty array, so the
 * backend clears them) for Edit. */
export const buildLabelsForPayload = (
  data: {
    targetType: "All hosts" | "Custom";
    customTarget: "labelsIncludeAny" | "labelsIncludeAll" | "labelsExcludeAny";
    labelTargets: Record<string, boolean>;
  },
  onInactive: "noChange" | "clear"
): {
  labels_include_any: string[] | undefined;
  labels_include_all: string[] | undefined;
  labels_exclude_any: string[] | undefined;
} => {
  const inactive: string[] | undefined =
    onInactive === "clear" ? [] : undefined;
  const activeKey = data.targetType === "Custom" ? data.customTarget : null;
  const selected = buildSelectedLabelsArray(data.labelTargets);
  const active = selected.length ? selected : inactive;
  return {
    labels_include_any: activeKey === "labelsIncludeAny" ? active : inactive,
    labels_include_all: activeKey === "labelsIncludeAll" ? active : inactive,
    labels_exclude_any: activeKey === "labelsExcludeAny" ? active : inactive,
  };
};

/** When every existing App Store app version shares the same auto-update
 * schedule, returns that schedule shaped for `AddVersionModal.defaultAutoUpdate`
 * so the Add form prefills from the sibling(s). Returns undefined for zero
 * versions or when siblings disagree (no single "right" schedule to prefer). */
export const getDefaultAutoUpdateFromVersions = (
  versions: IAppStoreAppVersion[] | null | undefined
): { enabled: boolean; windowStart: string; windowEnd: string } | undefined => {
  if (!versions?.length) return undefined;
  const first = {
    enabled: !!versions[0].auto_update_enabled,
    windowStart: versions[0].auto_update_window_start ?? "",
    windowEnd: versions[0].auto_update_window_end ?? "",
  };
  const allMatch = versions.every(
    (v) =>
      !!v.auto_update_enabled === first.enabled &&
      (v.auto_update_window_start ?? "") === first.windowStart &&
      (v.auto_update_window_end ?? "") === first.windowEnd
  );
  return allMatch ? first : undefined;
};
