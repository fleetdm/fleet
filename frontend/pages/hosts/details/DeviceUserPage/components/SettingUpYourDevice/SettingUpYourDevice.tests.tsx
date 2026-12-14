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

  const cancelledInstall: ISetupStep = {
    name: "step 2",
    status: "cancelled",
    type: "software_install",
  };
  const cancelledScript: ISetupStep = {
    name: "step 3",
    status: "cancelled",
    type: "software_script_run",
  };

  it.each([
    {
      when: "required steps were cancelled after a success",
      steps: [
        { name: "step 1", status: "success", type: "software_install" },
        cancelledInstall,
        cancelledScript,
      ] as ISetupStep[],
      requireAllSoftware: true,
      onSignInScreen: true,
      title: "Device setup failed",
      shows: /Setup didn.t finish/i,
      hides: /Configuration complete/i,
    },
    {
      when: "only a script step was cancelled",
      steps: [cancelledScript],
      requireAllSoftware: true,
      onSignInScreen: true,
      title: "Device setup failed",
      shows: /Setup didn.t finish/i,
      hides: /Configuration complete/i,
    },
    {
      when: "a step failed next to a cancelled one",
      steps: [failedStep, cancelledInstall],
      requireAllSoftware: true,
      onSignInScreen: true,
      title: "Device setup failed",
      shows: /failed to install/i,
      hides: /Setup didn.t finish/i,
    },
    {
      when: "a step was cancelled and the fleet doesn't require all software",
      steps: [cancelledInstall],
      requireAllSoftware: false,
      onSignInScreen: true,
      title: "Configuration complete",
      shows: /successfully configured/i,
      hides: /Device setup failed/i,
    },
    {
      when: "a required step was cancelled outside the sign-in screen",
      steps: [cancelledInstall],
      requireAllSoftware: true,
      onSignInScreen: false,
      title: "Configuration complete",
      shows: /successfully configured/i,
      hides: /Device setup failed/i,
    },
    {
      when: "a step is still running next to a cancelled one",
      steps: [
        { name: "step 1", status: "running", type: "software_install" },
        cancelledInstall,
      ] as ISetupStep[],
      requireAllSoftware: true,
      onSignInScreen: true,
      title: "Setting up your device...",
      shows: /currently being configured/i,
      hides: /Device setup failed/i,
    },
  ])(
    "shows $title when $when",
    ({ steps, requireAllSoftware, onSignInScreen, title, shows, hides }) => {
      // The status table, shown unless an install failed, needs a QueryClient.
      const renderWithQueryClient = createCustomRenderer({
        withBackendMock: true,
      });
      renderWithQueryClient(
        <SettingUpYourDevice
          setupSteps={steps}
          requireAllSoftware={requireAllSoftware}
          onSignInScreen={onSignInScreen}
        />
      );

      expect(screen.getByText(title)).toBeInTheDocument();
      expect(screen.getByText(shows)).toBeInTheDocument();
      expect(screen.queryByText(hides)).not.toBeInTheDocument();
    }
  );
});
