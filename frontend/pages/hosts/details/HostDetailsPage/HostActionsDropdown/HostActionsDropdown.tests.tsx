import { screen, waitFor } from "@testing-library/react";
import { noop } from "lodash";
import React from "react";

import createMockTeam from "__mocks__/teamMock";
import createMockUser from "__mocks__/userMock";
import { MDM_ENROLLMENT_STATUSES, MdmEnrollmentStatus } from "interfaces/mdm";
import { UserRole } from "interfaces/user";
import { createCustomRenderer } from "test/test-utils";

import { HostMdmDeviceStatusUIState } from "../../helpers";

import HostActionsDropdown from "./HostActionsDropdown";

describe("Host Actions Dropdown", () => {
  describe("Transfer action", () => {
    it("renders the Transfer action when on premium tier and the user is a global admin", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Transfer")).toBeInTheDocument();
    });

    it("renders the Transfer action when on premium tier and the user is a global maintainer", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isGlobalMaintainer: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Transfer")).toBeInTheDocument();
    });

    it("renders the Transfer action when on premium tier and the user is a global technician", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isGlobalTechnician: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Transfer")).toBeInTheDocument();
    });

    it("does not render the Transfer action for a fleet-scoped technician", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isTeamTechnician: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={1}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Transfer")).not.toBeInTheDocument();
    });
  });
  describe("Query action", () => {
    it("renders the Query action when the user is a global admin and the host is online", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Live report")).toBeInTheDocument();
    });

    it("renders the Query action as disabled with a tooltip when a host is offline", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="offline"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(
        screen.getByText("Live report").parentElement?.parentElement
          ?.parentElement
      ).toHaveClass("actions-dropdown-select__option--is-disabled");

      await waitFor(() => {
        waitFor(() => {
          user.hover(screen.getByText("Live report"));
        });

        expect(
          screen.getByText(/You can't run a live report on an offline host./i)
        ).toBeInTheDocument();
      });
    });

    it.each<[HostMdmDeviceStatusUIState, string]>([
      ["locked", "Live report is unavailable while host is locked."],
      ["wiped", "Live report is unavailable while host is wiped."],
      ["locking", "Live report is unavailable while host is locking."],
      ["unlocking", "Live report is unavailable while host is unlocking."],
      ["wiping", "Live report is unavailable while host is wiping."],
      ["resetting", "Live report is unavailable while host is resetting."],
      ["reset", "Live report is unavailable while host is reset."],
      ["reset_wipe_pending", "Live report is unavailable while host is reset."],
      [
        "clearing_passcode",
        "Live report is unavailable while host is clearing passcode.",
      ],
    ])(
      "explains why Live report is disabled on an online %s host",
      async (status, tooltip) => {
        const render = createCustomRenderer({
          context: {
            app: {
              isGlobalAdmin: true,
              currentUser: createMockUser(),
            },
          },
        });

        const { user } = render(
          <HostActionsDropdown
            hostTeamId={null}
            onSelect={noop}
            hostStatus="online"
            hostPlatform="ubuntu"
            hostMdmEnrollmentStatus={null}
            hostMdmDeviceStatus={status}
            hostScriptsEnabled
          />
        );

        await user.click(screen.getByText("Actions"));
        const option = screen.getByText("Live report");
        expect(option).toHaveAttribute("aria-disabled", "true");
        await user.hover(option);
        expect(await screen.findByText(tooltip)).toBeInTheDocument();
      }
    );
  });

  describe("Show disk encryption key action", () => {
    type DropdownProps = Partial<
      React.ComponentProps<typeof HostActionsDropdown>
    >;

    const openActions = async (props: DropdownProps) => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          {...props}
        />
      );

      await user.click(screen.getByText("Actions"));
    };

    const cases: { name: string; props: DropdownProps; shown: boolean }[] = [
      {
        name:
          "hides the action for a macOS device when the key is stored but the device is not connected to Fleet MDM",
        props: {
          isEncryptionKeyAvailable: true,
          isConnectedToFleetMdm: false,
          hostPlatform: "darwin",
        },
        shown: false,
      },
      {
        name: "hides the action for an iOS device",
        props: {
          isEncryptionKeyAvailable: true,
          isConnectedToFleetMdm: true,
          hostPlatform: "ios",
        },
        shown: false,
      },
      {
        name: "hides the action for an Android device",
        props: {
          isEncryptionKeyAvailable: true,
          isConnectedToFleetMdm: true,
          hostPlatform: "android",
        },
        shown: false,
      },
      {
        name:
          "includes the action when the key is stored and the macOS device is connected to Fleet MDM",
        props: {
          isEncryptionKeyAvailable: true,
          isConnectedToFleetMdm: true,
          hostPlatform: "darwin",
        },
        shown: true,
      },
      {
        name: "includes the action when the key is stored for a Linux device",
        props: { isEncryptionKeyAvailable: true, hostPlatform: "debian" },
        shown: true,
      },
      {
        name:
          "includes the action when only an archived key exists for a macOS device connected to Fleet MDM",
        props: {
          isEncryptionKeyArchived: true,
          isConnectedToFleetMdm: true,
          hostPlatform: "darwin",
        },
        shown: true,
      },
      {
        // Fleet never serves a Linux host's archived key, so the menu must not offer it.
        name:
          "hides the action when only an archived key exists for a Linux device",
        props: { isEncryptionKeyArchived: true, hostPlatform: "ubuntu" },
        shown: false,
      },
      {
        name: "includes the action when the key is stored for a Windows device",
        props: { isEncryptionKeyAvailable: true, hostPlatform: "windows" },
        shown: true,
      },
    ];

    it.each(cases)("$name", async ({ props, shown }) => {
      await openActions(props);

      const action = screen.queryByText("Show disk encryption key");
      if (shown) {
        expect(action).toBeInTheDocument();
      } else {
        expect(action).not.toBeInTheDocument();
      }
    });
  });

  describe("Turn off MDM action", () => {
    it("renders the action when the host is enrolled in mdm and the user is a global admin", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isMacMdmEnabledAndConfigured: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostPlatform="darwin"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Turn off MDM")).toBeInTheDocument();
    });

    it("renders the action when the host is enrolled in mdm and the user is a global maintainer", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isMacMdmEnabledAndConfigured: true,
            isGlobalMaintainer: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostPlatform="darwin"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Turn off MDM")).toBeInTheDocument();
    });

    it("renders the action when the host is enrolled in mdm and the user is a team admin", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isMacMdmEnabledAndConfigured: true,
            currentUser: createMockUser({
              fleets: [createMockTeam({ id: 1, role: "admin" })],
            }),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={1}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostPlatform="darwin"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Turn off MDM")).toBeInTheDocument();
    });

    it("renders the action when the host is enrolled in mdm and the user is at least a team maintainer", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isMacMdmEnabledAndConfigured: true,
            currentUser: createMockUser({
              fleets: [createMockTeam({ id: 1, role: "maintainer" })],
            }),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={1}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostPlatform="darwin"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Turn off MDM")).toBeInTheDocument();
    });

    it("does not render the action when the host is enrolled in a non Fleet MDM solution", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isMacMdmEnabledAndConfigured: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm={false}
          hostPlatform="darwin"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Turn off MDM")).not.toBeInTheDocument();
    });

    it("renders as enabled when the host is offline", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isMacMdmEnabledAndConfigured: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="offline"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostPlatform="darwin"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Turn off MDM").parentElement).not.toHaveClass(
        "actions-dropdown-select__option--is-disabled"
      );
    });

    it("does not render the action when the host platform is not darwin", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isMacMdmEnabledAndConfigured: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          onSelect={noop}
          hostTeamId={1}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostPlatform="windows"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Turn off MDM")).not.toBeInTheDocument();
    });

    it.each<[HostMdmDeviceStatusUIState, string]>([
      ["locked", "locked"],
      ["locking", "locking"],
      ["unlocking", "unlocking"],
      ["wiped", "wiped"],
      ["wiping", "wiping"],
    ])(
      "renders as disabled with a tooltip when the host is %s",
      async (status, stateText) => {
        const render = createCustomRenderer({
          context: {
            app: {
              isMacMdmEnabledAndConfigured: true,
              isGlobalAdmin: true,
              currentUser: createMockUser(),
            },
          },
        });

        const { user } = render(
          <HostActionsDropdown
            onSelect={noop}
            hostTeamId={null}
            hostStatus="online"
            hostMdmEnrollmentStatus="On (automatic)"
            isConnectedToFleetMdm
            hostPlatform="darwin"
            hostMdmDeviceStatus={status}
            hostScriptsEnabled
          />
        );

        await user.click(screen.getByText("Actions"));

        const option = screen.getByText("Turn off MDM");
        expect(option).toHaveAttribute("aria-disabled", "true");
        await user.hover(option);
        expect(
          await screen.findByText(
            `Turn off MDM is unavailable while host is ${stateText}.`
          )
        ).toBeInTheDocument();
      }
    );
  });

  describe("Delete action", () => {
    it("renders when the user is a global admin", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Delete")).toBeInTheDocument();
    });

    it("renders when the user is a global maintainer", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalMaintainer: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Delete")).toBeInTheDocument();
    });

    it("renders when the user is a team admin", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            currentUser: createMockUser({
              fleets: [createMockTeam({ id: 1, role: "admin" })],
            }),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={1}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Delete")).toBeInTheDocument();
    });

    it("renders when the user is a team maintainer", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            currentUser: createMockUser({
              fleets: [createMockTeam({ id: 1, role: "maintainer" })],
            }),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={1}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Delete")).toBeInTheDocument();
    });

    it("renders when the user is a global technician", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isGlobalTechnician: true,
            currentUser: createMockUser({ global_role: "technician" }),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Delete")).toBeInTheDocument();
    });

    it("renders when the user is a technician on the host's fleet", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            currentUser: createMockUser({
              fleets: [createMockTeam({ id: 1, role: "technician" })],
            }),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={1}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Delete")).toBeInTheDocument();
    });

    it("does not render when the user is a technician on another fleet", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            currentUser: createMockUser({
              fleets: [createMockTeam({ id: 1, role: "technician" })],
            }),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={2}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Delete")).not.toBeInTheDocument();
    });

    it("does not render when the user is a global technician on Fleet Free", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: false,
            isGlobalTechnician: true,
            currentUser: createMockUser({ global_role: "technician" }),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Delete")).not.toBeInTheDocument();
    });

    it("does not render when the user is a technician on the host's fleet on Fleet Free", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: false,
            currentUser: createMockUser({
              fleets: [createMockTeam({ id: 1, role: "technician" })],
            }),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={1}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Delete")).not.toBeInTheDocument();
    });

    it("does not render when the user is a global observer", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalObserver: true,
            currentUser: createMockUser({ global_role: "observer" }),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Delete")).not.toBeInTheDocument();
    });
  });

  describe("Lock action", () => {
    it("renders when the host is enrolled in mdm and the mdm is enabled and host is unlocked", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isMacMdmEnabledAndConfigured: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostPlatform="darwin"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Lock")).toBeInTheDocument();
    });

    it("renders as disabled with a tooltip when scripts_enabled is set to false for windows/linux", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isMacMdmEnabledAndConfigured: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostPlatform="debian"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled={false}
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(
        screen.getByText("Lock").parentElement?.parentElement?.parentElement
      ).toHaveClass("actions-dropdown-select__option--is-disabled");

      await waitFor(() => {
        waitFor(() => {
          user.hover(screen.getByText("Lock"));
        });

        expect(
          screen.getByText(/fleetd agent with --enable-scripts/i)
        ).toBeInTheDocument();
      });
    });

    it("does not render when the host is not enrolled in mdm", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isMacMdmEnabledAndConfigured: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="Off"
          isConnectedToFleetMdm
          hostPlatform="darwin"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Lock")).not.toBeInTheDocument();
    });

    it("does not render when the host is not enrolled in a Fleet MDM solution", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isMacMdmEnabledAndConfigured: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm={false}
          hostPlatform="darwin"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Lock")).not.toBeInTheDocument();
    });

    it("renders as disabled with a tooltip when the host is locking", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isMacMdmEnabledAndConfigured: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostPlatform="darwin"
          hostMdmDeviceStatus="locking"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      const option = screen.getByText("Lock");
      expect(option).toHaveAttribute("aria-disabled", "true");
      expect(screen.queryByText("Unlock")).not.toBeInTheDocument();
      await user.hover(option);
      expect(
        await screen.findByText("Lock is unavailable while host is locking.")
      ).toBeInTheDocument();
    });

    it("is replaced by Unlock when the host is locked", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus={null}
          hostPlatform="windows"
          hostMdmDeviceStatus="locked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Unlock")).not.toHaveAttribute(
        "aria-disabled",
        "true"
      );
      expect(screen.queryByText("Lock")).not.toBeInTheDocument();
    });
  });

  describe("Unlock action", () => {
    it("renders when the host is enrolled in mdm and the mdm is enabled and host is locked", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isMacMdmEnabledAndConfigured: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostPlatform="darwin"
          hostMdmDeviceStatus="locked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Unlock")).toBeInTheDocument();
    });

    it("renders when the host is enrolled in mdm and the mdm is enabled and host is unlocking", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isMacMdmEnabledAndConfigured: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostPlatform="darwin"
          hostMdmDeviceStatus="unlocking"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Unlock")).toBeInTheDocument();
    });

    it("does not render when the host is not enrolled in mdm", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isMacMdmEnabledAndConfigured: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="Off"
          isConnectedToFleetMdm
          hostPlatform="darwin"
          hostMdmDeviceStatus="locked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Unlock")).not.toBeInTheDocument();
    });

    it("does not render when the host is not enrolled in a Fleet MDM solution", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isMacMdmEnabledAndConfigured: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm={false}
          hostPlatform="darwin"
          hostMdmDeviceStatus="locked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Unlock")).not.toBeInTheDocument();
    });

    it("does not renders when a macOS host but does not have Fleet mac mdm enabled and configured", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isMacMdmEnabledAndConfigured: false,
            isWindowsMdmEnabledAndConfigured: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostPlatform="darwin"
          hostMdmDeviceStatus="locked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Unlock")).not.toBeInTheDocument();
    });

    it("renders as disabled with a tooltip when scripts_enabled is set to false for windows/linux", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isMacMdmEnabledAndConfigured: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="offline"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostPlatform="windows"
          hostMdmDeviceStatus="locked"
          hostScriptsEnabled={false}
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(
        screen.getByText("Unlock").parentElement?.parentElement?.parentElement
      ).toHaveClass("actions-dropdown-select__option--is-disabled");

      await waitFor(() => {
        waitFor(() => {
          user.hover(screen.getByText("Unlock"));
        });

        expect(
          screen.getByText(/fleetd agent with --enable-scripts/i)
        ).toBeInTheDocument();
      });
    });
  });

  describe("Wipe action", () => {
    it("renders as enabled when the host is unlocked", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isMacMdmEnabledAndConfigured: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostPlatform="darwin"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Wipe")).not.toHaveAttribute(
        "aria-disabled",
        "true"
      );
    });

    it.each<HostMdmDeviceStatusUIState>(["locked", "wiping", "wiped"])(
      "renders as disabled with a tooltip when the host is %s",
      async (status) => {
        const render = createCustomRenderer({
          context: {
            app: {
              isPremiumTier: true,
              isMacMdmEnabledAndConfigured: true,
              isGlobalAdmin: true,
              currentUser: createMockUser(),
            },
          },
        });

        const { user } = render(
          <HostActionsDropdown
            hostTeamId={null}
            onSelect={noop}
            hostStatus="online"
            hostMdmEnrollmentStatus="On (automatic)"
            isConnectedToFleetMdm
            hostPlatform="darwin"
            hostMdmDeviceStatus={status}
            hostScriptsEnabled
          />
        );

        await user.click(screen.getByText("Actions"));

        const option = screen.getByText("Wipe");
        expect(option).toHaveAttribute("aria-disabled", "true");
        await user.hover(option);
        expect(
          await screen.findByText(
            `Wipe is unavailable while host is ${status}.`
          )
        ).toBeInTheDocument();
      }
    );

    it("does not renders when a windows host but does not have Fleet windows mdm enabled and configured", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isMacMdmEnabledAndConfigured: true,
            isWindowsMdmEnabledAndConfigured: false,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostPlatform="windows"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Wipe")).not.toBeInTheDocument();
    });

    it("does not render for a macOS host if Fleet Apple MDM is not enabled and configured", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isMacMdmEnabledAndConfigured: false,
            isWindowsMdmEnabledAndConfigured: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostPlatform="darwin"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Wipe")).not.toBeInTheDocument();
    });

    it("renders as disabled with a tooltip when scripts_enabled is set to false for linux", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isMacMdmEnabledAndConfigured: true,
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostPlatform="debian"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled={false}
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(
        screen.getByText("Wipe").parentElement?.parentElement?.parentElement
      ).toHaveClass("actions-dropdown-select__option--is-disabled");

      await waitFor(() => {
        waitFor(() => {
          user.hover(screen.getByText("Wipe"));
        });

        expect(
          screen.getByText(/fleetd agent with --enable-scripts/i)
        ).toBeInTheDocument();
      });
    });
  });

  describe("Reset action", () => {
    const renderDropdown = ({
      hostPlatform = "windows",
      isWindowsMdmEnabledAndConfigured = true,
      isConnectedToFleetMdm = true,
      hostMdmDeviceStatus = "unlocked",
      hostMdmEnrollmentStatus = "On (automatic)",
      isPremiumTier = true,
      isGlobalAdmin = true,
      isGlobalMaintainer = false,
      isGlobalObserver = false,
      currentUser = createMockUser(),
      hostTeamId = null,
    }: {
      hostPlatform?: string;
      isWindowsMdmEnabledAndConfigured?: boolean;
      isConnectedToFleetMdm?: boolean;
      hostMdmDeviceStatus?: HostMdmDeviceStatusUIState;
      hostMdmEnrollmentStatus?: MdmEnrollmentStatus;
      isPremiumTier?: boolean;
      isGlobalAdmin?: boolean;
      isGlobalMaintainer?: boolean;
      isGlobalObserver?: boolean;
      currentUser?: ReturnType<typeof createMockUser>;
      hostTeamId?: number | null;
    }) => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier,
            isMacMdmEnabledAndConfigured: true,
            isWindowsMdmEnabledAndConfigured,
            isGlobalAdmin,
            isGlobalMaintainer,
            isGlobalObserver,
            currentUser,
          },
        },
      });
      return render(
        <HostActionsDropdown
          hostTeamId={hostTeamId}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus={hostMdmEnrollmentStatus}
          isConnectedToFleetMdm={isConnectedToFleetMdm}
          hostPlatform={hostPlatform}
          hostMdmDeviceStatus={hostMdmDeviceStatus}
          hostScriptsEnabled
        />
      );
    };

    it("renders after Wipe for a Windows host with MDM on", async () => {
      const { user } = renderDropdown({});

      await user.click(screen.getByText("Actions"));

      const labels = screen
        .getAllByText(/^(Wipe|Reset)$/)
        .map((el) => el.textContent);
      expect(labels).toEqual(["Wipe", "Reset"]);
    });

    it.each([
      {
        name: "a global maintainer",
        props: { isGlobalAdmin: false, isGlobalMaintainer: true },
      },
      ...(["admin", "maintainer"] as const).map((role) => ({
        name: `a fleet ${role} on a host in their fleet`,
        props: {
          isGlobalAdmin: false,
          currentUser: createMockUser({
            fleets: [createMockTeam({ id: 1, role })],
          }),
          hostTeamId: 1,
        },
      })),
    ])("renders for $name", async ({ props }) => {
      const { user } = renderDropdown(props);

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Reset")).toBeInTheDocument();
    });

    it.each([
      { name: "a macOS host", props: { hostPlatform: "darwin" } },
      { name: "a Linux host", props: { hostPlatform: "ubuntu" } },
      { name: "an Android host", props: { hostPlatform: "android" } },
      {
        name: "a Windows host when Windows MDM is off",
        props: { isWindowsMdmEnabledAndConfigured: false },
      },
      {
        name: "a Windows host not connected to Fleet MDM",
        props: { isConnectedToFleetMdm: false },
      },
      {
        name: "a Windows host not enrolled in MDM",
        props: { hostMdmEnrollmentStatus: "Off" as const },
      },
      { name: "Fleet Free", props: { isPremiumTier: false } },
      {
        name: "a global observer",
        props: { isGlobalAdmin: false, isGlobalObserver: true },
      },
      {
        name: "a fleet GitOps user on a host in their fleet",
        props: {
          isGlobalAdmin: false,
          currentUser: createMockUser({
            fleets: [createMockTeam({ id: 1, role: "gitops" })],
          }),
          hostTeamId: 1,
        },
      },
      {
        name: "a fleet maintainer on another fleet's host",
        props: {
          isGlobalAdmin: false,
          currentUser: createMockUser({
            fleets: [createMockTeam({ id: 2, role: "maintainer" })],
          }),
          hostTeamId: 1,
        },
      },
    ])("does not render for $name", async ({ props }) => {
      const { user } = renderDropdown(props);

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Reset")).not.toBeInTheDocument();
    });

    it.each<[HostMdmDeviceStatusUIState, string]>([
      ["locking", "locking"],
      ["locked", "locked"],
      ["unlocking", "unlocking"],
      ["wiping", "wiping"],
      ["wiped", "wiped"],
      ["resetting", "resetting"],
      ["reset", "reset"],
      ["reset_wipe_pending", "reset"],
    ])(
      "renders as disabled with a tooltip when the host is %s",
      async (status, stateText) => {
        const { user } = renderDropdown({ hostMdmDeviceStatus: status });

        await user.click(screen.getByText("Actions"));

        const option = screen.getByText("Reset");
        expect(option).toHaveAttribute("aria-disabled", "true");
        await user.hover(option);
        expect(
          await screen.findByText(
            `Reset is unavailable while host is ${stateText}.`
          )
        ).toBeInTheDocument();
      }
    );

    it.each(["resetting", "reset"] as const)(
      "keeps Wipe available and disables Lock for a Windows host that is %s",
      async (status) => {
        const { user } = renderDropdown({ hostMdmDeviceStatus: status });

        await user.click(screen.getByText("Actions"));

        expect(screen.getByText("Wipe")).not.toHaveAttribute(
          "aria-disabled",
          "true"
        );
        const lock = screen.getByText("Lock");
        expect(lock).toHaveAttribute("aria-disabled", "true");
        await user.hover(lock);
        expect(
          await screen.findByText(
            `Lock is unavailable while host is ${status}.`
          )
        ).toBeInTheDocument();
      }
    );

    it("disables Wipe while a wipe waits behind the reset", async () => {
      const { user } = renderDropdown({
        hostMdmDeviceStatus: "reset_wipe_pending",
      });

      await user.click(screen.getByText("Actions"));

      const wipe = screen.getByText("Wipe");
      expect(wipe).toHaveAttribute("aria-disabled", "true");
      await user.hover(wipe);
      expect(
        await screen.findByText("Wipe is unavailable while host is reset.")
      ).toBeInTheDocument();
    });
  });

  describe("Run script action", () => {
    it("renders the Run script action when scripts_enabled is set to true", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="offline"
          isConnectedToFleetMdm
          hostPlatform="windows"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));
      expect(screen.getByText("Run script")).toBeInTheDocument();
    });

    it("renders the Run script action for Arch-based Linux distributions", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          isConnectedToFleetMdm
          hostPlatform="omarchy"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));
      expect(screen.getByText("Run script")).toBeInTheDocument();
    });

    it("renders the Run script action for Debian-based Linux distributions with their own os-release ID", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          isConnectedToFleetMdm
          hostPlatform="amd-ryzen-ai-developer-platform"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));
      expect(screen.getByText("Run script")).toBeInTheDocument();
    });

    it("renders the Run script action as enabled when scripts_enabled is null", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="offline"
          isConnectedToFleetMdm
          hostPlatform="windows"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled={null}
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Run script")).toBeInTheDocument();

      expect(
        screen
          .getByText("Run script")
          .parentElement?.parentElement?.parentElement?.classList.contains(
            "actions-dropdown-select__option--is-disabled"
          )
      ).toBeFalsy();

      await waitFor(() => {
        waitFor(() => {
          user.hover(screen.getByText("Run script"));
        });

        expect(
          screen.queryByText(/fleetd agent with --enable-scripts/i)
        ).toBeNull();
      });
    });

    it("renders the Run script action as disabled with a tooltip when scripts_enabled is set to false", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          isConnectedToFleetMdm
          hostPlatform="darwin"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled={false}
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(
        screen.getByText("Run script").parentElement?.parentElement
          ?.parentElement
      ).toHaveClass("actions-dropdown-select__option--is-disabled");

      await waitFor(() => user.hover(screen.getByText("Run script")));
      expect(
        screen.getByText(/fleetd agent with --enable-scripts/i)
      ).toBeInTheDocument();
    });

    it("does not render the Run script action for ChromeOS", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostPlatform="chrome"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled={false}
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Run script")).not.toBeInTheDocument();
    });
    it("does not render the Run script action for global observers/+", async () => {
      // Global observer
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalObserver: true,
            currentUser: createMockUser(),
          },
        },
      });
      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="offline"
          isConnectedToFleetMdm
          hostPlatform="windows"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Run script")).not.toBeInTheDocument();
    });
    it("does not render the Run script action for team observers/+", async () => {
      // team observer
      const render = createCustomRenderer({
        context: {
          app: {
            isTeamObserver: true,
            currentUser: createMockUser(),
          },
        },
      });
      const { user } = render(
        <HostActionsDropdown
          hostTeamId={1}
          onSelect={noop}
          hostStatus="offline"
          isConnectedToFleetMdm
          hostPlatform="windows"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Run script")).not.toBeInTheDocument();
    });
  });

  describe("Render options only available for iOS and iPadOS", () => {
    it("renders only the transfer, wipe, clear passcode, and delete options for iOS", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isGlobalAdmin: true,
            isMacMdmEnabledAndConfigured: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostPlatform="ios"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled={false}
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Transfer")).toBeInTheDocument();
      expect(screen.queryByText("Wipe")).toBeInTheDocument();
      expect(screen.queryByText("Clear passcode")).toBeInTheDocument();
      expect(screen.queryByText("Delete")).toBeInTheDocument();

      expect(screen.queryByText("Live report")).not.toBeInTheDocument();
      expect(screen.queryByText("Run script")).not.toBeInTheDocument();
      expect(
        screen.queryByText("Show disk encryption key")
      ).not.toBeInTheDocument();
    });

    it("renders only the transfer, wipe, clear passcode, and delete options for iPadOS", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isGlobalAdmin: true,
            isMacMdmEnabledAndConfigured: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostPlatform="ipados"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled={false}
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Transfer")).toBeInTheDocument();
      expect(screen.queryByText("Wipe")).toBeInTheDocument();
      expect(screen.queryByText("Clear passcode")).toBeInTheDocument();
      expect(screen.queryByText("Delete")).toBeInTheDocument();

      expect(screen.queryByText("Live report")).not.toBeInTheDocument();
      expect(screen.queryByText("Run script")).not.toBeInTheDocument();
      expect(
        screen.queryByText("Show disk encryption key")
      ).not.toBeInTheDocument();
    });
  });

  describe("tvOS hosts", () => {
    it("renders only the transfer, turn off MDM, wipe, and delete options", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isGlobalAdmin: true,
            isMacMdmEnabledAndConfigured: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostPlatform="tvos"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled={false}
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Transfer")).toBeInTheDocument();
      expect(screen.getByText("Turn off MDM")).toBeInTheDocument();
      expect(screen.getByText("Wipe")).toBeInTheDocument();
      expect(screen.getByText("Delete")).toBeInTheDocument();

      [
        "Live report",
        "Run script",
        "Lock",
        "Unlock",
        "Unenroll",
        "Clear passcode",
        "Show disk encryption key",
      ].forEach((label) =>
        expect(screen.queryByText(label)).not.toBeInTheDocument()
      );
    });

    it("does not offer Unlock for a tvOS host reported as locked", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isGlobalAdmin: true,
            isMacMdmEnabledAndConfigured: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostPlatform="tvos"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostMdmDeviceStatus="locked"
          hostScriptsEnabled={false}
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Unlock")).not.toBeInTheDocument();
    });
  });

  describe("Android hosts", () => {
    it("renders Transfer + Clear passcode + Unenroll + Lock + Delete for a BYO Android host with MDM on", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isGlobalAdmin: true,
            isAndroidMdmEnabledAndConfigured: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostPlatform="android"
          hostMdmEnrollmentStatus="On (personal)"
          isConnectedToFleetMdm
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled={false}
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Transfer")).toBeInTheDocument();
      expect(screen.queryByText("Lock")).toBeInTheDocument();
      expect(screen.queryByText("Clear passcode")).toBeInTheDocument();
      expect(screen.queryByText("Unenroll")).toBeInTheDocument();
      expect(screen.queryByText("Delete")).toBeInTheDocument();

      // BYO Android: Wipe is rejected by both EE service validation and the dropdown helper.
      expect(screen.queryByText("Wipe")).not.toBeInTheDocument();
      // Android has no Fleet-side Unlock concept.
      expect(screen.queryByText("Unlock")).not.toBeInTheDocument();
      expect(screen.queryByText("Live report")).not.toBeInTheDocument();
      expect(screen.queryByText("Run script")).not.toBeInTheDocument();
    });

    it("renders Transfer + Clear passcode + Lock + Wipe + Delete for a COBO Android host with MDM on", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isGlobalAdmin: true,
            isAndroidMdmEnabledAndConfigured: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostPlatform="android"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled={false}
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Transfer")).toBeInTheDocument();
      expect(screen.queryByText("Lock")).toBeInTheDocument();
      expect(screen.queryByText("Clear passcode")).toBeInTheDocument();
      expect(screen.queryByText("Wipe")).toBeInTheDocument();
      expect(screen.queryByText("Delete")).toBeInTheDocument();

      // COBO Android: Unenroll is not surfaced; the explicit Wipe option is shown instead.
      expect(screen.queryByText("Unenroll")).not.toBeInTheDocument();
      expect(screen.queryByText("Unlock")).not.toBeInTheDocument();
      expect(screen.queryByText("Live report")).not.toBeInTheDocument();
      expect(screen.queryByText("Run script")).not.toBeInTheDocument();
    });

    it("shows Wipe for a COBO Android host on Fleet Free (Android Wipe is not Premium-gated)", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: false,
            isGlobalAdmin: true,
            isAndroidMdmEnabledAndConfigured: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostPlatform="android"
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled={false}
        />
      );

      await user.click(screen.getByText("Actions"));

      // Android (COBO) Wipe is available on Fleet Free.
      expect(screen.queryByText("Wipe")).toBeInTheDocument();
      // Lock and Clear passcode remain Premium-only, so they should not appear on Free tier.
      expect(screen.queryByText("Lock")).not.toBeInTheDocument();
      expect(screen.queryByText("Clear passcode")).not.toBeInTheDocument();
    });

    it("does NOT show Wipe for an Android host with enrollment status 'On (manual)' (Wipe requires COBO; allow-list, not negative check)", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isGlobalAdmin: true,
            isAndroidMdmEnabledAndConfigured: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostPlatform="android"
          hostMdmEnrollmentStatus="On (manual)"
          isConnectedToFleetMdm
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled={false}
        />
      );

      await user.click(screen.getByText("Actions"));

      // Lock and Clear passcode are still available for any MDM-on Android host.
      expect(screen.queryByText("Lock")).toBeInTheDocument();
      expect(screen.queryByText("Clear passcode")).toBeInTheDocument();
      // Wipe must NOT appear — COBO requires "On (automatic)" or "On (company-owned)".
      expect(screen.queryByText("Wipe")).not.toBeInTheDocument();
    });

    it("renders only Transfer + Delete when Android MDM is disabled", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            isGlobalAdmin: true,
            isAndroidMdmEnabledAndConfigured: false,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostPlatform="android"
          hostMdmEnrollmentStatus="Off"
          isConnectedToFleetMdm={false}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled={false}
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Transfer")).toBeInTheDocument();
      expect(screen.queryByText("Delete")).toBeInTheDocument();

      expect(screen.queryByText("Lock")).not.toBeInTheDocument();
      expect(screen.queryByText("Wipe")).not.toBeInTheDocument();
      expect(screen.queryByText("Clear passcode")).not.toBeInTheDocument();
      expect(screen.queryByText("Unenroll")).not.toBeInTheDocument();
    });

    it.each([
      {
        case: "COBO + locking",
        enrollment: "On (automatic)" as const,
        deviceStatus: "locking" as const,
        expectDisabled: ["Lock", "Wipe", "Clear passcode"],
        stateText: "locking",
      },
      {
        case: "COBO + locked",
        enrollment: "On (automatic)" as const,
        deviceStatus: "locked" as const,
        expectDisabled: ["Lock", "Wipe", "Clear passcode"],
        stateText: "locked",
      },
      {
        case: "COBO + wiping",
        enrollment: "On (automatic)" as const,
        deviceStatus: "wiping" as const,
        expectDisabled: ["Lock", "Wipe", "Clear passcode"],
        stateText: "wiping",
      },
      {
        case: "COBO + clearing_passcode",
        enrollment: "On (automatic)" as const,
        deviceStatus: "clearing_passcode" as const,
        expectDisabled: ["Lock", "Wipe", "Clear passcode"],
        stateText: "clearing passcode",
      },
      {
        case: "BYO + unenrolling",
        enrollment: "On (personal)" as const,
        deviceStatus: "unenrolling" as const,
        expectDisabled: ["Lock", "Unenroll", "Clear passcode"],
        stateText: "unenrolling",
      },
    ])(
      "disables MDM actions with a tooltip for Android when $case",
      async ({ enrollment, deviceStatus, expectDisabled, stateText }) => {
        const render = createCustomRenderer({
          context: {
            app: {
              isPremiumTier: true,
              isGlobalAdmin: true,
              isAndroidMdmEnabledAndConfigured: true,
              currentUser: createMockUser(),
            },
          },
        });

        const { user } = render(
          <HostActionsDropdown
            hostTeamId={null}
            onSelect={noop}
            hostStatus="online"
            hostPlatform="android"
            hostMdmEnrollmentStatus={enrollment}
            isConnectedToFleetMdm
            hostMdmDeviceStatus={deviceStatus}
            hostScriptsEnabled={false}
          />
        );

        await user.click(screen.getByText("Actions"));

        expect(screen.getByText("Transfer")).toBeInTheDocument();
        expect(screen.getByText("Delete")).toBeInTheDocument();

        // eslint-disable-next-line no-restricted-syntax
        for (const label of expectDisabled) {
          const option = screen.getByText(label);
          expect(option).toHaveAttribute("aria-disabled", "true");
          // eslint-disable-next-line no-await-in-loop
          await user.hover(option);
          expect(
            // eslint-disable-next-line no-await-in-loop
            await screen.findByText(
              `${label} is unavailable while host is ${stateText}.`
            )
          ).toBeInTheDocument();
        }
      }
    );
  });

  describe.each(["On (personal)", "On (manual - personal)"] as const)(
    "personally enrolled hosts (enrollment status %s)",
    (enrollmentStatus) => {
      it("render only the Transfer, Unenroll, and Delete options for personally enrolled ios host", async () => {
        const render = createCustomRenderer({
          context: {
            app: {
              isMacMdmEnabledAndConfigured: true,
              isPremiumTier: true,
              isGlobalAdmin: true,
              currentUser: createMockUser(),
            },
          },
        });

        const { user } = render(
          <HostActionsDropdown
            hostTeamId={null}
            onSelect={noop}
            hostStatus="online"
            hostMdmEnrollmentStatus={enrollmentStatus}
            hostMdmDeviceStatus="unlocked"
            isConnectedToFleetMdm
            hostScriptsEnabled
            hostPlatform="ios"
          />
        );

        await user.click(screen.getByText("Actions"));

        expect(screen.getByText("Transfer")).toBeInTheDocument();
        expect(screen.getByText("Delete")).toBeInTheDocument();
        expect(screen.queryByText("Live report")).not.toBeInTheDocument();
        expect(screen.queryByText("Clear passcode")).not.toBeInTheDocument();
        expect(screen.queryByText("Run script")).not.toBeInTheDocument();
        expect(screen.queryByText("Wipe")).not.toBeInTheDocument();
        expect(screen.queryByText("Lock")).not.toBeInTheDocument();
        expect(screen.queryByText("Unlock")).not.toBeInTheDocument();
        expect(screen.getByText("Unenroll")).toBeInTheDocument();
        expect(
          screen.queryByText("Show disk encryption key")
        ).not.toBeInTheDocument();
      });

      it("render only the Transfer, Unenroll, and Delete options for personally enrolled ipad host", async () => {
        const render = createCustomRenderer({
          context: {
            app: {
              isMacMdmEnabledAndConfigured: true,
              isPremiumTier: true,
              isGlobalAdmin: true,
              currentUser: createMockUser(),
            },
          },
        });

        const { user } = render(
          <HostActionsDropdown
            hostTeamId={null}
            onSelect={noop}
            hostStatus="online"
            hostMdmEnrollmentStatus={enrollmentStatus}
            isConnectedToFleetMdm
            hostMdmDeviceStatus="unlocked"
            hostScriptsEnabled
            hostPlatform="ipados"
          />
        );

        await user.click(screen.getByText("Actions"));

        expect(screen.getByText("Transfer")).toBeInTheDocument();
        expect(screen.getByText("Delete")).toBeInTheDocument();
        expect(screen.queryByText("Live report")).not.toBeInTheDocument();
        expect(screen.queryByText("Clear passcode")).not.toBeInTheDocument();
        expect(screen.queryByText("Run script")).not.toBeInTheDocument();
        expect(screen.queryByText("Wipe")).not.toBeInTheDocument();
        expect(screen.queryByText("Lock")).not.toBeInTheDocument();
        expect(screen.queryByText("Unlock")).not.toBeInTheDocument();
        expect(screen.getByText("Unenroll")).toBeInTheDocument();
        expect(
          screen.queryByText("Show disk encryption key")
        ).not.toBeInTheDocument();
      });
    }
  );

  describe("Show Recovery Lock password action", () => {
    it("renders the action when recovery lock is enabled and host is macOS connected to Fleet MDM", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm
          hostPlatform="darwin"
          isRecoveryLockPasswordEnabled
        />
      );

      expect(
        screen.queryByText("Show Recovery Lock password")
      ).not.toBeInTheDocument();

      await user.click(screen.getByText("Actions"));

      expect(
        screen.getByText("Show Recovery Lock password")
      ).toBeInTheDocument();
    });

    it("hides the action when recovery lock is not enabled and no password is available", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm
          hostPlatform="darwin"
          isRecoveryLockPasswordEnabled={false}
          recoveryLockPasswordAvailable={false}
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(
        screen.queryByText("Show Recovery Lock password")
      ).not.toBeInTheDocument();
    });

    it("renders the action when a recovery lock password is available even if the team setting is disabled", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm
          hostPlatform="darwin"
          isRecoveryLockPasswordEnabled={false}
          recoveryLockPasswordAvailable
        />
      );

      await user.click(screen.getByText("Actions"));

      const option = screen.getByText("Show Recovery Lock password");
      expect(option).toBeInTheDocument();
      expect(option).not.toHaveAttribute("aria-disabled", "true");
    });

    it("hides the action for non-macOS hosts", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm
          hostPlatform="windows"
          isRecoveryLockPasswordEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(
        screen.queryByText("Show Recovery Lock password")
      ).not.toBeInTheDocument();
    });

    it("hides the action when host is not connected to Fleet MDM", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm={false}
          hostPlatform="darwin"
          isRecoveryLockPasswordEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(
        screen.queryByText("Show Recovery Lock password")
      ).not.toBeInTheDocument();
    });

    it("disables the action when password is not available", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus={null}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm
          hostPlatform="darwin"
          isRecoveryLockPasswordEnabled
          recoveryLockPasswordAvailable={false}
        />
      );

      await user.click(screen.getByText("Actions"));

      const option = screen.getByText("Show Recovery Lock password");
      expect(option).toBeInTheDocument();
      expect(option).toHaveAttribute("aria-disabled", "true");

      await user.hover(option);
      await waitFor(() => {
        expect(
          screen.getByText(/Recovery Lock password isn't available yet/i)
        ).toBeInTheDocument();
      });
    });
  });

  describe("Show managed account action", () => {
    it("renders the action when managed local account is enabled and host is ADE-enrolled macOS connected to Fleet MDM", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm
          hostPlatform="darwin"
          isManagedLocalAccountEnabled
          managedAccountStatus="verified"
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Show managed account")).toBeInTheDocument();
    });

    it("renders the action for a global observer (the API authorizes any host-reader)", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalObserver: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm
          hostPlatform="darwin"
          isManagedLocalAccountEnabled
          managedAccountStatus="verified"
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Show managed account")).toBeInTheDocument();
    });

    it("renders the action for a team observer", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isTeamObserver: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={1}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm
          hostPlatform="darwin"
          isManagedLocalAccountEnabled
          managedAccountStatus="verified"
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Show managed account")).toBeInTheDocument();
    });

    it("hides the action when managed local account is not enabled", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm
          hostPlatform="darwin"
          isManagedLocalAccountEnabled={false}
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(
        screen.queryByText("Show managed account")
      ).not.toBeInTheDocument();
    });

    it("hides the action for non-ADE enrolled hosts (manual enrollment)", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (manual)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm
          hostPlatform="darwin"
          isManagedLocalAccountEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(
        screen.queryByText("Show managed account")
      ).not.toBeInTheDocument();
    });

    it("hides the action for hosts that are neither macOS nor Windows", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm
          hostPlatform="ubuntu"
          isManagedLocalAccountEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(
        screen.queryByText("Show managed account")
      ).not.toBeInTheDocument();
    });

    // Windows hosts get a managed account from fleetd after any MDM enrollment.
    it("shows the action for a Windows host that is not automatically enrolled", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (manual)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm
          hostPlatform="windows"
          isManagedLocalAccountEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Show managed account")).toBeInTheDocument();
    });

    it("shows the action for a Windows host with an existing account row even when the setting is off", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (manual)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm
          hostPlatform="windows"
          managedAccountStatus="verified"
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Show managed account")).toBeInTheDocument();
    });

    it("hides the action when host is not connected to Fleet MDM", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm={false}
          hostPlatform="darwin"
          isManagedLocalAccountEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(
        screen.queryByText("Show managed account")
      ).not.toBeInTheDocument();
    });

    it("hides the action on free tier", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: false,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm
          hostPlatform="darwin"
          isManagedLocalAccountEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(
        screen.queryByText("Show managed account")
      ).not.toBeInTheDocument();
    });

    it("disables the action with 'still being created' tooltip when status is pending", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm
          hostPlatform="darwin"
          isManagedLocalAccountEnabled
          managedAccountStatus="pending"
        />
      );

      await user.click(screen.getByText("Actions"));

      const option = screen.getByText("Show managed account");
      expect(option).toBeInTheDocument();
      expect(option).toHaveAttribute("aria-disabled", "true");

      await user.hover(option);
      await waitFor(() => {
        expect(
          screen.getByText(/The managed account is still being/i)
        ).toBeInTheDocument();
      });
    });

    it("disables the action with 'failed' tooltip when status is failed", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm
          hostPlatform="darwin"
          isManagedLocalAccountEnabled
          managedAccountStatus="failed"
        />
      );

      await user.click(screen.getByText("Actions"));

      const option = screen.getByText("Show managed account");
      expect(option).toBeInTheDocument();
      expect(option).toHaveAttribute("aria-disabled", "true");

      await user.hover(option);
      await waitFor(() => {
        expect(
          screen.getByText(/The managed account failed to be/i)
        ).toBeInTheDocument();
      });
    });

    it("shows the reported reason instead of the generic copy when the host sent one", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const detail =
        "this device's password policy rejected the generated 29-character password";

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (manual)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm
          hostPlatform="windows"
          isManagedLocalAccountEnabled
          managedAccountStatus="failed"
          managedAccountDetail={detail}
        />
      );

      await user.click(screen.getByText("Actions"));

      const option = screen.getByText("Show managed account");
      expect(option).toHaveAttribute("aria-disabled", "true");

      await user.hover(option);
      await waitFor(() => {
        expect(screen.getByText(detail)).toBeInTheDocument();
      });
      expect(
        screen.queryByText(/The managed account failed to be/i)
      ).not.toBeInTheDocument();
    });

    it("disables the action with 'next enrollment' tooltip when status is null (no record)", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm
          hostPlatform="darwin"
          isManagedLocalAccountEnabled
          managedAccountStatus={null}
        />
      );

      await user.click(screen.getByText("Actions"));

      const option = screen.getByText("Show managed account");
      expect(option).toBeInTheDocument();
      expect(option).toHaveAttribute("aria-disabled", "true");

      await user.hover(option);
      await waitFor(() => {
        expect(screen.getByText(/at the next enrollment/i)).toBeInTheDocument();
      });
    });

    it("enables the action when status is pending but password is available (e.g. viewed-and-waiting)", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (automatic)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm
          hostPlatform="darwin"
          isManagedLocalAccountEnabled
          managedAccountStatus="pending"
          managedAccountPasswordAvailable
        />
      );

      await user.click(screen.getByText("Actions"));

      const option = screen.getByText("Show managed account");
      expect(option).toBeInTheDocument();
      expect(option).not.toHaveAttribute("aria-disabled", "true");
    });

    it("renders the action for company-owned ADE enrollment status", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostMdmEnrollmentStatus="On (company-owned)"
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isConnectedToFleetMdm
          hostPlatform="darwin"
          isManagedLocalAccountEnabled
          managedAccountStatus="verified"
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Show managed account")).toBeInTheDocument();
    });
  });

  describe("Clear passcode action", () => {
    it("renders the action when an iOS host is enrolled in MDM", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            isMacMdmEnabledAndConfigured: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostPlatform="ios"
          hostMdmEnrollmentStatus="On (company-owned)"
          isConnectedToFleetMdm
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Clear passcode")).toBeInTheDocument();
    });

    // Technicians can clear passcodes on iOS/iPadOS hosts, globally or on a host
    // of their own fleet. Android stays admin/maintainer-only, and roles below
    // technician never see the action.
    it.each([
      {
        case: "renders for a global technician on an iOS host",
        currentUser: createMockUser(),
        isGlobalTechnician: true,
        hostTeamId: 1,
        hostPlatform: "ios",
        hostMdmEnrollmentStatus: "On (company-owned)" as const,
        expectVisible: true,
      },
      {
        case: "renders for a team technician on an iOS host of their fleet",
        currentUser: createMockUser({
          global_role: null,
          fleets: [createMockTeam({ id: 1, role: "technician" })],
        }),
        isGlobalTechnician: false,
        hostTeamId: 1,
        hostPlatform: "ios",
        hostMdmEnrollmentStatus: "On (company-owned)" as const,
        expectVisible: true,
      },
      {
        case: "does not render for an observer on an iOS host",
        currentUser: createMockUser({ global_role: "observer" }),
        isGlobalTechnician: false,
        hostTeamId: 1,
        hostPlatform: "ios",
        hostMdmEnrollmentStatus: "On (company-owned)" as const,
        expectVisible: false,
      },
      {
        case: "does not render for a technician on an Android host",
        currentUser: createMockUser(),
        isGlobalTechnician: true,
        hostTeamId: null,
        hostPlatform: "android",
        hostMdmEnrollmentStatus: "On (automatic)" as const,
        expectVisible: false,
      },
    ])(
      "$case",
      async ({
        currentUser,
        isGlobalTechnician,
        hostTeamId,
        hostPlatform,
        hostMdmEnrollmentStatus,
        expectVisible,
      }) => {
        const render = createCustomRenderer({
          context: {
            app: {
              isPremiumTier: true,
              isMacMdmEnabledAndConfigured: true,
              isAndroidMdmEnabledAndConfigured: true,
              isGlobalTechnician,
              currentUser,
            },
          },
        });

        const { user } = render(
          <HostActionsDropdown
            hostTeamId={hostTeamId}
            onSelect={noop}
            hostStatus="online"
            hostPlatform={hostPlatform}
            hostMdmEnrollmentStatus={hostMdmEnrollmentStatus}
            isConnectedToFleetMdm
            hostMdmDeviceStatus="unlocked"
            hostScriptsEnabled
          />
        );

        // A role with no actions at all on the host gets no dropdown to open.
        const actionsButton = screen.queryByText("Actions");
        if (actionsButton) {
          await user.click(actionsButton);
        }

        if (expectVisible) {
          expect(screen.queryByText("Clear passcode")).toBeInTheDocument();
        } else {
          expect(screen.queryByText("Clear passcode")).not.toBeInTheDocument();
        }
      }
    );

    it("does not render for non-iOS hosts", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            isMacMdmEnabledAndConfigured: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostPlatform="darwin"
          hostMdmEnrollmentStatus="On (company-owned)"
          isConnectedToFleetMdm
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Clear passcode")).not.toBeInTheDocument();
    });

    it("is hidden if Apple MDM is not enabled", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            isMacMdmEnabledAndConfigured: false,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostPlatform="ios"
          hostMdmEnrollmentStatus="On (company-owned)"
          isConnectedToFleetMdm
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Clear passcode")).not.toBeInTheDocument();
    });

    it("is hidden on Fleet free", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: false,
            isMacMdmEnabledAndConfigured: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostPlatform="ios"
          hostMdmEnrollmentStatus="On (company-owned)"
          isConnectedToFleetMdm
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.queryByText("Clear passcode")).not.toBeInTheDocument();
    });

    it.each<[HostMdmDeviceStatusUIState, string]>([
      ["locked", "locked"],
      ["locking", "locking"],
      ["unlocking", "unlocking"],
      ["locating", "locked"],
      ["wiping", "wiping"],
      ["wiped", "wiped"],
      ["clearing_passcode", "clearing passcode"],
    ])(
      "is disabled with tooltip when host status is %s",
      async (status, stateText) => {
        const render = createCustomRenderer({
          context: {
            app: {
              isGlobalAdmin: true,
              isPremiumTier: true,
              isMacMdmEnabledAndConfigured: true,
              currentUser: createMockUser(),
            },
          },
        });

        const { user } = render(
          <HostActionsDropdown
            hostTeamId={null}
            onSelect={noop}
            hostStatus="online"
            hostPlatform="ios"
            hostMdmEnrollmentStatus="On (company-owned)"
            isConnectedToFleetMdm
            hostMdmDeviceStatus={status}
            hostScriptsEnabled
          />
        );

        await user.click(screen.getByText("Actions"));

        const option = screen.getByText("Clear passcode");
        expect(option).toHaveAttribute("aria-disabled", "true");

        await user.hover(option);

        expect(
          await screen.findByText(
            `Clear passcode is unavailable while host is ${stateText}.`
          )
        ).toBeInTheDocument();
      }
    );

    it.each([
      {
        case: "is disabled with the passcode profile tooltip on Android",
        hostPlatform: "android",
        hostMdmEnrollmentStatus: "On (personal)" as const,
        tooltip: /This host has a profile that requires a passcode/,
      },
      {
        case: "keeps the permissions tooltip on iOS",
        hostPlatform: "ios",
        hostMdmEnrollmentStatus: "On (manual)" as const,
        tooltip: /Clear passcode permissions/,
      },
    ])(
      "$case when clear_passcode_allowed is false",
      async ({ hostPlatform, hostMdmEnrollmentStatus, tooltip }) => {
        const render = createCustomRenderer({
          context: {
            app: {
              isGlobalAdmin: true,
              isPremiumTier: true,
              isMacMdmEnabledAndConfigured: true,
              isAndroidMdmEnabledAndConfigured: true,
              currentUser: createMockUser(),
            },
          },
        });

        const { user } = render(
          <HostActionsDropdown
            hostTeamId={null}
            onSelect={noop}
            hostStatus="online"
            hostPlatform={hostPlatform}
            hostMdmEnrollmentStatus={hostMdmEnrollmentStatus}
            isConnectedToFleetMdm
            hostMdmDeviceStatus="unlocked"
            hostScriptsEnabled
            clearPasscodeAllowed={false}
          />
        );

        await user.click(screen.getByText("Actions"));

        const option = screen.getByText("Clear passcode");
        expect(option).toHaveAttribute("aria-disabled", "true");
        await user.hover(option);
        expect(await screen.findByText(tooltip)).toBeInTheDocument();
      }
    );

    it("is enabled on Android when clear_passcode_allowed is true", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            isAndroidMdmEnabledAndConfigured: true,
            currentUser: createMockUser(),
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostPlatform="android"
          hostMdmEnrollmentStatus="On (personal)"
          isConnectedToFleetMdm
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          clearPasscodeAllowed
        />
      );

      await user.click(screen.getByText("Actions"));

      expect(screen.getByText("Clear passcode")).not.toHaveAttribute(
        "aria-disabled",
        "true"
      );
    });
  });

  describe("Release from Apple Business action", () => {
    const globalAdminRender = createCustomRenderer({
      context: {
        app: {
          isGlobalAdmin: true,
          isPremiumTier: true,
          currentUser: createMockUser(),
          config: { mdm: { apple_business_enabled_and_configured: true } },
        },
      },
    });
    it("clicking it opens confirmation modal", async () => {
      const selectHandler = jest.fn();
      const { user } = globalAdminRender(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={selectHandler}
          hostStatus="online"
          hostPlatform="darwin"
          hostMdmEnrollmentStatus="On (company-owned)"
          isConnectedToFleetMdm
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isDEPAssignedToFleet
        />
      );

      await user.click(screen.getByText("Actions"));

      await waitFor(() =>
        expect(
          screen.getByText("Release from Apple Business")
        ).toBeInTheDocument()
      );

      await user.click(screen.getByText("Release from Apple Business"));

      expect(selectHandler).toHaveBeenCalledWith("releaseFromAB");
    });

    it("renders to global admin", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
            config: { mdm: { apple_business_enabled_and_configured: true } },
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostPlatform="darwin"
          hostMdmEnrollmentStatus="On (company-owned)"
          isConnectedToFleetMdm
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isDEPAssignedToFleet
        />
      );

      await user.click(screen.getByText("Actions"));

      await waitFor(() =>
        expect(
          screen.getByText("Release from Apple Business")
        ).toBeInTheDocument()
      );
    });
    it("renders to team admin", async () => {
      const teamID = 1;
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            currentUser: createMockUser({
              fleets: [createMockTeam({ id: teamID, role: "admin" })],
            }),
            config: { mdm: { apple_business_enabled_and_configured: true } },
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={teamID}
          onSelect={noop}
          hostStatus="online"
          hostPlatform="darwin"
          hostMdmEnrollmentStatus="On (company-owned)"
          isConnectedToFleetMdm
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isDEPAssignedToFleet
        />
      );

      await user.click(screen.getByText("Actions"));

      await waitFor(() =>
        expect(
          screen.getByText("Release from Apple Business")
        ).toBeInTheDocument()
      );
    });
    it("does not render to an any team admin", async () => {
      const teamID = 1;

      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier: true,
            currentUser: createMockUser({
              fleets: [createMockTeam({ id: 2, role: "admin" })],
            }),
            config: { mdm: { apple_business_enabled_and_configured: true } },
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={teamID}
          onSelect={noop}
          hostStatus="online"
          hostPlatform="darwin"
          hostMdmEnrollmentStatus="On (company-owned)"
          isConnectedToFleetMdm
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isDEPAssignedToFleet
        />
      );

      await user.click(screen.getByText("Actions"));

      await waitFor(() =>
        expect(
          screen.queryByText("Release from Apple Business")
        ).not.toBeInTheDocument()
      );
    });

    it("does not render when apple business is disabled", async () => {
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin: true,
            isPremiumTier: true,
            currentUser: createMockUser(),
            config: { mdm: { apple_business_enabled_and_configured: false } },
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostPlatform="darwin"
          hostMdmEnrollmentStatus="On (company-owned)"
          isConnectedToFleetMdm
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
          isDEPAssignedToFleet
        />
      );

      await user.click(screen.getByText("Actions"));

      await waitFor(() =>
        expect(
          screen.queryByText("Release from Apple Business")
        ).not.toBeInTheDocument()
      );
    });

    it("does not render when host is not DEP assigned to Fleet", async () => {
      const { user } = globalAdminRender(
        <HostActionsDropdown
          hostTeamId={null}
          onSelect={noop}
          hostStatus="online"
          hostPlatform="darwin"
          hostMdmEnrollmentStatus="On (company-owned)"
          isConnectedToFleetMdm={false}
          hostMdmDeviceStatus="unlocked"
          hostScriptsEnabled
        />
      );

      await user.click(screen.getByText("Actions"));

      await waitFor(() =>
        expect(
          screen.queryByText("Release from Apple Business")
        ).not.toBeInTheDocument()
      );
    });

    const inABValues: MdmEnrollmentStatus[] = [
      "On (company-owned)",
      "On (automatic)",
      "Pending",
    ];

    it.each(inABValues)(
      "does render for %s device state indicating it's in Apple Business",
      async (deviceState: MdmEnrollmentStatus) => {
        const { user } = globalAdminRender(
          <HostActionsDropdown
            hostTeamId={null}
            onSelect={noop}
            hostStatus="online"
            hostPlatform="darwin"
            hostMdmEnrollmentStatus={deviceState}
            isConnectedToFleetMdm
            isDEPAssignedToFleet
            hostMdmDeviceStatus="unlocked"
            hostScriptsEnabled
          />
        );

        await user.click(screen.getByText("Actions"));

        await waitFor(() =>
          expect(
            screen.getByText("Release from Apple Business")
          ).toBeInTheDocument()
        );
      }
    );

    it.each(MDM_ENROLLMENT_STATUSES.filter((s) => !inABValues.includes(s)))(
      "does not render for %s device state indicating it's not in Apple Business",
      async (deviceState: MdmEnrollmentStatus) => {
        const { user } = globalAdminRender(
          <HostActionsDropdown
            hostTeamId={null}
            onSelect={noop}
            hostStatus="online"
            hostPlatform="darwin"
            hostMdmEnrollmentStatus={deviceState}
            isConnectedToFleetMdm
            hostMdmDeviceStatus="unlocked"
            hostScriptsEnabled
            isDEPAssignedToFleet
          />
        );

        await user.click(screen.getByText("Actions"));

        await waitFor(() =>
          expect(
            screen.queryByText("Release from Apple Business")
          ).not.toBeInTheDocument()
        );
      }
    );
  });

  describe("View unlock PIN action", () => {
    const renderDropdown = async ({
      currentUser = createMockUser({ global_role: "admin" }),
      hostTeamId = null,
      isPremiumTier = true,
      hostPlatform = "android",
      unlockPinAvailable,
      hostMdmDeviceStatus = "unlocked",
    }: {
      currentUser?: ReturnType<typeof createMockUser>;
      hostTeamId?: number | null;
      isPremiumTier?: boolean;
      hostPlatform?: string;
      unlockPinAvailable?: boolean;
      hostMdmDeviceStatus?: HostMdmDeviceStatusUIState;
    } = {}) => {
      const render = createCustomRenderer({
        context: {
          app: {
            isPremiumTier,
            isAndroidMdmEnabledAndConfigured: true,
            isMacMdmEnabledAndConfigured: true,
            isGlobalAdmin: currentUser.global_role === "admin",
            isGlobalMaintainer: currentUser.global_role === "maintainer",
            isGlobalObserver: currentUser.global_role === "observer",
            isGlobalTechnician: currentUser.global_role === "technician",
            currentUser,
          },
        },
      });

      const { user } = render(
        <HostActionsDropdown
          hostTeamId={hostTeamId}
          onSelect={noop}
          hostStatus="online"
          hostPlatform={hostPlatform}
          hostMdmEnrollmentStatus="On (automatic)"
          isConnectedToFleetMdm
          hostMdmDeviceStatus={hostMdmDeviceStatus}
          hostScriptsEnabled={false}
          unlockPinAvailable={unlockPinAvailable}
        />
      );

      // The dropdown renders nothing when no actions are available.
      const actionsButton = screen.queryByText("Actions");
      if (actionsButton) {
        await user.click(actionsButton);
      }
    };

    it("shows the action directly after Lock for an Android admin when the PIN is available", async () => {
      await renderDropdown({ unlockPinAvailable: true });

      const labels = screen
        .getAllByText(
          /^(Transfer|Unenroll|Lock|View unlock PIN|Wipe|Clear passcode|Delete)$/
        )
        .map((element) => element.textContent);
      expect(labels).toContain("View unlock PIN");
      expect(labels.indexOf("View unlock PIN")).toBe(
        labels.indexOf("Lock") + 1
      );
    });

    it("shows the action for a team maintainer", async () => {
      await renderDropdown({
        unlockPinAvailable: true,
        hostTeamId: 1,
        currentUser: createMockUser({
          global_role: null,
          fleets: [createMockTeam({ id: 1, role: "maintainer" })],
        }),
      });
      expect(screen.getByText("View unlock PIN")).toBeInTheDocument();
    });

    it("shows the action for a global maintainer", async () => {
      await renderDropdown({
        unlockPinAvailable: true,
        currentUser: createMockUser({ global_role: "maintainer" }),
      });
      expect(screen.getByText("View unlock PIN")).toBeInTheDocument();
    });

    it("hides the action when the PIN is unavailable", async () => {
      await renderDropdown({ unlockPinAvailable: false });
      expect(screen.queryByText("View unlock PIN")).not.toBeInTheDocument();
    });

    it("hides the action when unlock_pin_available is missing", async () => {
      await renderDropdown();
      expect(screen.queryByText("View unlock PIN")).not.toBeInTheDocument();
    });

    it.each<HostMdmDeviceStatusUIState>([
      "locking",
      "locked",
      "unlocking",
      "wiping",
      "wiped",
      "clearing_passcode",
      "unenrolling",
    ])("hides the action while the device status is %s", async (status) => {
      await renderDropdown({
        unlockPinAvailable: true,
        hostMdmDeviceStatus: status,
      });
      expect(screen.queryByText("View unlock PIN")).not.toBeInTheDocument();
    });

    it("hides the action on Fleet Free", async () => {
      await renderDropdown({ unlockPinAvailable: true, isPremiumTier: false });
      expect(screen.queryByText("View unlock PIN")).not.toBeInTheDocument();
    });

    it.each<UserRole>(["observer", "observer_plus", "technician"])(
      "hides the action for a global %s",
      async (role) => {
        await renderDropdown({
          unlockPinAvailable: true,
          currentUser: createMockUser({ global_role: role }),
        });
        expect(screen.queryByText("View unlock PIN")).not.toBeInTheDocument();
      }
    );

    it.each<UserRole>(["observer", "observer_plus", "technician"])(
      "hides the action for a team %s",
      async (role) => {
        await renderDropdown({
          unlockPinAvailable: true,
          hostTeamId: 1,
          currentUser: createMockUser({
            global_role: null,
            fleets: [createMockTeam({ id: 1, role })],
          }),
        });
        expect(screen.queryByText("View unlock PIN")).not.toBeInTheDocument();
      }
    );

    it.each(["darwin", "ios", "windows", "ubuntu"])(
      "hides the action for a %s host",
      async (hostPlatform) => {
        await renderDropdown({ unlockPinAvailable: true, hostPlatform });
        expect(screen.queryByText("View unlock PIN")).not.toBeInTheDocument();
      }
    );

    it("still shows Lock and never shows Unlock on Android", async () => {
      await renderDropdown({ unlockPinAvailable: true });
      expect(screen.getByText("Lock")).toBeInTheDocument();
      expect(screen.queryByText("Unlock")).not.toBeInTheDocument();
    });
  });
});
