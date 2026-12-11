import React, { useState, useCallback, useEffect } from "react";
import { useQueryClient } from "react-query";

import Button from "components/buttons/Button";
import Card from "components/Card";
import InputField from "components/forms/fields/InputField";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import PageDescription from "components/PageDescription";
import { notify } from "components/ToastNotification";
import { IConfig } from "interfaces/config";
import { IInputFieldParseTarget } from "interfaces/form_field";
import SettingsSection from "pages/admin/components/SettingsSection";
import configAPI from "services/entities/config";
import { UNCHANGED_PASSWORD_API_RESPONSE } from "utilities/constants";

const API_KEY_JSON_PLACEHOLDER = `{
  "type": "service_account",
  "project_id": "fleet-idp-sync",
  "private_key_id": "<private key id>",
  "private_key": "-----BEGIN PRIVATE KEY----\\n<private key>\\n-----END PRIVATE KEY-----\\n",
  "client_email": "fleet-idp-sync@fleet-idp-sync.iam.gserviceaccount.com",
  "client_id": "<client id>",
  "token_uri": "https://oauth2.googleapis.com/token",
  "universe_domain": "googleapis.com"
}`;

const isObfuscatedApiKey = (apiKeyJson: Record<string, string>): boolean => {
  if (!apiKeyJson || Object.keys(apiKeyJson).length === 0) {
    return false;
  }
  return Object.values(apiKeyJson).every(
    (value) => value === UNCHANGED_PASSWORD_API_RESPONSE
  );
};

interface IGoogleWorkspaceFormErrors {
  domain?: string | null;
  customerId?: string | null;
  impersonatedUserEmail?: string | null;
  apiKeyJson?: string | null;
}

interface IGoogleWorkspaceFormData {
  domain: string;
  customerId: string;
  impersonatedUserEmail: string;
  apiKeyJson: string;
}

type ErrorWithMessage = {
  message: string;
  [key: string]: unknown;
};

const isErrorWithMessage = (error: unknown): error is ErrorWithMessage => {
  return (error as ErrorWithMessage).message !== undefined;
};

// As the server validates it: the leading "C" and the ID, as the Google Admin console shows it.
const GOOGLE_CUSTOMER_ID_REGEX = /^C[0-9A-Za-z]{6,32}$/;

const baseClass = "google-workspace-section";

interface IGoogleWorkspaceSectionProps {
  appConfig: IConfig;
}

const GoogleWorkspaceSection = ({
  appConfig,
}: IGoogleWorkspaceSectionProps): JSX.Element => {
  const queryClient = useQueryClient();

  const [formData, setFormData] = useState<IGoogleWorkspaceFormData>({
    domain: "",
    customerId: "",
    impersonatedUserEmail: "",
    apiKeyJson: "",
  });
  const [isUpdatingSettings, setIsUpdatingSettings] = useState(false);
  const [formErrors, setFormErrors] = useState<IGoogleWorkspaceFormErrors>({});

  // Sync form state from the config prop.
  useEffect(() => {
    const integrations = appConfig?.integrations.google_workspace;
    if (Array.isArray(integrations) && integrations.length > 0) {
      const {
        domain,
        customer_id,
        impersonated_user_email,
        api_key_json,
      } = integrations[0];
      setFormData({
        domain,
        customerId: customer_id ?? "",
        impersonatedUserEmail: impersonated_user_email,
        apiKeyJson: isObfuscatedApiKey(api_key_json)
          ? UNCHANGED_PASSWORD_API_RESPONSE
          : JSON.stringify(api_key_json, null, "\t"),
      });
    }
  }, [appConfig]);

  const gomEnabled = appConfig.gitops.gitops_mode_enabled;
  const { apiKeyJson, domain, customerId, impersonatedUserEmail } = formData;

  // The customer ID's format is checked on blur and submit, not while it's typed.
  const validateForm = (
    curFormData: IGoogleWorkspaceFormData,
    checkCustomerIdFormat = true
  ) => {
    const errors: IGoogleWorkspaceFormErrors = {};
    const trimmedCustomerId = curFormData.customerId.trim();
    if (
      checkCustomerIdFormat &&
      trimmedCustomerId &&
      !GOOGLE_CUSTOMER_ID_REGEX.test(trimmedCustomerId)
    ) {
      errors.customerId = "Enter a valid Google customer ID";
    }
    const anyFilled =
      !!curFormData.domain ||
      !!trimmedCustomerId ||
      !!curFormData.impersonatedUserEmail ||
      !!curFormData.apiKeyJson;

    // All-or-nothing: if any field is set, all are required, except that a customer ID stands in for the primary domain.
    if (anyFilled) {
      if (!curFormData.domain && !trimmedCustomerId) {
        errors.domain = "Enter a primary domain or customer ID";
      }
      if (!curFormData.impersonatedUserEmail) {
        errors.impersonatedUserEmail = "Admin email must be completed";
      }
      if (!curFormData.apiKeyJson) {
        errors.apiKeyJson = "API key JSON must be completed";
      }
    }
    if (
      curFormData.apiKeyJson &&
      curFormData.apiKeyJson !== UNCHANGED_PASSWORD_API_RESPONSE
    ) {
      try {
        JSON.parse(curFormData.apiKeyJson);
      } catch (e: unknown) {
        if (isErrorWithMessage(e)) {
          errors.apiKeyJson = e.message.toString();
        } else {
          throw e;
        }
      }
    }
    return errors;
  };

  const onInputChange = useCallback(
    ({ name, value }: IInputFieldParseTarget) => {
      const newFormData = { ...formData, [name]: value };
      setFormData(newFormData);
      setFormErrors(validateForm(newFormData, name !== "customerId"));
    },
    [formData]
  );

  const onCustomerIdBlur = () => {
    setFormErrors(validateForm(formData));
  };

  const onFormSubmit = async (evt: React.FormEvent<HTMLFormElement>) => {
    evt.preventDefault();

    const errors = validateForm(formData);
    setFormErrors(errors);
    if (Object.keys(errors).length > 0) {
      return;
    }

    setIsUpdatingSettings(true);

    try {
      // Disconnect: all fields cleared -> send empty array.
      const trimmedCustomerId = customerId.trim();
      const isDisconnect =
        !domain && !trimmedCustomerId && !impersonatedUserEmail && !apiKeyJson;

      let googleWorkspace: Record<string, unknown>[] = [];
      if (!isDisconnect) {
        // customer_id is always sent, so clearing the field removes it.
        const entry: Record<string, unknown> = {
          domain,
          customer_id: trimmedCustomerId,
          impersonated_user_email: impersonatedUserEmail,
        };
        // Only send api_key_json when it changed (masked value => preserve existing).
        // JSON.parse is inside the try so a malformed key can't throw uncaught.
        if (apiKeyJson && apiKeyJson !== UNCHANGED_PASSWORD_API_RESPONSE) {
          entry.api_key_json = JSON.parse(apiKeyJson);
        }
        googleWorkspace = [entry];
      }

      await configAPI.update({
        integrations: { google_workspace: googleWorkspace },
      });
      notify.success(
        "Successfully saved Google Workspace integration settings."
      );
      await queryClient.invalidateQueries(["config"]);
      await queryClient.invalidateQueries(["scim_details"]);
    } catch (e) {
      notify.error("Could not save Google Workspace integration settings.", {
        response: e,
      });
    } finally {
      setIsUpdatingSettings(false);
    }
  };

  return (
    <SettingsSection title="Google Workspace" className={baseClass}>
      <PageDescription
        content={
          <>
            Configure these settings to populate IdP host vitals from Google
            Workspace. When Google Workspace is connected, Fleet ignores SCIM
            provisioning from other IdPs (e.g Okta, Entra ID).
          </>
        }
        variant="right-panel"
      />
      <form onSubmit={onFormSubmit} autoComplete="off">
        <Card>
          <InputField
            label="API key JSON"
            onChange={onInputChange}
            name="apiKeyJson"
            value={apiKeyJson}
            parseTarget
            type="textarea"
            placeholder={API_KEY_JSON_PLACEHOLDER}
            inputClassName={`${baseClass}__api-key-json`}
            error={formErrors.apiKeyJson}
            disabled={gomEnabled}
            helpText={
              apiKeyJson === UNCHANGED_PASSWORD_API_RESPONSE
                ? "API key is configured. Replace with a new key to update."
                : "Paste the full contents of the service account JSON key file."
            }
          />
          <InputField
            label="Primary domain"
            onChange={onInputChange}
            name="domain"
            value={domain}
            parseTarget
            placeholder="example.com"
            error={formErrors.domain}
            disabled={gomEnabled}
            helpText="Your Google Workspace primary domain. Optional when a customer ID is set."
          />
          <InputField
            label="Customer ID"
            onChange={onInputChange}
            onBlur={onCustomerIdBlur}
            name="customerId"
            value={customerId}
            parseTarget
            placeholder="C0123abcd"
            error={formErrors.customerId}
            disabled={gomEnabled}
            helpText="Sync every domain in the Workspace: users and groups in all its domains, not just the primary domain. Find it in the Google Admin console under Account > Account settings."
          />
          <InputField
            label="Admin email to impersonate"
            onChange={onInputChange}
            name="impersonatedUserEmail"
            value={impersonatedUserEmail}
            parseTarget
            placeholder="admin@example.com"
            error={formErrors.impersonatedUserEmail}
            disabled={gomEnabled}
            helpText="A Google Workspace admin the service account impersonates via domain-wide delegation."
          />
          <div className="button-wrap">
            <GitOpsModeTooltipWrapper
              tipOffset={8}
              renderChildren={(disableChildren) => (
                <Button
                  type="submit"
                  disabled={
                    Object.keys(formErrors).length > 0 || disableChildren
                  }
                  className="save-loading"
                  isLoading={isUpdatingSettings}
                >
                  Save
                </Button>
              )}
            />
          </div>
        </Card>
      </form>
    </SettingsSection>
  );
};

export default GoogleWorkspaceSection;
