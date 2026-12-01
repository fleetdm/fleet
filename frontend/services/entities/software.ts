import { AxiosProgressEvent } from "axios";

import {
  ApplePlatform,
  CommaSeparatedPlatformString,
} from "interfaces/platform";
import {
  ISoftwareVersion,
  ISoftwareTitle,
  ISoftwareTitleDetails,
  IFleetMaintainedApp,
  IFleetMaintainedAppDetails,
  ISoftwarePackage,
  SoftwareCategory,
} from "interfaces/software";
import { IPackageFormData } from "pages/SoftwarePage/components/forms/PackageForm/PackageForm";
import { ISoftwareAndroidFormData } from "pages/SoftwarePage/components/forms/SoftwareAndroidForm/SoftwareAndroidForm";
import { ISoftwareMsStoreFormData } from "pages/SoftwarePage/components/forms/SoftwareMsStoreForm/SoftwareMsStoreForm";
import { ISoftwareVppFormData } from "pages/SoftwarePage/components/forms/SoftwareVppForm/SoftwareVppForm";
import { IAddFleetMaintainedData } from "pages/SoftwarePage/SoftwareAddPage/SoftwareFleetMaintained/FleetMaintainedAppDetailsPage/FleetMaintainedAppDetailsPage";
import { ISoftwareAutoUpdateConfigFormData } from "pages/SoftwarePage/SoftwareTitleDetailsPage/EditAutoUpdateConfigModal/EditAutoUpdateConfigModal";
import { ISoftwareConfigurationFormData } from "pages/SoftwarePage/SoftwareTitleDetailsPage/EditConfigurationModal/EditConfigurationModal";
import { ISoftwareDisplayNameFormData } from "pages/SoftwarePage/SoftwareTitleDetailsPage/EditIconModal/EditIconModal";
import { IEditPackageFormData } from "pages/SoftwarePage/SoftwareTitleDetailsPage/EditSoftwareModal/EditSoftwareModal";
import { IVersionPinFormData } from "pages/SoftwarePage/SoftwareTitleDetailsPage/VersionsModal/VersionsModal";
import sendRequest, {
  sendRequestWithHeaders,
  sendRequestWithProgressAndHeaders,
  uploadToStorage,
} from "services";
import { listNamesFromSelectedLabels } from "services/entities/labels";
import endpoints from "utilities/endpoints";
import {
  encodeScriptBase64,
  SCRIPTS_ENCODED_HEADER,
} from "utilities/scripts_encoding";
import {
  buildQueryStringFromParams,
  convertParamsToSnakeCase,
  getPathWithQueryParams,
} from "utilities/url";

export interface ISoftwareApiParams {
  page?: number;
  perPage?: number;
  orderKey?: string;
  orderDirection?: "asc" | "desc";
  query?: string;
  vulnerable?: boolean;
  max_cvss_score?: number;
  min_cvss_score?: number;
  exploit?: boolean;
  /** Comma-separated software sources. */
  source?: string;
  /** Comma-separated extension_for values, each narrowing its own source. */
  extension_for?: string;
  /** Premium only: limits results to software Fleet marked as an AI tool. */
  aiTool?: boolean;
  availableForInstall?: boolean;
  packagesOnly?: boolean;
  selfService?: boolean;
  teamId?: number;
}

export interface ISoftwareTitlesResponse {
  counts_updated_at: string | null;
  count: number;
  software_titles: ISoftwareTitle[];
  meta: {
    has_next_results: boolean;
    has_previous_results: boolean;
  };
}

export interface ISoftwareVersionsResponse {
  counts_updated_at: string | null;
  count: number;
  software: ISoftwareVersion[];
  meta: {
    has_next_results: boolean;
    has_previous_results: boolean;
  };
}

export interface ISoftwareTitleResponse {
  software_title: ISoftwareTitleDetails;
}

export interface ISoftwareVersionResponse {
  software: ISoftwareVersion;
}

export interface ISoftwareVersionsQueryKey extends ISoftwareApiParams {
  scope: "software-versions";
}

export interface ISoftwareTitlesQueryKey extends ISoftwareApiParams {
  platform?: CommaSeparatedPlatformString;
  scope: "software-titles" | "software-library";
}

export interface IGetSoftwareTitleQueryParams {
  softwareId: number;
  teamId?: number;
}

export interface IGetSoftwareTitleQueryKey
  extends IGetSoftwareTitleQueryParams {
  scope: "softwareById";
}

export interface IGetSoftwareVersionQueryParams {
  versionId: number;
  teamId?: number;
}

export interface IGetSoftwareVersionQueryKey
  extends IGetSoftwareVersionQueryParams {
  scope: "softwareVersion";
}

export interface ISoftwareInstallTokenResponse {
  token: string;
}

export interface ISoftwareFleetMaintainedAppsQueryParams {
  team_id: number;
  query?: string;
  order_key?: string;
  order_direction?: "asc" | "desc";
  page?: number;
  per_page?: number;
  /** Filter to apps available on a given platform. Uses the API's platform
   * vocabulary ("darwin"/"windows"), not the UI's ("macos"/"windows"). */
  platform?: "darwin" | "windows";
  /** When true, only return apps not yet added to the fleet ("Hide added apps"). */
  available?: boolean;
}

export interface ISoftwareFleetMaintainedAppsResponse {
  fleet_maintained_apps: IFleetMaintainedApp[];
  count: number;
  apps_updated_at: string | null;
  meta: {
    has_next_results: boolean;
    has_previous_results: boolean;
  };
}

export interface IFleetMaintainedAppResponse {
  fleet_maintained_app: IFleetMaintainedAppDetails;
}

interface IAddFleetMaintainedAppFormData {
  fleet_id: number;
  fleet_maintained_app_id: number;
  pre_install_query?: string;
  install_script?: string;
  post_install_script?: string;
  uninstall_script?: string;
  self_service?: boolean;
  automatic_install?: boolean;
  labels_include_any?: string[];
  labels_include_all?: string[];
  labels_exclude_any?: string[];
  categories: string[];
}

export interface IAddAppStoreAppFormData {
  app_store_id: string;
  fleet_id: number;
  platform: ApplePlatform | "android" | "windows";
  /** Admin-provided version name for the App Store app, unique per title per
   * fleet. Required by the backend for iOS/iPadOS/Android; omitted for macOS
   * VPP, which has a single version. */
  name?: string;
  // True by default for android apps
  self_service?: boolean;
  // No automatic_install on add Android app
  automatic_install?: boolean;
  labels_include_any?: string[];
  labels_include_all?: string[];
  labels_exclude_any?: string[];
  categories?: SoftwareCategory[];
  /** Serialized managed app configuration. iOS/iPadOS sends an XML plist
   * string; Android sends a parsed JSON object (axios serializes it to
   * the wire). The two shapes share this field. */
  configuration?: string | Record<string, unknown>;
  auto_update_enabled?: boolean;
  auto_update_window_start?: string;
  auto_update_window_end?: string;
  /** Apple App Store apps only. The API rejects it for Android. */
  vpp_token_id?: number;
  /** Microsoft Store apps only. The backend substitutes the defaults when
   * install_script or uninstall_script are empty. */
  install_script?: string;
  uninstall_script?: string;
  pre_install_query?: string;
  post_install_script?: string;
}

export interface IEditAppStoreAppFormData {
  fleet_id: number;
  /** Target a specific version on a multi-version App Store app title. Omit
   * on single-version titles for the legacy edit behavior. */
  version_id?: number;
  /** Rename the version. Must be unique for the title per fleet. */
  name?: string;
  self_service?: boolean;
  // No automatic_install on edit VPP or android app
  labels_include_any?: string[];
  labels_include_all?: string[];
  labels_exclude_any?: string[];
  categories?: SoftwareCategory[];
  display_name?: string;
  /** iOS/iPadOS: XML plist string. Android: parsed JSON object. `null`
   * (iOS/iPadOS) or `{}` (Android) clears a stored configuration. */
  configuration?: string | Record<string, unknown> | null;
  auto_update_enabled?: boolean;
  auto_update_window_start?: string;
  auto_update_window_end?: string;
}

const handleMsStoreForm = (
  teamId: number,
  formData: ISoftwareMsStoreFormData
) => {
  const { SOFTWARE_APP_STORE_APPS } = endpoints;

  // Microsoft Store empty-script semantics: the FE pre-fills install and
  // uninstall from the shared Fleet templates (see software_ms_store_scripts),
  // so a normal submit always carries the exact text the admin saw in the
  // editor. If the admin clears either editor to empty and submits, the BE
  // substitutes the same defaults at install time — the two layers agree on
  // "empty means default."
  const body: IAddAppStoreAppFormData = {
    app_store_id: formData.applicationID,
    fleet_id: teamId,
    platform: formData.platform,
    self_service: formData.selfService,
    install_script: formData.installScript,
    uninstall_script: formData.uninstallScript,
  };

  if (formData.preInstallQuery.trim()) {
    body.pre_install_query = formData.preInstallQuery;
  }
  if (formData.postInstallScript.trim()) {
    body.post_install_script = formData.postInstallScript;
  }

  if (formData.targetType === "Custom") {
    const selectedLabels = listNamesFromSelectedLabels(formData.labelTargets);
    if (formData.customTarget === "labelsIncludeAny") {
      body.labels_include_any = selectedLabels;
    } else if (formData.customTarget === "labelsIncludeAll") {
      body.labels_include_all = selectedLabels;
    } else {
      body.labels_exclude_any = selectedLabels;
    }
  }

  return sendRequest("POST", SOFTWARE_APP_STORE_APPS, body);
};

const handleAndroidForm = (
  teamId: number,
  formData: ISoftwareAndroidFormData
) => {
  const { SOFTWARE_APP_STORE_APPS } = endpoints;

  const body: IAddAppStoreAppFormData = {
    app_store_id: formData.applicationID,
    fleet_id: teamId,
    platform: formData.platform,
    self_service: formData.selfService,
    automatic_install: formData.automaticInstall,
  };

  if (formData.categories && formData.categories.length > 0) {
    body.categories = formData.categories as SoftwareCategory[];
  }

  if (formData.targetType === "Custom") {
    const selectedLabels = listNamesFromSelectedLabels(formData.labelTargets);
    if (formData.customTarget === "labelsIncludeAny") {
      body.labels_include_any = selectedLabels;
    } else if (formData.customTarget === "labelsIncludeAll") {
      body.labels_include_all = selectedLabels;
    } else {
      body.labels_exclude_any = selectedLabels;
    }
  }

  return sendRequest("POST", SOFTWARE_APP_STORE_APPS, body);
};

const handleVppAppForm = (teamId: number, formData: ISoftwareVppFormData) => {
  const { SOFTWARE_APP_STORE_APPS } = endpoints;

  if (!formData.selectedApp) {
    throw new Error("Selected app is required. This should not happen.");
  }

  const body: IAddAppStoreAppFormData = {
    app_store_id: formData.selectedApp.app_store_id,
    fleet_id: teamId,
    platform: formData.selectedApp?.platform, // Nested platform
    self_service: formData.selfService,
    automatic_install: formData.automaticInstall,
    vpp_token_id: formData.vppTokenId,
  };

  if (formData.categories && formData.categories.length > 0) {
    body.categories = formData.categories as SoftwareCategory[];
  }

  if (formData.targetType === "Custom") {
    const selectedLabels = listNamesFromSelectedLabels(formData.labelTargets);
    if (formData.customTarget === "labelsIncludeAny") {
      body.labels_include_any = selectedLabels;
    } else if (formData.customTarget === "labelsIncludeAll") {
      body.labels_include_all = selectedLabels;
    } else {
      body.labels_exclude_any = selectedLabels;
    }
  }

  return sendRequest("POST", SOFTWARE_APP_STORE_APPS, body);
};

const handleDisplayNameForm = (
  data: ISoftwareDisplayNameFormData,
  formData: FormData
) => {
  formData.append("display_name", data.displayName || "");
};

const appendPackageFile = async (
  formData: FormData,
  file: File,
  teamId: number | undefined,
  directUpload: boolean | undefined,
  onUploadProgress?: (progressEvent: AxiosProgressEvent) => void,
  signal?: AbortSignal
) => {
  if (!directUpload) {
    formData.append("software", file);
    return;
  }
  const uploadId = await uploadToStorage({
    target: "software_package",
    file,
    teamId,
    onUploadProgress,
    signal,
  });
  formData.append("upload_id", uploadId);
  formData.append("filename", file.name);
};

const handleEditPackageForm = (
  data: IEditPackageFormData,
  formData: FormData,
  orignalPackage: ISoftwarePackage,
  omitPreInstallQuery = false
) => {
  formData.append("self_service", data.selfService.toString());
  // Base64 encode script fields to bypass WAF rules that block script patterns
  formData.append(
    "install_script",
    encodeScriptBase64(data.installScript) || ""
  );
  if (!omitPreInstallQuery) {
    formData.append(
      "pre_install_query",
      encodeScriptBase64(data.preInstallQuery || "") || ""
    );
  }
  formData.append(
    "post_install_script",
    encodeScriptBase64(data.postInstallScript || "") || ""
  );
  formData.append(
    "uninstall_script",
    encodeScriptBase64(data.uninstallScript || "") || ""
  );
  if (data.categories) {
    data.categories.forEach((category) => {
      formData.append("categories", category);
    });
  }

  // clear out labels if targetType is "All hosts"
  if (data.targetType === "All hosts") {
    if (orignalPackage.labels_include_any) {
      formData.append("labels_include_any", "");
    } else if (orignalPackage.labels_include_all) {
      formData.append("labels_include_all", "");
    } else {
      formData.append("labels_exclude_any", "");
    }
  }

  // add custom labels if targetType is "Custom"
  if (data.targetType === "Custom") {
    const selectedLabels = listNamesFromSelectedLabels(data.labelTargets);
    let labelKey = "";
    if (data.customTarget === "labelsIncludeAny") {
      labelKey = "labels_include_any";
    } else if (data.customTarget === "labelsIncludeAll") {
      labelKey = "labels_include_all";
    } else {
      labelKey = "labels_exclude_any";
    }
    selectedLabels?.forEach((label) => {
      formData.append(labelKey, label);
    });
  }
};

const handleDisplayNameAppStoreAppForm = (
  formData: ISoftwareDisplayNameFormData,
  body: IEditAppStoreAppFormData
) => {
  body.display_name = formData.displayName || "";
};

const handleConfigurationAppStoreAppForm = (
  formData: ISoftwareConfigurationFormData,
  body: IEditAppStoreAppFormData
) => {
  // Use ?? to preserve empty strings (iOS/iPadOS clears config with "")
  body.configuration = formData.configuration ?? "{}";
};

const handleAutoUpdateConfigAppStoreAppForm = (
  formData: ISoftwareAutoUpdateConfigFormData,
  body: IEditAppStoreAppFormData
) => {
  body.auto_update_enabled = formData.autoUpdateEnabled;
  if (formData.autoUpdateEnabled) {
    body.auto_update_window_start = formData.autoUpdateStartTime;
    body.auto_update_window_end = formData.autoUpdateEndTime;
  }
  if (formData.targetType === "Custom") {
    const selectedLabels = listNamesFromSelectedLabels(formData.labelTargets);
    if (formData.customTarget === "labelsIncludeAny") {
      body.labels_include_any = selectedLabels;
    } else if (formData.customTarget === "labelsIncludeAll") {
      body.labels_include_all = selectedLabels;
    } else {
      body.labels_exclude_any = selectedLabels;
    }
  } else {
    body.labels_exclude_any = [];
    body.labels_include_any = [];
    body.labels_include_all = [];
  }
};

const handleEditAppStoreAppForm = (
  formData: ISoftwareVppFormData,
  body: IEditAppStoreAppFormData
) => {
  body.self_service = formData.selfService;

  if (formData.categories && formData.categories.length > 0) {
    body.categories = formData.categories as SoftwareCategory[];
  } else {
    body.categories = [];
  }

  if (formData.targetType === "Custom") {
    const selectedLabels = listNamesFromSelectedLabels(formData.labelTargets);
    if (formData.customTarget === "labelsIncludeAny") {
      body.labels_include_any = selectedLabels;
    } else if (formData.customTarget === "labelsIncludeAll") {
      body.labels_include_all = selectedLabels;
    } else {
      body.labels_exclude_any = selectedLabels;
    }
  } else {
    body.labels_exclude_any = [];
    body.labels_include_any = [];
    body.labels_include_all = [];
  }
};

export default {
  getSoftwareTitles: (
    params: ISoftwareApiParams
  ): Promise<ISoftwareTitlesResponse> => {
    const { SOFTWARE_TITLES } = endpoints;
    const snakeCaseParams = convertParamsToSnakeCase(params);
    const { team_id, ...restTitleParams } = snakeCaseParams;
    const queryString = buildQueryStringFromParams({
      ...restTitleParams,
      fleet_id: team_id,
    });
    const path = `${SOFTWARE_TITLES}?${queryString}`;
    return sendRequest("GET", path);
  },

  getSoftwareTitle: ({
    softwareId,
    teamId,
  }: IGetSoftwareTitleQueryParams): Promise<ISoftwareTitleResponse> => {
    const endpoint = endpoints.SOFTWARE_TITLE(softwareId);
    const queryString = buildQueryStringFromParams({ fleet_id: teamId });
    const path =
      typeof teamId === "undefined" ? endpoint : `${endpoint}?${queryString}`;
    return sendRequest("GET", path);
  },

  getSoftwareVersions: (params: ISoftwareApiParams) => {
    const { SOFTWARE_VERSIONS } = endpoints;
    const snakeCaseParams = convertParamsToSnakeCase(params);
    const { team_id, ...restVersionParams } = snakeCaseParams;
    const queryString = buildQueryStringFromParams({
      ...restVersionParams,
      fleet_id: team_id,
    });
    const path = `${SOFTWARE_VERSIONS}?${queryString}`;
    return sendRequest("GET", path);
  },

  getSoftwareVersion: ({
    versionId,
    teamId,
  }: IGetSoftwareVersionQueryParams) => {
    const endpoint = endpoints.SOFTWARE_VERSION(versionId);
    const queryString = buildQueryStringFromParams({ fleet_id: teamId });
    const path =
      typeof teamId === "undefined" ? endpoint : `${endpoint}?${queryString}`;

    return sendRequest("GET", path);
  },

  addSoftwarePackage: async ({
    data,
    teamId,
    softwareTitleId,
    timeout,
    onUploadProgress,
    signal,
    directUpload,
  }: {
    data: IPackageFormData;
    teamId?: number;
    /** When set, add this package to an existing software title (multi-package flow).
     * When omitted, the server creates a new title for the uploaded file (original flow). */
    softwareTitleId?: number;
    timeout?: number;
    onUploadProgress?: (progressEvent: AxiosProgressEvent) => void;
    signal?: AbortSignal;
    directUpload?: boolean;
  }) => {
    const { SOFTWARE_PACKAGE_ADD } = endpoints;

    if (!data.software) {
      throw new Error("Software package is required");
    }

    const formData = new FormData();
    await appendPackageFile(
      formData,
      data.software,
      teamId,
      directUpload,
      onUploadProgress,
      signal
    );
    softwareTitleId !== undefined &&
      formData.append("software_title_id", softwareTitleId.toString());
    formData.append("self_service", data.selfService.toString());
    // Base64 encode script fields to bypass WAF rules that block script patterns
    data.installScript &&
      formData.append(
        "install_script",
        encodeScriptBase64(data.installScript) || ""
      );
    data.uninstallScript &&
      formData.append(
        "uninstall_script",
        encodeScriptBase64(data.uninstallScript) || ""
      );
    data.preInstallQuery &&
      formData.append(
        "pre_install_query",
        encodeScriptBase64(data.preInstallQuery) || ""
      );
    data.postInstallScript &&
      formData.append(
        "post_install_script",
        encodeScriptBase64(data.postInstallScript) || ""
      );
    data.automaticInstall &&
      formData.append("automatic_install", data.automaticInstall.toString());
    teamId && formData.append("fleet_id", teamId.toString());
    if (data.categories) {
      data.categories.forEach((category) => {
        formData.append("categories", category);
      });
    }

    if (data.targetType === "Custom") {
      const selectedLabels = listNamesFromSelectedLabels(data.labelTargets);
      let labelKey = "";
      if (data.customTarget === "labelsIncludeAny") {
        labelKey = "labels_include_any";
      } else if (data.customTarget === "labelsIncludeAll") {
        labelKey = "labels_include_all";
      } else {
        labelKey = "labels_exclude_any";
      }
      selectedLabels?.forEach((label) => {
        formData.append(labelKey, label);
      });
    }

    return sendRequestWithProgressAndHeaders({
      method: "POST",
      path: SOFTWARE_PACKAGE_ADD,
      data: formData,
      customHeaders: { [SCRIPTS_ENCODED_HEADER]: "base64" },
      timeout,
      skipParseError: true,
      onUploadProgress: formData.has("upload_id")
        ? undefined
        : onUploadProgress,
      signal,
    });
  },

  editSoftwarePackage: async ({
    data,
    orignalPackage,
    softwareId,
    installerId,
    teamId,
    timeout,
    onUploadProgress,
    signal,
    omitPreInstallQuery,
    directUpload,
  }: {
    data:
      | IEditPackageFormData
      | ISoftwareDisplayNameFormData
      | ISoftwareConfigurationFormData
      | IVersionPinFormData;
    orignalPackage?: ISoftwarePackage;
    softwareId: number;
    /** Targets one specific package on a multi-package title. Omit on
     * single-package titles to keep the legacy single-package edit behavior. */
    installerId?: number;
    teamId: number;
    timeout?: number;
    onUploadProgress?: (progressEvent: AxiosProgressEvent) => void;
    signal?: AbortSignal;
    omitPreInstallQuery?: boolean;
    directUpload?: boolean;
  }) => {
    const { EDIT_SOFTWARE_PACKAGE } = endpoints;
    const formData = new FormData();
    formData.append("fleet_id", teamId.toString());
    installerId !== undefined &&
      formData.append("installer_id", installerId.toString());

    if ("configuration" in data) {
      // Handles Edit configuration form (iOS/iPadOS in-house apps)
      formData.append("configuration", data.configuration);
    } else if ("pinnedVersion" in data) {
      // Handles the Versions modal: pin an FMA to a cached version. An empty
      // string clears the pin (back to "Latest"); the backend reads `version`.
      formData.append("version", data.pinnedVersion);
    } else if ("displayName" in data) {
      // Handles Edit display name form only
      handleDisplayNameForm(data, formData);
    } else {
      // TODO: Confirm if orignalPackage is required
      if (!orignalPackage) {
        throw new Error("originalPackage is required for EditPackageFormData");
      }
      // Handles primary Edit Package form
      const packageData = data as IEditPackageFormData;
      handleEditPackageForm(
        packageData,
        formData,
        orignalPackage,
        omitPreInstallQuery
      );
      if (packageData.software) {
        await appendPackageFile(
          formData,
          packageData.software,
          teamId,
          directUpload,
          onUploadProgress,
          signal
        );
      }
    }

    return sendRequestWithProgressAndHeaders({
      method: "PATCH",
      path: EDIT_SOFTWARE_PACKAGE(softwareId),
      data: formData,
      customHeaders: { [SCRIPTS_ENCODED_HEADER]: "base64" },
      timeout,
      skipParseError: true,
      onUploadProgress: formData.has("upload_id")
        ? undefined
        : onUploadProgress,
      signal,
    });
  },

  addAppStoreApp: (
    teamId: number,
    formData:
      | ISoftwareVppFormData
      | ISoftwareAndroidFormData
      | ISoftwareMsStoreFormData
  ) => {
    if ("platform" in formData) {
      if (formData.platform === "windows") {
        return handleMsStoreForm(teamId, formData as ISoftwareMsStoreFormData);
      }
      return handleAndroidForm(teamId, formData as ISoftwareAndroidFormData);
    }

    // Apple VPP form data
    return handleVppAppForm(teamId, formData as ISoftwareVppFormData);
  },

  // Dedicated add-another-version call for multi-version App Store titles
  // (iOS/iPadOS/Android). Posts to the same endpoint as `addAppStoreApp` with
  // the title's existing `app_store_id` + `platform`, plus the per-version
  // name and any provided per-version settings.
  addAppStoreAppVersion: (
    teamId: number,
    data: {
      app_store_id: string;
      platform: ApplePlatform | "android" | "windows";
      name: string;
      self_service?: boolean;
      configuration?: string | Record<string, unknown>;
      labels_include_any?: string[];
      labels_include_all?: string[];
      labels_exclude_any?: string[];
      categories?: SoftwareCategory[];
      auto_update_enabled?: boolean;
      auto_update_window_start?: string;
      auto_update_window_end?: string;
      vpp_token_id?: number;
      /** Microsoft Store versions only. */
      install_script?: string;
      uninstall_script?: string;
      pre_install_query?: string;
      post_install_script?: string;
    }
  ) => {
    const { SOFTWARE_APP_STORE_APPS } = endpoints;
    const body: IAddAppStoreAppFormData = {
      fleet_id: teamId,
      ...data,
    };
    return sendRequest("POST", SOFTWARE_APP_STORE_APPS, body);
  },

  // Dedicated edit-this-version call for multi-version App Store titles.
  // Sends the combined payload in one PATCH so a save can simultaneously
  // change name + configuration + labels + auto-update + self-service.
  // Distinct from the field-sliced `editAppStoreApp` paths used elsewhere.
  editAppStoreAppVersion: (
    softwareId: number,
    teamId: number,
    versionId: number,
    data: {
      name?: string;
      self_service?: boolean;
      /** `null` (iOS/iPadOS) or `{}` (Android) clears a stored configuration. */
      configuration?: string | Record<string, unknown> | null;
      labels_include_any?: string[];
      labels_include_all?: string[];
      labels_exclude_any?: string[];
      categories?: SoftwareCategory[];
      auto_update_enabled?: boolean;
      auto_update_window_start?: string;
      auto_update_window_end?: string;
      /** Microsoft Store versions only. */
      install_script?: string;
      uninstall_script?: string;
      pre_install_query?: string;
      post_install_script?: string;
    }
  ) => {
    const { EDIT_SOFTWARE_APP_STORE_APP } = endpoints;
    const body: IEditAppStoreAppFormData = {
      fleet_id: teamId,
      version_id: versionId,
      ...data,
    };
    return sendRequest("PATCH", EDIT_SOFTWARE_APP_STORE_APP(softwareId), body);
  },

  editAppStoreApp: (
    softwareId: number,
    teamId: number,
    formData:
      | ISoftwareVppFormData
      | ISoftwareAndroidFormData
      | ISoftwareDisplayNameFormData
      | ISoftwareConfigurationFormData
      | ISoftwareAutoUpdateConfigFormData,
    /** Targets one specific version on a multi-version App Store app title.
     * Omit on single-version titles for the legacy edit behavior. */
    versionId?: number
  ) => {
    const { EDIT_SOFTWARE_APP_STORE_APP } = endpoints;

    const body: IEditAppStoreAppFormData = { fleet_id: teamId };
    if (versionId !== undefined) {
      body.version_id = versionId;
    }

    if ("displayName" in formData) {
      // Handles Edit display name form only
      handleDisplayNameAppStoreAppForm(
        formData as ISoftwareDisplayNameFormData,
        body
      );
    } else if ("configuration" in formData) {
      // Handles Edit configuration form only
      handleConfigurationAppStoreAppForm(
        formData as ISoftwareConfigurationFormData,
        body
      );
    } else if ("autoUpdateEnabled" in formData) {
      // Handles Edit auto update configuration form only
      handleAutoUpdateConfigAppStoreAppForm(
        formData as ISoftwareAutoUpdateConfigFormData,
        body
      );
    } else {
      // Handles primary Edit AppStoreApp form
      // 4.77 Currently, only VPP apps can be edited, not Google Play apps
      handleEditAppStoreAppForm(formData as IEditPackageFormData, body);
    }

    return sendRequest("PATCH", EDIT_SOFTWARE_APP_STORE_APP(softwareId), body);
  },

  getSoftwareIcon: (softwareId: number, teamId: number) => {
    const { SOFTWARE_ICON } = endpoints;
    const path = getPathWithQueryParams(SOFTWARE_ICON(softwareId), {
      fleet_id: teamId,
    });
    return sendRequest(
      "GET",
      path,
      undefined,
      "blob",
      undefined,
      undefined,
      true
    ); // returnRaw is true to get headers
  },

  // This API call is for both:
  // "/api/v1/fleet/software/titles/{softwareId}/icon?fleet_id={teamId}"
  // "/api/v1/fleet/device/{deviceToken}/software/titles/{softwareId}/icon"
  getSoftwareIconFromApiUrl: (apiUrl: string) => {
    // sendRequest prepends "/api" to the path, so we need to remove it
    // if it's already included in the apiUrl param
    const result = apiUrl.replace(/^\/api/, "");

    return sendRequest("GET", result, undefined, "blob");
  },

  deleteSoftwareIcon: (softwareId: number, teamId: number) => {
    const { SOFTWARE_ICON } = endpoints;
    const path = getPathWithQueryParams(SOFTWARE_ICON(softwareId), {
      fleet_id: teamId,
    });
    return sendRequest("DELETE", path);
  },

  editSoftwareIcon: (
    softwareId: number,
    teamId: number,
    fileObject: { icon: File }
  ) => {
    const { SOFTWARE_ICON } = endpoints;
    const path = getPathWithQueryParams(SOFTWARE_ICON(softwareId), {
      fleet_id: teamId,
    });

    const formData = new FormData();
    formData.append("icon", fileObject.icon);

    return sendRequest("PUT", path, formData);
  },

  // Endpoint for deleting packages or VPP. Pass `installerId` to delete one
  // specific package on a multi-package title; pass `versionId` to delete one
  // specific App Store app version on a multi-version title. Omit both to
  // keep the legacy single-package / all-versions behavior (deletes the whole
  // installer slot or every version on the title).
  deleteSoftwareInstaller: (
    softwareId: number,
    teamId: number,
    installerId?: number,
    versionId?: number
  ) => {
    const { SOFTWARE_AVAILABLE_FOR_INSTALL } = endpoints;
    const path = getPathWithQueryParams(
      SOFTWARE_AVAILABLE_FOR_INSTALL(softwareId),
      {
        fleet_id: teamId,
        installer_id: installerId,
        version_id: versionId,
      }
    );
    return sendRequest("DELETE", path);
  },

  getSoftwarePackageToken: (
    softwareTitleId: number,
    teamId: number,
    /** Pins the token to a specific package on a multi-package title. Omit for
     * single-package titles to fall back to the first-added package. */
    installerId?: number
  ): Promise<ISoftwareInstallTokenResponse> => {
    const path = `${endpoints.SOFTWARE_PACKAGE_TOKEN(
      softwareTitleId
    )}?${buildQueryStringFromParams({
      alt: "media",
      fleet_id: teamId,
      installer_id: installerId,
    })}`;

    return sendRequest("POST", path);
  },

  getSoftwareInstallResult: (installUuid: string) => {
    const { SOFTWARE_INSTALL_RESULTS } = endpoints;
    const path = SOFTWARE_INSTALL_RESULTS(installUuid);
    return sendRequest("GET", path);
  },

  getFleetMaintainedApps: (
    params: ISoftwareFleetMaintainedAppsQueryParams
  ): Promise<ISoftwareFleetMaintainedAppsResponse> => {
    const { SOFTWARE_FLEET_MAINTAINED_APPS } = endpoints;
    const { team_id, ...rest } = params;
    const queryStr = buildQueryStringFromParams({ ...rest, fleet_id: team_id });
    const path = `${SOFTWARE_FLEET_MAINTAINED_APPS}?${queryStr}`;
    return sendRequest("GET", path);
  },

  getFleetMaintainedApp: (
    id: number,
    teamId?: string
  ): Promise<IFleetMaintainedAppResponse> => {
    const { SOFTWARE_FLEET_MAINTAINED_APP } = endpoints;
    const path = getPathWithQueryParams(SOFTWARE_FLEET_MAINTAINED_APP(id), {
      fleet_id: teamId,
    });
    return sendRequest("GET", path);
  },

  addFleetMaintainedApp: (
    teamId: number,
    formData: IAddFleetMaintainedData
  ) => {
    const { SOFTWARE_FLEET_MAINTAINED_APPS } = endpoints;

    // Base64 encode script fields to bypass WAF rules that block script patterns
    const body: IAddFleetMaintainedAppFormData = {
      fleet_id: teamId,
      fleet_maintained_app_id: formData.appId,
      pre_install_query: encodeScriptBase64(formData.preInstallQuery),
      install_script: encodeScriptBase64(formData.installScript),
      post_install_script: encodeScriptBase64(formData.postInstallScript),
      uninstall_script: encodeScriptBase64(formData.uninstallScript),
      self_service: formData.selfService,
      automatic_install: formData.forceInstall,
      categories: formData.categories,
    };

    if (formData.targetType === "Custom") {
      const selectedLabels = listNamesFromSelectedLabels(formData.labelTargets);
      if (formData.customTarget === "labelsIncludeAny") {
        body.labels_include_any = selectedLabels;
      } else if (formData.customTarget === "labelsIncludeAll") {
        body.labels_include_all = selectedLabels;
      } else {
        body.labels_exclude_any = selectedLabels;
      }
    }

    return sendRequestWithHeaders(
      "POST",
      SOFTWARE_FLEET_MAINTAINED_APPS,
      body,
      {
        [SCRIPTS_ENCODED_HEADER]: "base64",
      }
    );
  },
};
