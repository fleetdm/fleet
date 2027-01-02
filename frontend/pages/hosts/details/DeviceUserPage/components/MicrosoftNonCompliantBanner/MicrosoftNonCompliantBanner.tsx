import React from "react";

import CustomLink from "components/CustomLink";
import InfoBanner from "components/InfoBanner";
import { HostPlatform } from "interfaces/platform";
import { LEARN_MORE_ABOUT_BASE_LINK } from "utilities/constants";

const baseClass = "microsoft-non-compliant-banner";

interface IMicrosoftNonCompliantBannerProps {
  platform: HostPlatform;
}

const MicrosoftNonCompliantBanner = ({
  platform,
}: IMicrosoftNonCompliantBannerProps) => (
  <InfoBanner
    className={baseClass}
    color="red"
    icon="error-outline"
    iconColor="ui-error"
  >
    <span>
      This {platform === "ipados" ? "iPad" : "iPhone"} can&apos;t access work
      apps because it doesn&apos;t meet your organization&apos;s requirements.
    </span>
    <CustomLink
      url={`${LEARN_MORE_ABOUT_BASE_LINK}/entra-conditional-access-ios-blocked`}
      text="Learn how to fix it"
      newTab
    />
  </InfoBanner>
);

export default MicrosoftNonCompliantBanner;
