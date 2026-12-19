import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import React from "react";
import { Column } from "react-table";

import createMockHost from "__mocks__/hostMock";
import { IHost } from "interfaces/host";
import { HostPlatform } from "interfaces/platform";
import {
  expectTruncationTooltip,
  mockTruncatedTextLayout,
} from "test/test-utils";

import {
  generateAvailableTableHeaders,
  getPrimaryDeviceUser,
  toFleetColumnId,
} from "./HostTableConfig";

// react-table's `Column` union includes group columns, which carry no `Cell`,
// so the property isn't reachable through that type alone.
type IColumnWithCell = Column<IHost> & { Cell?: React.ElementType };

describe("getPrimaryDeviceUser", () => {
  it("returns no primary email, no suffix, and no tooltip lines when there are no emails", () => {
    expect(getPrimaryDeviceUser([])).toEqual({
      primaryEmail: undefined,
      suffixCount: 0,
      tooltipLines: [],
    });
  });

  it("returns the single email as primary with no suffix and no tooltip lines when there is exactly one", () => {
    expect(
      getPrimaryDeviceUser([{ email: "solo@acmecorp.com", source: "custom" }])
    ).toEqual({
      primaryEmail: "solo@acmecorp.com",
      suffixCount: 0,
      tooltipLines: [],
    });
  });

  it("prioritizes the IdP-sourced email over chrome/custom, regardless of array order", () => {
    const { primaryEmail, suffixCount } = getPrimaryDeviceUser([
      { email: "custom1@acmecorp.com", source: "custom" },
      { email: "chrome@acmecorp.com", source: "google_chrome_profiles" },
      { email: "idp.user@acmecorp.com", source: "mdm_idp_accounts" },
      { email: "custom2@acmecorp.com", source: "custom" },
    ]);
    expect(primaryEmail).toBe("idp.user@acmecorp.com");
    expect(suffixCount).toBe(3);
  });

  it("treats `idp` and `mdm_idp_accounts` as equivalent primary sources", () => {
    const { primaryEmail } = getPrimaryDeviceUser([
      { email: "custom@acmecorp.com", source: "custom" },
      { email: "chrome@acmecorp.com", source: "google_chrome_profiles" },
      { email: "idp.user@acmecorp.com", source: "idp" },
    ]);
    expect(primaryEmail).toBe("idp.user@acmecorp.com");
  });

  it("falls back to the first chrome profile email when no IdP email is present", () => {
    const { primaryEmail, suffixCount } = getPrimaryDeviceUser([
      { email: "custom1@acmecorp.com", source: "custom" },
      { email: "chrome@acmecorp.com", source: "google_chrome_profiles" },
    ]);
    expect(primaryEmail).toBe("chrome@acmecorp.com");
    expect(suffixCount).toBe(1);
  });

  it("falls back to the first available email when neither IdP nor chrome sources are present", () => {
    const { primaryEmail, suffixCount } = getPrimaryDeviceUser([
      { email: "custom1@acmecorp.com", source: "custom" },
      { email: "custom2@acmecorp.com", source: "custom" },
    ]);
    expect(primaryEmail).toBe("custom1@acmecorp.com");
    expect(suffixCount).toBe(1);
  });

  it("lists the primary email first in tooltipLines, followed by the rest", () => {
    const { tooltipLines } = getPrimaryDeviceUser([
      { email: "custom1@acmecorp.com", source: "custom" },
      { email: "idp.user@acmecorp.com", source: "mdm_idp_accounts" },
    ]);
    expect(tooltipLines).toEqual([
      "idp.user@acmecorp.com",
      "custom1@acmecorp.com",
    ]);
  });

  it("shows the first 5 emails then a '+N more' line when the remainder is 2 or more", () => {
    const users = Array.from({ length: 7 }, (_, i) => ({
      email: `user${i}@acmecorp.com`,
      source: "custom",
    }));
    const { suffixCount, tooltipLines } = getPrimaryDeviceUser(users);
    expect(suffixCount).toBe(6);
    expect(tooltipLines).toEqual([
      "user0@acmecorp.com",
      "user1@acmecorp.com",
      "user2@acmecorp.com",
      "user3@acmecorp.com",
      "user4@acmecorp.com",
      "+2 more",
    ]);
  });

  it("shows all 6 emails inline instead of collapsing a single remainder into '+1 more'", () => {
    const users = Array.from({ length: 6 }, (_, i) => ({
      email: `user${i}@acmecorp.com`,
      source: "custom",
    }));
    const { tooltipLines } = getPrimaryDeviceUser(users);
    expect(tooltipLines).toHaveLength(6);
    expect(tooltipLines.some((line) => line.includes("more"))).toBe(false);
  });

  it("does not append a '+N more' line when the total is exactly the cap", () => {
    const users = Array.from({ length: 5 }, (_, i) => ({
      email: `user${i}@acmecorp.com`,
      source: "custom",
    }));
    const { tooltipLines } = getPrimaryDeviceUser(users);
    expect(tooltipLines).toHaveLength(5);
    expect(tooltipLines.some((line) => line.includes("more"))).toBe(false);
  });

  it("dedupes identical emails that appear under multiple sources", () => {
    const { primaryEmail, suffixCount, tooltipLines } = getPrimaryDeviceUser([
      { email: "shared@acmecorp.com", source: "mdm_idp_accounts" },
      { email: "shared@acmecorp.com", source: "custom" },
      { email: "chrome@acmecorp.com", source: "google_chrome_profiles" },
    ]);
    expect(primaryEmail).toBe("shared@acmecorp.com");
    expect(suffixCount).toBe(1);
    expect(tooltipLines).toEqual([
      "shared@acmecorp.com",
      "chrome@acmecorp.com",
    ]);
  });

  it("still picks the IdP email as primary when its `custom` duplicate is ordered first (backend sorts by email, source)", () => {
    // Regression: with a naive "first occurrence wins" dedupe, the
    // `custom` row would drop the `mdm_idp_accounts` row for the same
    // address, leaving no IdP source in the deduped list and demoting
    // primary to an unrelated address.
    const { primaryEmail, suffixCount } = getPrimaryDeviceUser([
      { email: "alice@acmecorp.com", source: "custom" },
      { email: "bob@acmecorp.com", source: "custom" },
      { email: "bob@acmecorp.com", source: "mdm_idp_accounts" },
    ]);
    expect(primaryEmail).toBe("bob@acmecorp.com");
    expect(suffixCount).toBe(1);
  });
});

describe("HostTableConfig - Host column", () => {
  const LONG_HOST_NAME = `DESKTOP-${"0123456789ABCDEF".repeat(8)}`;

  const renderHostCell = (displayName: string) => {
    const hostColumn = generateAvailableTableHeaders({
      isFreeTier: false,
      isOnlyObserver: false,
    }).find(
      (h) => (h as Column<IHost>).id === "display_name"
    ) as IColumnWithCell;
    const Cell = hostColumn.Cell as React.ElementType;
    return render(
      <Cell
        cell={{ value: displayName }}
        row={{
          original: {
            id: 1,
            status: "online",
            seen_time: "2026-01-01T00:00:00Z",
            platform: "windows",
          },
        }}
      />
    );
  };

  afterEach(() => {
    jest.restoreAllMocks();
  });

  it("renders the host name through the truncation wrapper and keeps the last seen title", () => {
    renderHostCell("DESKTOP-U3RE7T8");

    const link = screen.getByTitle("Online");
    expect(
      within(link).getByText("DESKTOP-U3RE7T8", {
        selector: ".data-table__tooltip-truncated-text",
      })
    ).toBeVisible();
  });

  it("shows the full host name in a tooltip when it is truncated", async () => {
    mockTruncatedTextLayout();

    renderHostCell(LONG_HOST_NAME);

    await expectTruncationTooltip(userEvent, LONG_HOST_NAME);
  });

  it("does not show a tooltip when the host name fits", async () => {
    renderHostCell("DESKTOP-U3RE7T8");

    await userEvent.hover(
      screen.getByText("DESKTOP-U3RE7T8", {
        selector: ".data-table__tooltip-truncated-text",
      })
    );
    expect(screen.queryByRole("tooltip")).not.toBeInTheDocument();
  });
});

describe.each([
  ["Hostname", "hostname"],
  ["Computer name", "computer_name"],
])("HostTableConfig - %s column", (_title, columnId) => {
  const LONG_NAME = `DESKTOP-${"0123456789ABCDEF".repeat(8)}`;

  const renderNameCell = (value: string | null) => {
    const column = generateAvailableTableHeaders({
      isFreeTier: false,
      isOnlyObserver: false,
    }).find((h) => (h as Column<IHost>).id === columnId) as IColumnWithCell;
    const Cell = column.Cell as React.ElementType;
    return render(<Cell cell={{ value }} />);
  };

  afterEach(() => {
    jest.restoreAllMocks();
  });

  it("enables the full-name tooltip when the name is truncated", () => {
    mockTruncatedTextLayout();

    const { container } = renderNameCell(LONG_NAME);

    expect(
      screen.getByText(LONG_NAME, {
        selector: ".data-table__tooltip-truncated-text",
      })
    ).toBeVisible();
    expect(
      container
        .querySelector(".data-table__tooltip-truncated-text-container")
        ?.getAttribute("data-tip-disable")
    ).toBe("false");
  });

  it("disables the tooltip when the name fits", () => {
    const { container } = renderNameCell("DESKTOP-U3RE7T8");

    expect(
      container
        .querySelector(".data-table__tooltip-truncated-text-container")
        ?.getAttribute("data-tip-disable")
    ).toBe("true");
  });

  it("renders the default empty value when there is no name", () => {
    renderNameCell(null);

    expect(
      screen.getByText("---", {
        selector: ".data-table__tooltip-truncated-text",
      })
    ).toBeVisible();
  });
});

describe("HostTableConfig - User email column", () => {
  const getDeviceMappingColumn = () => {
    const columns = generateAvailableTableHeaders({
      isFreeTier: false,
      isOnlyObserver: false,
    });
    const column = columns.find(
      (c) => (c as Column<IHost>).id === "device_mapping"
    ) as IColumnWithCell | undefined;
    if (!column) throw new Error("device_mapping column not found");
    return column;
  };

  const renderCell = (value: Array<{ email: string; source: string }>) => {
    const Cell = getDeviceMappingColumn().Cell as React.ElementType;
    return render(<Cell cell={{ value }} />);
  };

  it("renders the default empty value with no suffix when there are no emails", () => {
    const { container } = renderCell([]);
    const textEl = container.querySelector(
      ".data-table__tooltip-truncated-text"
    );
    expect(textEl?.textContent).toBe("---");
    expect(
      container.querySelector(".data-table__suffix")
    ).not.toBeInTheDocument();
  });

  it("renders the primary email with a '+N' suffix and enables the tooltip when there are multiple emails", () => {
    const { container } = renderCell([
      { email: "custom1@acmecorp.com", source: "custom" },
      { email: "idp.user@acmecorp.com", source: "mdm_idp_accounts" },
    ]);
    const textEl = container.querySelector(
      ".data-table__tooltip-truncated-text"
    );
    const suffixEl = container.querySelector(".data-table__suffix");
    const tooltipTrigger = container.querySelector(
      ".data-table__tooltip-truncated-text-container"
    );

    expect(textEl?.textContent).toBe("idp.user@acmecorp.com");
    expect(suffixEl?.textContent).toBe("+1");
    // Tooltip should be enabled here even though the primary email isn't
    // long enough to be visually truncated, because a suffix is present.
    expect(tooltipTrigger?.getAttribute("data-tip-disable")).toBe("false");
  });

  it("does not render a suffix or force the tooltip open for a single, untruncated email", () => {
    const { container } = renderCell([
      { email: "solo@acmecorp.com", source: "custom" },
    ]);
    expect(
      container.querySelector(".data-table__suffix")
    ).not.toBeInTheDocument();
    const tooltipTrigger = container.querySelector(
      ".data-table__tooltip-truncated-text-container"
    );
    expect(tooltipTrigger?.getAttribute("data-tip-disable")).toBe("true");
  });
});

describe("HostTableConfig - Serial number column", () => {
  const headers = generateAvailableTableHeaders({
    isFreeTier: false,
    isOnlyObserver: false,
  });

  const serialColumn = headers.find(
    (h) => (h as Column<IHost>).id === "hardware_serial"
  ) as IColumnWithCell | undefined;

  if (!serialColumn || typeof serialColumn.Cell !== "function") {
    throw new Error("hardware_serial column or Cell not found");
  }

  const Cell = serialColumn.Cell as React.ElementType;

  const renderSerialCell = (
    serial: string,
    platform: string,
    mdm?: { enrollment_status: string }
  ) =>
    render(
      <Cell
        cell={{ value: serial }}
        row={{
          original: {
            platform,
            hardware_serial: serial,
            mdm,
          },
        }}
      />
    );

  it("shows the serial number for a macOS host", () => {
    renderSerialCell("ABC123", "darwin", {
      enrollment_status: "On (automatic)",
    });
    expect(screen.getByText("ABC123")).toBeInTheDocument();
    expect(screen.queryByText("Not supported")).not.toBeInTheDocument();
  });

  it("shows the serial number for a managed Android host", () => {
    renderSerialCell("PIXEL10A", "android", {
      enrollment_status: "On (automatic)",
    });
    expect(screen.getByText("PIXEL10A")).toBeInTheDocument();
    expect(screen.queryByText("Not supported")).not.toBeInTheDocument();
  });

  it("shows the serial number for an Android host with no mdm data", () => {
    // Regression guard: the cell must not crash dereferencing a missing `mdm`.
    renderSerialCell("PIXEL10A", "android", undefined);
    expect(screen.getByText("PIXEL10A")).toBeInTheDocument();
    expect(screen.queryByText("Not supported")).not.toBeInTheDocument();
  });

  it("shows the serial number for a managed (ADE) iPadOS host", () => {
    renderSerialCell("IPAD123", "ipados", {
      enrollment_status: "On (automatic)",
    });
    expect(screen.getByText("IPAD123")).toBeInTheDocument();
    expect(screen.queryByText("Not supported")).not.toBeInTheDocument();
  });

  it("shows 'Not supported' for an Android work-profile host", () => {
    renderSerialCell("", "android", {
      enrollment_status: "On (personal)",
    });
    expect(screen.getByText("Not supported")).toBeInTheDocument();
  });

  it("shows 'Not supported' for an account-driven enrolled iOS host", () => {
    renderSerialCell("", "ios", {
      enrollment_status: "On (personal)",
    });
    expect(screen.getByText("Not supported")).toBeInTheDocument();
  });

  it("shows 'Not supported' for a manual BYOD iOS host", () => {
    renderSerialCell("IPHONE123", "ios", {
      enrollment_status: "On (manual - personal)",
    });
    expect(screen.getByText("Not supported")).toBeInTheDocument();
    expect(screen.queryByText("IPHONE123")).not.toBeInTheDocument();
  });
});

describe("HostTableConfig - Disk space available column", () => {
  const renderDiskCell = (platform: HostPlatform, gigsAvailable: number) => {
    const diskColumn = generateAvailableTableHeaders({
      isFreeTier: false,
      isOnlyObserver: false,
    }).find(
      (h) => (h as Column<IHost>).id === "gigs_disk_space_available"
    ) as IColumnWithCell;
    const Cell = diskColumn.Cell as React.ElementType;
    return render(
      <Cell
        cell={{ value: gigsAvailable }}
        row={{
          original: createMockHost({
            platform,
            gigs_disk_space_available: gigsAvailable,
            percent_disk_space_available: 0,
          }),
        }}
      />
    );
  };

  it.each<HostPlatform>(["chrome", "tvos"])(
    "shows 'Not supported' for a %s host",
    (platform) => {
      renderDiskCell(platform, 0);
      expect(screen.getByText("Not supported")).toBeInTheDocument();
    }
  );

  it("shows 'No data available' for an iPadOS host that hasn't reported yet", () => {
    renderDiskCell("ipados", 0);
    expect(screen.getByText("No data available")).toBeInTheDocument();
  });
});

describe("HostTableConfig - Operating system column", () => {
  const renderOSCell = (osName: string, osVersion: string) => {
    const osColumn = generateAvailableTableHeaders({
      isFreeTier: false,
      isOnlyObserver: false,
    }).find((h) => (h as Column<IHost>).id === "os_version") as IColumnWithCell;
    const Cell = osColumn.Cell as React.ElementType;
    return render(
      <Cell
        cell={{ value: osVersion }}
        row={{ original: { os_name: osName, os_version: osVersion } }}
      />
    );
  };

  it.each([
    ["macOS", "15.2", "macOS 15.2"],
    ["Omarchy", "4.0.0", "Omarchy 4.0.0"],
    ["", "", "---"],
  ])("renders %p %p as %p", (osName, osVersion, expected) => {
    renderOSCell(osName, osVersion);
    expect(
      screen.getByText(expected, {
        selector: ".data-table__tooltip-truncated-text",
      })
    ).toBeInTheDocument();
  });

  it("adds the rolling release tooltip to Arch-based hosts", async () => {
    renderOSCell("CachyOS Linux", "rolling");

    const osText = screen.getByText("CachyOS Linux", {
      selector: ".data-table__tooltip-truncated-text",
    });
    await userEvent.hover(within(osText).getByText("rolling"));
    expect(
      await screen.findByText(/Version follows a rolling release model/)
    ).toBeInTheDocument();
  });
});

describe("HostTableConfig - Status column", () => {
  it("renders '---' with the Windows Autopilot tooltip for a pending Windows host", async () => {
    const statusColumn = generateAvailableTableHeaders({
      isFreeTier: false,
      isOnlyObserver: false,
    }).find((h) => (h as Column<IHost>).id === "status") as IColumnWithCell;
    const Cell = statusColumn.Cell as React.ElementType;
    const user = userEvent.setup();

    render(
      <Cell
        cell={{ value: "offline" }}
        row={{
          original: {
            platform: "windows",
            mdm: { enrollment_status: "Pending" },
          },
        }}
      />
    );

    await user.hover(screen.getByText("---"));

    expect(
      await screen.findByText(
        "Device is pending enrollment in Windows Autopilot and status is not yet available."
      )
    ).toBeInTheDocument();
  });
});

describe("HostTableConfig - Fleet column", () => {
  it("is sorted and hidden by `fleet_name`, and saved `team_name` settings carry over", () => {
    const ids = generateAvailableTableHeaders({
      isFreeTier: false,
      isOnlyObserver: false,
    }).map((h) => (h as Column<IHost>).id);

    expect(ids).toContain("fleet_name");
    expect(ids).not.toContain("team_name");
    expect(toFleetColumnId("team_name")).toBe("fleet_name");
    expect(toFleetColumnId("hostname")).toBe("hostname");
  });
});

describe("HostTableConfig - Selection column", () => {
  const getSelectionColumn = () =>
    (generateAvailableTableHeaders({
      isFreeTier: false,
      isOnlyObserver: false,
    }).find((h) => (h as Column<IHost>).id === "selection") as unknown) as {
      Header: React.ElementType;
      Cell: React.ElementType;
    };

  it("names each row checkbox after its host", () => {
    const { Cell } = getSelectionColumn();
    render(
      <Cell
        row={{
          original: { id: 1, display_name: "DESKTOP-U3RE7T8" },
          getToggleRowSelectedProps: () => ({ checked: false }),
          toggleRowSelected: jest.fn(),
        }}
      />
    );

    expect(
      screen.getByRole("checkbox", { name: "Select DESKTOP-U3RE7T8" })
    ).toBeVisible();
  });

  it("names the select-all checkbox", () => {
    const { Header } = getSelectionColumn();
    render(
      <Header
        getToggleAllRowsSelectedProps={() => ({
          checked: false,
          indeterminate: false,
        })}
        toggleAllRowsSelected={jest.fn()}
      />
    );

    expect(
      screen.getByRole("checkbox", { name: "Select all hosts on this page" })
    ).toBeVisible();
  });
});
