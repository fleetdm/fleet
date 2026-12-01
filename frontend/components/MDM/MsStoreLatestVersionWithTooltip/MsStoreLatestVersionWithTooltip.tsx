import React from "react";

import CustomLink from "components/CustomLink";
import TooltipWrapper from "components/TooltipWrapper";

interface IMsStoreLatestVersionWithTooltipProps {
  /** e.g. 9NBHCS1LX4R0. Builds the Microsoft Store detail link. */
  msStoreId: string;
}

/** For Microsoft Store apps' version UI, we show "Latest" with a tooltip
 * linking to the Microsoft Store listing. */
const MsStoreLatestVersionWithTooltip = ({
  msStoreId,
}: IMsStoreLatestVersionWithTooltipProps) => {
  return (
    <TooltipWrapper
      tipContent={
        <span>
          Fleet installs the latest version available in the{" "}
          <CustomLink
            text="Microsoft Store"
            url={`https://apps.microsoft.com/detail/${msStoreId}`}
            newTab
            variant="tooltip-link"
          />
          .
        </span>
      }
    >
      <span>Latest</span>
    </TooltipWrapper>
  );
};

export default MsStoreLatestVersionWithTooltip;
