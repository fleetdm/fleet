import React from "react";

import ActivityItem from "components/ActivityItem";

import { IHostActivityItemComponentProps } from "../../ActivityConfig";

const baseClass = "removed-label-from-host-activity-item";

const RemovedLabelFromHostActivityItem = ({
  activity,
}: IHostActivityItemComponentProps) => {
  return (
    <ActivityItem
      className={baseClass}
      activity={activity}
      hideCancel
      hideShowDetails
    >
      <b>{activity.actor_full_name}</b> removed the label{" "}
      <b>{activity.details?.label_name}</b> from this host.
    </ActivityItem>
  );
};

export default RemovedLabelFromHostActivityItem;
