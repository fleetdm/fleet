import React from "react";

import ActivityItem from "components/ActivityItem";

import { IHostActivityItemComponentProps } from "../../ActivityConfig";

const CanceledWindowsZeroTouchActivityItem = ({
  activity,
}: IHostActivityItemComponentProps) => {
  return (
    <ActivityItem activity={activity} hideCancel hideShowDetails>
      <b>{activity.actor_full_name ?? "Fleet"} </b>
      canceled setup at the Windows sign-in screen. The end user can sign in to
      Windows without the IdP.
    </ActivityItem>
  );
};

export default CanceledWindowsZeroTouchActivityItem;
