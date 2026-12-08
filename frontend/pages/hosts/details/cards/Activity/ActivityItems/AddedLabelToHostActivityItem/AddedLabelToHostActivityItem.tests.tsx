import { render, screen } from "@testing-library/react";
import React from "react";

import { createMockHostPastActivity } from "__mocks__/activityMock";
import { ActivityType } from "interfaces/activity";

import AddedLabelToHostActivityItem from "./AddedLabelToHostActivityItem";

describe("AddedLabelToHostActivityItem", () => {
  const activity = createMockHostPastActivity({
    actor_full_name: "Test User",
    type: ActivityType.AddedLabelToHost,
    details: { label_name: "Workstations" },
  });

  it("renders the actor and the label name", () => {
    render(<AddedLabelToHostActivityItem activity={activity} tab="past" />);

    expect(screen.getByText("Test User")).toBeVisible();
    expect(screen.getByText("Workstations")).toBeVisible();
    expect(screen.getByText(/to this host\./)).toBeVisible();
  });

  it("does not render the cancel or show details icons", () => {
    render(<AddedLabelToHostActivityItem activity={activity} tab="past" />);

    expect(screen.queryByTestId("close-icon")).not.toBeInTheDocument();
    expect(screen.queryByTestId("info-icon")).not.toBeInTheDocument();
  });
});
