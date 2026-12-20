import React from "react";

import CustomLink from "components/CustomLink";
import { IApiError } from "interfaces/errors";

export const AI_PROVIDER_MODELS_LEARN_MORE_URL =
  "https://fleetdm.com/learn-more-about/ai-provider-models";

// Reasons PATCH /config returns for ai_provider. They match the server's text, which the toasts translate.
const REASON_MODEL_NOT_FOUND = "Model not found. Check the model ID.";
const REASON_NOT_TEXT_MODEL =
  "Not a text model. Choose a supported text model.";
const REASON_INVALID_KEY = "The API key isn't valid.";
const REASON_NO_ACCESS = "The API key doesn't have access or is restricted.";
const REASON_RATE_LIMITED = "The provider is rate limiting requests.";
const REASON_UNREACHABLE = "Couldn't connect to the provider.";
const REASON_UNREADABLE = "The provider returned an unexpected response.";

const PREFIX = "Couldn't update AI model settings.";

export const GENERIC_ERROR_MESSAGE = `${PREFIX} Please try again.`;

interface IModelIds {
  lowModel: string;
  highModel: string;
}

const modelIdForField = (field: string, models: IModelIds) =>
  field === "ai_provider.low_model" ? models.lowModel : models.highModel;

/** The toast for a failed save of the AI and MCP page. */
export const getSaveErrorMessage = (
  response: unknown,
  models: IModelIds
): React.ReactNode => {
  const { status, data } = (response ?? {}) as {
    status?: number;
    data?: IApiError;
  };
  // With both models failing, the first error is shown.
  const error = data?.errors?.[0];
  if (status !== 422 || !error) {
    return GENERIC_ERROR_MESSAGE;
  }

  switch (error.reason) {
    case REASON_MODEL_NOT_FOUND:
      return (
        <>
          {PREFIX} <b>{modelIdForField(error.name, models)}</b> was not found.
          Check the model ID and try again.{" "}
          <CustomLink
            url={AI_PROVIDER_MODELS_LEARN_MORE_URL}
            text="Learn more"
            newTab
            variant="flash-message-link"
          />
        </>
      );
    case REASON_NOT_TEXT_MODEL:
      return (
        <>
          {PREFIX} <b>{modelIdForField(error.name, models)}</b> is not a text
          model. Choose a supported text model and try again.{" "}
          <CustomLink
            url={AI_PROVIDER_MODELS_LEARN_MORE_URL}
            text="Learn more"
            newTab
            variant="flash-message-link"
          />
        </>
      );
    case REASON_INVALID_KEY:
      return `${PREFIX} The API key isn't valid. Please try again.`;
    case REASON_NO_ACCESS:
      return `${PREFIX} The API key doesn't have access or is restricted. Please try again.`;
    case REASON_RATE_LIMITED:
      return `${PREFIX} The provider is rate limiting requests. Please try again later.`;
    case REASON_UNREACHABLE:
    case REASON_UNREADABLE:
      return GENERIC_ERROR_MESSAGE;
    default:
      return `${PREFIX} ${error.reason}`;
  }
};
