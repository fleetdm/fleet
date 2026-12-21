import React from "react";

/** Toast copy for a failed conditional access request, given the server's reason. */
// eslint-disable-next-line import/prefer-default-export
export const getConditionalAccessErrorMessage = (
  action: string,
  reason: string
): React.ReactNode => {
  return reason
    ? `Couldn't ${action}. ${reason}`
    : "Something's gone wrong. Please try again.";
};
