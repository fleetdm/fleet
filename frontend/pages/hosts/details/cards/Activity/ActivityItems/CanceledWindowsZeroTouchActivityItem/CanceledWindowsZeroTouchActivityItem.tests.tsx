import { render, screen } from "@testing-library/react";
import React from "react";

import { createMockHostPastActivity } from "__mocks__/activityMock";
import { ActivityType } from "interfaces/activity";

import CanceledWindowsZeroTouchActivityItem from "./CanceledWindowsZeroTouchActivityItem";

describe("CanceledWindowsZeroTouchActivityItem", () => {
  it("renders the actor and what canceling means for the end user", () => {
    render(
      <CanceledWindowsZeroTouchActivityItem
        activity={createMockHostPastActivity({
          actor_full_name: "Test User",
          type: ActivityType.CanceledWindowsZeroTouch,
          details: { host_display_name: "DESKTOP-1" },
        })}
        tab="past"
      />
    );

    expect(screen.getByText("Test User")).toBeVisible();
    expect(
      screen.getByText(/canceled setup at the Windows sign-in screen/i)
    ).toBeVisible();
    expect(screen.queryByTestId("close-icon")).not.toBeInTheDocument();
  });

  it("names Fleet when Fleet canceled because zero-touch no longer applies", () => {
    render(
      <CanceledWindowsZeroTouchActivityItem
        activity={createMockHostPastActivity({
          actor_full_name: undefined,
          type: ActivityType.CanceledWindowsZeroTouch,
          details: { host_display_name: "DESKTOP-1" },
        })}
        tab="past"
      />
    );

    expect(screen.getByText("Fleet")).toBeVisible();
  });
});
