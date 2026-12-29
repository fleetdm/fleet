import React, { useState } from "react";
import { useDebouncedCallback } from "use-debounce";

import RevealButton from "components/buttons/RevealButton";
import CustomLink from "components/CustomLink";
import Editor from "components/Editor";
import Checkbox from "components/forms/fields/Checkbox";
import InputField from "components/forms/fields/InputField";
import Slider from "components/forms/fields/Slider";
import FormField from "components/forms/FormField";
import InfoBanner from "components/InfoBanner";
import { DropdownTargetLabelSelector } from "components/TargetLabelSelector";
import { ITextFieldProps, TextFieldName } from "hooks/useFormValidation";
import { ILabelSummary } from "interfaces/label";
import { isAppleTV, isIPadOrIPhone } from "interfaces/platform";
import {
  IAppStoreAppVersion,
  isAppleMdmOnlySoftware,
  isMsStoreApp,
  SoftwareCategory,
} from "interfaces/software";
import AdvancedOptionsFields from "pages/SoftwarePage/components/forms/AdvancedOptionsFields";
import { CategoriesSelector } from "pages/SoftwarePage/components/forms/SoftwareOptionsSelector/SoftwareOptionsSelector";
import {
  CUSTOM_TARGET_OPTIONS,
  generateHelpText,
  getAutoUpdateWindowDurationMinutes,
  HHMM_RE,
  IOS_CONFIG_LEARN_MORE_URL,
  IOS_CONFIG_SCAFFOLD,
  placeCursorInIosConfigScaffold,
  validateXml,
} from "pages/SoftwarePage/helpers";
import { LEARN_MORE_ABOUT_BASE_LINK } from "utilities/constants";
import {
  getMsStoreDefaultInstallScript,
  getMsStoreDefaultUninstallScript,
  MS_STORE_INSTALL_SCRIPT_HELP_TEXT,
  MS_STORE_POST_INSTALL_SCRIPT_HELP_TEXT,
  MS_STORE_UNINSTALL_SCRIPT_HELP_TEXT,
} from "utilities/software_ms_store_scripts";

const baseClass = "version-form-fields";

export type VersionTargetType = "All hosts" | "Custom";
export type VersionCustomTarget =
  | "labelsIncludeAny"
  | "labelsIncludeAll"
  | "labelsExcludeAny";

export interface IVersionFormData {
  name: string;
  configuration: string;
  selfService: boolean;
  categories: SoftwareCategory[];
  targetType: VersionTargetType;
  customTarget: VersionCustomTarget;
  labelTargets: Record<string, boolean>;
  autoUpdateEnabled: boolean;
  autoUpdateWindowStart: string;
  autoUpdateWindowEnd: string;
  /** Microsoft Store versions only. Unused for other platforms. */
  preInstallQuery: string;
  installScript: string;
  postInstallScript: string;
  uninstallScript: string;
}

// Scaffolds pre-filled into the configuration Editor on a fresh form. The
// Add/Edit modals treat an unmodified scaffold as "no configuration" so the
// row isn't force-saved with an empty value. Windows store apps have no
// managed configuration, so the scaffold is empty and the Editor is hidden.
export const EMPTY_XML_SCAFFOLD = "<dict>\n  \n</dict>";
export const EMPTY_JSON_SCAFFOLD = "{}";
export const getEmptyConfigScaffold = (platform: string): string => {
  if (isIPadOrIPhone(platform)) return IOS_CONFIG_SCAFFOLD;
  if (isAppleTV(platform)) return EMPTY_XML_SCAFFOLD;
  if (platform === "windows") return "";
  return EMPTY_JSON_SCAFFOLD;
};

export const DEFAULT_VERSION_FORM_DATA: IVersionFormData = {
  name: "",
  configuration: "",
  selfService: false,
  categories: [],
  targetType: "All hosts",
  customTarget: "labelsIncludeAny",
  labelTargets: {},
  autoUpdateEnabled: false,
  autoUpdateWindowStart: "",
  autoUpdateWindowEnd: "",
  preInstallQuery: "",
  installScript: "",
  postInstallScript: "",
  uninstallScript: "",
};

/** Fleet's PowerShell defaults for new Microsoft Store versions. Call this
 * when building the Add Version modal's initial state for a Windows title so
 * the script Editor fields pre-fill the same template the Add Software page
 * shows. The BE substitutes the defaults anyway if the fields are empty, but
 * admins need to see the template to edit it. */
export const getMsStoreVersionDefaults = (): Pick<
  IVersionFormData,
  "installScript" | "uninstallScript"
> => ({
  installScript: getMsStoreDefaultInstallScript(),
  uninstallScript: getMsStoreDefaultUninstallScript(),
});

/** Shared Microsoft Store POST/PATCH payload shape. PATCH rejects empty
 * install/uninstall scripts, so a cleared editor falls back to Fleet's shared
 * default template. Pre-install query and post-install script send the
 * admin's value as an empty string when cleared, so PATCH actually clears
 * the stored value instead of preserving it under its "omitted means keep"
 * rule. The Add modal mirrors this shape so Add and Edit stay in lockstep. */
export const buildMsStoreVersionPayload = (
  data: IVersionFormData
): {
  install_script: string;
  uninstall_script: string;
  pre_install_query: string;
  post_install_script: string;
} => ({
  install_script: data.installScript || getMsStoreDefaultInstallScript(),
  uninstall_script: data.uninstallScript || getMsStoreDefaultUninstallScript(),
  pre_install_query: data.preInstallQuery.trim(),
  post_install_script: data.postInstallScript.trim(),
});

/** Shared validator for Add and Edit version modals. Mirrors the shape used
 * by `EditAutoUpdateConfigModal/helpers.tsx`: at least one label when Target
 * is Custom, and a valid >=60-minute window (or wrap-to-next-day) when
 * Auto updates is enabled. Name validation is caller-supplied so the sibling
 * set differs per modal. */
export const validateVersionForm = (
  data: IVersionFormData,
  checkNameUniqueness: (trimmedName: string) => boolean,
  platform: string
): Record<string, string> => {
  const errors: Record<string, string> = {};
  const trimmed = data.name.trim();
  if (!trimmed) {
    errors.name = "Enter a version name";
  } else if (!checkNameUniqueness(trimmed)) {
    errors.name = "A version with this name already exists on this fleet";
  }

  // Android configuration must be a valid JSON object (the API strict-decodes
  // it). The backend checks the iOS/iPadOS rules past well-formed XML.
  // Windows store versions carry no managed configuration, only scripts
  // and the pre-install query, which the backend validates.
  if (platform === "android" && data.configuration) {
    try {
      JSON.parse(data.configuration);
    } catch {
      errors.configuration = "Enter valid JSON";
    }
  } else if (isIPadOrIPhone(platform)) {
    const xmlError = validateXml(data.configuration);
    if (xmlError) {
      errors.configuration = xmlError;
    }
  }

  if (data.targetType === "Custom") {
    const selected = Object.values(data.labelTargets).filter(Boolean).length;
    if (selected === 0) {
      errors.labelTargets = "Select at least one label";
    }
  }

  if (data.autoUpdateEnabled) {
    const startValid =
      !!data.autoUpdateWindowStart && HHMM_RE.test(data.autoUpdateWindowStart);
    const endValid =
      !!data.autoUpdateWindowEnd && HHMM_RE.test(data.autoUpdateWindowEnd);
    if (!startValid) {
      errors.autoUpdateWindowStart = data.autoUpdateWindowStart
        ? "Use HH:MM format"
        : "Enter a start time";
    }
    if (!endValid) {
      errors.autoUpdateWindowEnd = data.autoUpdateWindowEnd
        ? "Use HH:MM format"
        : "Enter an end time";
    }
    if (startValid && endValid) {
      const durationMinutes = getAutoUpdateWindowDurationMinutes(
        data.autoUpdateWindowStart,
        data.autoUpdateWindowEnd
      );
      if (durationMinutes !== null && durationMinutes < 60) {
        errors.autoUpdateWindowEnd = "Window must be at least 60 minutes";
      }
    }
  }

  return errors;
};

interface IResolvedTarget {
  customTarget: VersionCustomTarget;
  targetType: VersionTargetType;
  labelTargets: Record<string, boolean>;
}

const toLabelTargets = (labels: { name: string }[]): Record<string, boolean> =>
  labels.reduce<Record<string, boolean>>((acc, l) => {
    acc[l.name] = true;
    return acc;
  }, {});

const resolveTargetFromVersion = (
  version: IAppStoreAppVersion
): IResolvedTarget => {
  if (version.labels_include_all?.length) {
    return {
      customTarget: "labelsIncludeAll",
      targetType: "Custom",
      labelTargets: toLabelTargets(version.labels_include_all),
    };
  }
  if (version.labels_exclude_any?.length) {
    return {
      customTarget: "labelsExcludeAny",
      targetType: "Custom",
      labelTargets: toLabelTargets(version.labels_exclude_any),
    };
  }
  if (version.labels_include_any?.length) {
    return {
      customTarget: "labelsIncludeAny",
      targetType: "Custom",
      labelTargets: toLabelTargets(version.labels_include_any),
    };
  }
  return {
    customTarget: "labelsIncludeAny",
    targetType: "All hosts",
    labelTargets: {},
  };
};

/** Translate a persisted version into the form shape (edit pre-fill). */
// Android configuration arrives as a parsed object (axios); iOS/iPadOS as an
// XML plist string. The Editor needs a string either way.
const configurationToEditorString = (
  configuration: IAppStoreAppVersion["configuration"]
): string => {
  if (!configuration) return "";
  if (typeof configuration === "string") return configuration;
  return JSON.stringify(configuration, null, "\t");
};

export const versionToFormData = (
  version: IAppStoreAppVersion
): IVersionFormData => {
  const { customTarget, targetType, labelTargets } = resolveTargetFromVersion(
    version
  );
  // Microsoft Store versions pre-fill install/uninstall with Fleet's default
  // templates when the BE stored an empty value — otherwise an admin editing
  // an existing version would see blank editors that the BE then silently
  // substitutes defaults for at install time. Matches the Add flow.
  const useMsStoreDefaults = isMsStoreApp(version);
  return {
    name: version.name,
    configuration: configurationToEditorString(version.configuration),
    selfService: version.self_service,
    categories: version.categories ?? [],
    targetType,
    customTarget,
    labelTargets,
    autoUpdateEnabled: !!version.auto_update_enabled,
    autoUpdateWindowStart: version.auto_update_window_start ?? "",
    autoUpdateWindowEnd: version.auto_update_window_end ?? "",
    preInstallQuery: version.pre_install_query ?? "",
    installScript:
      version.install_script ||
      (useMsStoreDefaults ? getMsStoreDefaultInstallScript() : ""),
    postInstallScript: version.post_install_script ?? "",
    uninstallScript:
      version.uninstall_script ||
      (useMsStoreDefaults ? getMsStoreDefaultUninstallScript() : ""),
  };
};

interface IVersionFormFieldsProps {
  formData: IVersionFormData;
  /** From `useFormValidation`. Text inputs (Name, Configuration, times). */
  getTextFieldProps: (name: TextFieldName<IVersionFormData>) => ITextFieldProps;
  /** From `useFormValidation`. Compound / toggle-complete controls
   * (Checkbox, Slider, category multi-select, Target radio/dropdown, label
   * selector merges). */
  commitFields: (changes: Partial<IVersionFormData>) => void;
  getError: (name: string) => string | undefined;
  /** Platform of the title's App Store app. Drives configuration mode
   * (XML for iOS/iPadOS/tvOS, JSON for Android) and gates the auto-update
   * section (iOS/iPadOS/tvOS) and the self-service section (iOS/iPadOS only:
   * an Apple TV has no end user surface to install from). */
  platform: "ios" | "ipados" | "tvos" | "android" | string;
  /** Display name of the app, used in the auto-update help text. */
  appDisplayName: string;
  labels: ILabelSummary[];
  /** Fleet id. Passed to the shared `CategoriesSelector` so it can load the
   * fleet's self-service categories dynamically (undefined falls back to the
   * hardcoded list). */
  teamId: number;
  /** Click handler for the Category section's "Preview end user experience"
   * button (iOS/iPadOS when self-service is on). Opens the title-level
   * self-service preview modal. */
  onClickPreviewEndUserExperience: () => void;
  /** Android web apps hold a single version: hide Name, Configuration, and
   * the multiple-versions targeting banner. */
  isWebApp?: boolean;
  /** When true, every control is disabled and removed from the tab order
   * (text inputs, Editor via `readOnly`, Slider, Checkbox, radios, label
   * dropdown, category checkboxes). */
  disabled?: boolean;
}

const VersionFormFields = ({
  formData,
  getTextFieldProps,
  commitFields,
  getError,
  platform,
  appDisplayName,
  labels,
  teamId,
  onClickPreviewEndUserExperience,
  isWebApp = false,
  disabled = false,
}: IVersionFormFieldsProps) => {
  const isAppleApp = isAppleMdmOnlySoftware(platform);
  const isWindowsStore = platform === "windows";
  const [showAdvancedOptions, setShowAdvancedOptions] = useState(false);
  // Windows store apps don't carry a managed configuration or auto-update
  // window; the Self-service + Categories controls still apply.
  const supportsSelfService = isIPadOrIPhone(platform) || isWindowsStore;
  // tvOS has no self-service toggle, so its categories are always editable.
  const showCategories =
    isAppleTV(platform) || (supportsSelfService && formData.selfService);
  const editorMode = isAppleApp ? "xml" : "json";
  const showConfigurationEditor = !isWebApp && !isWindowsStore;

  const configFieldProps = getTextFieldProps("configuration");

  // 3s pause after the last keystroke surfaces the configuration error
  // without flashing mid-edit, matching the SQL editor's behavior. Blur and
  // submit still validate immediately via useFormValidation.
  const debounceValidateConfig = useDebouncedCallback(() => {
    configFieldProps.onBlur();
  }, 3000);

  const onChangeConfiguration = (value: string) => {
    configFieldProps.onChange(value);
    // Clear any existing error immediately; the 3s debounce re-adds it if
    // the content is still invalid once the user stops typing.
    configFieldProps.onFocus();
    debounceValidateConfig();
  };

  const onBlurConfiguration = () => {
    // Blur-time validation runs now; drop the pending debounced copy so it
    // can't fire after the user refocuses and clears the error.
    debounceValidateConfig.cancel();
    configFieldProps.onBlur();
  };

  const onSelectCategory = ({
    name,
    value,
  }: {
    name: string;
    value: boolean;
  }) => {
    const category = name as SoftwareCategory;
    const next = value
      ? [...formData.categories, category]
      : formData.categories.filter((c) => c !== category);
    commitFields({ categories: next });
  };

  const onSelectTargetType = (next: string) => {
    commitFields({ targetType: next as VersionTargetType });
  };
  const onSelectCustomTargetOption = (next: string) => {
    commitFields({ customTarget: next as VersionCustomTarget });
  };
  const onSelectLabel = ({ name, value }: { name: string; value: boolean }) => {
    commitFields({
      labelTargets: { ...formData.labelTargets, [name]: value },
    });
  };

  const getConfigHelp = (): [string, string] => {
    if (isIPadOrIPhone(platform)) {
      return [
        "Customize end user experience, enable VPN, or keep the app after unenrollment. Changes update the app on all hosts in scope.",
        IOS_CONFIG_LEARN_MORE_URL,
      ];
    }
    if (isAppleApp) {
      return [
        "Updating the configuration will update the app on all hosts in scope.",
        `${LEARN_MORE_ABOUT_BASE_LINK}/app-managed-configuration`,
      ];
    }
    return [
      "Customize end user experience, grant permissions, or enable auto updates. Changes update the app on all hosts in scope.",
      `${LEARN_MORE_ABOUT_BASE_LINK}/android-software-managed-configuration`,
    ];
  };
  const [configHelpSentence, configHelpUrl] = getConfigHelp();

  const configHelpText = (
    <>
      {configHelpSentence}{" "}
      <CustomLink newTab text="Learn more" url={configHelpUrl} />
    </>
  );

  return (
    <div className={baseClass}>
      {!isWebApp && (
        <InputField
          {...getTextFieldProps("name")}
          label="Name"
          placeholder="e.g. Production"
          autofocus
          inputOptions={{ maxLength: 255 }}
          disabled={disabled}
        />
      )}

      {showConfigurationEditor && (
        <Editor
          {...configFieldProps}
          onChange={onChangeConfiguration}
          onBlur={onBlurConfiguration}
          label="Configuration"
          mode={editorMode}
          helpText={configHelpText}
          onLoad={placeCursorInIosConfigScaffold}
          readOnly={disabled}
        />
      )}

      {supportsSelfService && (
        <Slider
          value={formData.selfService}
          onChange={() => commitFields({ selfService: !formData.selfService })}
          activeText="Self-service"
          inactiveText="Self-service"
          disabled={disabled}
        />
      )}

      {showCategories && (
        <CategoriesSelector
          onSelectCategory={onSelectCategory}
          selectedCategories={formData.categories}
          // The preview shows self-service, which tvOS doesn't have.
          onClickPreviewEndUserExperience={
            isAppleTV(platform) ? undefined : onClickPreviewEndUserExperience
          }
          teamId={teamId}
          label="Category"
          previewButtonLabel="View end user experience"
          disabled={disabled}
        />
      )}

      {isAppleApp && (
        <FormField name="auto-updates" label="Auto updates">
          <div className={`${baseClass}__auto-updates`}>
            <p className={`${baseClass}__auto-updates-help`}>
              Automatically update <strong>{appDisplayName}</strong> on all
              targeted hosts when a new version is available.
            </p>
            <Checkbox
              value={formData.autoUpdateEnabled}
              disabled={disabled}
              onChange={(next: boolean) =>
                commitFields({ autoUpdateEnabled: next })
              }
              name="auto-update-enabled"
            >
              Enable auto updates
            </Checkbox>
            {formData.autoUpdateEnabled && (
              <div className={`${baseClass}__auto-update-window`}>
                <InputField
                  {...getTextFieldProps("autoUpdateWindowStart")}
                  label="Window start (host local time)"
                  type="time"
                  placeholder="00:00"
                  disabled={disabled}
                />
                <InputField
                  {...getTextFieldProps("autoUpdateWindowEnd")}
                  label="Window end (host local time)"
                  type="time"
                  placeholder="04:00"
                  disabled={disabled}
                />
              </div>
            )}
          </div>
        </FormField>
      )}

      <DropdownTargetLabelSelector
        selectedTargetType={formData.targetType}
        selectedCustomTarget={formData.customTarget}
        selectedLabels={formData.labelTargets}
        customTargetOptions={CUSTOM_TARGET_OPTIONS}
        onSelectTargetType={onSelectTargetType}
        onSelectCustomTarget={onSelectCustomTargetOption}
        onSelectLabel={onSelectLabel}
        labels={labels}
        dropdownHelpText={generateHelpText(false, formData.customTarget)}
        error={getError("labelTargets")}
        disableOptions={disabled}
        labelInfoBanner={
          isWebApp ? undefined : (
            <InfoBanner icon="info">
              If multiple versions target the same host, Fleet will deploy the
              one that was added first.
              <br />
              Want to roll out a new version to multiple hosts?{" "}
              <CustomLink
                url={`${LEARN_MORE_ABOUT_BASE_LINK}/roll-out-new-package-version`}
                text="Learn how"
                newTab
              />
            </InfoBanner>
          )
        }
      />

      {isWindowsStore && (
        <div className={`${baseClass}__advanced-options`}>
          <RevealButton
            isShowing={showAdvancedOptions}
            showText="Advanced options"
            hideText="Advanced options"
            caretPosition="after"
            onClick={() => setShowAdvancedOptions(!showAdvancedOptions)}
          />
          {showAdvancedOptions && (
            <AdvancedOptionsFields
              className={`${baseClass}__advanced-options-fields`}
              showSchemaButton={false}
              installScriptHelpText={MS_STORE_INSTALL_SCRIPT_HELP_TEXT}
              postInstallScriptHelpText={MS_STORE_POST_INSTALL_SCRIPT_HELP_TEXT}
              uninstallScriptHelpText={MS_STORE_UNINSTALL_SCRIPT_HELP_TEXT}
              errors={{
                preInstallQuery: getError("preInstallQuery"),
                postInstallScript: getError("postInstallScript"),
              }}
              preInstallQuery={formData.preInstallQuery}
              installScript={formData.installScript}
              postInstallScript={formData.postInstallScript}
              uninstallScript={formData.uninstallScript}
              onClickShowSchema={() => undefined}
              onChangePreInstallQuery={(value) =>
                commitFields({ preInstallQuery: value || "" })
              }
              onChangeInstallScript={(value) =>
                commitFields({ installScript: value })
              }
              onChangePostInstallScript={(value) =>
                commitFields({ postInstallScript: value || "" })
              }
              onChangeUninstallScript={(value) =>
                commitFields({ uninstallScript: value || "" })
              }
              // See SoftwareMsStoreForm — both flags together make the
              // editors read-only.
              gitopsCompatible
              gitOpsModeEnabled={disabled}
            />
          )}
        </div>
      )}
    </div>
  );
};

export default VersionFormFields;
