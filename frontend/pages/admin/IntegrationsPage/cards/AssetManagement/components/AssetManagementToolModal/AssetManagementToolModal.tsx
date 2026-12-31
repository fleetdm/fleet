import { noop } from "lodash";
import React, { useEffect, useRef, useState } from "react";

import Button from "components/buttons/Button";
import DropdownWrapper from "components/forms/fields/DropdownWrapper";
import InputField from "components/forms/fields/InputField";
import { isValidURL } from "components/forms/validators";
import Modal from "components/Modal";
import { notify } from "components/ToastNotification";
import useFormValidation, { IFormErrors } from "hooks/useFormValidation";
import { IConfig } from "interfaces/config";
import { getErrorReason } from "interfaces/errors";
import { IServiceNowIntegration } from "interfaces/integration";
import configAPI from "services/entities/config";
import { UNCHANGED_PASSWORD_API_RESPONSE } from "utilities/constants";

const baseClass = "asset-management-tool-modal";

const SERVICENOW = "servicenow";
const TOOL_OPTIONS = [{ label: "ServiceNow", value: SERVICENOW }];

interface IAssetManagementToolFormData {
  url: string;
  apiKey: string;
}

const withoutTrailingSlashes = (url: string) => url.trim().replace(/\/+$/, "");

// The form holds only a key the admin typed. In the edit modal an empty key
// keeps the stored one, which the server does for the mask.
const keyToSend = (apiKey: string, isEditing: boolean) =>
  apiKey === "" && isEditing ? UNCHANGED_PASSWORD_API_RESPONSE : apiKey;

const validate = (
  data: IAssetManagementToolFormData,
  savedUrl?: string
): IFormErrors => {
  const errors: IFormErrors = {};
  const apiKey = keyToSend(data.apiKey, savedUrl !== undefined);

  if (!data.url) {
    errors.url = "Enter a URL";
  } else if (!isValidURL({ url: data.url, protocols: ["https"] })) {
    errors.url = "Enter a valid HTTPS URL";
  }

  if (!apiKey) {
    errors.apiKey = "Enter an API key";
  } else if (
    savedUrl !== undefined &&
    apiKey === UNCHANGED_PASSWORD_API_RESPONSE &&
    withoutTrailingSlashes(data.url) !== withoutTrailingSlashes(savedUrl)
  ) {
    errors.apiKey = "Enter the API key again to change the URL";
  }

  return errors;
};

interface IAssetManagementToolModalProps {
  serviceNow?: IServiceNowIntegration | null;
  onExit: () => void;
  onSaved: (updatedConfig: IConfig) => void;
}

const AssetManagementToolModal = ({
  serviceNow,
  onExit,
  onSaved,
}: IAssetManagementToolModalProps) => {
  const isEditing = !!serviceNow;

  // Cancel doesn't abort the request, so a late result must not toast or
  // close a modal that was opened since.
  const isMountedRef = useRef(true);
  useEffect(() => {
    isMountedRef.current = true;
    return () => {
      isMountedRef.current = false;
    };
  }, []);

  const {
    getTextFieldProps,
    handleSubmit,
    isSubmitting,
  } = useFormValidation<IAssetManagementToolFormData>({
    initialFormData: { url: serviceNow?.url ?? "", apiKey: "" },
    validate: (data) => validate(data, serviceNow?.url),
  });

  // The mask stands in for the stored key only while the field is empty and
  // unfocused, so typing never adds to it.
  const [isApiKeyFocused, setIsApiKeyFocused] = useState(false);
  const apiKeyFieldProps = getTextFieldProps("apiKey");
  const showsStoredKeyMask =
    isEditing && !isApiKeyFocused && apiKeyFieldProps.value === "";

  const onValidSubmit = async (data: IAssetManagementToolFormData) => {
    try {
      const updatedConfig: IConfig = await configAPI.update({
        integrations: {
          servicenow: {
            url: data.url,
            api_key: keyToSend(data.apiKey, isEditing),
          },
        },
      });
      if (isMountedRef.current) {
        notify.success(
          isEditing
            ? "Successfully edited ServiceNow."
            : "Successfully added ServiceNow."
        );
        onExit();
      }
      onSaved(updatedConfig);
    } catch (e) {
      if (isMountedRef.current) {
        const fallback = isEditing
          ? "Could not edit ServiceNow. Please try again."
          : "Could not add ServiceNow. Please try again.";
        notify.error(getErrorReason(e) || fallback, { response: e });
      }
    }
  };

  return (
    <Modal
      title={
        isEditing ? "Edit asset management tool" : "Add asset management tool"
      }
      onExit={onExit}
      className={baseClass}
    >
      <form onSubmit={handleSubmit(onValidSubmit)} autoComplete="off">
        <DropdownWrapper
          name="tool"
          label="Tool"
          ariaLabel="Tool"
          value={SERVICENOW}
          options={TOOL_OPTIONS}
          // ServiceNow is the only tool, so there's nothing to switch to.
          onChange={noop}
          isDisabled={isSubmitting}
        />
        <InputField
          autofocus
          {...getTextFieldProps("url")}
          label="URL"
          placeholder="https://example.service-now.com"
          disabled={isSubmitting}
        />
        <InputField
          {...apiKeyFieldProps}
          value={
            showsStoredKeyMask
              ? UNCHANGED_PASSWORD_API_RESPONSE
              : apiKeyFieldProps.value
          }
          type="password"
          onFocus={() => {
            setIsApiKeyFocused(true);
            apiKeyFieldProps.onFocus();
          }}
          onBlur={() => {
            setIsApiKeyFocused(false);
            apiKeyFieldProps.onBlur();
          }}
          blockAutoComplete
          label="API key"
          disabled={isSubmitting}
        />
        <div className="modal-cta-wrap">
          <Button
            type="submit"
            disabled={isSubmitting}
            isLoading={isSubmitting}
          >
            {isEditing ? "Save" : "Add"}
          </Button>
          <Button onClick={onExit} variant="secondary">
            Cancel
          </Button>
        </div>
      </form>
    </Modal>
  );
};

export default AssetManagementToolModal;
