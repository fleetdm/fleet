import React from "react";

import ActivityItem from "components/ActivityItem";
import { ActivityType } from "interfaces/activity";
import { getDisplayedSoftwareName } from "pages/SoftwarePage/helpers";

import { IHostActivityItemComponentProps } from "../../ActivityConfig";

const baseClass = "canceled-install-software-activity-item";

const CanceledInstallSoftwareActivityItem = ({
  activity,
}: IHostActivityItemComponentProps) => {
  const fromSetupExperience = activity.details?.from_setup_experience;
  const versionName = activity.details?.version_name;
  const hostPlatform = activity.details?.host_platform;
  const versionSuffix =
    activity.type === ActivityType.CanceledInstallAppStoreApp &&
    hostPlatform === "windows" &&
    versionName
      ? ` (${versionName})`
      : "";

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
