import { render, screen, waitFor } from "@testing-library/react";
import { noop } from "lodash";
import React from "react";

import {
  createMockHostSoftware,
  createMockHostAppStoreApp,
  createMockHostSoftwarePackage,
} from "__mocks__/hostMock";
import { renderWithSetup } from "test/test-utils";

import InstallStatusCell from "./InstallStatusCell";

// Mock lodash uniqueId to always return the same id for stable tests
jest.mock("lodash", () => ({
  ...jest.requireActual("lodash"),
  uniqueId: jest.fn(() => "test-tooltip-id"),
}));

const testSoftwarePackage = createMockHostSoftwarePackage();

describe("InstallStatusCell - component", () => {
  it("renders 'Installed' status without tooltip", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: "installed",
            package: testSoftwarePackage,
          }),
          ui_status: "installed",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    expect(
      screen.getByRole("button", { name: /installed/i })
    ).toBeInTheDocument();
    expect(screen.getByTestId("success-icon")).toBeInTheDocument();

    await user.hover(screen.getByText("Installed"));

    // No tooltip on install status
    expect(
      screen.queryByText(/Software was installed/i)
    ).not.toBeInTheDocument();

    // There SHOULD be a button with this label
    expect(
      screen.queryByRole("button", { name: /installed/i })
    ).toBeInTheDocument();
  });

  it("renders 'Installed' status with tooltip button even if not installed via Fleet", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: "installed",
            package: createMockHostSoftwarePackage({
              last_install: null,
            }),
          }),
          ui_status: "installed",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    expect(
      screen.getByRole("button", { name: /installed/i })
    ).toBeInTheDocument();
    expect(screen.getByTestId("success-icon")).toBeInTheDocument();

    await user.hover(screen.getByText("Installed"));

    expect(
      screen.queryByRole("button", { name: /installed/i })
    ).toBeInTheDocument();
  });

  it("renders 'Installing...' status with tooltip", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: "pending_install",
            package: testSoftwarePackage,
          }),
          ui_status: "installing",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
        isHostOnline
      />
    );

    expect(screen.getByText("Installing...")).toBeInTheDocument();
    expect(screen.getByTestId("spinner")).toBeInTheDocument();

    await user.hover(screen.getByText("Installing..."));
    await waitFor(() => {
      expect(
        screen.getByText(/Fleet is installing software./i)
      ).toBeInTheDocument();
    });

    // Not clickable
    expect(
      screen.queryByRole("button", { name: /installing/i })
    ).not.toBeInTheDocument();
  });

  it("renders 'Ran' status for a script-only package", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: "installed",
            package: createMockHostSoftwarePackage({
              name: "mock software.sh",
            }),
            source: "sh_packages",
          }),
          ui_status: "ran_script",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    expect(screen.getByRole("button", { name: /ran/i })).toBeInTheDocument();
    expect(screen.getByTestId("success-icon")).toBeInTheDocument();

    await user.hover(screen.getByText(/ran/i));

    expect(await screen.findByRole("tooltip")).toHaveTextContent(
      /The script ran \(finished with exit code 0\)/i
    );

    // There SHOULD be a button with this label
    expect(screen.queryByRole("button", { name: /ran/i })).toBeInTheDocument();
  });

  it("renders 'Install (pending)' status with tooltip if host is offline", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: "pending_install",
            package: testSoftwarePackage,
          }),
          ui_status: "pending_install",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    expect(
      screen.getByRole("button", { name: /Install \(pending\)/i })
    ).toBeInTheDocument();
    expect(screen.getByTestId("pending-icon")).toBeInTheDocument();

    await user.hover(screen.getByText("Install (pending)"));
    await waitFor(() => {
      expect(
        screen.getByText(/Fleet will install software/i)
      ).toBeInTheDocument();
    });
  });

  it("renders 'Running...' status for a script-only package with tooltip if host is online", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: "pending_install",
            package: createMockHostSoftwarePackage({
              last_uninstall: {
                script_execution_id: "123-abc",
                uninstalled_at: "2022-01-01T12:00:00Z",
              },
            }),
          }),
          source: "sh_packages",
          ui_status: "running_script",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
        isHostOnline
      />
    );

    expect(screen.getByText("Running...")).toBeInTheDocument();
    expect(screen.getByTestId("spinner")).toBeInTheDocument();

    await user.hover(screen.getByText("Running..."));
    await waitFor(() => {
      expect(
        screen.getByText(/Fleet is running the script./i)
      ).toBeInTheDocument();
    });

    // Not clickable
    expect(
      screen.queryByRole("button", { name: /running/i })
    ).not.toBeInTheDocument();
  });

  it("renders 'Run (pending)' for a script-only package with tooltip if host is offline", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: "pending_install",
            package: testSoftwarePackage,
            source: "sh_packages",
          }),
          ui_status: "pending_script",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    expect(
      screen.getByRole("button", { name: /Run \(pending\)/i })
    ).toBeInTheDocument();
    expect(screen.getByTestId("pending-icon")).toBeInTheDocument();

    await user.hover(screen.getByText("Run (pending)"));
    await waitFor(() => {
      expect(
        screen.getByText(/Fleet will run the script/i)
      ).toBeInTheDocument();
    });
  });

  it("renders 'Uninstalling...' status with tooltip if host is online", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: "pending_uninstall",
            package: createMockHostSoftwarePackage({
              last_uninstall: {
                script_execution_id: "123-abc",
                uninstalled_at: "2022-01-01T12:00:00Z",
              },
            }),
          }),
          ui_status: "uninstalling",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
        isHostOnline
      />
    );

    expect(screen.getByText("Uninstalling...")).toBeInTheDocument();
    expect(screen.getByTestId("spinner")).toBeInTheDocument();

    await user.hover(screen.getByText("Uninstalling..."));
    await waitFor(() => {
      expect(
        screen.getByText(/Fleet is uninstalling software./i)
      ).toBeInTheDocument();
    });

    // Not clickable
    expect(
      screen.queryByRole("button", { name: /uninstalling/i })
    ).not.toBeInTheDocument();
  });

  it("renders 'Uninstall (pending)' status with tooltip if host is offline", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: "pending_uninstall",
            package: createMockHostSoftwarePackage({
              last_uninstall: {
                script_execution_id: "123-abc",
                uninstalled_at: "2022-01-01T12:00:00Z",
              },
            }),
          }),
          ui_status: "pending_uninstall",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    expect(
      screen.getByRole("button", { name: /Uninstall \(pending\)/i })
    ).toBeInTheDocument();
    expect(screen.getByTestId("pending-icon")).toBeInTheDocument();

    await user.hover(screen.getByText("Uninstall (pending)"));
    await waitFor(() => {
      expect(
        screen.getByText(/Fleet will uninstall software/i)
      ).toBeInTheDocument();
    });
  });

  it("renders 'Failed' status with tooltip", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: "failed_install",
            package: testSoftwarePackage,
          }),
          ui_status: "failed_install",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    expect(screen.getByRole("button", { name: /Failed/i })).toBeInTheDocument();
    expect(screen.getByTestId("error-icon")).toBeInTheDocument();

    await user.hover(screen.getByText("Failed"));
    await waitFor(() => {
      expect(
        screen.getByText(/Software failed to install/i)
      ).toBeInTheDocument();
    });
  });

  it("renders 'Patch skipped' status with tooltip and opens install details on click", async () => {
    const onShowInstallDetails = jest.fn();
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: "failed_install",
            skipped_install: true,
            package: testSoftwarePackage,
          }),
          ui_status: "skipped_install",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={onShowInstallDetails}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    const button = screen.getByRole("button", { name: /patch skipped/i });
    expect(button).toBeInTheDocument();
    expect(screen.getByTestId("error-icon")).toBeInTheDocument();

    await user.hover(button);
    await waitFor(() => {
      expect(screen.getByText(/The app was open/i)).toBeInTheDocument();
    });

    await user.click(button);
    expect(onShowInstallDetails).toHaveBeenCalledTimes(1);
  });

  it("renders 'Failed' for a script-only package that failed to run", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: "failed_install",
            package: testSoftwarePackage,
            source: "sh_packages",
          }),
          ui_status: "failed_script",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    expect(screen.getByRole("button", { name: /Failed/i })).toBeInTheDocument();
    expect(screen.getByTestId("error-icon")).toBeInTheDocument();

    await user.hover(screen.getByText(/Failed/));
    await waitFor(() => {
      expect(screen.getByText(/The script failed to run/i)).toBeInTheDocument();
    });
  });

  it("renders 'Failed (uninstall)' status with tooltip", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: "failed_uninstall",
            package: createMockHostSoftwarePackage({
              last_uninstall: {
                script_execution_id: "123-abc",
                uninstalled_at: "2022-01-01T12:00:00Z",
              },
            }),
          }),
          ui_status: "failed_uninstall",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    expect(
      screen.getByRole("button", { name: /Failed \(uninstall\)/i })
    ).toBeInTheDocument();
    expect(screen.getByTestId("error-icon")).toBeInTheDocument();

    await user.hover(screen.getByText("Failed (uninstall)"));
    await waitFor(() => {
      expect(
        screen.getByText(/Software failed to uninstall/i)
      ).toBeInTheDocument();
    });
  });

  it("renders 'Installed' with failed install tooltip for failed_install_installed", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: "failed_install",
            package: createMockHostSoftwarePackage({
              last_install: {
                installed_at: "2022-01-01T12:00:00Z",
              } as any,
            }),
          }),
          ui_status: "failed_install_installed",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    expect(
      screen.getByRole("button", { name: /Installed/i })
    ).toBeInTheDocument();
    expect(screen.getByTestId("success-icon")).toBeInTheDocument();

    await user.hover(screen.getByText("Installed"));
    await waitFor(() => {
      // Core failure message
      expect(
        screen.getByText(/Software failed to install/i)
      ).toBeInTheDocument();
    });
  });

  it("renders 'Installed' with failed uninstall tooltip for failed_uninstall_installed", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: "failed_uninstall",
            package: createMockHostSoftwarePackage({
              last_uninstall: {
                script_execution_id: "123-abc",
                uninstalled_at: "2022-01-01T12:00:00Z",
              },
            }),
          }),
          ui_status: "failed_uninstall_installed",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    expect(
      screen.getByRole("button", { name: /Installed/i })
    ).toBeInTheDocument();
    expect(screen.getByTestId("success-icon")).toBeInTheDocument();

    await user.hover(screen.getByText("Installed"));
    await waitFor(() => {
      // Core failure message
      expect(
        screen.getByText(/Software failed to uninstall/i)
      ).toBeInTheDocument();
      // Ensure the “to uninstall again” part of the tooltip is present
      expect(screen.getByText(/to uninstall again/i)).toBeInTheDocument();
    });
  });

  it("renders 'Failed' with failure tooltip for failed_install_update_available", async () => {
    const onShowInstallDetails = jest.fn();
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: "failed_install",
            package: testSoftwarePackage,
          }),
          ui_status: "failed_install_update_available",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={onShowInstallDetails}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );
    const failedButton = screen.getByRole("button", { name: /Failed/i });
    expect(failedButton).toBeInTheDocument();
    expect(screen.getByTestId("error-icon")).toBeInTheDocument();

    await user.hover(screen.getByText("Failed"));
    await waitFor(() => {
      expect(screen.getByText(/failed to install/i)).toBeInTheDocument();
    });

    failedButton.click();
    expect(onShowInstallDetails).toHaveBeenCalled();
  });

  it("renders 'Update available' with failed uninstall tooltip for failed_uninstall_update_available", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: "failed_uninstall",
            package: createMockHostSoftwarePackage({
              last_uninstall: {
                script_execution_id: "123-abc",
                uninstalled_at: "2022-01-01T12:00:00Z",
              },
            }),
          }),
          ui_status: "failed_uninstall_update_available",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );
    expect(
      screen.getByRole("button", { name: /Update available/i })
    ).toBeInTheDocument();
    expect(screen.getByTestId("error-icon")).toBeInTheDocument();

    await user.hover(screen.getByText("Update available"));
    await waitFor(() => {
      expect(screen.getByText(/to uninstall again/i)).toBeInTheDocument();
    });
  });

  it("renders 'Update available' for status null but update_available", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: null,
            package: testSoftwarePackage,
          }),
          ui_status: "update_available",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );
    expect(
      screen.getByRole("button", { name: /Update available/i })
    ).toBeInTheDocument();
    expect(screen.getByTestId("error-icon")).toBeInTheDocument();

    await user.hover(screen.getByText("Update available"));
    await waitFor(() => {
      expect(
        screen.getByText(/Fleet can update software/i)
      ).toBeInTheDocument();
    });
  });

  it("renders 'Updating' for status pending_install but update_available", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: "pending_install",
            package: testSoftwarePackage,
          }),
          ui_status: "updating",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
        isHostOnline
      />
    );

    await user.hover(screen.getByText("Updating..."));
    await waitFor(() => {
      expect(
        screen.getByText(/Fleet is updating software./i)
      ).toBeInTheDocument();
    });

    // Not clickable
    expect(
      screen.queryByRole("button", { name: /updating/i })
    ).not.toBeInTheDocument();
  });

  it("renders 'Update (pending)' status with tooltip if host is offline", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: "pending_install",
            package: testSoftwarePackage,
          }),
          ui_status: "pending_update",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    expect(
      screen.getByRole("button", { name: /Update \(pending\)/i })
    ).toBeInTheDocument();
    expect(screen.getByTestId("pending-icon")).toBeInTheDocument();

    await user.hover(screen.getByText("Update (pending)"));
    await waitFor(() => {
      expect(
        screen.getByText(/Fleet will update software/i)
      ).toBeInTheDocument();
    });
  });

  it("renders '---' for package available for install", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: null,
            package: testSoftwarePackage,
          }),
          ui_status: "uninstalled",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    expect(screen.getByText("---")).toBeInTheDocument();

    await user.hover(screen.getByText("---"));
    await waitFor(() => {
      expect(screen.getByText(/can be/i)).toBeInTheDocument();
      expect(screen.getByText(/installed/i)).toBeInTheDocument();
    });

    // Not clickable
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it("renders '---' for App Store app that's available for install", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: null,
            package: { ...testSoftwarePackage, self_service: false },
          }),
          ui_status: "uninstalled",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    expect(screen.getByText("---")).toBeInTheDocument();

    await user.hover(screen.getByText("---"));
    await waitFor(() => {
      expect(screen.getByText(/can be/i)).toBeInTheDocument();
      expect(screen.getByText(/installed/i)).toBeInTheDocument();
    });

    // Not clickable
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it("renders '---' for a script-only package available for run", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: null,
            package: testSoftwarePackage,
            source: "sh_packages",
          }),
          ui_status: "never_ran_script",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    expect(screen.getByText("---")).toBeInTheDocument();

    await user.hover(screen.getByText("---"));
    await waitFor(() => {
      expect(screen.getByText(/can be run on the host/i)).toBeInTheDocument();
    });

    // Not clickable
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it("renders '---' even for package with self_service true", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: null,
            package: {
              ...testSoftwarePackage,
              name: "SelfService Software",
              self_service: true,
            },
          }),
          ui_status: "uninstalled",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    expect(screen.getAllByText("---").length).toBeGreaterThan(0);

    await user.hover(screen.getAllByText("---")[0]);
    await waitFor(() => {
      expect(screen.getByText(/can be/i)).toBeInTheDocument();
      expect(screen.getByText(/installed/i)).toBeInTheDocument();
    });

    // Not clickable
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it("renders '---' even for App Store app with self_service true", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: null,
            app_store_app: createMockHostAppStoreApp({ self_service: true }),
          }),
          ui_status: "uninstalled",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    expect(screen.getAllByText("---").length).toBeGreaterThan(0);

    await user.hover(screen.getAllByText("---")[0]);
    await waitFor(() => {
      expect(screen.getByText(/Mock Software/i)).toBeInTheDocument();
      expect(screen.getByText(/can be/i)).toBeInTheDocument();
    });

    // Not clickable
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it("omits 'Actions >' from the empty-status tooltip for App Store apps", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: null,
            app_store_app: createMockHostAppStoreApp({ self_service: true }),
          }),
          ui_status: "uninstalled",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    await user.hover(screen.getAllByText("---")[0]);
    await waitFor(() => {
      expect(screen.getByText(/Install/)).toBeInTheDocument();
    });
    expect(screen.queryByText(/Actions/)).not.toBeInTheDocument();
  });

  it("omits 'Actions >' from the empty-status tooltip for packages", async () => {
    const { user } = renderWithSetup(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: null,
            package: testSoftwarePackage,
          }),
          ui_status: "uninstalled",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    await user.hover(screen.getByText("---"));
    await waitFor(() => {
      expect(screen.getByText(/can be/i)).toBeInTheDocument();
    });
    expect(screen.queryByText(/Actions/)).not.toBeInTheDocument();
  });

  it("renders placeholder for missing status and packages", () => {
    render(
      <InstallStatusCell
        software={{
          ...createMockHostSoftware({
            status: null,
            app_store_app: null,
            package: null,
          }),
          ui_status: "uninstalled",
        }}
        onShowUpdateDetails={noop}
        onShowInstallDetails={noop}
        onShowIpaInstallDetails={noop}
        onShowScriptDetails={noop}
        onShowUninstallDetails={noop}
        onShowVPPInstallDetails={noop}
      />
    );

    expect(screen.getByText("---")).toBeInTheDocument();

    // Not clickable
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });
});
