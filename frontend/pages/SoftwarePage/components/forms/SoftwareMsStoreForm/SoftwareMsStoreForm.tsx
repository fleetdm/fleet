import classnames from "classnames";
import React, { useState } from "react";

import Button from "components/buttons/Button";
import RevealButton from "components/buttons/RevealButton";
import CustomLink from "components/CustomLink";
import InputField from "components/forms/fields/InputField";
import Slider from "components/forms/fields/Slider";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import { DropdownTargetLabelSelector } from "components/TargetLabelSelector";
import useFormValidation from "hooks/useFormValidation";
import useGitOpsMode from "hooks/useGitOpsMode";
import { ILabelSummary } from "interfaces/label";
import {
  CUSTOM_TARGET_OPTIONS,
  generateHelpText,
  getSelfServiceTooltip,
} from "pages/SoftwarePage/helpers";
import {
  LEARN_MORE_ABOUT_BASE_LINK,
  MICROSOFT_STORE_APP_URL,
} from "utilities/constants";
import {
  getMsStoreDefaultInstallScript,
  getMsStoreDefaultUninstallScript,
  MS_STORE_INSTALL_SCRIPT_HELP_TEXT,
  MS_STORE_POST_INSTALL_SCRIPT_HELP_TEXT,
  MS_STORE_UNINSTALL_SCRIPT_HELP_TEXT,
} from "utilities/software_ms_store_scripts";

import AdvancedOptionsFields from "../AdvancedOptionsFields";

import validate from "./helpers";

const baseClass = "software-ms-store-form";

export interface ISoftwareMsStoreFormData {
  applicationID: string;
  selfService: boolean;
  automaticInstall: boolean;
  targetType: string;
  customTarget: string;
  labelTargets: Record<string, boolean>;
  preInstallQuery: string;
  installScript: string;
  postInstallScript: string;
  uninstallScript: string;
  platform: "windows";
}

interface ISoftwareMsStoreFormProps {
  labels: ILabelSummary[] | null;
  isLoadingLabels?: boolean;
  isErrorLabels?: boolean;
  onSubmit: (formData: ISoftwareMsStoreFormData) => void;
  isLoading?: boolean;
  onCancel: () => void;
}

const SoftwareMsStoreForm = ({
  labels,
  isLoadingLabels = false,
  isErrorLabels = false,
  onSubmit,
  isLoading = false,
  onCancel,
}: ISoftwareMsStoreFormProps) => {
  const { gitOpsModeEnabled } = useGitOpsMode("software");
  const [showAdvancedOptions, setShowAdvancedOptions] = useState(false);

  const {
    formData,
    commitFields,
    getError,
    getTextFieldProps,
    handleSubmit,
    isSubmitting,
  } = useFormValidation<ISoftwareMsStoreFormData>({
    initialFormData: {
      applicationID: "",
      selfService: false,
      automaticInstall: false,
      targetType: "All hosts",
      customTarget: "labelsIncludeAny",
      labelTargets: {},
      preInstallQuery: "",
      installScript: getMsStoreDefaultInstallScript(),
      postInstallScript: "",
      uninstallScript: getMsStoreDefaultUninstallScript(),
      platform: "windows",
    },
    validate,
    isSubmitting: isLoading,
  });

  const onSelectTargetType = (value: string) => {
    commitFields({ targetType: value });
  };

  const onSelectCustomTargetOption = (value: string) => {
    commitFields({ customTarget: value });
  };

  const onSelectLabel = ({ name, value }: { name: string; value: boolean }) => {
    commitFields({ labelTargets: { ...formData.labelTargets, [name]: value } });
  };

  const onToggleSelfService = () => {
    commitFields({ selfService: !formData.selfService });
  };

  const contentWrapperClasses = classnames(`${baseClass}__content-wrapper`, {
    [`${baseClass}__content-disabled`]: isLoading,
  });

  const formContentClasses = classnames(`${baseClass}__form-content`, {
    [`${baseClass}__form-content--disabled`]: gitOpsModeEnabled,
  });

  return (
    <form className={baseClass} onSubmit={handleSubmit(onSubmit)}>
      {isLoading && <div className={`${baseClass}__overlay`} />}
      <div className={contentWrapperClasses}>
        <div className={formContentClasses}>
          <div className={`${baseClass}__form-fields`}>
            <InputField
              autofocus
              label="Application ID"
              placeholder="9nrx63209r7b"
              helpText={
                <>
                  The ID at the end of the app&apos;s{" "}
                  <CustomLink
                    text="Microsoft Store URL"
                    url={`${LEARN_MORE_ABOUT_BASE_LINK}/microsoft-store-msix-apps`}
                    newTab
                  />{" "}
                  E.g. &quot;9nrx63209r7b&quot; from &quot;
                  {MICROSOFT_STORE_APP_URL}9nrx63209r7b&quot;.
                </>
              }
              {...getTextFieldProps("applicationID")}
              disabled={gitOpsModeEnabled}
            />
          </div>
          <Slider
            value={formData.selfService}
            onChange={onToggleSelfService}
            activeText="Self-service"
            inactiveText="Self-service"
            labelTooltip={getSelfServiceTooltip(false, false)}
            disabled={gitOpsModeEnabled}
          />
          <DropdownTargetLabelSelector
            selectedTargetType={formData.targetType}
            selectedCustomTarget={formData.customTarget}
            selectedLabels={formData.labelTargets}
            customTargetOptions={CUSTOM_TARGET_OPTIONS}
            className={`${baseClass}__target`}
            onSelectTargetType={onSelectTargetType}
            onSelectCustomTarget={onSelectCustomTargetOption}
            onSelectLabel={onSelectLabel}
            labels={labels || []}
            isLoadingLabels={isLoadingLabels}
            isErrorLabels={isErrorLabels}
            error={getError("labelTargets")}
            dropdownHelpText={generateHelpText(false, formData.customTarget)}
            disableOptions={gitOpsModeEnabled}
          />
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
                postInstallScriptHelpText={
                  MS_STORE_POST_INSTALL_SCRIPT_HELP_TEXT
                }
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
                // AdvancedOptionsFields disables editors only when BOTH
                // `gitopsCompatible` and `gitOpsModeEnabled` are true. Our
                // editors ARE GitOps-compatible for Microsoft Store apps, so
                // pass both to make them read-only in GitOps mode.
                gitopsCompatible
                gitOpsModeEnabled={gitOpsModeEnabled}
              />
            )}
          </div>
        </div>
        <div className={`${baseClass}__action-buttons`}>
          <GitOpsModeTooltipWrapper
            entityType="software"
            position="top"
            tipOffset={8}
            renderChildren={(disableChildren) => (
              <Button
                type="submit"
                disabled={disableChildren || isSubmitting}
                isLoading={isLoading}
                className={`${baseClass}__add-software-btn`}
              >
                Add software
              </Button>
            )}
          />
          <Button onClick={onCancel} variant="secondary">
            Cancel
          </Button>
        </div>
      </div>
    </form>
  );
};

export default SoftwareMsStoreForm;
