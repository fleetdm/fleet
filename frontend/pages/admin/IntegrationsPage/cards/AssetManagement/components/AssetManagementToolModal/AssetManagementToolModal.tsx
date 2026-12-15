import { noop } from "lodash";
import React, { useEffect, useRef } from "react";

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

const validate = (
  data: IAssetManagementToolFormData,
  savedUrl?: string
): IFormErrors => {
  const errors: IFormErrors = {};

  if (!data.url) {
    errors.url = "Enter a URL";
  } else if (!isValidURL({ url: data.url, protocols: ["https"] })) {
    errors.url = "Enter a valid HTTPS URL";
  }

  if (!data.apiKey) {
    errors.apiKey = "Enter an API key";
  } else if (
    savedUrl !== undefined &&
    data.apiKey === UNCHANGED_PASSWORD_API_RESPONSE &&
    withoutTrailingSlashes(data.url) !== withoutTrailingSlashes(savedUrl)
  ) {
    // The server won't send the stored key to a different URL.
    errors.apiKey = "Enter the API key again to change the URL";
  }

  return errors;
};

interface IAssetManagementToolModalProps {
  serviceNow?: IServiceNowIntegration | null;
  onCancel: () => void;
  onSuccess: (updatedConfig: IConfig) => void;
}

const AssetManagementToolModal = ({
  serviceNow,
  onCancel,
  onSuccess,
}: IAssetManagementToolModalProps) => {
  const isEditing = !!serviceNow;

  // Cancel doesn't abort the request, so a late result must not toast.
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
    initialFormData: {
      url: serviceNow?.url ?? "",
      // The masked key from the API. Sent back unchanged, it keeps the stored key.
      apiKey: serviceNow?.api_key ?? "",
    },
    validate: (data) => validate(data, serviceNow?.url),
    skipTrim: ["apiKey"],
  });

  const onValidSubmit = async (data: IAssetManagementToolFormData) => {
    try {
      const updatedConfig: IConfig = await configAPI.update({
        integrations: {
          servicenow: { url: data.url, api_key: data.apiKey },
        },
      });
      if (isMountedRef.current) {
        notify.success(
          isEditing
            ? "Successfully edited ServiceNow."
            : "Successfully added ServiceNow."
        );
      }
      onSuccess(updatedConfig);
    } catch (e) {
      if (isMountedRef.current) {
        const fallback = isEditing
          ? "Could not edit ServiceNow. Please try again."
          : "Could not add ServiceNow. Please try again.";
        // The server's reason says what ServiceNow rejected (URL, key, or
        // discovery source), which the fallback can't.
        notify.error(getErrorReason(e) || fallback, { response: e });
      }
    }
  };

  return (
    <Modal
      title={
        isEditing ? "Edit asset management tool" : "Add asset management tool"
      }
      onExit={onCancel}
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
          {...getTextFieldProps("apiKey")}
          type="password"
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
          <Button onClick={onCancel} variant="secondary">
            Cancel
          </Button>
        </div>
      </form>
    </Modal>
  );
};

export default AssetManagementToolModal;
