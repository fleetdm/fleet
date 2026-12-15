import React from "react";

import Button from "components/buttons/Button";
import CustomLink from "components/CustomLink";
import Checkbox from "components/forms/fields/Checkbox";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import useFormValidation from "hooks/useFormValidation";
import SettingsSection from "pages/admin/components/SettingsSection";

import { IAppConfigFormProps } from "../constants";

interface IAiAndMcpFormData {
  disableAIFeatures: boolean;
  disableMCP: boolean;
}

const AiAndMcp = ({
  appConfig,
  handleSubmit,
  isPremiumTier,
  isUpdatingSettings,
}: IAppConfigFormProps): JSX.Element => {
  const {
    formData,
    commitFields,
    handleSubmit: onSubmit,
    isSubmitting,
  } = useFormValidation<IAiAndMcpFormData>({
    initialFormData: {
      disableAIFeatures:
        appConfig.server_settings.ai_features_disabled || false,
      disableMCP: appConfig.server_settings.mcp_disabled || false,
    },
    validate: () => ({}),
    isSubmitting: isUpdatingSettings,
  });

  const onValidSubmit = (data: IAiAndMcpFormData) =>
    handleSubmit({
      server_settings: {
        ai_features_disabled: data.disableAIFeatures,
        mcp_disabled: data.disableMCP,
      },
    });

  return (
    <SettingsSection title="AI and MCP">
      <form onSubmit={onSubmit(onValidSubmit)} autoComplete="off">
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
    </SettingsSection>
  );
};

export default AiAndMcp;
