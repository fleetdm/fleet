import { render, screen } from "@testing-library/react";
import { noop } from "lodash";
import React from "react";

import {
  createMockHostSoftware,
  createMockHostSoftwarePackage,
} from "__mocks__/hostMock";
import { renderWithSetup } from "test/test-utils";

import SoftwareUpdateModal from "./SoftwareUpdateModal";

describe("SoftwareUpdateModal", () => {
  it("shows modal title and both buttons in update scenario", async () => {
    const mockSoftware = createMockHostSoftware();

    const onExit = jest.fn();
    const onUpdate = jest.fn();

    const { user } = renderWithSetup(
      <SoftwareUpdateModal
        hostDisplayName="Test Host"
        software={mockSoftware}
        onExit={onExit}
        onUpdate={onUpdate}
      />
    );

    expect(screen.getByText("Update details")).toBeVisible();

    expect(screen.queryByText("Close")).not.toBeInTheDocument();

    // Click Update: both handlers called
    await user.click(screen.getByRole("button", { name: "Update" }));
    expect(onUpdate).toHaveBeenCalledWith(mockSoftware.id);
    expect(onExit).toHaveBeenCalledTimes(1);

    // Click Cancel: only exit handler called
    onExit.mockClear();
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onExit).toHaveBeenCalledTimes(1);
    expect(onUpdate).toHaveBeenCalledTimes(1); // shouldn't increment from previous
  });

  it("shows 'Close' button and hides Update/Cancel when disableUpdate is true", () => {
    const mockSoftware = createMockHostSoftware();

    render(
      <SoftwareUpdateModal
        hostDisplayName="Test Host"
        software={mockSoftware}
        onExit={noop}
        onUpdate={noop}
        disableUpdate
      />
    );
    expect(
      screen.queryByRole("button", { name: "Update" })
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Cancel" })
    ).not.toBeInTheDocument();
    expect(screen.getByText("Close")).toBeInTheDocument();
  });

  it("shows 'Close' button and not update/cancel when status is pending_install", () => {
    const mockSoftware = createMockHostSoftware({ status: "pending_install" });

    render(
      <SoftwareUpdateModal
        hostDisplayName="Offline Workstation"
        software={mockSoftware}
        onExit={noop}
        onUpdate={noop}
      />
    );
    expect(
      screen.queryByRole("button", { name: "Cancel" })
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Update" })
    ).not.toBeInTheDocument();
    expect(screen.queryByText("Close")).toBeInTheDocument();
  });

  it("renders correct status message for 'pending_install'", () => {
    const mockSoftware = createMockHostSoftware({ status: "pending_install" });
    render(
      <SoftwareUpdateModal
        hostDisplayName="Offline Laptop"
        software={mockSoftware}
        onExit={noop}
        onUpdate={noop}
      />
    );

    expect(screen.queryByTestId("pending-icon")).toBeInTheDocument();
    expect(
      screen.getByText(/Fleet is updating or will update/i)
    ).toBeInTheDocument();
    expect(screen.getByText(/Offline Laptop/)).toBeInTheDocument();
    expect(screen.getByText(/\(mock software\.app\)/)).toBeInTheDocument();
  });

  it("renders device user message", () => {
    const mockSoftware = createMockHostSoftware({
      status: "pending_install",
    });
    render(
      <SoftwareUpdateModal
        hostDisplayName="Test Host"
        software={mockSoftware}
        isDeviceUser
        onExit={noop}
        onUpdate={noop}
      />
    );

    expect(screen.queryByTestId("pending-icon")).toBeInTheDocument();
    expect(
      screen.getByText(/Fleet is updating or will update/i)
    ).toBeInTheDocument();
    expect(screen.getByText(/\(mock software\.app\)/i)).toBeInTheDocument();
    expect(screen.getByText(/Test Host/i)).toBeInTheDocument();
    expect(screen.getByText(/when it comes online/i)).toBeInTheDocument();
  });

  it("renders generic message for host details > software > library", () => {
    const mockSoftware = createMockHostSoftware({});
    render(
      <SoftwareUpdateModal
        hostDisplayName="Test PC"
        software={mockSoftware}
        onExit={noop}
        onUpdate={noop}
      />
    );

    expect(screen.queryByTestId("error-icon")).toBeInTheDocument();
    expect(screen.getByText(/New version of/i)).toBeInTheDocument();
    expect(screen.getByText(/Mock Software/i)).toBeInTheDocument();
    expect(
      screen.getByText(/Update the current version on/i)
    ).toBeInTheDocument();
    expect(screen.getByText(/Test PC/i)).toBeInTheDocument();
  });

  it("renders 'Current version' if exactly one version is installed", () => {
    const mockSoftware = createMockHostSoftware({});
    render(
      <SoftwareUpdateModal
        hostDisplayName="Test Host"
        software={mockSoftware}
        onExit={noop}
        onUpdate={noop}
      />
    );
    expect(screen.getByText("Current version:")).toBeInTheDocument();
  });

  it("renders 'Current versions' if more than one installed", () => {
    const mockSoftware = createMockHostSoftware({
      installed_versions: [
        {
          version: "1.0.0",
          bundle_identifier: "abc",
          last_opened_at: "2023-01-01T00:00:00Z",
          vulnerabilities: [],
          installed_paths: ["/Applications/test.appA"],
        },
        {
          version: "2.0.0",
          bundle_identifier: "xyz",
          last_opened_at: "2024-06-01T00:00:00Z",
          vulnerabilities: [],
          installed_paths: ["/Applications/test.appB"],
        },
      ],
    });
    render(
      <SoftwareUpdateModal
        hostDisplayName="Test Host"
        software={mockSoftware}
        onExit={noop}
        onUpdate={noop}
      />
    );
    expect(screen.getByText("Current versions:")).toBeInTheDocument();
  });

  // Shouldn't happen, unless tarballs or weird edge case
  it("does not render current versions if list is empty", () => {
    const mockSoftware = createMockHostSoftware({
      installed_versions: [],
      status: "installed",
    });
    render(
      <SoftwareUpdateModal
        hostDisplayName="Test Host"
        software={mockSoftware}
        onExit={noop}
        onUpdate={noop}
      />
    );
    expect(screen.queryByText(/Current version:/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/Current versions:/i)).not.toBeInTheDocument();
  });

  it("does not render current versions if status is 'pending_install'", () => {
    const mockSoftware = createMockHostSoftware({
      status: "pending_install",
    });
    render(
      <SoftwareUpdateModal
        hostDisplayName="Test Host"
        software={mockSoftware}
        onExit={noop}
        onUpdate={noop}
      />
    );
    expect(screen.queryByText(/Current version:/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/Current versions:/i)).not.toBeInTheDocument();
  });

  describe("multiple copies of a macOS app", () => {
    const makeVersion = (version: string, path: string) => ({
      version,
      bundle_identifier: "com.tinyspeck.slackmacgap",
      last_opened_at: "2024-06-01T00:00:00Z",
      vulnerabilities: [],
      installed_paths: [path],
    });
    const renderModal = (
      overrides: Parameters<typeof createMockHostSoftware>[0]
    ) =>
      render(
        <SoftwareUpdateModal
          hostDisplayName="Test Host"
          software={createMockHostSoftware({
            display_name: "Slack",
            package: createMockHostSoftwarePackage({
              version: "2.0.0",
            }),
            ...overrides,
          })}
          onExit={noop}
          onUpdate={noop}
          isDeviceUser
        />
      );
    const MULTIPLE_COPIES = /are installed, and updating only replaces the original version in the Applications folder/;

    it("explains that only the version in Applications is updated", () => {
      renderModal({
        installed_versions: [
          makeVersion("1.0.0", "/Applications/Slack.app"),
          makeVersion("2.0.0", "/Applications/Slack 2.app"),
        ],
      });
      expect(screen.getByText(MULTIPLE_COPIES)).toBeInTheDocument();
      expect(
        screen.getByText(
          /If this update keeps showing, delete the other versions/
        )
      ).toBeInTheDocument();
    });

    it("counts copies of the same version at different paths", () => {
      renderModal({
        installed_versions: [
          {
            ...makeVersion("1.0.0", "/Applications/Slack.app"),
            installed_paths: [
              "/Applications/Slack.app",
              "/Users/test/Downloads/Slack.app",
            ],
          },
        ],
      });
      expect(screen.getByText(MULTIPLE_COPIES)).toBeInTheDocument();
    });

    it("does not count fleetd's own copy under /opt/orbit", () => {
      renderModal({
        installed_versions: [
          makeVersion("1.0.0", "/Applications/Slack.app"),
          makeVersion("0.5.0", "/opt/orbit/bin/slack/Slack.app"),
        ],
      });
      expect(screen.queryByText(MULTIPLE_COPIES)).not.toBeInTheDocument();
    });

    it("does not show the note for a single copy", () => {
      renderModal({
        installed_versions: [makeVersion("1.0.0", "/Applications/Slack.app")],
      });
      expect(screen.queryByText(MULTIPLE_COPIES)).not.toBeInTheDocument();
    });

    it("does not show the note for non-macOS software", () => {
      renderModal({
        source: "programs",
        installed_versions: [
          makeVersion("2.0.0", "C:\\Program Files\\Slack"),
          makeVersion("1.0.0", "C:\\Users\\test\\Slack"),
        ],
      });
      expect(screen.queryByText(MULTIPLE_COPIES)).not.toBeInTheDocument();
    });

    it("does not show the note while the update is pending", () => {
      renderModal({
        status: "pending_install",
        installed_versions: [
          makeVersion("1.0.0", "/Applications/Slack.app"),
          makeVersion("2.0.0", "/Applications/Slack 2.app"),
        ],
      });
      expect(screen.queryByText(MULTIPLE_COPIES)).not.toBeInTheDocument();
    });
  });
});
