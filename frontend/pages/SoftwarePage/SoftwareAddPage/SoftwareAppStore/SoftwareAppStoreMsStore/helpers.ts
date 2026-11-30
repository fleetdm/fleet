import { ReactElement } from "react";

import { getErrorReason } from "interfaces/errors";

import {
  ADD_SOFTWARE_ERROR_PREFIX,
  DEFAULT_ADD_SOFTWARE_ERROR_MESSAGE,
  ensurePeriod,
  formatAlreadyAvailableInstallMessage,
} from "../../helpers";

// Backend verbatim errors we show without reformatting: they already read in
// Fleet voice ("Classic app ...", "Couldn't find the Microsoft Store ID ...").
const CLASSIC_APP_MATCH = "classic";
const NO_PACKAGE_MATCH = "couldn't find the microsoft store id";

// eslint-disable-next-line import/prefer-default-export
export const getErrorMessage = (e: unknown): string | ReactElement => {
  const reason = getErrorReason(e);
  const lowered = reason.toLowerCase();

  // "<App> is a classic Win32 app..." and "Couldn't find the Microsoft Store ID
  // <x>..." come back already formatted by the BE and should surface verbatim.
  if (lowered.includes(CLASSIC_APP_MATCH) || lowered.includes(NO_PACKAGE_MATCH)) {
    return reason;
  }

  if (lowered.includes("already")) {
    const alreadyAvailableMessage = formatAlreadyAvailableInstallMessage(reason);
    if (alreadyAvailableMessage) {
      return alreadyAvailableMessage;
    }
  }

  if (reason) {
    return `${ADD_SOFTWARE_ERROR_PREFIX} ${ensurePeriod(reason)}`;
  }

  return DEFAULT_ADD_SOFTWARE_ERROR_MESSAGE;
};
