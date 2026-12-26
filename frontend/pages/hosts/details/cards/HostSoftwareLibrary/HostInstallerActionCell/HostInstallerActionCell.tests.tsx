import { render, screen, waitFor } from "@testing-library/react";
import { noop } from "lodash";
import React from "react";

import {
  createMockHostAppStoreApp,
  createMockHostSoftware,
  createMockHostSoftwarePackage,
  DEFAULT_INSTALLED_VERSION,
} from "__mocks__/hostMock";
import { createMockAppStoreApp } from "__mocks__/softwareMock";
import { IHostAppStoreApp } from "interfaces/software";
import { renderWithSetup } from "test/test-utils";

import {
  getActionButtonState,
  HostInstallerActionCell,
} from "./HostInstallerActionCell";

const mockSoftwarePackage = createMockHostSoftwarePackage();
const mockAppStoreApp = createMockHostAppStoreApp();

describe("getButtonActionState helper function", () => {
  it("disables both buttons and sets tooltips when host scripts are off and not an app store app", () => {
    const result = getActionButtonState({
      hostScriptsEnabled: false,
      status: null,
      appStoreApp: null,
      softwareId: 1,
      softwarePackage: mockSoftwarePackage,
      hostMDMEnrolled: false,
      installedVersionsDetected: true,
    });

    expect(result).toEqual({
      installDisabled: true,
      installTooltip: "To install, turn on host scripts.",
      uninstallDisabled: true,
      uninstallTooltip: "To uninstall, turn on host scripts.",
      moreDisabled: false,
    });
  });

  it("disables both buttons when status is pending_install", () => {
    const result = getActionButtonState({
      hostScriptsEnabled: true,
      status: "pending_install",
      appStoreApp: null,
      softwareId: 1,
      softwarePackage: mockSoftwarePackage,
      hostMDMEnrolled: true,
      installedVersionsDetected: false,
    });

    expect(result.installDisabled).toBe(true);
    expect(result.uninstallDisabled).toBe(true);
  });

  it("disables both buttons when status is pending_uninstall", () => {
    const result = getActionButtonState({
      hostScriptsEnabled: true,
      status: "pending_uninstall",
      appStoreApp: null,
      softwareId: 1,
      softwarePackage: mockSoftwarePackage,
      hostMDMEnrolled: true,
      installedVersionsDetected: true,
    });

    expect(result.installDisabled).toBe(true);
    expect(result.uninstallDisabled).toBe(true);
  });

  it("disables uninstall button for app store app", () => {
    const result = getActionButtonState({
      hostScriptsEnabled: true,
      status: null,
      appStoreApp: mockAppStoreApp,
      softwareId: 1,
      softwarePackage: null,
      hostMDMEnrolled: true,
      installedVersionsDetected: true,
    });

    expect(result.uninstallDisabled).toBe(true);
    expect(result.installDisabled).toBe(false);
  });

  it("disables install button and sets tooltip for app store app if not enrolled in MDM", () => {
    const result = getActionButtonState({
      hostScriptsEnabled: true,
      status: null,
      appStoreApp: mockAppStoreApp,
      softwareId: 1,
      softwarePackage: null,
      hostMDMEnrolled: false,
      installedVersionsDetected: false,
    });

    expect(result.installDisabled).toBe(true);
    expect(result.installTooltip).toBe(
      "To install, turn on MDM for this host."
    );
    expect(result.uninstallDisabled).toBe(true);
  });

  it("returns enabled buttons when all conditions are good", () => {
    const result = getActionButtonState({
      hostScriptsEnabled: true,
      status: null,
      appStoreApp: null,
      softwareId: 1,
      softwarePackage: mockSoftwarePackage,
      hostMDMEnrolled: true,
      installedVersionsDetected: true,
    });

    expect(result.installDisabled).toBe(false);
    expect(result.uninstallDisabled).toBe(false);
    expect(result.installTooltip).toBeUndefined();
    expect(result.uninstallTooltip).toBeUndefined();
  });
  it("returns enabled buttons and no tooltips for isMyDevicePage", () => {
    const result = getActionButtonState({
      hostScriptsEnabled: false, // ignored when isMyDevicePage
      status: null,
      appStoreApp: null,
      softwareId: 1,
      softwarePackage: mockSoftwarePackage,
      hostMDMEnrolled: false,
      isMyDevicePage: true,
      installedVersionsDetected: true,
    });
    expect(result).toEqual({
      installDisabled: false,
      uninstallDisabled: false,
      moreDisabled: false,
    });
  });

  it("disables both buttons and sets tooltips when host scripts are off and package is not IPA/appStore and script versions not detected", () => {
    const result = getActionButtonState({
      hostScriptsEnabled: false,
      status: null,
      appStoreApp: null,
      softwareId: 1,
      softwarePackage: mockSoftwarePackage,
      hostMDMEnrolled: false,
      installedVersionsDetected: false,
    });
    expect(result).toEqual({
      installDisabled: true,
      installTooltip: "To install, turn on host scripts.",
      uninstallDisabled: true,
      uninstallTooltip: "To uninstall, turn on host scripts.",
      moreDisabled: true,
    });
  });

  it("disables install button for IPA/appStore if hostMDMEnrolled is false", () => {
    const result = getActionButtonState({
      hostScriptsEnabled: true,
      status: null,
      appStoreApp: mockAppStoreApp,
      softwareId: 1,
      softwarePackage: mockSoftwarePackage,
      hostMDMEnrolled: false,
      installedVersionsDetected: true,
    });
    expect(result.installDisabled).toBe(true);
    expect(result.uninstallDisabled).toBe(true);
    expect(result.installTooltip).toBe(
      "To install, turn on MDM for this host."
    );
  });

  it("returns enabled buttons and no tooltips for non-IPA, scripts enabled", () => {
    const result = getActionButtonState({
      hostScriptsEnabled: true,
      status: null,
      appStoreApp: null,
      softwareId: 1,
      softwarePackage: mockSoftwarePackage,
      hostMDMEnrolled: true,
      installedVersionsDetected: true,
    });
    expect(result.installDisabled).toBe(false);
    expect(result.uninstallDisabled).toBe(false);
    expect(result.installTooltip).toBeUndefined();
    expect(result.uninstallTooltip).toBeUndefined();
    expect(result.moreDisabled).toBe(false);
  });

  it("returns disabled uninstall and enabled install for IPA/appStore app with MDM enrolled", () => {
    const result = getActionButtonState({
      hostScriptsEnabled: true,
      status: null,
      appStoreApp: mockAppStoreApp,
      softwareId: 1,
      softwarePackage: mockSoftwarePackage,
      hostMDMEnrolled: true,
      installedVersionsDetected: true,
    });
    expect(result.installDisabled).toBe(false);
    expect(result.uninstallDisabled).toBe(true);
    expect(result.installTooltip).toBeUndefined();
    expect(result.uninstallTooltip).toBeUndefined();
  });

  // Microsoft Store apps install via fleetd scripts, not MDM. Script gating
  // applies and the MDM gate does not.
  const msStoreAppStoreApp = createMockHostAppStoreApp({ platform: "windows" });

  it("gates a Microsoft Store app on host scripts, not MDM", () => {
    const scriptsOff = getActionButtonState({
      hostScriptsEnabled: false,
      status: null,
      appStoreApp: msStoreAppStoreApp,
      softwareId: 1,
      softwarePackage: null,
      hostMDMEnrolled: false,
      installedVersionsDetected: false,
    });
    expect(scriptsOff.installDisabled).toBe(true);
    expect(scriptsOff.installTooltip).toBe("To install, turn on host scripts.");

    const scriptsOnMdmOff = getActionButtonState({
      hostScriptsEnabled: true,
      status: null,
      appStoreApp: msStoreAppStoreApp,
      softwareId: 1,
      softwarePackage: null,
      hostMDMEnrolled: false,
      installedVersionsDetected: false,
    });
    expect(scriptsOnMdmOff.installDisabled).toBe(false);
    expect(scriptsOnMdmOff.uninstallDisabled).toBe(false);
    expect(scriptsOnMdmOff.installTooltip).toBeUndefined();
  });

  it.each(["ios", "ipados", "tvos"] as const)(
    "doesn't need host scripts to install an in-house app on %s",
    (platform) => {
      const result = getActionButtonState({
        hostScriptsEnabled: false,
        softwareId: 1,
        status: null,
        softwarePackage: createMockHostSoftwarePackage({ platform }),
        appStoreApp: null,
        hostMDMEnrolled: true,
        installedVersionsDetected: false,
      });
      expect(result.installDisabled).toBe(false);
      expect(result.installTooltip).toBeUndefined();
      expect(result.uninstallDisabled).toBe(true);
    }
  );
});

describe("HostInstallerActionCell component", () => {
  const baseClass = "test";
  const defaultSoftware = createMockHostSoftware();

  it("renders enabled reinstall and uninstall buttons for an installed software", () => {
    render(
      <HostInstallerActionCell
        software={{ ...defaultSoftware, ui_status: "installed" }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );

    // Install button
    const installBtn = screen.getByTestId(`${baseClass}__install-button--test`);
    expect(installBtn).toHaveTextContent("Reinstall");
    expect(screen.getByTestId("retry-icon")).toBeInTheDocument();
    expect(installBtn.closest("button")).not.toBeDisabled();

    // Uninstall button
    const uninstallBtn = screen.getByTestId(
      `${baseClass}__uninstall-button--test`
    );
    expect(uninstallBtn).toHaveTextContent("Uninstall");
    expect(screen.getByTestId("trash-icon")).toBeInTheDocument();
    expect(uninstallBtn.closest("button")).not.toBeDisabled();
  });

  it("disables install button when host scripts are not enabled", () => {
    render(
      <HostInstallerActionCell
        software={{ ...defaultSoftware, ui_status: "installed" }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled={false}
        hostMDMEnrolled={false}
      />
    );

    const installBtn = screen.getByTestId(`${baseClass}__install-button--test`);
    expect(installBtn.closest("button")).toBeDisabled();
  });

  it("does not render uninstall button for app store app", () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          package: null,
          app_store_app: mockAppStoreApp,
          ui_status: "installed",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );

    expect(
      screen.queryByTestId(`${baseClass}__uninstall-button--test`)
    ).toBeNull();
    expect(screen.queryByTestId("trash-icon")).not.toBeInTheDocument();
  });

  it("does not render uninstall button if no softwarePackage", () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          ui_status: "installed",
          package: null,
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );

    expect(
      screen.queryByTestId(`${baseClass}__uninstall-button--test`)
    ).toBeNull();
    expect(screen.queryByTestId("trash-icon")).not.toBeInTheDocument();
  });

  it("updates button text/icon when status changes to non-pending", () => {
    const { rerender } = render(
      <HostInstallerActionCell
        software={{
          ...createMockHostSoftware({ installed_versions: [] }),
          status: "pending_install",
          ui_status: "pending_install",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );

    // Should show initial text
    expect(
      screen.getByTestId(`${baseClass}__install-button--test`)
    ).toHaveTextContent("Install");
    expect(screen.getByTestId("install-icon")).toBeInTheDocument();

    expect(
      screen.queryByTestId(`${baseClass}__uninstall-button--test`)
    ).toBeNull();
    expect(screen.queryByTestId("trash-icon")).not.toBeInTheDocument();

    // Change status to installed
    rerender(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          status: "installed",
          ui_status: "installed",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );

    // Should update text
    expect(
      screen.getByTestId(`${baseClass}__install-button--test`)
    ).toHaveTextContent("Reinstall");
    expect(screen.getByTestId("retry-icon")).toBeInTheDocument();

    expect(
      screen.getByTestId(`${baseClass}__uninstall-button--test`)
    ).toHaveTextContent("Uninstall");
    expect(screen.getByTestId("trash-icon")).toBeInTheDocument();
  });

  it("shows tooltip on disabled install button for MDM enrollment", async () => {
    const { user } = renderWithSetup(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          app_store_app: mockAppStoreApp,
          ui_status: "installed",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled={false}
      />
    );
    const btn = screen.getByTestId(`${baseClass}__install-button--test`);
    await user.hover(btn);
    await waitFor(() => {
      expect(
        screen.getByText(/To install, turn on MDM for this host/)
      ).toBeInTheDocument();
    });
  });

  it('renders correct retry/reinstall for "failed_install" with installed_versions', () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          status: "failed_install",
          ui_status: "failed_install_installed",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );
    const installBtn = screen.getByTestId(`${baseClass}__install-button--test`);
    expect(screen.getByTestId("retry-icon")).toBeInTheDocument();
    expect(installBtn).toHaveTextContent("Retry");

    const uninstallBtn = screen.getByTestId(
      `${baseClass}__uninstall-button--test`
    );
    expect(screen.getByTestId("trash-icon")).toBeInTheDocument();
    expect(uninstallBtn).toHaveTextContent("Uninstall");
  });

  it("renders Install and no Uninstall when the only inventoried copy is fleetd's own under /opt/orbit", () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          status: null,
          ui_status: "uninstalled",
          installed_versions: [
            {
              ...DEFAULT_INSTALLED_VERSION,
              installed_paths: ["/opt/orbit/bin/mock/mock.app"],
            },
          ],
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );
    const installBtn = screen.getByTestId(`${baseClass}__install-button--test`);
    expect(installBtn).toHaveTextContent("Install");
    expect(installBtn).not.toHaveTextContent("Reinstall");
    expect(
      screen.queryByTestId(`${baseClass}__uninstall-button--test`)
    ).toBeNull();
  });

  it('renders retry and no uninstall for "failed_install" with no installed_versions', () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          status: "failed_install",
          ui_status: "failed_install",
          package: null,
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );
    const installBtn = screen.getByTestId(`${baseClass}__install-button--test`);
    expect(screen.getByTestId("retry-icon")).toBeInTheDocument();
    expect(installBtn).toHaveTextContent("Retry");
    // Uninstall does not exist
    expect(
      screen.queryByTestId(`${baseClass}__uninstall-button--test`)
    ).toBeNull();
    expect(screen.queryByTestId("trash-icon")).toBeNull();
  });

  it('renders correct icons/text for "failed_install_update_available" with installed_versions', () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          status: "failed_install",
          ui_status: "failed_install_update_available",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );
    const installBtn = screen.getByTestId(`${baseClass}__install-button--test`);
    expect(screen.getByTestId("retry-icon")).toBeInTheDocument();
    expect(installBtn).toHaveTextContent("Retry");
    const uninstallBtn = screen.getByTestId(
      `${baseClass}__uninstall-button--test`
    );
    expect(screen.getByTestId("trash-icon")).toBeInTheDocument();
    expect(uninstallBtn).toHaveTextContent("Uninstall");
  });

  it('renders Reinstall and Retry uninstall for "failed_uninstall" with installed_versions', () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          status: "failed_uninstall",
          ui_status: "failed_uninstall_installed",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );
    // Both reinstall and retry uninstall have the same icon
    const retryIcons = screen.getAllByTestId("retry-icon");
    expect(retryIcons).toHaveLength(2);

    const installBtn = screen.getByTestId(`${baseClass}__install-button--test`);
    expect(installBtn).toHaveTextContent("Reinstall");
    const uninstallBtn = screen.getByTestId(
      `${baseClass}__uninstall-button--test`
    );
    expect(uninstallBtn).toHaveTextContent("Retry uninstall");
  });

  it('renders Reinstall with no Uninstall button for "failed_uninstall" with no installed_versions', () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          status: "failed_uninstall",
          ui_status: "failed_uninstall",
          package: null,
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );
    const installBtn = screen.getByTestId(`${baseClass}__install-button--test`);
    expect(screen.getByTestId("retry-icon")).toBeInTheDocument();
    expect(installBtn).toHaveTextContent("Reinstall");

    expect(
      screen.queryByTestId(`${baseClass}__uninstall-button--test`)
    ).toBeNull();
  });

  it('renders Reinstall and Retry Uninstall for "failed_uninstall_update_available" with installed_versions', () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          status: "failed_uninstall",
          ui_status: "failed_uninstall_update_available",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );
    expect(screen.getByTestId("update-icon")).toBeInTheDocument();
    expect(screen.getByTestId("retry-icon")).toBeInTheDocument();

    const installBtn = screen.getByTestId(`${baseClass}__install-button--test`);
    expect(installBtn).toHaveTextContent("Update");
    const uninstallBtn = screen.getByTestId(
      `${baseClass}__uninstall-button--test`
    );
    expect(uninstallBtn).toHaveTextContent("Retry uninstall");
  });

  it('renders Update and Uninstall and disables action buttons for "updating"', () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          status: "pending_install",
          ui_status: "updating",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );
    const installBtn = screen.getByTestId(`${baseClass}__install-button--test`);
    expect(screen.getByTestId("update-icon")).toBeInTheDocument();
    expect(installBtn).toHaveTextContent("Update");
    expect(installBtn.closest("button")).toBeDisabled();

    const uninstallBtn = screen.getByTestId(
      `${baseClass}__uninstall-button--test`
    );
    expect(screen.getByTestId("trash-icon")).toBeInTheDocument();
    expect(uninstallBtn).toHaveTextContent("Uninstall");
    expect(uninstallBtn.closest("button")).toBeDisabled();
  });

  it('renders Update and Uninstall and disables action buttons for "pending_update"', () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          status: "pending_install",
          ui_status: "pending_update",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );
    const installBtn = screen.getByTestId(`${baseClass}__install-button--test`);
    expect(screen.getByTestId("update-icon")).toBeInTheDocument();
    expect(installBtn).toHaveTextContent("Update");
    expect(installBtn.closest("button")).toBeDisabled();

    const uninstallBtn = screen.getByTestId(
      `${baseClass}__uninstall-button--test`
    );
    expect(screen.getByTestId("trash-icon")).toBeInTheDocument();
    expect(uninstallBtn).toHaveTextContent("Uninstall");
    expect(uninstallBtn.closest("button")).toBeDisabled();
  });

  it('renders Update and Uninstall for "update_available" ui_status', () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          status: "installed",
          ui_status: "update_available",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );

    const installBtn = screen.getByTestId(`${baseClass}__install-button--test`);
    expect(installBtn).toHaveTextContent("Update");
    expect(screen.getByTestId("update-icon")).toBeInTheDocument();
    expect(installBtn.closest("button")).not.toBeDisabled();

    const uninstallBtn = screen.getByTestId(
      `${baseClass}__uninstall-button--test`
    );
    expect(uninstallBtn).toHaveTextContent("Uninstall");
    expect(screen.getByTestId("trash-icon")).toBeInTheDocument();
    expect(uninstallBtn.closest("button")).not.toBeDisabled();
  });

  it('renders Update (not Install) for "skipped_install" ui_status — the label column shows "Patch skipped", but the action is still a deferred update', () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          status: "failed_install",
          skipped_install: true,
          ui_status: "skipped_install",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );

    const installBtn = screen.getByTestId(`${baseClass}__install-button--test`);
    expect(installBtn).toHaveTextContent("Update");
    expect(screen.getByTestId("update-icon")).toBeInTheDocument();
    expect(installBtn.closest("button")).not.toBeDisabled();
  });

  it('renders Reinstall and Uninstall for "uninstalling" ui_status', () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          status: "pending_uninstall",
          ui_status: "uninstalling",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );

    const installBtn = screen.getByTestId(`${baseClass}__install-button--test`);
    expect(installBtn).toHaveTextContent("Reinstall");
    expect(screen.getByTestId("retry-icon")).toBeInTheDocument();
    expect(installBtn.closest("button")).toBeDisabled();

    const uninstallBtn = screen.getByTestId(
      `${baseClass}__uninstall-button--test`
    );
    expect(uninstallBtn).toHaveTextContent("Uninstall");
    expect(screen.getByTestId("trash-icon")).toBeInTheDocument();
    expect(uninstallBtn.closest("button")).toBeDisabled();
  });

  it('renders Reinstall and Uninstall for "pending_uninstall" ui_status', () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          status: "pending_uninstall",
          ui_status: "pending_uninstall",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );

    const installBtn = screen.getByTestId(`${baseClass}__install-button--test`);
    expect(installBtn).toHaveTextContent("Reinstall");
    expect(screen.getByTestId("retry-icon")).toBeInTheDocument();
    expect(installBtn.closest("button")).toBeDisabled();

    const uninstallBtn = screen.getByTestId(
      `${baseClass}__uninstall-button--test`
    );
    expect(uninstallBtn).toHaveTextContent("Uninstall");
    expect(screen.getByTestId("trash-icon")).toBeInTheDocument();
    expect(uninstallBtn.closest("button")).toBeDisabled();
  });
  it("renders Reinstall and Uninstall buttons for tgz package with no installed_versions", () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          source: "tgz_packages",
          ui_status: "installed",
          status: "installed",
          package: mockSoftwarePackage,
          installed_versions: [], // no versions ever show for tgz packages
          app_store_app: null,
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );

    const installBtn = screen.getByTestId(`${baseClass}__install-button--test`);
    expect(installBtn).toHaveTextContent("Reinstall");
    expect(screen.getByTestId("retry-icon")).toBeInTheDocument();
    expect(installBtn.closest("button")).toBeEnabled();

    const uninstallBtn = screen.getByTestId(
      `${baseClass}__uninstall-button--test`
    );
    expect(uninstallBtn).toHaveTextContent("Uninstall");
    expect(screen.getByTestId("trash-icon")).toBeInTheDocument();
    expect(uninstallBtn.closest("button")).toBeEnabled();
  });
  it("renders disabled Reinstall and disabled Uninstall buttons for tgz package with no installed_versions when uninstall pending", () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          source: "tgz_packages",
          ui_status: "pending_uninstall",
          status: "pending_uninstall",
          package: mockSoftwarePackage,
          installed_versions: [], // no versions ever show for tgz packages
          app_store_app: null,
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );

    const installBtn = screen.getByTestId(`${baseClass}__install-button--test`);
    expect(installBtn).toHaveTextContent("Reinstall");
    expect(screen.getByTestId("retry-icon")).toBeInTheDocument();
    expect(installBtn.closest("button")).toBeDisabled();

    const uninstallBtn = screen.getByTestId(
      `${baseClass}__uninstall-button--test`
    );
    expect(uninstallBtn).toHaveTextContent("Uninstall");
    expect(screen.getByTestId("trash-icon")).toBeInTheDocument();
    expect(uninstallBtn.closest("button")).toBeDisabled();
  });
  it("renders Reinstall and Retry uninstall buttons for tgz package with no installed_versions when uninstall failed", () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          source: "tgz_packages",
          ui_status: "failed_uninstall",
          status: "failed_uninstall",
          package: mockSoftwarePackage,
          installed_versions: [], // no versions ever show for tgz packages
          app_store_app: null,
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );

    const installBtn = screen.getByTestId(`${baseClass}__install-button--test`);
    expect(installBtn).toHaveTextContent("Reinstall");
    expect(installBtn.closest("button")).toBeEnabled();

    const uninstallBtn = screen.getByTestId(
      `${baseClass}__uninstall-button--test`
    );
    expect(uninstallBtn).toHaveTextContent("Retry uninstall");
    expect(uninstallBtn.closest("button")).toBeEnabled();

    // Both reinstall and retry uninstall have the same icon
    const retryIcons = screen.getAllByTestId("retry-icon");
    expect(retryIcons).toHaveLength(2);
  });

  it.each([["installed" as const], ["recently_installed" as const]])(
    "renders enabled Uninstall when ui_status is %s but installed_versions is empty (title-id mismatch, fleet#42026)",
    (uiStatus) => {
      render(
        <HostInstallerActionCell
          software={{
            ...defaultSoftware,
            status: "installed",
            ui_status: uiStatus,
            package: mockSoftwarePackage,
            installed_versions: [],
            app_store_app: null,
          }}
          onClickInstallAction={noop}
          onClickUninstallAction={noop}
          baseClass={baseClass}
          hostScriptsEnabled
          hostMDMEnrolled
        />
      );

      const uninstallBtn = screen.getByTestId(
        `${baseClass}__uninstall-button--test`
      );
      expect(uninstallBtn).toHaveTextContent("Uninstall");
      expect(uninstallBtn.closest("button")).toBeEnabled();
    }
  );

  // .tgz and script-only installers may be uploaded without an uninstall
  // script; gate the Uninstall action on has_uninstall_script.
  it("does not render Uninstall for a tgz package without an uninstall script", () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          source: "tgz_packages",
          ui_status: "installed",
          status: "installed",
          package: createMockHostSoftwarePackage({
            has_uninstall_script: false,
          }),
          installed_versions: [],
          app_store_app: null,
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );

    expect(
      screen.queryByTestId(`${baseClass}__uninstall-button--test`)
    ).toBeNull();
  });

  it.each([
    ["sh_packages" as const],
    ["ps1_packages" as const],
    ["py_packages" as const],
  ])(
    "renders enabled Uninstall for a %s script package that has ran and has an uninstall script",
    (source) => {
      render(
        <HostInstallerActionCell
          software={{
            ...defaultSoftware,
            source,
            status: "installed",
            ui_status: "ran_script",
            package: mockSoftwarePackage,
            installed_versions: [],
            app_store_app: null,
          }}
          onClickInstallAction={noop}
          onClickUninstallAction={noop}
          baseClass={baseClass}
          hostScriptsEnabled
          hostMDMEnrolled
        />
      );

      const uninstallBtn = screen.getByTestId(
        `${baseClass}__uninstall-button--test`
      );
      expect(uninstallBtn).toHaveTextContent("Uninstall");
      expect(uninstallBtn.closest("button")).toBeEnabled();
    }
  );

  it("does not render Uninstall for a script package with no uninstall script", () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          source: "ps1_packages",
          status: "installed",
          ui_status: "ran_script",
          package: createMockHostSoftwarePackage({
            has_uninstall_script: false,
          }),
          installed_versions: [],
          app_store_app: null,
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );

    expect(
      screen.queryByTestId(`${baseClass}__uninstall-button--test`)
    ).toBeNull();
  });

  it("does not render Uninstall for a script package that never ran, even with an uninstall script", () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          source: "sh_packages",
          status: null,
          ui_status: "never_ran_script",
          package: mockSoftwarePackage,
          installed_versions: [],
          app_store_app: null,
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
      />
    );

    expect(
      screen.queryByTestId(`${baseClass}__uninstall-button--test`)
    ).toBeNull();
  });

  // Parent returns false on API error (see HostSoftwareLibrary.onClick*Action).
  // Without the child re-enable, the row's optimistic pending state persists
  // and the user has to refresh.
  it.each([
    ["uninstall" as const, "installed" as const],
    ["install" as const, "failed_install" as const],
  ])(
    "re-enables the %s button after an API failure",
    async (action, uiStatus) => {
      const failing = jest.fn().mockResolvedValue(false);
      const { user } = renderWithSetup(
        <HostInstallerActionCell
          software={{ ...defaultSoftware, ui_status: uiStatus }}
          onClickInstallAction={action === "install" ? failing : noop}
          onClickUninstallAction={action === "uninstall" ? failing : noop}
          baseClass={baseClass}
          hostScriptsEnabled
          hostMDMEnrolled
        />
      );

      const btn = screen.getByTestId(`${baseClass}__${action}-button--test`);
      await user.click(btn);

      expect(failing).toHaveBeenCalled();
      await waitFor(() => {
        expect(btn.closest("button")).toBeEnabled();
      });
    }
  );
});

describe("HostInstallerActionCell dropdown on My Device page", () => {
  const baseClass = "test";
  const defaultSoftware = createMockHostSoftware();

  it("renders dropdown with Uninstall option when on My Device Page", async () => {
    const { user } = renderWithSetup(
      <HostInstallerActionCell
        software={{ ...defaultSoftware, ui_status: "installed" }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
        isMyDevicePage
      />
    );

    expect(
      screen.getByTestId(`${baseClass}__install-button--test`)
    ).toBeInTheDocument(); // Install button is always rendered
    const moreDropdown = screen.getByText("More");
    await user.click(moreDropdown);
    expect(screen.getByText("Uninstall")).toBeInTheDocument();
  });

  it("renders dropdown with 'How to open' option for apps/programs", async () => {
    const { user } = renderWithSetup(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          source: "apps",
          ui_status: "installed",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        onClickOpenInstructionsAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
        isMyDevicePage
      />
    );

    const moreDropdown = screen.getByText("More");
    await user.click(moreDropdown);
    expect(screen.getByText("How to open")).toBeInTheDocument();
  });

  it("does not render dropdown when no extra actions available", () => {
    render(
      <HostInstallerActionCell
        software={{
          ...createMockHostSoftware({
            package: null,
            app_store_app: createMockAppStoreApp({
              version: "",
            }) as IHostAppStoreApp,
          }),
          ui_status: "installed", // no uninstall for iOS devices
          source: "ios_apps", // no instructions for iOS devices
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
        isMyDevicePage
      />
    );

    expect(screen.queryByText("More")).not.toBeInTheDocument();
  });

  it("calls the proper callback when selecting uninstall option from dropdown", async () => {
    const onClickUninstallAction = jest.fn();
    const { user } = renderWithSetup(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          ui_status: "installed",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={onClickUninstallAction}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
        isMyDevicePage
      />
    );

    const moreDropdown = screen.getByText("More");
    await user.click(moreDropdown);
    await user.click(screen.getByText("Uninstall"));

    expect(onClickUninstallAction).toHaveBeenCalledTimes(1);
  });

  it("calls the proper callback when selecting 'How to open' option from dropdown", async () => {
    const onClickOpenInstructionsAction = jest.fn();
    const { user } = renderWithSetup(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          source: "programs",
          ui_status: "installed",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        onClickOpenInstructionsAction={onClickOpenInstructionsAction}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
        isMyDevicePage
      />
    );

    const moreDropdown = screen.getByText("More");
    await user.click(moreDropdown);
    await user.click(screen.getByText("How to open"));

    expect(onClickOpenInstructionsAction).toHaveBeenCalledTimes(1);
  });

  it("disables More dropdown when moreDisabled is true (pending state)", () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          source: "apps",
          ui_status: "pending_install",
          status: "pending_install",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
        isMyDevicePage
      />
    );

    const moreDropdown = screen.getByRole("combobox");
    expect(moreDropdown).toBeDisabled();
  });

  it('does not render "How to open" option for non-"app"/"program" sources like "pkg_packages" but does render "Uninstall"', () => {
    render(
      <HostInstallerActionCell
        software={{
          ...defaultSoftware,
          source: "pkg_packages",
          ui_status: "installed",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
        isMyDevicePage
      />
    );

    expect(screen.queryByText("Uninstall")).toBeInTheDocument();
    expect(screen.queryByText("How to open")).not.toBeInTheDocument();
  });
  it('does not render "Uninstall" option for VPP apps but does render "How to Open"', () => {
    render(
      <HostInstallerActionCell
        software={{
          ...createMockHostSoftware({
            package: null,
            app_store_app: createMockHostAppStoreApp(),
          }),
          ui_status: "installed",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        onClickOpenInstructionsAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
        isMyDevicePage
      />
    );

    expect(screen.queryByText("Uninstall")).not.toBeInTheDocument();
    expect(screen.queryByText("How to open")).toBeInTheDocument();
  });

  it("renders Reinstall and Uninstall for an installed Microsoft Store app", () => {
    render(
      <HostInstallerActionCell
        software={{
          ...createMockHostSoftware({
            package: null,
            app_store_app: createMockHostAppStoreApp({ platform: "windows" }),
            source: "programs",
          }),
          status: "installed",
          ui_status: "installed",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
      />
    );

    const installBtn = screen.getByTestId(`${baseClass}__install-button--test`);
    expect(installBtn).toHaveTextContent("Reinstall");
    const uninstallBtn = screen.getByTestId(
      `${baseClass}__uninstall-button--test`
    );
    expect(uninstallBtn).toHaveTextContent("Uninstall");
    expect(installBtn.closest("button")).not.toBeDisabled();
    expect(uninstallBtn.closest("button")).not.toBeDisabled();
  });

  it.each([["installed" as const], ["recently_installed" as const]])(
    "renders standalone Uninstall button on My Device when ui_status is %s but installed_versions is empty (title-id mismatch, fleet#42026)",
    (uiStatus) => {
      // installed_versions is empty so canViewOpenInstructions is false; Uninstall surfaces
      // as a standalone button rather than via the More dropdown.
      render(
        <HostInstallerActionCell
          software={{
            ...createMockHostSoftware({
              package: mockSoftwarePackage,
              installed_versions: [],
            }),
            status: "installed",
            ui_status: uiStatus,
          }}
          onClickInstallAction={noop}
          onClickUninstallAction={noop}
          baseClass={baseClass}
          hostScriptsEnabled
          hostMDMEnrolled
          isMyDevicePage
        />
      );

      const uninstallBtn = screen.getByTestId(
        `${baseClass}__uninstall-button--test`
      );
      expect(uninstallBtn).toHaveTextContent("Uninstall");
      expect(uninstallBtn.closest("button")).toBeEnabled();
    }
  );

  it("leaves reinstall/uninstall buttons enabled after clicking Uninstall on My Device (fleet#50856)", async () => {
    // Empty installed_versions surfaces Uninstall as a standalone button rather
    // than under the More dropdown, so we can click it directly in a test.
    const { user } = renderWithSetup(
      <HostInstallerActionCell
        software={{
          ...createMockHostSoftware({
            package: mockSoftwarePackage,
            installed_versions: [],
          }),
          status: "installed",
          ui_status: "installed",
        }}
        onClickInstallAction={noop}
        onClickUninstallAction={noop}
        baseClass={baseClass}
        hostScriptsEnabled
        hostMDMEnrolled
        isMyDevicePage
      />
    );

    const uninstallBtn = screen.getByTestId(
      `${baseClass}__uninstall-button--test`
    );
    const installBtn = screen.getByTestId(`${baseClass}__install-button--test`);

    await user.click(uninstallBtn);

    expect(uninstallBtn.closest("button")).toBeEnabled();
    expect(installBtn.closest("button")).toBeEnabled();
  });
});
