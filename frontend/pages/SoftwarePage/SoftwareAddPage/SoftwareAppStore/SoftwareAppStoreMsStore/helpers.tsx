import React, { ReactElement } from "react";

import CustomLink from "components/CustomLink";
import { getErrorReason } from "interfaces/errors";
import { LEARN_MORE_ABOUT_BASE_LINK } from "utilities/constants";

import {
  ADD_SOFTWARE_ERROR_PREFIX,
  DEFAULT_ADD_SOFTWARE_ERROR_MESSAGE,
  ensurePeriod,
  formatAlreadyAvailableInstallMessage,
} from "../../helpers";

// Verbatim prefixes Carlo's BE emits for each Microsoft Store add error. See
// server/fleet/errors.go (MicrosoftStore*Message constants) in PR #60233.
const CLASSIC_APP_PREFIX = "Couldn't add. Fleet doesn't support ";
const NO_LISTING_PREFIX =
  "Couldn't add. This app isn't available in the Microsoft Store.";
const NO_PACKAGE_PREFIX = "Couldn't add. Microsoft doesn't provide a package";
const UNREACHABLE_PREFIX =
  "Couldn't add. Fleet couldn't reach the Microsoft Store.";

// Extracts "X" from "Couldn't add. Fleet doesn't support X as a Microsoft
// Store app. Add it as a Fleet-maintained app or a custom package instead."
const CLASSIC_APP_NAME_RE = /^Couldn't add\. Fleet doesn't support (.+?) as a Microsoft Store app\./;

// eslint-disable-next-line import/prefer-default-export
export const getErrorMessage = (e: unknown): string | ReactElement => {
  const reason = getErrorReason(e);

  if (reason.startsWith(CLASSIC_APP_PREFIX)) {
    const match = reason.match(CLASSIC_APP_NAME_RE);
    const appName = match?.[1];
    return (
      <>
        Couldn&apos;t add. Fleet doesn&apos;t support{" "}
        {appName ? <b>{appName}</b> : "this app"} as a Microsoft Store app. Add
        it as a Fleet-maintained app or a custom package instead.{" "}
        {/* TODO: confirm the "classic-app" learn-more docs slug with the docs team */}
        <CustomLink
          url={`${LEARN_MORE_ABOUT_BASE_LINK}/microsoft-store-classic-app`}
          text="Learn more"
          newTab
        />
      </>
    );
  }

  if (reason.startsWith(NO_PACKAGE_PREFIX)) {
    return (
      <>
        {reason}{" "}
        {/* TODO: confirm the "no-package" learn-more docs slug with the docs team */}
        <CustomLink
          url={`${LEARN_MORE_ABOUT_BASE_LINK}/microsoft-store-no-package`}
          text="Learn more"
          newTab
        />
      </>
    );
  }

  // No-listing and unreachable surface the BE message verbatim: no FE-added
  // emphasis, no Learn more link in Figma.
  if (
    reason.startsWith(NO_LISTING_PREFIX) ||
    reason.startsWith(UNREACHABLE_PREFIX)
  ) {
    return reason;
  }

  if (reason.toLowerCase().includes("already")) {
    const alreadyAvailableMessage = formatAlreadyAvailableInstallMessage(
      reason
    );
    if (alreadyAvailableMessage) {
      return alreadyAvailableMessage;
    }
  }

  if (reason) {
    return `${ADD_SOFTWARE_ERROR_PREFIX} ${ensurePeriod(reason)}`;
  }

  return DEFAULT_ADD_SOFTWARE_ERROR_MESSAGE;
};
