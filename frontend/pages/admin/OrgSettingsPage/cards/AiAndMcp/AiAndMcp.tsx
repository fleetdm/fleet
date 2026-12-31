import React, { useContext } from "react";
import { useQueryClient } from "react-query";

import Button from "components/buttons/Button";
import CustomLink from "components/CustomLink";
import Checkbox from "components/forms/fields/Checkbox";
import DropdownWrapper from "components/forms/fields/DropdownWrapper";
import InputField from "components/forms/fields/InputField";
import Radio from "components/forms/fields/Radio";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import { notify } from "components/ToastNotification";
import TooltipWrapper from "components/TooltipWrapper";
import { AppContext } from "context/app";
import useFormValidation, { IFormErrors } from "hooks/useFormValidation";
import { AIProviderName, IConfig } from "interfaces/config";
import { getErrorReason } from "interfaces/errors";
import SettingsSection from "pages/admin/components/SettingsSection";
import configAPI from "services/entities/config";

import { DeepPartial, IAppConfigFormProps } from "../constants";

import { getSaveErrorMessage } from "./helpers";

const baseClass = "ai-and-mcp";

type CustomProvider = Exclude<AIProviderName, "">;

interface IAiAndMcpFormData {
  disableAIFeatures: boolean;
  disableMCP: boolean;
  useCustomAI: boolean;
  provider: CustomProvider;
  baseUrl: string;
  apiKey: string;
  lowModel: string;
  highModel: string;
}

const PROVIDER_OPTIONS = [
  { label: "Anthropic", value: "anthropic" },
  { label: "OpenAI", value: "openai" },
];

const MODEL_PLACEHOLDERS: Record<
  CustomProvider,
  { low: string; high: string }
> = {
  anthropic: { low: "claude-haiku-5-5", high: "claude-sonnet-5-5" },
  openai: { low: "gpt-6-luna", high: "gpt-6.2-sol" },
};

// Centers the Generative AI tooltip above the radio button, not the whole option row.
const RADIO_BUTTON_SELECTOR = ".radio__control-button";

const validate = (data: IAiAndMcpFormData): IFormErrors => {
  const errors: IFormErrors = {};
  if (data.disableAIFeatures || !data.useCustomAI) {
    return errors;
  }
  if (!data.apiKey) {
    errors.apiKey = "Enter API key";
  }
  if (!data.lowModel) {
    errors.lowModel = "Enter a model ID for Low";
  }
  if (!data.highModel) {
    errors.highModel = "Enter a model ID for High";
  }
  return errors;
};

const formDataFromConfig = (appConfig: IConfig): IAiAndMcpFormData => {
  const aiProvider = appConfig.ai_provider;
  return {
    disableAIFeatures: appConfig.server_settings.ai_features_disabled || false,
    disableMCP: appConfig.server_settings.mcp_disabled || false,
    useCustomAI: !!aiProvider?.provider,
    provider: aiProvider?.provider || "anthropic",
    baseUrl: aiProvider?.base_url || "",
    apiKey: aiProvider?.api_key || "",
    lowModel: aiProvider?.low_model || "",
    highModel: aiProvider?.high_model || "",
  };
};

const AiAndMcp = ({
  appConfig,
  isPremiumTier,
}: IAppConfigFormProps): JSX.Element => {
  const queryClient = useQueryClient();
  const { setConfig } = useContext(AppContext);

  const {
    formData,
    setField,
    setFieldError,
    clearFieldError,
    commitFields,
    getTextFieldProps,
    handleSubmit: onSubmit,
    reset,
    isSubmitting,
  } = useFormValidation<IAiAndMcpFormData>({
    initialFormData: formDataFromConfig(appConfig),
    validate,
    skipTrim: ["apiKey"],
  });

  // One request for the whole page: a provider check that fails saves nothing, the checkboxes included.
  const onValidSubmit = async (data: IAiAndMcpFormData) => {
    const updates: DeepPartial<IConfig> = {
      server_settings: {
        ai_features_disabled: data.disableAIFeatures,
        mcp_disabled: data.disableMCP,
      },
    };
    // AI models can't be edited while Generative AI is off, so they're left as saved.
    if (!data.disableAIFeatures) {
      updates.ai_provider = data.useCustomAI
        ? {
            provider: data.provider,
            base_url: data.baseUrl,
            api_key: data.apiKey,
            low_model: data.lowModel,
            high_model: data.highModel,
          }
        : { provider: "", api_key: "", low_model: "", high_model: "" };
    }

    try {
      const updatedConfig = await configAPI.update(updates);
      notify.success("Successfully updated AI model settings.");
      reset(formDataFromConfig(updatedConfig));
      // Set from the response, not a refetch: another server instance's
      // cache can still hold the old config.
      queryClient.setQueryData(["config"], updatedConfig);
      setConfig(updatedConfig);
    } catch (response) {
      const urlError = getErrorReason(response, {
        nameEquals: "ai_provider.base_url",
      });
      if (urlError) {
        setFieldError("baseUrl", urlError, { fromServer: true });
      }
      notify.error(getSaveErrorMessage(response, data), { response });
    }
  };

  const aiModelsDisabled = formData.disableAIFeatures;
  const placeholders = formData.baseUrl
    ? {
        low: "Bedrock model or inference profile ID",
        high: "Bedrock model or inference profile ID",
      }
    : MODEL_PLACEHOLDERS[formData.provider];

  const renderAiModelOption = (
    useCustomAI: boolean,
    disableChildren?: boolean
  ) => (
    <TooltipWrapper
      tipContent={
        <>
          To customize AI models, <br />
          enable <b>Generative AI</b>.
        </>
      }
      disableTooltip={!aiModelsDisabled || disableChildren}
      underline={false}
      position="top"
      showArrow
      anchorChildSelector={RADIO_BUTTON_SELECTOR}
    >
      <Radio
        id={useCustomAI ? "ai-models-custom" : "ai-models-native"}
        name="aiModels"
        value={useCustomAI ? "custom" : "native"}
        label={useCustomAI ? "Custom" : "Fleet's native AI"}
        checked={formData.useCustomAI === useCustomAI}
        disabled={aiModelsDisabled || disableChildren || isSubmitting}
        onChange={() => commitFields({ useCustomAI })}
        helpText={
          useCustomAI ? undefined : (
            <>
              By default, Fleet uses Anthropic&apos;s models.{" "}
              <CustomLink
                url="https://fleetdm.com/learn-more-about/build-configuration-profiles-with-ai"
                text="Learn more"
                newTab
              />
            </>
          )
        }
      />
    </TooltipWrapper>
  );

  // Each field gets its own GitOps tooltip, so the tooltip shows beside the hovered field.
  const renderGitOpsField = (
    renderField: (disabled: boolean) => React.ReactNode
  ) => (
    <GitOpsModeTooltipWrapper
      position="left"
      isInputField
      renderChildren={(disableChildren) =>
        renderField(!!(aiModelsDisabled || disableChildren || isSubmitting))
      }
    />
  );

  const renderCustomFields = () => (
    <div className={`${baseClass}__custom`}>
      {renderGitOpsField((disabled) => (
        <DropdownWrapper
          label="Provider"
          name="provider"
          options={PROVIDER_OPTIONS}
          value={formData.provider}
          isSearchable={false}
          isDisabled={disabled}
          // A key or model for one provider doesn't work with the other, so
          // switching clears them.
          onChange={(option) => {
            if (option && option.value !== formData.provider) {
              clearFieldError("baseUrl");
              commitFields({
                provider: option.value as CustomProvider,
                baseUrl: "",
                apiKey: "",
                lowModel: "",
                highModel: "",
              });
            }
          }}
        />
      ))}
      {renderGitOpsField((disabled) => (
        <InputField
          label="Bedrock base URL (optional)"
          {...getTextFieldProps("baseUrl")}
          onChange={(value: string) => {
            setField("baseUrl", value);
            setField("apiKey", "");
          }}
          placeholder="https://bedrock-runtime.us-east-1.amazonaws.com"
          disabled={disabled}
          helpText="Enter a regional Amazon Bedrock Runtime or Mantle URL. Leave blank to use the provider directly. Changing the URL clears the API key."
        />
      ))}
      {renderGitOpsField((disabled) => (
        <InputField
          label="API key"
          type="password"
          {...getTextFieldProps("apiKey")}
          blockAutoComplete
          disabled={disabled}
          helpText={
            formData.baseUrl ? (
              "Enter a Bedrock API key with model lookup and inference permissions."
            ) : (
              <>
                Enter an API key from your provider.{" "}
                <CustomLink
                  url="https://fleetdm.com/learn-more-about/ai-provider-api-key"
                  text="Learn how"
                  newTab
                />
              </>
            )
          }
        />
      ))}
      <div className={`${baseClass}__models`}>
        <p className={`${baseClass}__models-title`}>Models</p>
        <p className={`${baseClass}__models-description`}>
          Specify a model for each task level.{" "}
          <CustomLink
            url="https://fleetdm.com/learn-more-about/ai-provider-models"
            text="Learn more"
            newTab
          />
        </p>
        {renderGitOpsField((disabled) => (
          <InputField
            label="Low"
            {...getTextFieldProps("lowModel")}
            placeholder={placeholders.low}
            disabled={disabled}
            helpText="Used for configuration profile description and name. Also, used for policy autofill."
          />
        ))}
        {renderGitOpsField((disabled) => (
          <InputField
            label="High"
            {...getTextFieldProps("highModel")}
            placeholder={placeholders.high}
            disabled={disabled}
            helpText="Used for Windows and macOS profile generation."
          />
        ))}
      </div>
    </div>
  );

  return (
    <form
      className={baseClass}
      onSubmit={onSubmit(onValidSubmit)}
      autoComplete="off"
    >
      <SettingsSection title="AI and MCP">
        {isPremiumTier && (
          <GitOpsModeTooltipWrapper
            position="left"
            renderChildren={(disableChildren) => (
              <Checkbox
                disabled={disableChildren || isSubmitting}
                onChange={() =>
                  commitFields({ disableMCP: !formData.disableMCP })
                }
                name="disableMCP"
                value={!formData.disableMCP}
                labelTooltipContent={
                  !disableChildren && (
                    <>
                      When disabled, AI harnesses (e.g. Claude) can&apos;t
                      connect to Fleet&apos;s MCP server.
                      <br />
                      <i>
                        (Default: <strong>On</strong>)
                      </i>
                    </>
                  )
                }
                helpText={
                  <>
                    Connect Fleet&apos;s MCP server to your AI harness (Claude,
                    Codex, Copilot, etc.) so that you can ask questions about
                    your fleet.{" "}
                    <CustomLink
                      url="https://fleetdm.com/guides/fleet-mcp"
                      text="Learn more"
                      newTab
                    />
                  </>
                }
              >
                MCP server
              </Checkbox>
            )}
          />
        )}
        <GitOpsModeTooltipWrapper
          position="left"
          renderChildren={(disableChildren) => (
            <Checkbox
              disabled={disableChildren || isSubmitting}
              onChange={() =>
                commitFields({ disableAIFeatures: !formData.disableAIFeatures })
              }
              name="disableAIFeatures"
              value={!formData.disableAIFeatures}
              labelTooltipContent={
                !disableChildren && (
                  <>
                    When disabled, removes AI features that generate policy
                    descriptions, policy resolutions, and configuration
                    profiles.
                    <br />
                    <i>
                      (Default: <strong>On</strong>)
                    </i>
                  </>
                )
              }
              helpText="Only policy queries (SQL) and profile prompts are sent to the LLM. Fleet doesn't use this data to train models."
            >
              Generative AI
            </Checkbox>
          )}
        />
      </SettingsSection>
      <SettingsSection title="AI models">
        <div className={`${baseClass}__ai-models`}>
          <GitOpsModeTooltipWrapper
            position="left"
            renderChildren={(disableChildren) => (
              <div className={`${baseClass}__ai-model-options`}>
                {renderAiModelOption(false, disableChildren)}
                {renderAiModelOption(true, disableChildren)}
              </div>
            )}
          />
          {formData.useCustomAI && renderCustomFields()}
        </div>
      </SettingsSection>
      <GitOpsModeTooltipWrapper
        renderChildren={(disableChildren) => (
          <Button
            type="submit"
            disabled={disableChildren || isSubmitting}
            className="button-wrap"
            isLoading={isSubmitting}
          >
            Save
          </Button>
        )}
      />
    </form>
  );
};

export default AiAndMcp;
