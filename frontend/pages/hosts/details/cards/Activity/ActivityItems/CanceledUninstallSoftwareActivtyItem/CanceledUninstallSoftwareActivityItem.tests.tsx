import { render, screen } from "@testing-library/react";
import React from "react";

import { createMockHostPastActivity } from "__mocks__/activityMock";
import { ActivityType } from "interfaces/activity";

import CanceledUninstallSoftwareActivtyItem from "./CanceledUninstallSoftwareActivtyItem";

describe("CanceledUninstallSoftwareActivityItem", () => {
  const mockActivity = createMockHostPastActivity({
    type: ActivityType.CanceledUninstallSoftware,
    details: { software_title: "test.sh" },
  });

  it("renders the activity content", () => {
    render(
      <CanceledUninstallSoftwareActivtyItem
        tab="past"
        activity={mockActivity}
      />
    );

    expect(screen.getByText("Test User")).toBeVisible();
    expect(screen.getByText(/canceled/i)).toBeVisible();
    expect(screen.getByText(/test.sh/i)).toBeVisible();
    expect(screen.getByText(/uninstall on this host/i)).toBeVisible();
  });

  it("does not render the cancel icon", () => {
    render(
      <CanceledUninstallSoftwareActivtyItem
        tab="past"
        activity={mockActivity}
      />
    );

    expect(screen.queryByTestId("close-icon")).not.toBeInTheDocument();
  });

  it("does not render the show details icon", () => {
    render(
      <CanceledUninstallSoftwareActivtyItem
        tab="past"
        activity={mockActivity}
      />
    );

    expect(screen.queryByTestId("info-icon")).not.toBeInTheDocument();
  });

  it("appends the version name on a Windows canceled_uninstall_app_store_app activity", () => {
    const activity = createMockHostPastActivity({
      type: ActivityType.CanceledUninstallAppStoreApp,
      details: {
        software_title: "ChatGPT",
        host_platform: "windows",
        version_name: "v1.2.3",
      },
    });

    render(
      <CanceledUninstallSoftwareActivtyItem tab="past" activity={activity} />
    );

    expect(screen.getByText(/\(v1\.2\.3\)/)).toBeVisible();
  });
});
