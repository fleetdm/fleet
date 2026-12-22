import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import React from "react";
import { browserHistory } from "react-router";

import { createMockHostSummary } from "__mocks__/hostMock";
import createMockUser from "__mocks__/userMock";
import { BootstrapPackageStatus } from "interfaces/mdm";
import { HostPlatform } from "interfaces/platform";
import { createCustomRenderer, renderWithSetup } from "test/test-utils";

import HostSummary from "./HostSummary";

describe("Host Summary section", () => {
  afterEach(() => {
    jest.restoreAllMocks();
  });
  describe("Issues data", () => {
    it("omit issues header if no issues", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });
      const summaryData = createMockHostSummary({});

      render(<HostSummary summaryData={summaryData} />);

      expect(screen.queryByText("Issues")).not.toBeInTheDocument();
    });
  });

  describe("Fleet data", () => {
    it("renders the team name when present", () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });
      const summaryData = createMockHostSummary({ fleet_name: "Engineering" });
      render(<HostSummary summaryData={summaryData} isPremiumTier />);
      expect(screen.getByText("Fleet").nextElementSibling).toHaveTextContent(
        "Engineering"
      );
    });

    it("renders 'No team' when fleet_name is '---'", () => {
      const render = createCustomRenderer({
        /* ...context... */
      });
      const summaryData = createMockHostSummary({ fleet_name: "---" });
      render(<HostSummary summaryData={summaryData} isPremiumTier />);
      expect(screen.getByText("Unassigned")).toBeInTheDocument();
    });
  });

  describe("iOS and iPadOS data", () => {
    it("for iOS, renders Fleet data only", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const summaryData = createMockHostSummary({
        fleet_id: 2,
        fleet_name: "Mobile",
        platform: "ios",
        os_name: "iOS",
        os_version: "14.7.1",
      });

      const teamName = summaryData.fleet_name as string;

      render(<HostSummary summaryData={summaryData} isPremiumTier />);

      expect(screen.getByText("Fleet").nextElementSibling).toHaveTextContent(
        teamName
      );
    });
    it("for iPadOS, renders Fleet data only", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const summaryData = createMockHostSummary({
        fleet_id: 2,
        fleet_name: "Mobile",
        platform: "ipados",
        os_name: "iPadOS",
        os_version: "16.7.8",
      });

      const teamName = summaryData.fleet_name as string;

      render(<HostSummary summaryData={summaryData} isPremiumTier />);

      expect(screen.getByText("Fleet").nextElementSibling).toHaveTextContent(
        teamName
      );
    });
  });

  describe("Maintenance window data", () => {
    it("renders maintenance window data with timezone", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const summaryData = createMockHostSummary({
        maintenance_window: {
          starts_at: "3025-06-24T20:48:14-03:00",
          timezone: "America/Argentina/Buenos_Aires",
        },
      });
      const prettyStartTime = /Jun 24 at 8:48 PM/;

      render(<HostSummary summaryData={summaryData} isPremiumTier />);

      expect(screen.getByText("Scheduled maintenance")).toBeInTheDocument();
      expect(screen.getByText(prettyStartTime)).toBeInTheDocument();
    });
  });

  describe("Mobile Status row", () => {
    it.each<[string, HostPlatform, string]>([
      ["Android", "android", "Android 14"],
      ["iOS", "ios", "iOS 17.4"],
      ["iPadOS", "ipados", "iPadOS 17.4"],
    ])(
      "renders the Status row for a Free-tier %s host",
      (_label, platform, os_version) => {
        const render = createCustomRenderer({
          context: {
            app: {
              isPremiumTier: false,
              isGlobalAdmin: true,
              currentUser: createMockUser(),
            },
          },
        });
        const summaryData = createMockHostSummary({
          platform,
          os_version,
          status: "online",
        });

        render(<HostSummary summaryData={summaryData} isPremiumTier={false} />);

        expect(screen.getByText("Status")).toBeInTheDocument();
        expect(screen.getByText("Online")).toBeInTheDocument();
      }
    );
  });

  describe("Online history entry point", () => {
    it.each<[string, HostPlatform]>([
      ["macOS", "darwin"],
      ["iOS", "ios"],
      ["iPadOS", "ipados"],
      ["Android", "android"],
    ])(
      "wraps the status pill in a clickable button for %s when toggleOnlineHistoryModal is provided",
      async (_label, platform) => {
        const toggleOnlineHistoryModal = jest.fn();
        const summaryData = createMockHostSummary({
          platform,
          status: "online",
        });

        const { user } = renderWithSetup(
          <HostSummary
            summaryData={summaryData}
            toggleOnlineHistoryModal={toggleOnlineHistoryModal}
          />
        );

        await user.click(screen.getByRole("button", { name: /online/i }));
        expect(toggleOnlineHistoryModal).toHaveBeenCalled();
      }
    );

    it("renders the status pill as plain text when toggleOnlineHistoryModal is not provided (e.g., My device page)", () => {
      const summaryData = createMockHostSummary({
        platform: "darwin",
        status: "online",
      });

      renderWithSetup(<HostSummary summaryData={summaryData} />);

      expect(screen.getByText("Online")).toBeInTheDocument();
      expect(
        screen.queryByRole("button", { name: /online/i })
      ).not.toBeInTheDocument();
    });
  });

  describe("Patch deadline", () => {
    it("renders the deadline in the host's timezone on a macOS Premium host", () => {
      const summaryData = createMockHostSummary({
        platform: "darwin",
        timezone: "America/Argentina/Buenos_Aires",
        patch_deadline_at: "2026-10-13T20:00:00Z",
      });

      renderWithSetup(
        <HostSummary
          summaryData={summaryData}
          isPremiumTier
          showPatchDeadline
        />
      );

      expect(screen.getByText("Patch deadline")).toBeInTheDocument();
      // 20:00 UTC → 17:00 in Buenos Aires (UTC-3)
      expect(screen.getByText(/Oct 13 at 5:00 PM/)).toBeInTheDocument();
    });

    it("formats the deadline in 24-hour time for an en-GB viewer", () => {
      const languageSpy = jest
        .spyOn(window.navigator, "language", "get")
        .mockReturnValue("en-GB");

      try {
        const summaryData = createMockHostSummary({
          platform: "darwin",
          timezone: "America/Argentina/Buenos_Aires",
          patch_deadline_at: "2026-10-13T20:00:00Z",
        });

        renderWithSetup(
          <HostSummary
            summaryData={summaryData}
            isPremiumTier
            showPatchDeadline
          />
        );

        // 20:00 UTC → 17:00 in Buenos Aires. en-GB → 24-hour time.
        expect(screen.getByText(/17:00/)).toBeInTheDocument();
        expect(screen.queryByText(/PM/)).not.toBeInTheDocument();
      } finally {
        languageSpy.mockRestore();
      }
    });

    it("renders '---' when a deadline is set but the host's timezone hasn't been collected yet", () => {
      const summaryData = createMockHostSummary({
        platform: "darwin",
        timezone: null,
        patch_deadline_at: "2026-10-13T20:00:00Z",
      });

      renderWithSetup(
        <HostSummary
          summaryData={summaryData}
          isPremiumTier
          showPatchDeadline
        />
      );

      const label = screen.getByText("Patch deadline");
      expect(label.nextElementSibling).toHaveTextContent("---");
    });

    it("renders '---' when the browser doesn't support the host's timezone", () => {
      const summaryData = createMockHostSummary({
        platform: "darwin",
        timezone: "Not/AZone",
        patch_deadline_at: "2026-10-13T20:00:00Z",
      });

      renderWithSetup(
        <HostSummary
          summaryData={summaryData}
          isPremiumTier
          showPatchDeadline
        />
      );

      const label = screen.getByText("Patch deadline");
      expect(label.nextElementSibling).toHaveTextContent("---");
    });

    it("renders '---' on a macOS Premium host with no scheduled deadline", () => {
      const summaryData = createMockHostSummary({
        platform: "darwin",
        patch_deadline_at: null,
      });

      renderWithSetup(
        <HostSummary
          summaryData={summaryData}
          isPremiumTier
          showPatchDeadline
        />
      );

      const label = screen.getByText("Patch deadline");
      expect(label.nextElementSibling).toHaveTextContent("---");
    });

    it("hides Patch deadline on non-macOS hosts", () => {
      const summaryData = createMockHostSummary({
        platform: "windows",
        patch_deadline_at: "2026-10-13T20:00:00Z",
      });

      renderWithSetup(
        <HostSummary
          summaryData={summaryData}
          isPremiumTier
          showPatchDeadline
        />
      );

      expect(screen.queryByText("Patch deadline")).not.toBeInTheDocument();
    });

    it("hides Patch deadline on Fleet Free", () => {
      const summaryData = createMockHostSummary({
        platform: "darwin",
        patch_deadline_at: "2026-10-13T20:00:00Z",
      });

      renderWithSetup(
        <HostSummary
          summaryData={summaryData}
          isPremiumTier={false}
          showPatchDeadline
        />
      );

      expect(screen.queryByText("Patch deadline")).not.toBeInTheDocument();
    });

    it("hides Patch deadline when showPatchDeadline is not set (e.g., My device page)", () => {
      const summaryData = createMockHostSummary({
        platform: "darwin",
        patch_deadline_at: "2026-10-13T20:00:00Z",
      });

      renderWithSetup(<HostSummary summaryData={summaryData} isPremiumTier />);

      expect(screen.queryByText("Patch deadline")).not.toBeInTheDocument();
    });
  });

  describe("Bootstrap package data", () => {
    it("renders Bootstrap package indicator when status is present", () => {
      const toggleBootstrapPackageModal = jest.fn();
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });
      const summaryData = createMockHostSummary({ platform: "darwin" });
      const bootstrapPackageData = {
        status: "installed" as BootstrapPackageStatus,
      };
      render(
        <HostSummary
          summaryData={summaryData}
          bootstrapPackageData={bootstrapPackageData}
          toggleBootstrapPackageModal={toggleBootstrapPackageModal}
        />
      );
      expect(screen.getByText("Bootstrap package")).toBeInTheDocument();
    });
  });

  it.each([
    "admin",
    "maintainer",
    "observer",
    "observer_plus",
    "technician",
  ] as const)("gates deadline edit for %s", (role) => {
    const render = createCustomRenderer({
      context: { app: { currentUser: createMockUser({ global_role: role }) } },
    });
    render(
      <HostSummary
        summaryData={{
          ...createMockHostSummary({ platform: "darwin" }),
          fleet_id: 7,
        }}
        isPremiumTier
        showPatchDeadline
      />
    );
    expect(
      !!screen.queryByRole("button", { name: "Edit patch deadline" })
    ).toBe(role === "admin" || role === "maintainer");
  });
  it.each([7, null, "---"])(
    "opens fleet deadline settings for %s",
    async (fleetId) => {
      const push = jest
        .spyOn(browserHistory, "push")
        .mockImplementation(jest.fn());
      const render = createCustomRenderer({
        context: {
          app: {
            currentUser: createMockUser(),
            config: { gitops: { gitops_mode_enabled: true } },
          },
        },
      });
      render(
        <HostSummary
          summaryData={{
            ...createMockHostSummary({ platform: "darwin" }),
            fleet_id: fleetId,
          }}
          isPremiumTier
          showPatchDeadline
        />
      );
      const editButton = screen.getByRole("button", {
        name: "Edit patch deadline",
      });
      expect(editButton.closest("dt")).toHaveTextContent("Patch deadline");
      await userEvent.click(editButton);
      expect(push).toHaveBeenCalledWith(
        expect.stringContaining(
          `fleet_id=${typeof fleetId === "number" ? fleetId : 0}`
        )
      );
    }
  );

  it.each([
    "admin",
    "maintainer",
    "observer",
    "observer_plus",
    "technician",
  ] as const)("gates fleet deadline edit for %s", (role) => {
    const render = createCustomRenderer({
      context: {
        app: {
          currentUser: createMockUser({
            global_role: null,
            fleets: [{ id: 7, name: "Fleet", role }],
          }),
        },
      },
    });
    render(
      <HostSummary
        summaryData={{
          ...createMockHostSummary({ platform: "darwin" }),
          fleet_id: 7,
        }}
        isPremiumTier
        showPatchDeadline
      />
    );
    expect(
      !!screen.queryByRole("button", { name: "Edit patch deadline" })
    ).toBe(role === "admin" || role === "maintainer");
  });
  it("hides edit for an admin of another fleet", () => {
    const render = createCustomRenderer({
      context: {
        app: {
          currentUser: createMockUser({
            global_role: null,
            fleets: [{ id: 8, name: "Fleet", role: "admin" }],
          }),
        },
      },
    });
    render(
      <HostSummary
        summaryData={{
          ...createMockHostSummary({ platform: "darwin" }),
          fleet_id: 7,
        }}
        isPremiumTier
        showPatchDeadline
      />
    );
    expect(
      screen.queryByRole("button", { name: "Edit patch deadline" })
    ).not.toBeInTheDocument();
  });
  it.each([
    [false, "darwin", true],
    [true, "windows", true],
    [true, "darwin", false],
  ] as const)(
    "hides edit outside Premium admin macOS row",
    (premium, platform, showPatchDeadline) => {
      const render = createCustomRenderer({
        context: { app: { currentUser: createMockUser() } },
      });
      render(
        <HostSummary
          summaryData={createMockHostSummary({ platform })}
          isPremiumTier={premium}
          showPatchDeadline={showPatchDeadline}
        />
      );
      expect(
        screen.queryByRole("button", { name: "Edit patch deadline" })
      ).not.toBeInTheDocument();
    }
  );
});
