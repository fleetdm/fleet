import { render, screen } from "@testing-library/react";
import React from "react";

import { createMockHostPastActivity } from "__mocks__/activityMock";
import { ActivityType } from "interfaces/activity";

import SetHostEntraDeviceIdActivityItem from "./SetHostEntraDeviceIdActivityItem";

describe("SetHostEntraDeviceIdActivityItem", () => {
  it.each([
    ["saved", undefined],
    ["replaced", "0d6c1f8e-52a3-4b7d-8e19-6f2b9a4c7d31"],
  ])("renders who signed in when Fleet %s the ID", (verb, replacedId) => {
    const activity = createMockHostPastActivity({
      type: ActivityType.SetHostEntraDeviceId,
      actor_full_name: undefined,
      fleet_initiated: true,
      details: {
        host_display_name: "Anna's iPhone",
        entra_device_id: "c3d1a9e2-7b4f-4e8a-9f1d-2a6b8c0e4f12",
        entra_user_principal_name: "anna@example.com",
        replaced_entra_device_id: replacedId,
      },
    });
    render(<SetHostEntraDeviceIdActivityItem activity={activity} tab="past" />);

    expect(screen.getByText("Fleet")).toBeVisible();
    expect(screen.getByText("anna@example.com")).toBeVisible();
    expect(
      screen.getByText(`${verb} this host's Microsoft Entra device ID when`, {
        exact: false,
      })
    ).toBeVisible();
  });
});
