import React, { useState } from "react";

import Button from "components/buttons/Button";
import CustomLink from "components/CustomLink";
import Checkbox from "components/forms/fields/Checkbox";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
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
  const [formData, setFormData] = useState<IAiAndMcpFormData>({
    disableAIFeatures: appConfig.server_settings.ai_features_disabled || false,
    disableMCP: appConfig.server_settings.mcp_disabled || false,
  });

  const onFormSubmit = (evt: React.MouseEvent<HTMLFormElement>) => {
    evt.preventDefault();
    handleSubmit({
      server_settings: {
        ai_features_disabled: formData.disableAIFeatures,
        mcp_disabled: formData.disableMCP,
      },
    });
  };

  return (
    <SettingsSection title="AI and MCP">
      <form onSubmit={onFormSubmit} autoComplete="off">
        <GitOpsModeTooltipWrapper
          position="left"
          renderChildren={(disableChildren) => (
            <Checkbox
              disabled={disableChildren}
              onChange={() =>
                setFormData((prev) => ({
                  ...prev,
                  disableAIFeatures: !prev.disableAIFeatures,
                }))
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
        {isPremiumTier && (
          <GitOpsModeTooltipWrapper
            position="left"
            renderChildren={(disableChildren) => (
              <Checkbox
                disabled={disableChildren}
                onChange={() =>
                  setFormData((prev) => ({
                    ...prev,
                    disableMCP: !prev.disableMCP,
                  }))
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
          renderChildren={(disableChildren) => (
            <Button
              type="submit"
              disabled={disableChildren}
              className="button-wrap"
              isLoading={isUpdatingSettings}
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
