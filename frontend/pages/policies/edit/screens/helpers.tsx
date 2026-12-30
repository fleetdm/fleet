import React from "react";

import { notify } from "components/ToastNotification";
import {
  getAIProviderErrorMessage,
  getAIProviderErrorReason,
} from "utilities/ai_provider_errors";

/** Shows a failed policy autofill, with Figma's text when the customer's AI
 * provider failed. */
// eslint-disable-next-line import/prefer-default-export
export const notifyAutofillError = (error: unknown) => {
  const providerReason = getAIProviderErrorReason(error);
  notify.error(
    providerReason !== undefined ? (
      <>
        Couldn&apos;t autofill policy.{" "}
        {getAIProviderErrorMessage(providerReason)}
      </>
    ) : (
      "Couldn't autofill policy data."
    ),
    { response: error }
  );
};
