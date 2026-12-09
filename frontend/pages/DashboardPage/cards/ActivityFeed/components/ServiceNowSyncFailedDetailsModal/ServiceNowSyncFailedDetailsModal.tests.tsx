import { screen } from "@testing-library/react";
import React from "react";

import { renderWithSetup } from "test/test-utils";

import ServiceNowSyncFailedDetailsModal from "./ServiceNowSyncFailedDetailsModal";

const ERROR =
  "ServiceNow rejected the API key. Check the key, and that the Table API has an access policy that allows API keys";

describe("ServiceNowSyncFailedDetailsModal", () => {
  it("describes the failed sync with its relative time", () => {
    const createdAt = new Date(
      Date.now() - 3 * 24 * 60 * 60 * 1000
    ).toISOString();
    renderWithSetup(
      <ServiceNowSyncFailedDetailsModal
        error={ERROR}
        createdAt={createdAt}
        onCancel={jest.fn()}
      />
    );

    expect(screen.getByText("Sync details")).toBeVisible();
    expect(
      screen.getByText("Fleet failed to sync hosts to ServiceNow (3 days ago).")
    ).toBeVisible();
  });

  it("hides the error until Details is opened", async () => {
    const { user } = renderWithSetup(
      <ServiceNowSyncFailedDetailsModal error={ERROR} onCancel={jest.fn()} />
    );

    expect(screen.queryByText(ERROR)).not.toBeInTheDocument();
    expect(screen.queryByText("Error details:")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /details/i }));

    expect(screen.getByText("Error details:")).toBeVisible();
    expect(screen.getByText(ERROR)).toBeVisible();
  });

  it("offers no Details toggle when the activity carries no error", () => {
    renderWithSetup(
      <ServiceNowSyncFailedDetailsModal error="" onCancel={jest.fn()} />
    );

    expect(
      screen.getByText("Fleet failed to sync hosts to ServiceNow.")
    ).toBeVisible();
    expect(
      screen.queryByRole("button", { name: /details/i })
    ).not.toBeInTheDocument();
  });

  it("calls onCancel from Close", async () => {
    const onCancel = jest.fn();
    const { user } = renderWithSetup(
      <ServiceNowSyncFailedDetailsModal error={ERROR} onCancel={onCancel} />
    );

    await user.click(screen.getByText("Close"));

    expect(onCancel).toHaveBeenCalledTimes(1);
  });
});
