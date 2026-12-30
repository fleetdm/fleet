import { screen } from "@testing-library/react";
import React from "react";

import createMockConfig from "__mocks__/configMock";
import { ILabelSummary } from "interfaces/label";
import { createCustomRenderer } from "test/test-utils";

import SoftwareMsStoreForm from "./SoftwareMsStoreForm";

const labels: ILabelSummary[] = [
  { id: 1, name: "Windows pilot", label_type: "regular" },
  { id: 2, name: "Department: Engineering", label_type: "regular" },
];

describe("SoftwareMsStoreForm", () => {
  it("defaults the target to All hosts and keeps Advanced options collapsed", () => {
    const render = createCustomRenderer();
    render(
      <SoftwareMsStoreForm
        labels={labels}
        onSubmit={jest.fn()}
        onCancel={jest.fn()}
      />
    );

    expect(
      screen.getByRole("textbox", { name: "Application ID" })
    ).toBeVisible();
    expect(screen.getByText("Target")).toBeInTheDocument();
    expect(screen.getByRole("radio", { name: "All hosts" })).toBeChecked();
    expect(
      screen.getByRole("button", { name: "Advanced options" })
    ).toBeVisible();
    // Advanced options content stays hidden until the reveal is clicked.
    expect(screen.queryByText("Pre-install query")).not.toBeInTheDocument();
    expect(screen.queryByText("Install script")).not.toBeInTheDocument();
  });

  it("shows pre-install query and script editors once Advanced options opens", async () => {
    const render = createCustomRenderer();
    const { user } = render(
      <SoftwareMsStoreForm
        labels={labels}
        onSubmit={jest.fn()}
        onCancel={jest.fn()}
      />
    );

    await user.click(screen.getByRole("button", { name: "Advanced options" }));

    expect(screen.getByText("Pre-install query")).toBeVisible();
    expect(screen.getByText("Install script")).toBeVisible();
    expect(screen.getByText("Post-install script")).toBeVisible();
    expect(screen.getByText("Uninstall script")).toBeVisible();
  });

  it("surfaces the Application-ID required error on submit instead of submitting", async () => {
    const onSubmit = jest.fn();
    const render = createCustomRenderer();
    const { user } = render(
      <SoftwareMsStoreForm
        labels={labels}
        onSubmit={onSubmit}
        onCancel={jest.fn()}
      />
    );
    const submitButton = screen.getByRole("button", { name: "Add software" });
    expect(submitButton).toBeEnabled();

    await user.click(submitButton);

    expect(onSubmit).not.toHaveBeenCalled();
    expect(screen.getByText("Enter an application ID")).toBeInTheDocument();
  });

  it("submits with platform=windows and the Fleet-default scripts pre-filled", async () => {
    const onSubmit = jest.fn();
    const render = createCustomRenderer();
    const { user } = render(
      <SoftwareMsStoreForm
        labels={labels}
        onSubmit={onSubmit}
        onCancel={jest.fn()}
      />
    );

    await user.type(
      screen.getByRole("textbox", { name: "Application ID" }),
      " 9nrx63209r7b "
    );
    await user.click(screen.getByRole("button", { name: "Add software" }));

    expect(onSubmit).toHaveBeenCalledTimes(1);
    const submitted = onSubmit.mock.calls[0][0];
    expect(submitted).toEqual(
      expect.objectContaining({
        applicationID: "9nrx63209r7b",
        platform: "windows",
        targetType: "All hosts",
        selfService: false,
        postInstallScript: "",
        preInstallQuery: "",
      })
    );
    // Jest stubs .ps1 imports to "test-file-stub" (see frontend/__mocks__/
    // fileMock.js); the real template is covered by in-browser rendering.
    expect(submitted.installScript).toBeTruthy();
    expect(submitted.uninstallScript).toBeTruthy();
  });

  it("disables the target options and submit in GitOps mode", () => {
    const render = createCustomRenderer({
      context: {
        app: {
          config: createMockConfig({
            gitops: {
              gitops_mode_enabled: true,
              repository_url: "https://example.com/repo",
              exceptions: { labels: false, software: false, secrets: false },
            },
          }),
        },
      },
    });
    render(
      <SoftwareMsStoreForm
        labels={labels}
        onSubmit={jest.fn()}
        onCancel={jest.fn()}
      />
    );

    expect(screen.getByRole("radio", { name: "All hosts" })).toBeDisabled();
    expect(screen.getByRole("radio", { name: "Custom" })).toBeDisabled();
    expect(
      screen.getByRole("textbox", { name: "Application ID" })
    ).toBeDisabled();
    expect(screen.getByRole("button", { name: "Add software" })).toBeDisabled();
  });

  it("does not call onSubmit when the Add software button is clicked in GitOps mode", async () => {
    const onSubmit = jest.fn();
    const render = createCustomRenderer({
      context: {
        app: {
          config: createMockConfig({
            gitops: {
              gitops_mode_enabled: true,
              repository_url: "https://example.com/repo",
              exceptions: { labels: false, software: false, secrets: false },
            },
          }),
        },
      },
    });
    const { user } = render(
      <SoftwareMsStoreForm
        labels={labels}
        onSubmit={onSubmit}
        onCancel={jest.fn()}
      />
    );

    // The submit button is pointer-events:none via disabled state, but
    // clicking it is a no-op either way; the assertion that matters is
    // that onSubmit never fires.
    await user.click(screen.getByRole("button", { name: "Add software" }));

    expect(onSubmit).not.toHaveBeenCalled();
  });
});
