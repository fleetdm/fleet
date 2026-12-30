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
import { isIPadOrIPhone } from "interfaces/platform";
import { IAppStoreAppVersion, isMsStoreApp } from "interfaces/software";
import CategoriesEndUserExperienceModal from "pages/SoftwarePage/components/modals/CategoriesEndUserExperienceModal";
import {
  buildLabelsForPayload,
  routeConfigurationError,
  routeVersionNameError,
} from "pages/SoftwarePage/helpers";
import labelsAPI, { getCustomLabels } from "services/entities/labels";
import softwareAPI from "services/entities/software";
import { DEFAULT_USE_QUERY_OPTIONS } from "utilities/constants";

import VersionFormFields, {
  buildMsStoreVersionPayload,
  getEmptyConfigScaffold,
  IVersionFormData,
  validateVersionForm,
  versionToFormData,
} from "../VersionFormFields";

const baseClass = "edit-version-modal";

interface IEditVersionModalProps {
  softwareId: number;
  teamId: number;
  version: IAppStoreAppVersion;
  /** Resolved title display name — `version.name` is the admin's version
   * label (e.g. "Production"), not the app name, so we can't fall back to
   * it for app-identity copy like the Auto updates help text. */
  titleDisplayName: string;
  /** Other version names on this title, used for client-side uniqueness
   * validation. Excludes the version being edited. */
  siblingVersionNames: string[];
  /** Android web apps hold a single version, so the modal only edits
   * targets (no Name or Configuration). */
  isWebApp?: boolean;
  onExit: () => void;
  onSuccess: () => void;
}

const EditVersionModal = ({
  softwareId,
  teamId,
  version,
  titleDisplayName,
  siblingVersionNames,
  isWebApp = false,
  onExit,
  onSuccess,
}: IEditVersionModalProps) => {
  const queryClient = useQueryClient();
  const { gitOpsModeEnabled } = useGitOpsMode("software");

  // Submitting an unmodified scaffold is treated as "no configuration".
  const emptyScaffold = getEmptyConfigScaffold(version.platform);

  const siblingNamesSet = new Set(
    siblingVersionNames.map((n) => n.toLowerCase())
  );

  const [serverErrors, setServerErrors] = useState<IFormErrors | null>(null);
  const [
    showPreviewEndUserExperience,
    setShowPreviewEndUserExperience,
  ] = useState(false);

  const validate = (data: IVersionFormData): IFormErrors =>
    validateVersionForm(
      data,
      (trimmed) => !siblingNamesSet.has(trimmed.toLowerCase()),
      version.platform
    );

  const initialFormData = (() => {
    const base = versionToFormData(version);
    // Pre-fill the editor with the scaffold when the stored config is empty.
    if (!base.configuration) base.configuration = emptyScaffold;
    return base;
  })();

  const {
    formData,
    getTextFieldProps,
    commitFields,
    getError,
    setFieldError,
    handleSubmit,
    isSubmitting,
  } = useFormValidation<IVersionFormData>({
    initialFormData,
    validate,
    serverErrors,
  });

  const { data: labels } = useQuery<ILabelSummary[], Error>(
    ["custom_labels", teamId],
    () => labelsAPI.summary(teamId).then((res) => getCustomLabels(res.labels)),
    { ...DEFAULT_USE_QUERY_OPTIONS }
  );

  const onValidSubmit = async (data: IVersionFormData) => {
    // Empty editor or unmodified scaffold clears the config (null for
    // iOS/iPadOS, {} for Android). Typing {} into the Android editor is a
    // deliberate clear, same effect as the scaffold.
    let configurationPayload: string | Record<string, unknown> | null;
    if (!data.configuration || data.configuration === emptyScaffold) {
      configurationPayload = version.platform === "android" ? {} : null;
    } else {
      configurationPayload =
        version.platform === "android"
          ? (JSON.parse(data.configuration) as Record<string, unknown>)
          : data.configuration;
    }

    try {
      await softwareAPI.editAppStoreAppVersion(softwareId, teamId, version.id, {
        // Web apps don't expose Name or Configuration; omit so they're unchanged.
        ...(!isWebApp && {
          name: data.name,
          // Microsoft Store versions don't carry managed configuration, so
          // omit the field entirely instead of sending a "clear" payload.
          ...(!isMsStoreApp(version) && {
            configuration: configurationPayload,
          }),
        }),
        self_service: data.selfService,
        categories: data.categories,
        ...buildLabelsForPayload(data, "clear"),
        // Microsoft Store versions don't expose an Auto updates UI; omit the
        // fields entirely for Windows rather than writing false/null defaults.
        ...(!isMsStoreApp(version) && {
          auto_update_enabled: data.autoUpdateEnabled,
          auto_update_window_start:
            data.autoUpdateEnabled && data.autoUpdateWindowStart
              ? data.autoUpdateWindowStart
              : undefined,
          auto_update_window_end:
            data.autoUpdateEnabled && data.autoUpdateWindowEnd
              ? data.autoUpdateWindowEnd
              : undefined,
        }),
        ...(isMsStoreApp(version) && buildMsStoreVersionPayload(data)),
      });

      notify.success(
        <>
          Successfully updated{" "}
          <strong>{isWebApp ? titleDisplayName : data.name}</strong>.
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
      if (
        !routeConfigurationError(
          e,
          "Couldn't update configuration.",
          isIPadOrIPhone(version.platform),
          (msg) => setFieldError("configuration", msg, { fromServer: true })
        )
      ) {
        routeVersionNameError(
          e,
          setServerErrors,
          "Couldn't update. Please try again."
        );
      }
    }
  };

  return (
    <>
      <Modal
        className={baseClass}
        title={isWebApp ? "Edit targets" : "Edit version"}
        onExit={onExit}
        width={isWebApp ? "medium" : "large"}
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
              platform={version.platform}
              appDisplayName={titleDisplayName}
              labels={labels ?? []}
              teamId={teamId}
              onClickPreviewEndUserExperience={() =>
                setShowPreviewEndUserExperience(true)
              }
              isWebApp={isWebApp}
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
                  Save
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
          isIosOrIpadosApp={isIPadOrIPhone(version.platform)}
        />
      )}
    </>
  );
};

export default EditVersionModal;
