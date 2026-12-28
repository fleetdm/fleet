import React from "react";

import CustomLink from "components/CustomLink";
import InfoBanner from "components/InfoBanner";
import { joinWithAnd } from "utilities/strings/stringUtils";

const baseClass = "vpp-renewal-message";

interface IVppRenewalMessageProps {
  expired: boolean;
  /** Organization names of the expired VPP tokens */
  expiredOrgNames?: string[];
}

const getExpiredCopy = (orgNames: string[]) => {
  if (orgNames.length === 0) {
    return "Your Volume Purchasing Program (VPP) content token has expired. You can’t add or install App Store apps. Users with the admin role in Fleet can renew VPP.";
  }
  if (orgNames.length === 1) {
    return `The Volume Purchasing Program (VPP) token for ${orgNames[0]} has expired. You can’t add or install App Store apps from this token. Users with admin role can renew it.`;
  }
  const list = joinWithAnd(orgNames);
  // Avoid "Inc.." when the last org name already ends the sentence.
  const sentenceEnd = list.endsWith(".") ? "" : ".";
  return `Volume Purchasing Program (VPP) tokens expired for ${list}${sentenceEnd} You can’t add or install App Store apps from these tokens. Users with admin role can renew it.`;
};

const VppRenewalMessage = ({
  expired,
  expiredOrgNames = [],
}: IVppRenewalMessageProps) => {
  return (
    <InfoBanner
      className={baseClass}
      color="yellow"
      cta={
        <CustomLink
          url="/settings/integrations/mdm/vpp"
          text="Renew VPP"
          className={`${baseClass}`}
          variant="banner-link"
        />
      }
    >
      {expired ? (
        getExpiredCopy(expiredOrgNames)
      ) : (
        <>
          Your Volume Purchasing Program (VPP) content token is less than 30
          days from expiration. If it expires, you won’t be able to add or
          install App Store apps. Users with the admin role in Fleet can renew
          VPP.
        </>
      )}
    </InfoBanner>
  );
};

export default VppRenewalMessage;
