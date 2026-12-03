import React from "react";

import ActivityItem from "components/ActivityItem";
import { ActivityType } from "interfaces/activity";
import { isMobilePlatform } from "interfaces/platform";
import { getDisplayedSoftwareName } from "pages/SoftwarePage/helpers";

import { IHostActivityItemComponentProps } from "../../ActivityConfig";

const baseClass = "canceled-install-software-activity-item";

const CanceledInstallSoftwareActivityItem = ({
  activity,
}: IHostActivityItemComponentProps) => {
  const fromSetupExperience = activity.details?.from_setup_experience;
  const versionName = activity.details?.version_name;
  const hostPlatform = activity.details?.host_platform;
  const isAppStoreCancel =
    activity.type === ActivityType.CanceledInstallAppStoreApp;
  // Mobile VPP always gets the version suffix; Windows MS Store opts in.
  // macOS VPP's "Default version" placeholder stays suppressed.
  let versionSuffix = "";
  if (versionName && isAppStoreCancel) {
    if (isMobilePlatform(hostPlatform || "")) {
      versionSuffix = ` (${versionName})`;
    } else if (hostPlatform === "windows") {
      versionSuffix = ` (${versionName})`;
    }
  }

  return (
    <ActivityItem
      className={baseClass}
      activity={activity}
      hideCancel
      hideShowDetails
    >
      <>
        <b>{activity.actor_full_name}</b> canceled{" "}
        <b>
          {getDisplayedSoftwareName(
            activity.details.software_title,
            activity.details.software_display_name
          )}
        </b>
        {versionSuffix} install on this host
        {fromSetupExperience ? " during setup experience" : ""}.
      </>
    </ActivityItem>
  );
};

export default CanceledInstallSoftwareActivityItem;
