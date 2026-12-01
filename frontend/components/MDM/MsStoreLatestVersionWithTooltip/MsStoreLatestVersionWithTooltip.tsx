import React from "react";

import TooltipWrapper from "components/TooltipWrapper";

/** For Microsoft Store apps' version UI, we show "Latest" with a static
 * tooltip explaining Fleet always installs the current store version. */
const MsStoreLatestVersionWithTooltip = () => {
  return (
    <TooltipWrapper tipContent="Fleet installs the latest version available in the Microsoft Store.">
      <span>Latest</span>
    </TooltipWrapper>
  );
};

export default MsStoreLatestVersionWithTooltip;
