import React from "react";

import ActivityItem from "components/ActivityItem";

import { IHostActivityItemComponentProps } from "../../ActivityConfig";

const baseClass = "added-label-to-host-activity-item";

const AddedLabelToHostActivityItem = ({
  activity,
}: IHostActivityItemComponentProps) => {
  return (
    <ActivityItem
      className={baseClass}
      activity={activity}
      hideCancel
      hideShowDetails
    >
      <b>{activity.actor_full_name}</b> added the label{" "}
      <b>{activity.details?.label_name}</b> to this host.
    </ActivityItem>
  );
};

export default AddedLabelToHostActivityItem;
