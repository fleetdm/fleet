import React from "react";

import InfoBanner from "components/InfoBanner";
import { joinWithAnd } from "utilities/strings/stringUtils";

const baseClass = "apple-bm-token-invalid-message";

interface IAppleBMTokenInvalidMessageProps {
  /** Organization names of the invalid AB tokens */
  orgNames: string[];
}

const AppleBMTokenInvalidMessage = ({
  orgNames,
}: IAppleBMTokenInvalidMessageProps) => {
  const isPlural = orgNames.length > 1;

  return (
    <InfoBanner className={baseClass} color="yellow">
      Your Apple Business (AB) {isPlural ? "tokens" : "token"} for{" "}
      {joinWithAnd(orgNames)} {isPlural ? "are" : "is"} invalid. macOS, iOS,
      iPadOS, and tvOS hosts won’t automatically enroll into Fleet. Users with
      the admin role in Fleet can renew the {isPlural ? "tokens" : "token"}.
    </InfoBanner>
  );
};

export default AppleBMTokenInvalidMessage;
