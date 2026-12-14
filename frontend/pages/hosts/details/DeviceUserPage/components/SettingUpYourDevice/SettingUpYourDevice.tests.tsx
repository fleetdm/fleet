import { render, screen } from "@testing-library/react";
import React from "react";

import { ISetupStep } from "interfaces/setup";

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

  it.each([
    {
      when: "with no failed step",
      steps: [{ ...failedStep, status: "success" as const, error: null }],
      shows: /Please contact your IT admin/i,
      hides: /failed to install/i,
    },
    {
      when: "with a failed install",
      steps: [failedStep],
      shows: /failed to install/i,
      hides: /Restart your device/i,
    },
  ])(
    "shows the failure on the sign-in screen when zero-touch setup failed $when",
    ({ steps, shows, hides }) => {
      render(
        <SettingUpYourDevice
          setupSteps={steps}
          requireAllSoftware
          onSignInScreen
          setupFailed
        />
      );

      expect(screen.getByText("Device setup failed")).toBeInTheDocument();
      expect(screen.getByText(shows)).toBeInTheDocument();
      expect(screen.queryByText(hides)).not.toBeInTheDocument();
      expect(
        screen.queryByText("Configuration complete")
      ).not.toBeInTheDocument();
      expect(screen.queryByRole("table")).not.toBeInTheDocument();
    }
  );

  it("keeps the in-progress message while zero-touch setup runs after every step finished", () => {
    render(
      <SettingUpYourDevice
        setupSteps={[{ name: "step 1", status: "success", type: "script_run" }]}
        onSignInScreen
        settingUp
      />
    );

    expect(screen.getByText("Setting up your device...")).toBeInTheDocument();
    expect(
      screen.queryByText("Configuration complete")
    ).not.toBeInTheDocument();
    expect(screen.getByRole("table")).toBeInTheDocument();
  });

  it("tells the end user to restart when required software failed outside the sign-in screen", () => {
    render(
      <SettingUpYourDevice setupSteps={[failedStep]} requireAllSoftware />
    );

    expect(screen.getByText("Device setup failed")).toBeInTheDocument();
    expect(screen.getByText(/Restart your device/i)).toBeInTheDocument();
  });

  it.each([
    { when: "has error text", step: failedStep, detailsButtons: 1 },
    {
      when: "has no error text",
      step: { ...failedStep, error: null },
      detailsButtons: 0,
    },
  ])(
    "shows Details only when the failed install $when",
    ({ step, detailsButtons }) => {
      render(<SettingUpYourDevice setupSteps={[step]} requireAllSoftware />);

      expect(screen.getByText("Device setup failed")).toBeInTheDocument();
      expect(
        screen.queryAllByRole("button", { name: /Details/i })
      ).toHaveLength(detailsButtons);
    }
  );
});
