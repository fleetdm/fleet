import classnames from "classnames";
import React, { useState } from "react";
import { useQuery, useQueryClient } from "react-query";

import Button from "components/buttons/Button";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import Modal from "components/Modal";
import { notify } from "components/ToastNotification";
import useFormValidation, { IFormErrors } from "hooks/useFormValidation";
import useGitOpsMode from "hooks/useGitOpsMode";
import { ILabelSummary } from "interfaces/label";
import { IAppStoreAppVersion, isMsStoreApp } from "interfaces/software";
import CategoriesEndUserExperienceModal from "pages/SoftwarePage/components/modals/CategoriesEndUserExperienceModal";
import {
  buildLabelsForPayload,
  routeVersionNameError,
} from "pages/SoftwarePage/helpers";
import labelsAPI, { getCustomLabels } from "services/entities/labels";
import softwareAPI from "services/entities/software";
import { DEFAULT_USE_QUERY_OPTIONS } from "utilities/constants";
import {
  getMsStoreDefaultInstallScript,
  getMsStoreDefaultUninstallScript,
} from "utilities/software_ms_store_scripts";

import VersionFormFields, {
  DEFAULT_VERSION_FORM_DATA,
  getEmptyConfigScaffold,
  getMsStoreVersionDefaults,
  IVersionFormData,
  validateVersionForm,
} from "../VersionFormFields";

const baseClass = "add-version-modal";

interface IAddVersionModalProps {
  teamId: number;
  /** The title's first `app_store_apps` entry. The new version inherits
   * `app_store_id`, `platform`, and `vpp_token` from this. */
  appStore: IAppStoreAppVersion;
  /** Title name / display name, shown in form microcopy. */
  titleDisplayName: string;
  /** Existing version names on this title, used for client-side uniqueness
   * validation before the request hits the backend. */
  existingVersionNames: string[];
  /** When true, the "Target" field defaults to `Custom` so the admin's label
   * scope wins the first-added race. Set when adding the 2nd+ version. */
  defaultTargetCustom?: boolean;
  /** Auto-update schedule pre-fill. Set by the caller when every existing
   * version on this title shares the same schedule so the Add form suggests
   * it; each version still stores its own schedule server-side. Admins can
   * toggle it off or change times before saving. */
  defaultAutoUpdate?: {
    enabled: boolean;
    windowStart: string;
    windowEnd: string;
  };
  onExit: () => void;
  onSuccess: () => void;
}

const AddVersionModal = ({
  teamId,
  appStore,
  titleDisplayName,
  existingVersionNames,
  defaultTargetCustom = false,
  defaultAutoUpdate,
  onExit,
  onSuccess,
}: IAddVersionModalProps) => {
  const queryClient = useQueryClient();
  const { gitOpsModeEnabled } = useGitOpsMode("software");

  // Submitting an unmodified scaffold is treated as "no configuration".
  const emptyScaffold = getEmptyConfigScaffold(appStore.platform);

  const existingNamesSet = new Set(
    existingVersionNames.map((n) => n.toLowerCase())
  );

  const [serverErrors, setServerErrors] = useState<IFormErrors | null>(null);
  const [
    showPreviewEndUserExperience,
    setShowPreviewEndUserExperience,
  ] = useState(false);

  const validate = (data: IVersionFormData): IFormErrors =>
    validateVersionForm(
      data,
      (trimmed) => !existingNamesSet.has(trimmed.toLowerCase()),
      appStore.platform
    );

  const {
    formData,
    getTextFieldProps,
    commitFields,
    getError,
    handleSubmit,
    isSubmitting,
  } = useFormValidation<IVersionFormData>({
    initialFormData: {
      ...DEFAULT_VERSION_FORM_DATA,
      // Android: no UI control, API requires `self_service` → default true.
      selfService: appStore.platform === "android",
      configuration: emptyScaffold,
      targetType: defaultTargetCustom ? "Custom" : "All hosts",
      ...(isMsStoreApp(appStore) && getMsStoreVersionDefaults()),
      ...(defaultAutoUpdate && {
        autoUpdateEnabled: defaultAutoUpdate.enabled,
        autoUpdateWindowStart: defaultAutoUpdate.windowStart,
        autoUpdateWindowEnd: defaultAutoUpdate.windowEnd,
      }),
    },
    validate,
    serverErrors,
  });

  const { data: labels } = useQuery<ILabelSummary[], Error>(
    ["custom_labels", teamId],
    () => labelsAPI.summary(teamId).then((res) => getCustomLabels(res.labels)),
    { ...DEFAULT_USE_QUERY_OPTIONS }
  );

  const onValidSubmit = async (data: IVersionFormData) => {
    // Android configuration is a JSON object on the wire; parse the editor
    // string before sending. iOS/iPadOS send the XML plist as a string.
    const hasConfig =
      !!data.configuration && data.configuration !== emptyScaffold;
    let configurationPayload: string | Record<string, unknown> | undefined;
    if (hasConfig) {
      configurationPayload =
        appStore.platform === "android"
          ? (JSON.parse(data.configuration) as Record<string, unknown>)
          : data.configuration;
    }

    try {
      await softwareAPI.addAppStoreAppVersion(teamId, {
        app_store_id: appStore.app_store_id,
        platform: appStore.platform,
        vpp_token_id: appStore.vpp_token?.id,
        name: data.name,
        self_service: data.selfService,
        categories: data.categories.length ? data.categories : undefined,
        configuration: configurationPayload,
        ...buildLabelsForPayload(data, "noChange"),
        // Microsoft Store versions don't expose an Auto updates UI; omit the
        // auto-update fields entirely for Windows.
        ...(!isMsStoreApp(appStore) && {
          auto_update_enabled: data.autoUpdateEnabled || undefined,
          auto_update_window_start:
            data.autoUpdateEnabled && data.autoUpdateWindowStart
              ? data.autoUpdateWindowStart
              : undefined,
          auto_update_window_end:
            data.autoUpdateEnabled && data.autoUpdateWindowEnd
              ? data.autoUpdateWindowEnd
              : undefined,
        }),
        // Mirror the Edit payload shape so Add and Edit behave the same: send
        // explicit empty strings for cleared query/post-install (POST treats
        // them as empty), and always include a non-empty install/uninstall
        // script so Add doesn't quietly depend on BE-side default substitution.
        ...(isMsStoreApp(appStore) && {
          install_script:
            data.installScript || getMsStoreDefaultInstallScript(),
          uninstall_script:
            data.uninstallScript || getMsStoreDefaultUninstallScript(),
          pre_install_query: data.preInstallQuery.trim(),
          post_install_script: data.postInstallScript.trim(),
        }),
      });

      notify.success(
        <>
          Successfully added new <strong>{data.name}</strong> version.
        </>
      );
      queryClient.invalidateQueries({
        queryKey: [{ scope: "software-titles" }],
      });
      queryClient.invalidateQueries({
        queryKey: [{ scope: "software-library" }],
      });
      onSuccess();
    } catch (e) {
      routeVersionNameError(
        e,
        setServerErrors,
        "Couldn't add. Please try again."
      );
    }
  };

  return (
    <>
      <Modal
        className={baseClass}
        title="Add version"
        onExit={onExit}
        width="large"
      >
        <form
          className={`${baseClass}__form`}
          onSubmit={handleSubmit(onValidSubmit)}
        >
          <div
            className={classnames(`${baseClass}__form-content`, {
              [`${baseClass}__form-content--disabled`]: gitOpsModeEnabled,
            })}
          >
            <VersionFormFields
              formData={formData}
              getTextFieldProps={getTextFieldProps}
              commitFields={commitFields}
              getError={getError}
              platform={appStore.platform}
              appDisplayName={titleDisplayName}
              labels={labels ?? []}
              teamId={teamId}
              onClickPreviewEndUserExperience={() =>
                setShowPreviewEndUserExperience(true)
              }
              disabled={gitOpsModeEnabled}
            />
          </div>

          <div className="modal-cta-wrap">
            <GitOpsModeTooltipWrapper
              position="top"
              tipOffset={8}
              entityType="software"
              renderChildren={(gitOpsDisabled) => (
                <Button
                  type="submit"
                  isLoading={isSubmitting}
                  disabled={isSubmitting || !!gitOpsDisabled}
                >
                  Add
                </Button>
              )}
            />
            <Button
              onClick={onExit}
              variant="secondary"
              disabled={isSubmitting}
            >
              Cancel
            </Button>
          </div>
        </form>
      </Modal>
      {showPreviewEndUserExperience && (
        <CategoriesEndUserExperienceModal
          onCancel={() => setShowPreviewEndUserExperience(false)}
          teamId={teamId}
          // Button that opens this is iOS/iPadOS-only (gated in VersionFormFields).
          isIosOrIpadosApp
        />
      )}
    </>
  );
};

export default AddVersionModal;
