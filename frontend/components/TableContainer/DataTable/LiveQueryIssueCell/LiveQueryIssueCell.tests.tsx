import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import React from "react";

import LiveQueryIssueCell from "./LiveQueryIssueCell";

describe("LiveQueryIssueCell", () => {
  it("shows only the host name for an online host that checks in quickly", () => {
    render(
      <LiveQueryIssueCell
        displayName="fastHost"
        distributedInterval={10}
        status="online"
      />
    );

    expect(
      screen.getByText("fastHost", {
        selector: ".data-table__tooltip-truncated-text",
      })
    ).toBeInTheDocument();
    expect(screen.queryByTestId("error-icon")).not.toBeInTheDocument();
  });

  it.each([
    {
      status: "offline",
      distributedInterval: 10,
      tip: /offline hosts will not respond to a live report/i,
    },
    {
      status: "online",
      distributedInterval: 120,
      tip: /might take up to 120 seconds to respond/i,
    },
  ])(
    "shows the host name with an issue icon (status: $status, interval: $distributedInterval)",
    async ({ status, distributedInterval, tip }) => {
      render(
        <LiveQueryIssueCell
          displayName="slowHost"
          distributedInterval={distributedInterval}
          status={status}
        />
      );

      expect(
        screen.getByText("slowHost", {
          selector: ".data-table__tooltip-truncated-text",
        })
      ).toBeInTheDocument();
      await userEvent.hover(screen.getByTestId("error-icon"));
      expect(await screen.findByText(tip)).toBeInTheDocument();
    }
  );
});
