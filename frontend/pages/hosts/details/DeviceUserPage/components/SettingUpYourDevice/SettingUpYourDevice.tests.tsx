import { render, screen } from "@testing-library/react";
import React from "react";

import { ISetupStep } from "interfaces/setup";
import { createCustomRenderer } from "test/test-utils";

import SettingUpYourDevice from "./SettingUpYourDevice";

describe("SettingUpYourDevice", () => {
  it("shows the in-progress message with a spinner before the steps are known", () => {
    render(<SettingUpYourDevice />);

    expect(screen.getByText("Setting up your device...")).toBeInTheDocument();
    expect(screen.getByTestId("spinner")).toBeInTheDocument();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  const failedStep: ISetupStep = {
    name: "step 1",
    status: "failure",
    type: "software_install",
    error: "error message",
  };

  it("tells the end user to contact IT on the sign-in screen when required software failed", () => {
    render(
      <SettingUpYourDevice
        setupSteps={[failedStep]}
        requireAllSoftware
        onSignInScreen
      />
    );

    expect(screen.getByText("Device setup failed")).toBeInTheDocument();
    expect(
      screen.getByText(/Please contact your IT admin/i)
    ).toBeInTheDocument();
    expect(screen.queryByText(/Restart your device/i)).not.toBeInTheDocument();
  });

  it("tells the end user to restart when required software failed outside the sign-in screen", () => {
    render(
      <SettingUpYourDevice setupSteps={[failedStep]} requireAllSoftware />
    );

    expect(screen.getByText("Device setup failed")).toBeInTheDocument();
    expect(screen.getByText(/Restart your device/i)).toBeInTheDocument();
  });

  it("tells the end user to contact IT on the sign-in screen when required steps were cancelled", () => {
    const renderWithQueryClient = createCustomRenderer({
      withBackendMock: true,
    });
    renderWithQueryClient(
      <SettingUpYourDevice
        setupSteps={[
          { name: "step 1", status: "success", type: "software_install" },
          { name: "step 2", status: "cancelled", type: "software_install" },
          { name: "step 3", status: "cancelled", type: "software_script_run" },
        ]}
        requireAllSoftware
        onSignInScreen
      />
    );

    expect(screen.getByText("Device setup failed")).toBeInTheDocument();
    expect(screen.getByText(/Setup didn.t finish/i)).toBeInTheDocument();
    expect(
      screen.getByText(/Please contact your IT admin/i)
    ).toBeInTheDocument();
    expect(
      screen.queryByText("Configuration complete")
    ).not.toBeInTheDocument();
  });

  it("keeps showing setup in progress while a step is still running next to a cancelled one", () => {
    const renderWithQueryClient = createCustomRenderer({
      withBackendMock: true,
    });
    renderWithQueryClient(
      <SettingUpYourDevice
        setupSteps={[
          { name: "step 1", status: "running", type: "software_install" },
          { name: "step 2", status: "cancelled", type: "software_install" },
        ]}
        requireAllSoftware
        onSignInScreen
      />
    );

    expect(screen.getByText("Setting up your device...")).toBeInTheDocument();
    expect(screen.queryByText("Device setup failed")).not.toBeInTheDocument();
  });
});
