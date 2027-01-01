import React from "react";

import ActivityItem from "components/ActivityItem";

import { IHostActivityItemComponentProps } from "../../ActivityConfig";

const SetHostEntraDeviceIdActivityItem = ({
  activity,
}: IHostActivityItemComponentProps) => {
  const {
    entra_user_principal_name: account,
    replaced_entra_device_id: replacedId,
  } = activity.details ?? {};
  return (
    <ActivityItem activity={activity} hideCancel hideShowDetails>
      <b>Fleet</b> {replacedId ? "replaced" : "saved"} this host&apos;s
      Microsoft Entra device ID when <b>{account}</b> signed in.
    </ActivityItem>
  );
};

export default SetHostEntraDeviceIdActivityItem;
