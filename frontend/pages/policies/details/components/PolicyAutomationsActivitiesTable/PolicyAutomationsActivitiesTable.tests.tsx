import { screen, waitFor } from "@testing-library/react";
import React from "react";

import {
  PRE_INSTALL_QUERY_FAIL_OUTPUT,
  SKIPPED_INSTALL_DETAILS,
} from "components/ActivityDetails/InstallDetails/constants";
import {
  SKIPPED_INSTALL_DEADLINE_EXPLANATION,
  SKIPPED_INSTALL_NOTIFY_EXPLANATION,
} from "components/ActivityDetails/NotifyBeforePatchingDetailsModal/helpers";
import { ActivityType } from "interfaces/activity";
import { IPolicy, IPolicyAutomationActivity } from "interfaces/policy";
import policiesAPI from "services/entities/policies";
import {
  createCustomRenderer,
  expectTruncationTooltip,
  mockTruncatedTextLayout,
} from "test/test-utils";

import {
  getAutomationRunDisplayName,
  getAutomationStatusIcon,
  getDetailOutputText,
} from "./helpers";
import PolicyAutomationsActivitiesTable from "./PolicyAutomationsActivitiesTable";

jest.mock("services/entities/policies");

const mockPolicy: IPolicy = {
  id: 123,
  name: "Test policy",
  query: "SELECT 1",
  description: "",
  author_id: 1,
  author_name: "Test",
  author_email: "test@example.com",
  resolution: "",
  platform: "",
  fleet_id: null,
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
  critical: false,
  calendar_events_enabled: false,
  conditional_access_enabled: false,
  type: "custom",
};

const mockActivity = (
  overrides: Partial<IPolicyAutomationActivity> = {}
): IPolicyAutomationActivity => ({
  id: 1,
  created_at: "2026-06-12T15:04:05Z",
  type: ActivityType.InstalledSoftware,
  fleet_initiated: true,
  details: { policy_id: 123, software_title: "1Password" },
  host_id: 42,
  host_display_name: "Anna's MacBook Pro",
  status: "success",
  output: null,
  pre_install_output: null,
  post_install_output: null,
  ...overrides,
});

const mockResponse = (
  activities: IPolicyAutomationActivity[],
  count = activities.length
) => ({
  activities,
  count,
  meta: { has_next_results: false, has_previous_results: false },
});

describe("getAutomationRunDisplayName", () => {
  it("labels software success and failure with the title", () => {
    expect(
      getAutomationRunDisplayName(mockActivity({ status: "success" }))
    ).toBe("Software installed (1Password)");
    expect(getAutomationRunDisplayName(mockActivity({ status: "error" }))).toBe(
      "Software failed (1Password)"
    );
  });

  it("prefers the display-name override over the raw title on software success and failure", () => {
    expect(
      getAutomationRunDisplayName(
        mockActivity({
          status: "success",
          details: {
            policy_id: 123,
            software_title: "1Password",
            software_display_name: "1Password (renamed by admin)",
          },
        })
      )
    ).toBe("Software installed (1Password (renamed by admin))");
    expect(
      getAutomationRunDisplayName(
        mockActivity({
          status: "error",
          details: {
            policy_id: 123,
            software_title: "1Password",
            software_display_name: "1Password (renamed by admin)",
          },
        })
      )
    ).toBe("Software failed (1Password (renamed by admin))");
  });

  it("labels a patch-when-closed skip as skipped, not failed", () => {
    expect(
      getAutomationRunDisplayName(
        mockActivity({
          status: "error",
          details: {
            policy_id: 123,
            software_title: "1Password",
            skipped_install: true,
          },
        })
      )
    ).toBe("Patch skipped (1Password)");
  });

  it("prefers the display-name override on a patch-skipped row", () => {
    expect(
      getAutomationRunDisplayName(
        mockActivity({
          status: "error",
          details: {
            policy_id: 123,
            software_title: "1Password",
            software_display_name: "1Password (renamed by admin)",
            skipped_install: true,
          },
        })
      )
    ).toBe("Patch skipped (1Password (renamed by admin))");
  });

  it("labels a successful notify as 'Notified end user' and a failure as 'Failed to notify'", () => {
    expect(
      getAutomationRunDisplayName(
        mockActivity({
          type: ActivityType.NotifiedEndUserBeforePatching,
          status: "success",
          details: { policy_id: 123, software_title: "1Password" },
        })
      )
    ).toBe("Notified end user (1Password)");
    expect(
      getAutomationRunDisplayName(
        mockActivity({
          type: ActivityType.NotifiedEndUserBeforePatching,
          status: "error",
          details: { policy_id: 123, software_title: "1Password" },
        })
      )
    ).toBe("Failed to notify (1Password)");
  });

  it("falls back to software_titles[0] on notify rows when software_title is absent and no policy scope is passed", () => {
    expect(
      getAutomationRunDisplayName(
        mockActivity({
          type: ActivityType.NotifiedEndUserBeforePatching,
          status: "success",
          details: {
            policy_id: 123,
            software_titles: ["1Password", "Slack"],
          },
        })
      )
    ).toBe("Notified end user (1Password)");
  });

  it("scopes a multi-title notify to the title paired with the current policy", () => {
    expect(
      getAutomationRunDisplayName(
        mockActivity({
          type: ActivityType.NotifiedEndUserBeforePatching,
          status: "success",
          details: {
            software_titles: ["1Password", "Slack"],
            policy_ids: [222, 123],
          },
        }),
        123
      )
    ).toBe("Notified end user (Slack)");
  });

  it("prefers details.software[i].display_name over the paired software_titles[i]", () => {
    expect(
      getAutomationRunDisplayName(
        mockActivity({
          type: ActivityType.NotifiedEndUserBeforePatching,
          status: "success",
          details: {
            software: [
              {
                title: "1Password",
                display_name: "1Password (renamed by admin)",
              },
            ],
            software_titles: ["1Password"],
            policy_ids: [123],
          },
        }),
        123
      )
    ).toBe("Notified end user (1Password (renamed by admin))");
    expect(
      getAutomationRunDisplayName(
        mockActivity({
          type: ActivityType.NotifiedEndUserBeforePatching,
          status: "error",
          details: {
            software: [
              {
                title: "1Password",
                display_name: "1Password (renamed by admin)",
              },
            ],
            software_titles: ["1Password"],
            policy_ids: [123],
          },
        }),
        123
      )
    ).toBe("Failed to notify (1Password (renamed by admin))");
  });

  it("picks the display_name paired with currentPolicyId on a multi-title notify", () => {
    expect(
      getAutomationRunDisplayName(
        mockActivity({
          type: ActivityType.NotifiedEndUserBeforePatching,
          status: "success",
          details: {
            software: [
              {
                title: "1Password",
                display_name: "1Password (renamed by admin)",
              },
              { title: "Slack", display_name: "Slack (renamed by admin)" },
            ],
            policy_ids: [222, 123],
          },
        }),
        123
      )
    ).toBe("Notified end user (Slack (renamed by admin))");
  });

  it("falls back to the raw title when software[i].display_name is empty", () => {
    expect(
      getAutomationRunDisplayName(
        mockActivity({
          type: ActivityType.NotifiedEndUserBeforePatching,
          status: "success",
          details: {
            software: [{ title: "1Password" }],
            policy_ids: [123],
          },
        }),
        123
      )
    ).toBe("Notified end user (1Password)");
  });

  it("falls back to the first title when policy_ids and software_titles are desynced", () => {
    // A deleted policy leaves patch_notification_apps.policy_id NULL, so the
    // BE emits fewer policy_ids than software_titles and index-alignment is
    // no longer safe. Fall back to the first title rather than mismatching.
    expect(
      getAutomationRunDisplayName(
        mockActivity({
          type: ActivityType.NotifiedEndUserBeforePatching,
          status: "success",
          details: {
            software_titles: ["1Password", "Slack"],
            policy_ids: [123],
          },
        }),
        123
      )
    ).toBe("Notified end user (1Password)");
  });

  it("treats App Store (VPP) apps as software", () => {
    expect(
      getAutomationRunDisplayName(
        mockActivity({
          type: ActivityType.InstalledAppStoreApp,
          details: { policy_id: 123, software_title: "Logic Pro" },
        })
      )
    ).toBe("Software installed (Logic Pro)");
  });

  it("labels scripts with the script name", () => {
    expect(
      getAutomationRunDisplayName(
        mockActivity({
          type: ActivityType.RanScript,
          status: "error",
          details: { policy_id: 123, script_name: "remediate.sh" },
        })
      )
    ).toBe("Script failed (remediate.sh)");
  });

  it("labels the named automation types", () => {
    const cases: [
      ActivityType,
      IPolicyAutomationActivity["status"],
      string
    ][] = [
      [
        ActivityType.RanAutomationCalendarEvent,
        "success",
        "Calendar event created",
      ],
      [
        ActivityType.FailedAutomationCalendarEvent,
        "error",
        "Calendar event failed",
      ],
      [
        ActivityType.RanAutomationConditionalAccess,
        "success",
        "Single sign-on blocked",
      ],
      [
        ActivityType.FailedAutomationConditionalAccess,
        "error",
        "Single sign-on failed",
      ],
      [ActivityType.RanAutomationWebhook, "success", "Webhook queued"],
      [ActivityType.FailedAutomationWebhook, "error", "Webhook failed"],
      [ActivityType.RanAutomationTicket, "success", "Ticket queued"],
      [ActivityType.FailedAutomationTicket, "error", "Ticket failed"],
    ];
    cases.forEach(([type, status, label]) => {
      expect(getAutomationRunDisplayName(mockActivity({ type, status }))).toBe(
        label
      );
    });
  });
});

describe("getAutomationStatusIcon", () => {
  it("uses a muted grey error glyph for a skip, red for other failures, green for success", () => {
    expect(
      getAutomationStatusIcon(
        mockActivity({
          status: "error",
          details: {
            policy_id: 123,
            software_title: "1Password",
            skipped_install: true,
          },
        })
      )
    ).toEqual({ name: "error", color: "ui-fleet-black-50" });
    expect(getAutomationStatusIcon(mockActivity({ status: "error" }))).toEqual({
      name: "error",
    });
    expect(
      getAutomationStatusIcon(mockActivity({ status: "success" }))
    ).toEqual({ name: "success" });
  });

  it("uses the grey error glyph for a successful 'end user notified' row and red for the failure row", () => {
    expect(
      getAutomationStatusIcon(
        mockActivity({
          type: ActivityType.NotifiedEndUserBeforePatching,
          status: "success",
        })
      )
    ).toEqual({ name: "error", color: "ui-fleet-black-50" });
    expect(
      getAutomationStatusIcon(
        mockActivity({
          type: ActivityType.NotifiedEndUserBeforePatching,
          status: "error",
        })
      )
    ).toEqual({ name: "error" });
  });
});

describe("getDetailOutputText for notify rows", () => {
  it("renders the 1-hour sentence when time_before is 3600", () => {
    expect(
      getDetailOutputText(
        mockActivity({
          type: ActivityType.NotifiedEndUserBeforePatching,
          status: "success",
          details: {
            policy_id: 123,
            software_title: "1Password",
            time_before: 3600,
          },
        })
      )
    ).toMatch(/Patch will be forced in 1 hour\./);
  });

  it("renders the 5-minute sentence when time_before is 300 (reminder)", () => {
    const text = getDetailOutputText(
      mockActivity({
        type: ActivityType.NotifiedEndUserBeforePatching,
        status: "success",
        details: {
          policy_id: 123,
          software_title: "1Password",
          time_before: 300,
        },
      })
    );
    expect(text).toMatch(/Patch will be forced in 5 minutes\./);
    // The recovery-cadence tail is a system default and stays "1 hour".
    expect(text).toMatch(/patches it after 1 hour/);
  });

  it("renders the exit-code reason for a screen-locked notify failure (#53769)", () => {
    expect(
      getDetailOutputText(
        mockActivity({
          type: ActivityType.NotifiedEndUserBeforePatching,
          status: "error",
          details: {
            policy_id: 123,
            software_title: "1Password",
            time_before: 3600,
            script_execution_id: "exec-1",
            exit_code: 41,
          },
        })
      )
    ).toMatch(/screen was locked/i);
  });

  it("renders the deferred sentence for a notify failure with no script execution id", () => {
    expect(
      getDetailOutputText(
        mockActivity({
          type: ActivityType.NotifiedEndUserBeforePatching,
          status: "error",
          details: {
            policy_id: 123,
            software_title: "1Password",
            time_before: 3600,
          },
        })
      )
    ).toMatch(/Another notification was displayed/);
  });

  it("returns the unexpected-failure sentence for a notify failure with an unmapped exit code", () => {
    expect(
      getDetailOutputText(
        mockActivity({
          type: ActivityType.NotifiedEndUserBeforePatching,
          status: "error",
          output: "screen was locked",
          details: {
            policy_id: 123,
            software_title: "1Password",
            time_before: 3600,
            script_execution_id: "exec-1",
            exit_code: 99,
          },
        })
      )
    ).toMatch(/notification failed unexpectedly/i);
  });

  it("returns the 'end user wasn't logged in' sentence for a notify failure with exit code 40", () => {
    expect(
      getDetailOutputText(
        mockActivity({
          type: ActivityType.NotifiedEndUserBeforePatching,
          status: "error",
          output: "No user is logged in at the GUI.",
          details: {
            policy_id: 123,
            software_title: "1Password",
            time_before: 3600,
            script_execution_id: "exec-1",
            exit_code: 40,
          },
        })
      )
    ).toMatch(/end user wasn't logged in/i);
  });

  it("returns the 'scripts are disabled' sentence for a notify failure with exit code -2", () => {
    expect(
      getDetailOutputText(
        mockActivity({
          type: ActivityType.NotifiedEndUserBeforePatching,
          status: "error",
          output: "Scripts are disabled",
          details: {
            policy_id: 123,
            software_title: "1Password",
            time_before: 3600,
            script_execution_id: "exec-1",
            exit_code: -2,
          },
        })
      )
    ).toMatch(/scripts are disabled on the host/i);
  });
});

describe("getDetailOutputText", () => {
  it("explains a patch-when-closed skip rather than returning empty text", () => {
    expect(
      getDetailOutputText(
        mockActivity({
          status: "error",
          pre_install_output: "",
          details: {
            policy_id: 123,
            software_title: "1Password",
            skipped_install: true,
            patch_when_closed: true,
          },
        })
      )
    ).toBe(SKIPPED_INSTALL_DETAILS);
  });

  it("explains a notify-before-patching skip with the notification sentence", () => {
    // pre_install_output is empty on this endpoint — the booleans discriminate.
    expect(
      getDetailOutputText(
        mockActivity({
          status: "error",
          pre_install_output: "",
          details: {
            policy_id: 123,
            software_title: "1Password",
            skipped_install: true,
            patch_when_closed: false,
            notify_before_patching: true,
          },
        })
      )
    ).toBe(SKIPPED_INSTALL_NOTIFY_EXPLANATION);
  });

  it("explains a deadline skip with the deadline sentence", () => {
    expect(
      getDetailOutputText(
        mockActivity({
          status: "error",
          pre_install_output: "",
          details: {
            policy_id: 123,
            software_title: "1Password",
            skipped_install: true,
            patch_when_closed: false,
            patch_deadline: true,
          },
        })
      )
    ).toBe(SKIPPED_INSTALL_DEADLINE_EXPLANATION);
  });

  // Legacy fallback: on activity rows written before the booleans landed,
  // patch_when_closed === false still implies notify (deadline didn't exist
  // yet in that window).
  it("falls back to notify copy when only patch_when_closed:false is present", () => {
    expect(
      getDetailOutputText(
        mockActivity({
          status: "error",
          pre_install_output: "",
          details: {
            policy_id: 123,
            software_title: "1Password",
            skipped_install: true,
            patch_when_closed: false,
          },
        })
      )
    ).toBe(SKIPPED_INSTALL_NOTIFY_EXPLANATION);
  });

  it("treats a skip recorded before patch_when_closed existed as patch-when-closed", () => {
    expect(
      getDetailOutputText(
        mockActivity({
          status: "error",
          pre_install_output: "",
          details: {
            policy_id: 123,
            software_title: "1Password",
            skipped_install: true,
          },
        })
      )
    ).toBe(SKIPPED_INSTALL_DETAILS);
  });

  it("reports the query-fail copy for an install stopped by its pre-install query", () => {
    expect(
      getDetailOutputText(
        mockActivity({
          status: "error",
          pre_install_output: "",
          details: { policy_id: 123, software_title: "1Password" },
        })
      )
    ).toBe(PRE_INSTALL_QUERY_FAIL_OUTPUT);
  });

  it("returns empty text when no pre-install query was configured", () => {
    expect(
      getDetailOutputText(
        mockActivity({
          status: "error",
          pre_install_output: null,
          details: { policy_id: 123, software_title: "1Password" },
        })
      )
    ).toBe("");
  });

  it("returns empty text for a successful install even though its pre-install output is empty", () => {
    expect(
      getDetailOutputText(
        mockActivity({
          status: "success",
          pre_install_output: "",
          details: { policy_id: 123, software_title: "1Password" },
        })
      )
    ).toBe("");
  });

  it("does not report the query-fail copy for a non-install activity even with an empty pre-install output", () => {
    expect(
      getDetailOutputText(
        mockActivity({
          type: ActivityType.RanScript,
          status: "error",
          pre_install_output: "",
          details: { policy_id: 123, script_name: "remediate.sh" },
        })
      )
    ).toBe("");
  });
});

describe("PolicyAutomationsActivitiesTable", () => {
  const render = createCustomRenderer({ withBackendMock: true });

  beforeEach(() => {
    jest.clearAllMocks();
  });

  afterEach(() => {
    jest.restoreAllMocks();
  });

  it("renders the header, run count, and a host link", async () => {
    (policiesAPI.getAutomationActivities as jest.Mock).mockResolvedValue(
      mockResponse([mockActivity()], 1)
    );

    render(
      <PolicyAutomationsActivitiesTable
        policy={mockPolicy}
        canResetPolicy={false}
      />
    );

    expect(screen.getByText("Automation runs")).toBeInTheDocument();
    expect(await screen.findByText("Anna's MacBook Pro")).toBeInTheDocument();
    expect(screen.getByText("1 run")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Search hosts")).toBeInTheDocument();
  });

  it("shows the full host name in a tooltip when it is truncated", async () => {
    const longHostName = `DESKTOP-${"0123456789ABCDEF".repeat(8)}`;
    mockTruncatedTextLayout();
    (policiesAPI.getAutomationActivities as jest.Mock).mockResolvedValue(
      mockResponse([mockActivity({ host_display_name: longHostName })], 1)
    );

    const { user } = render(
      <PolicyAutomationsActivitiesTable
        policy={mockPolicy}
        canResetPolicy={false}
      />
    );

    await expectTruncationTooltip(user, longHostName);
  });

  it("prefills the host search and fetches that host's runs", async () => {
    (policiesAPI.getAutomationActivities as jest.Mock).mockResolvedValue(
      mockResponse([mockActivity()], 1)
    );

    render(
      <PolicyAutomationsActivitiesTable
        policy={mockPolicy}
        canResetPolicy={false}
        initialSearchQuery="Anna's MacBook Pro"
      />
    );

    expect(await screen.findByPlaceholderText("Search hosts")).toHaveValue(
      "Anna's MacBook Pro"
    );
    expect(policiesAPI.getAutomationActivities).toHaveBeenCalledWith(
      expect.objectContaining({ query: "Anna's MacBook Pro" })
    );
  });

  it("fetches the given host's runs by id only, showing its name in the search", async () => {
    (policiesAPI.getAutomationActivities as jest.Mock).mockResolvedValue(
      mockResponse([mockActivity()], 1)
    );

    render(
      <PolicyAutomationsActivitiesTable
        policy={mockPolicy}
        canResetPolicy={false}
        initialSearchQuery="Anna's MacBook Pro"
        hostId={42}
      />
    );

    await waitFor(() =>
      expect(policiesAPI.getAutomationActivities).toHaveBeenCalledWith(
        expect.objectContaining({ query: undefined, hostId: 42 })
      )
    );
    expect(screen.getByPlaceholderText("Search hosts")).toHaveValue(
      "Anna's MacBook Pro"
    );
  });

  it("keeps the search and filtered empty state for a host with no runs", async () => {
    (policiesAPI.getAutomationActivities as jest.Mock).mockResolvedValue(
      mockResponse([], 0)
    );

    render(
      <PolicyAutomationsActivitiesTable
        policy={mockPolicy}
        canResetPolicy={false}
        hostId={42}
      />
    );

    expect(
      await screen.findByText("No automation runs match your filters")
    ).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Search hosts")).toBeInTheDocument();
  });

  it("reports search changes", async () => {
    (policiesAPI.getAutomationActivities as jest.Mock).mockResolvedValue(
      mockResponse([mockActivity()], 1)
    );
    const onSearchQueryChange = jest.fn();

    const { user } = render(
      <PolicyAutomationsActivitiesTable
        policy={mockPolicy}
        canResetPolicy={false}
        onSearchQueryChange={onSearchQueryChange}
      />
    );

    await user.type(await screen.findByPlaceholderText("Search hosts"), "Anna");

    await waitFor(() =>
      expect(onSearchQueryChange).toHaveBeenLastCalledWith("Anna")
    );
  });

  it("renders one row per host for a batch activity sharing an activity id", async () => {
    (policiesAPI.getAutomationActivities as jest.Mock).mockResolvedValue(
      mockResponse([
        mockActivity({
          id: 41,
          type: ActivityType.RanAutomationWebhook,
          details: { policy_id: 123 },
          host_id: 1,
          host_display_name: "batch-host-a",
        }),
        mockActivity({
          id: 41,
          type: ActivityType.RanAutomationWebhook,
          details: { policy_id: 123 },
          host_id: 2,
          host_display_name: "batch-host-b",
        }),
      ])
    );

    render(
      <PolicyAutomationsActivitiesTable
        policy={mockPolicy}
        canResetPolicy={false}
      />
    );

    // Both (activity, host) rows must render even though they share id 41.
    expect(await screen.findByText("batch-host-a")).toBeInTheDocument();
    expect(screen.getByText("batch-host-b")).toBeInTheDocument();
    expect(screen.getByText("2 runs")).toBeInTheDocument();
  });

  it("shows the Reset policy button only when allowed", async () => {
    (policiesAPI.getAutomationActivities as jest.Mock).mockResolvedValue(
      mockResponse([mockActivity()], 1)
    );

    const { rerender } = render(
      <PolicyAutomationsActivitiesTable
        policy={mockPolicy}
        canResetPolicy={false}
      />
    );
    await screen.findByText("Anna's MacBook Pro");
    expect(
      screen.queryByRole("button", { name: /reset policy/i })
    ).not.toBeInTheDocument();

    rerender(
      <PolicyAutomationsActivitiesTable policy={mockPolicy} canResetPolicy />
    );
    expect(
      screen.getByRole("button", { name: /reset policy/i })
    ).toBeInTheDocument();
  });

  it("renders the empty state when there are no runs", async () => {
    (policiesAPI.getAutomationActivities as jest.Mock).mockResolvedValue(
      mockResponse([], 0)
    );

    render(
      <PolicyAutomationsActivitiesTable
        policy={mockPolicy}
        canResetPolicy={false}
      />
    );

    expect(await screen.findByText("No automation runs")).toBeInTheDocument();
  });

  it("resets the whole policy from the header button", async () => {
    (policiesAPI.getAutomationActivities as jest.Mock).mockResolvedValue(
      mockResponse([mockActivity()], 1)
    );
    (policiesAPI.reset as jest.Mock).mockResolvedValue(undefined);

    const { user } = render(
      <PolicyAutomationsActivitiesTable policy={mockPolicy} canResetPolicy />
    );

    await user.click(screen.getByRole("button", { name: "Reset policy" }));
    await user.click(screen.getByRole("button", { name: "Reset" }));

    await waitFor(() =>
      expect(policiesAPI.reset).toHaveBeenCalledWith(123, undefined)
    );
  });

  it("resets the policy only for the run's host when opened from a run", async () => {
    (policiesAPI.getAutomationActivities as jest.Mock).mockResolvedValue(
      mockResponse([mockActivity()], 1)
    );
    (policiesAPI.reset as jest.Mock).mockResolvedValue(undefined);

    const { user } = render(
      <PolicyAutomationsActivitiesTable policy={mockPolicy} canResetPolicy />
    );

    await user.click(await screen.findByText("Software installed (1Password)"));
    // The header also has a "Reset policy" button; the run's modal renders last.
    const resetButtons = screen.getAllByRole("button", {
      name: "Reset policy",
    });
    await user.click(resetButtons[resetButtons.length - 1]);
    expect(
      screen.getByText("Anna's MacBook Pro", { selector: "b" })
    ).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Reset" }));

    await waitFor(() =>
      expect(policiesAPI.reset).toHaveBeenCalledWith(123, 42)
    );
  });

  it("keeps a host-scoped reset when the run's host has no display name", async () => {
    (policiesAPI.getAutomationActivities as jest.Mock).mockResolvedValue(
      mockResponse([mockActivity({ host_display_name: "" })], 1)
    );
    (policiesAPI.reset as jest.Mock).mockResolvedValue(undefined);

    const { user } = render(
      <PolicyAutomationsActivitiesTable policy={mockPolicy} canResetPolicy />
    );

    await user.click(await screen.findByText("Software installed (1Password)"));
    const resetButtons = screen.getAllByRole("button", {
      name: "Reset policy",
    });
    await user.click(resetButtons[resetButtons.length - 1]);
    expect(
      screen.getByText(/this host until its next check in/)
    ).toBeInTheDocument();
    expect(screen.queryByText(/all hosts/)).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Reset" }));

    await waitFor(() =>
      expect(policiesAPI.reset).toHaveBeenCalledWith(123, 42)
    );
  });

  it("shows a loading spinner while the next page loads", async () => {
    const firstPage = Array.from({ length: 50 }, (_, i) =>
      mockActivity({
        id: i + 1,
        host_id: i + 1,
        host_display_name: `host-${i + 1}`,
      })
    );
    let resolveSecondPage: (
      response: ReturnType<typeof mockResponse>
    ) => void = () => undefined;
    const secondPage = new Promise<ReturnType<typeof mockResponse>>(
      (resolve) => {
        resolveSecondPage = resolve;
      }
    );
    jest
      .mocked(policiesAPI.getAutomationActivities)
      .mockImplementation(({ page }) =>
        page === 0
          ? Promise.resolve({
              ...mockResponse(firstPage, 51),
              meta: { has_next_results: true, has_previous_results: false },
            })
          : secondPage
      );

    const { user } = render(
      <PolicyAutomationsActivitiesTable
        policy={mockPolicy}
        canResetPolicy={false}
      />
    );
    expect(await screen.findByText("host-1")).toBeInTheDocument();
    expect(screen.queryByTestId("spinner")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Next" }));

    // The previous page stays on screen until the next one arrives.
    expect(await screen.findByTestId("spinner")).toBeInTheDocument();
    expect(screen.getByText("host-1")).toBeInTheDocument();

    resolveSecondPage(
      mockResponse(
        [mockActivity({ id: 51, host_id: 51, host_display_name: "host-51" })],
        51
      )
    );
    expect(await screen.findByText("host-51")).toBeInTheDocument();
    expect(screen.queryByTestId("spinner")).not.toBeInTheDocument();
  });

  it("renders early notice output", () => {
    expect(
      getDetailOutputText(
        mockActivity({
          type: ActivityType.NotifiedEndUserBeforePatching,
          status: "success",
          details: {
            policy_id: 123,
            software_title: "Slack",
            time_before: null,
          },
        })
      )
    ).toBe("End user was notified about the patch deadline.");
  });
});
