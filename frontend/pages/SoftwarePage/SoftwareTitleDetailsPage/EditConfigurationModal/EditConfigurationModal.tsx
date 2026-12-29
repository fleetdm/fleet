import React, { useState } from "react";
import { useDebouncedCallback } from "use-debounce";

import Button from "components/buttons/Button";
import CustomLink from "components/CustomLink";
import Editor from "components/Editor";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import Modal from "components/Modal";
import ModalFooter from "components/ModalFooter";
import { notify } from "components/ToastNotification";
import useGitOpsMode from "hooks/useGitOpsMode";
import {
  IAppStoreApp,
  ISoftwarePackage,
  isSoftwarePackage,
} from "interfaces/software";
import softwareAPI from "services/entities/software";
import { LEARN_MORE_ABOUT_BASE_LINK } from "utilities/constants";

import {
  getDisplayedSoftwareName,
  IOS_CONFIG_LEARN_MORE_URL,
  IOS_CONFIG_SCAFFOLD,
  placeCursorInIosConfigScaffold,
  routeConfigurationError,
  validateXml,
} from "../../helpers";
import InstallerDetailsWidget from "../SoftwareInstallerCard/InstallerDetailsWidget";

import { getErrorMessage, validateJson, getPlatformLabel } from "./helpers";

const baseClass = "edit-configuration-modal";

export interface ISoftwareConfigurationFormData {
  configuration: string;
}

interface IEditConfigurationModalProps {
  softwareId: number;
  teamId: number;
  softwareInstaller: IAppStoreApp | ISoftwarePackage;
  /** Whether this is an iOS/iPadOS app (VPP or in-house .ipa) */
  isApplePlatform: boolean;
  refetchSoftwareTitle: () => void;
  onExit: () => void;
}

const EditConfigurationModal = ({
  softwareInstaller,
  softwareId,
  teamId,
  isApplePlatform,
  refetchSoftwareTitle,
  onExit,
}: IEditConfigurationModalProps) => {
  const { gitOpsModeEnabled } = useGitOpsMode("software");
  const isInHouseApp = isSoftwarePackage(softwareInstaller);

  const validateForm = (curFormData: string): string | null => {
    if (isApplePlatform) {
      return validateXml(curFormData);
    }
    return validateJson(curFormData);
  };

  const getInitialValue = (): string => {
    if (isApplePlatform) {
      // iOS/iPadOS config is always a string on the wire; the union includes
      // Record for Android. Cast narrows to the apple branch.
      return (softwareInstaller.configuration as string) || IOS_CONFIG_SCAFFOLD;
    }
    return JSON.stringify(softwareInstaller.configuration, null, "\t") || "{}";
  };

  const initialValue = getInitialValue();

  const [isUpdatingConfiguration, setIsUpdatingConfiguration] = useState(false);
  const [formData, setFormData] = useState<string>(initialValue);
  // Seed from validateForm so the error is visible on open if the stored config
  // is somehow invalid (unlikely — the backend validates on save, but guards
  // against older data that predates current validation rules).
  const [formError, setFormError] = useState<string | null>(() =>
    validateForm(initialValue)
  );

  const buildSubmitPayload = (): ISoftwareConfigurationFormData => {
    if (isApplePlatform) {
      // iOS/iPadOS: send XML as a string. "" clears it.
      return {
        configuration: formData === IOS_CONFIG_SCAFFOLD ? "" : formData,
      };
    }
    // Android: send parsed JSON object (cast to string to match interface;
    // runtime value is an object that gets serialized by sendRequest)
    if (formData === "") {
      return { configuration: ({} as unknown) as string };
    }
    return {
      configuration: (JSON.parse(formData) as unknown) as string,
    };
  };

  const onEditConfiguration = async (
    evt: React.MouseEvent<HTMLFormElement>
  ) => {
    evt.preventDefault();

    // Also drops a previous server error before the next request.
    const error = validateForm(formData);
    setFormError(error);
    if (error) {
      return;
    }

    setIsUpdatingConfiguration(true);

    try {
      if (isInHouseApp) {
        // In-house .ipa: multipart PATCH via editSoftwarePackage
        await softwareAPI.editSoftwarePackage({
          data: buildSubmitPayload(),
          softwareId,
          packageId: softwareInstaller.id,
          teamId,
        });
      } else {
        // VPP / Android: JSON PATCH via editAppStoreApp
        await softwareAPI.editAppStoreApp(
          softwareId,
          teamId,
          softwareInstaller.id,
          buildSubmitPayload()
        );
      }

      notify.success(
        <>
          <strong>
            {getDisplayedSoftwareName(
              softwareInstaller.name,
              softwareInstaller.display_name
            )}
          </strong>{" "}
          configuration updated.
        </>
      );

      refetchSoftwareTitle();
      onExit();
    } catch (e) {
      if (
        !routeConfigurationError(
          e,
          "Couldn't update configuration.",
          isApplePlatform,
          setFormError
        )
      ) {
        notify.error(getErrorMessage(e, isApplePlatform), { response: e });
      }
    }
    setIsUpdatingConfiguration(false);
  };

  // 3s pause after the last keystroke surfaces the error without flashing
  // mid-edit. Submit still validates immediately.
  const debounceValidate = useDebouncedCallback((value: string) => {
    setFormError(validateForm(value));
  }, 3000);

  const onInputChange = (value: string) => {
    setFormData(value);
    if (formError) {
      setFormError(null);
    }
    debounceValidate(value);
  };

  const onInputBlur = () => {
    // Beat the pending debounce so tabbing away surfaces the error immediately.
    debounceValidate.cancel();
    setFormError(validateForm(formData));
  };

  const editorMode = isApplePlatform ? "xml" : "json";

  const renderHelpText = () => {
    if (isApplePlatform) {
      return (
        <div className={`${baseClass}__help-text`}>
          Customize end user experience, enable VPN, or keep the app after
          unenrollment.{" "}
          <CustomLink
            newTab
            text="Learn more"
            url={IOS_CONFIG_LEARN_MORE_URL}
          />
        </div>
      );
    }
    return (
      <div className={`${baseClass}__help-text`}>
        Customize end user experience, grant permissions, or enable auto
        updates. Changes update the app on all hosts in scope.{" "}
        <CustomLink
          newTab
          text="Learn more"
          url={`${LEARN_MORE_ABOUT_BASE_LINK}/android-software-managed-configuration`}
        />
      </div>
    );
  };

  const renderDescription = () => {
    if (!isApplePlatform) {
      return null;
    }
    return (
      <p className={`${baseClass}__description`}>
        Configuration edits, including variable changes, are only applied during
        future installs and updates. Learn more about{" "}
        <CustomLink
          newTab
          text="variables"
          url={`${LEARN_MORE_ABOUT_BASE_LINK}/fleet-variables`}
        />
      </p>
    );
  };

  const renderForm = () => (
    <Editor
      mode={editorMode}
      value={formData}
      helpText={renderHelpText()}
      onChange={onInputChange}
      onBlur={onInputBlur}
      onLoad={placeCursorInIosConfigScaffold}
      readOnly={isUpdatingConfiguration}
      disabled={gitOpsModeEnabled}
      error={formError}
      label="Configuration"
    />
  );

  const renderInstallerDetails = () => {
    if (isApplePlatform) {
      const version = isInHouseApp
        ? softwareInstaller.version
        : (softwareInstaller as IAppStoreApp).latest_version;
      return (
        <InstallerDetailsWidget
          softwareName={getDisplayedSoftwareName(
            softwareInstaller.name,
            softwareInstaller.display_name
          )}
          installerType={isInHouseApp ? "package" : "app-store"}
          version={version}
          isFma={false}
          isScriptPackage={false}
        />
      );
    }
    const appStoreApp = softwareInstaller as IAppStoreApp;
    return (
      <InstallerDetailsWidget
        softwareName={getDisplayedSoftwareName(
          appStoreApp.name,
          appStoreApp.display_name
        )}
        androidPlayStoreId={appStoreApp.app_store_id}
        customDetails={getPlatformLabel(appStoreApp.platform)}
        installerType="app-store"
        isFma={false}
        isScriptPackage={false}
      />
    );
  };

  const renderSaveButton = () => (
    <GitOpsModeTooltipWrapper
      position="top"
      tipOffset={8}
      entityType="software"
      renderChildren={(gitOpsDisabled) => (
        <Button
          type="submit"
          onClick={onEditConfiguration}
          isLoading={isUpdatingConfiguration}
          disabled={isUpdatingConfiguration || !!gitOpsDisabled}
        >
          Save
        </Button>
      )}
    />
  );

  const renderFooter = () => {
    if (isApplePlatform) {
      return (
        <ModalFooter
          primaryButtons={
            <>
              <Button onClick={onExit} variant="secondary">
                Cancel
              </Button>
              {renderSaveButton()}
            </>
          }
        />
      );
    }
    return <ModalFooter primaryButtons={renderSaveButton()} />;
  };

  return (
    <Modal
      className={baseClass}
      title="Edit configuration"
      onExit={onExit}
      width="large"
    >
      {renderInstallerDetails()}
      {renderDescription()}
      {renderForm()}
      {renderFooter()}
    </Modal>
  );
};

export default EditConfigurationModal;
