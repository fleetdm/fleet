import React from "react";

import ActivityItem from "components/ActivityItem";
import { ActivityType } from "interfaces/activity";
import { getDisplayedSoftwareName } from "pages/SoftwarePage/helpers";

import { IHostActivityItemComponentProps } from "../../ActivityConfig";

const baseClass = "canceled-uninstall-software-activty-item";

const CanceledUninstallSoftwareActivtyItem = ({
  activity,
}: IHostActivityItemComponentProps) => {
  const versionName = activity.details?.version_name;
  // canceled_uninstall_app_store_app is MS-Store-only, so the activity type
  // alone gates platform.
  const versionSuffix =
    activity.type === ActivityType.CanceledUninstallAppStoreApp && versionName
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
        {versionSuffix} uninstall on this host.
      </>
    </ActivityItem>
  );
};

export default CanceledUninstallSoftwareActivtyItem;
