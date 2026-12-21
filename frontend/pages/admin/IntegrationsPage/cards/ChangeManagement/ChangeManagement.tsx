import React, { useContext, useState } from "react";
import { useQuery } from "react-query";

import Button from "components/buttons/Button";
import CustomLink from "components/CustomLink";
import DataError from "components/DataError";
import Checkbox from "components/forms/fields/Checkbox";
import InputField from "components/forms/fields/InputField";
import { isValidURL } from "components/forms/validators";
import PageDescription from "components/PageDescription";
import PremiumFeatureMessage from "components/PremiumFeatureMessage";
import SectionHeader from "components/SectionHeader";
import Spinner from "components/Spinner";
import { notify } from "components/ToastNotification";
import TooltipWrapper from "components/TooltipWrapper";
import { AppContext } from "context/app";
import { IConfig } from "interfaces/config";
import { getErrorReason } from "interfaces/errors";
import { IInputFieldParseTarget } from "interfaces/form_field";
import SettingsSection from "pages/admin/components/SettingsSection";
import configAPI from "services/entities/config";
import { LEARN_MORE_ABOUT_BASE_LINK } from "utilities/constants";

const baseClass = "change-management";

interface IChangeManagementFormData {
  gitOpsModeEnabled: boolean;
  repoURL: string;
  exceptLabels: boolean;
  exceptSoftware: boolean;
  exceptSecrets: boolean;
}

interface IChangeManagementFormErrors {
  repository_url?: string | null;
}

const validate = (formData: IChangeManagementFormData) => {
  const errs: IChangeManagementFormErrors = {};
  const { gitOpsModeEnabled, repoURL } = formData;
  if (gitOpsModeEnabled) {
    if (!repoURL) {
      errs.repository_url =
        "Git repository URL is required when GitOps mode is enabled";
    } else if (!isValidURL({ url: repoURL, protocols: ["http", "https"] })) {
      errs.repository_url =
        "Git repository URL must include protocol (e.g. https://)";
    }
  }
  return errs;
};

interface IChangeManagementProps {
  appConfig: IConfig;
}

const ChangeManagement = ({ appConfig }: IChangeManagementProps) => {
  const { setConfig } = useContext(AppContext);

  const [formData, setFormData] = useState<IChangeManagementFormData>(() => {
    // Start from the config the page already loaded so remounting this card
    // (e.g. when switching tabs) doesn't flash the dummy defaults while the
    // fresh config response is in flight.
    const { gitops } = appConfig;
    return {
      gitOpsModeEnabled: gitops?.gitops_mode_enabled ?? false,
      repoURL: gitops?.repository_url ?? "",
      exceptLabels: gitops?.exceptions?.labels ?? false,
      exceptSoftware: gitops?.exceptions?.software ?? false,
      exceptSecrets: gitops?.exceptions?.secrets ?? true,
    };
  });
  const [formErrors, setFormErrors] = useState<IChangeManagementFormErrors>({});
  const [isUpdating, setIsUpdating] = useState(false);

  const { isLoading: isLoadingConfig, error: isLoadingConfigError } = useQuery<
    IConfig,
    Error,
    IConfig
  >(["integrations"], () => configAPI.loadAll(), {
    refetchOnWindowFocus: false,
    onSuccess: (data) => {
      const {
        gitops: {
          gitops_mode_enabled: gitOpsModeEnabled,
          repository_url: repoURL,
          exceptions,
        },
      } = data;
      setFormData({
        gitOpsModeEnabled,
        repoURL,
        exceptLabels: exceptions.labels,
        exceptSoftware: exceptions.software,
        exceptSecrets: exceptions.secrets,
      });
      setConfig(data);
    },
  });

  const { isPremiumTier } = useContext(AppContext);

  if (!isPremiumTier)
    return (
      <SettingsSection title="Change management">
        <PremiumFeatureMessage />
      </SettingsSection>
    );

  const {
    gitOpsModeEnabled,
    repoURL,
    exceptLabels,
    exceptSoftware,
    exceptSecrets,
  } = formData;

  if (isLoadingConfig) {
    return <Spinner />;
  }
  if (isLoadingConfigError) {
    return <DataError />;
  }

  const handleSubmit = async (evt: React.FormEvent<HTMLFormElement>) => {
    evt.preventDefault();

    const errs = validate(formData);
    if (Object.keys(errs).length > 0) {
      setFormErrors(errs);
      return;
    }
    setIsUpdating(true);
    try {
      const updatedConfig = await configAPI.update({
        gitops: {
          gitops_mode_enabled: formData.gitOpsModeEnabled,
          repository_url: formData.repoURL,
          exceptions: {
            labels: formData.exceptLabels,
            software: formData.exceptSoftware,
            secrets: formData.exceptSecrets,
          },
        },
      });

      setFormData({
        gitOpsModeEnabled: updatedConfig.gitops.gitops_mode_enabled,
        repoURL: updatedConfig.gitops.repository_url,
        exceptLabels: updatedConfig.gitops.exceptions.labels,
        exceptSoftware: updatedConfig.gitops.exceptions.software,
        exceptSecrets: updatedConfig.gitops.exceptions.secrets,
      });

      setConfig(updatedConfig);

      notify.success("Successfully updated settings");
    } catch (e) {
      const message = getErrorReason(e);
      notify.error(message || "Failed to update settings", { response: e });
    } finally {
      setIsUpdating(false);
    }
  };

  const onInputChange = ({ name, value }: IInputFieldParseTarget) => {
    const newFormData = { ...formData, [name]: value };
    setFormData(newFormData);
    const newErrs = validate(newFormData);
    // only set errors that are updates of existing errors
    // new errors are only set onBlur or submit
    const errsToSet: Record<string, string> = {};
    Object.keys(formErrors).forEach((k) => {
      // @ts-ignore
      if (newErrs[k]) {
        // @ts-ignore
        errsToSet[k] = newErrs[k];
      }
    });
    setFormErrors(errsToSet);
  };

  const onInputBlur = () => {
    setFormErrors(validate(formData));
  };

  return (
    <div className={baseClass}>
      <SectionHeader title="Change management" />
      <PageDescription
        content={
          <>
            When using a git repository to manage Fleet, you can optionally put
            the UI in GitOps mode. This prevents you from making changes in the
            UI that would be overridden by GitOps workflows.{" "}
            <CustomLink
              newTab
              url={`${LEARN_MORE_ABOUT_BASE_LINK}/gitops`}
              text="Learn more about GitOps"
            />
          </>
        }
        variant="right-panel"
      />
      <form onSubmit={handleSubmit}>
        <Checkbox
          onChange={onInputChange}
          name="gitOpsModeEnabled"
          value={gitOpsModeEnabled}
          parseTarget
        >
          <TooltipWrapper tipContent="GitOps mode is a UI-only setting. API permissions are restricted based on user role.">
            Enable GitOps mode
          </TooltipWrapper>
        </Checkbox>
        {/* Git repository URL */}
        <InputField
          label="Git repository URL"
          onChange={onInputChange}
          name="repoURL"
          value={repoURL}
          parseTarget
          onBlur={onInputBlur}
          error={formErrors.repository_url}
          helpText="When GitOps mode is enabled, you will be directed here to make changes."
          disabled={!gitOpsModeEnabled}
        />
        <div className={`form-field`}>
          <div className="form-field__label">
            <TooltipWrapper tipContent="Opt-in to managing outside of git. Running GitOps won’t override changes made in the UI or API.">
              Exceptions
            </TooltipWrapper>
          </div>
          <div className="form-field">
            <Checkbox
              onChange={onInputChange}
              name="exceptLabels"
              value={exceptLabels}
              parseTarget
            >
              Labels
            </Checkbox>
            <Checkbox
              onChange={onInputChange}
              name="exceptSoftware"
              value={exceptSoftware}
              parseTarget
            >
              Software
            </Checkbox>
            <Checkbox
              onChange={onInputChange}
              name="exceptSecrets"
              value={exceptSecrets}
              parseTarget
            >
              Enroll secrets
            </Checkbox>
          </div>
        </div>

        <div className="button-wrap">
          <Button
            type="submit"
            disabled={!!Object.keys(formErrors).length}
            isLoading={isUpdating}
          >
            Save
          </Button>
        </div>
      </form>
    </div>
  );
};

export default ChangeManagement;
