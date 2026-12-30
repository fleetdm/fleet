import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import React from "react";

import {
  createMockOSVersion,
  createMockOSVersionsResponse,
  createMockSoftwareVulnerability,
} from "__mocks__/softwareMock";
import { createMockRouter, WithRouterContext } from "test/test-utils";

import SoftwareOSTable from "./SoftwareOSTable";

const mockRouter = createMockRouter();

describe("Software operating systems table", () => {
  it("Renders the page-wide disabled state when software inventory is disabled", async () => {
    render(
      <SoftwareOSTable
        router={mockRouter}
        isSoftwareEnabled={false} // Set to false
        data={createMockOSVersionsResponse({
          count: 0,
          os_versions: [],
        })}
        perPage={20}
        orderDirection="asc"
        orderKey="hosts_count"
        currentPage={0}
        teamId={1}
        isLoading={false}
      />
    );

    expect(screen.getByText("Software inventory disabled")).toBeInTheDocument();
  });

  it("Renders the page-wide empty state when no software is present", () => {
    render(
      <SoftwareOSTable
        router={mockRouter}
        isSoftwareEnabled
        data={createMockOSVersionsResponse({
          count: 0,
          os_versions: [],
        })}
        perPage={20}
        orderDirection="asc"
        orderKey="hosts_count"
        currentPage={0}
        teamId={1}
        isLoading={false}
      />
    );

    expect(
      screen.getByText("No operating systems detected")
    ).toBeInTheDocument();
    expect(screen.getByText("0 items")).toBeInTheDocument();
    expect(screen.getByText("All platforms")).toBeInTheDocument();
    expect(screen.queryByText("Search")).toBeNull();
    expect(screen.queryByText("Updated")).toBeNull();
  });

  it("Renders Android rows with their vulnerabilities, not a 'Not supported' state", () => {
    render(
      <SoftwareOSTable
        router={mockRouter}
        isSoftwareEnabled
        data={createMockOSVersionsResponse({
          count: 1,
          os_versions: [
            createMockOSVersion({
              os_version_id: 3,
              os_name: "Android",
              os_version: "16 (2026-05-01)",
              platform: "android",
              hosts_count: 189,
              vulnerabilities: [
                createMockSoftwareVulnerability({ cve: "CVE-2026-0073" }),
              ],
            }),
          ],
        })}
        perPage={20}
        orderDirection="asc"
        orderKey="hosts_count"
        currentPage={0}
        teamId={1}
        isLoading={false}
      />
    );

    expect(screen.getByText("16 (2026-05-01)")).toBeInTheDocument();
    expect(screen.getByText("CVE-2026-0073")).toBeInTheDocument();
    expect(screen.queryByText("Not supported")).toBeNull();
  });

  it("drops order_key/order_direction from the URL when the platform filter changes, so the page recomputes its platform-dependent default sort", async () => {
    render(
      <SoftwareOSTable
        router={mockRouter}
        isSoftwareEnabled
        data={createMockOSVersionsResponse({
          count: 1,
          os_versions: [
            createMockOSVersion({
              os_version_id: 1,
              platform: "windows",
              hosts_count: 10,
            }),
          ],
        })}
        perPage={20}
        orderDirection="asc"
        orderKey="hosts_count"
        currentPage={0}
        teamId={1}
        isLoading={false}
        platform="all"
      />
    );

    await userEvent.click(screen.getByText("All platforms"));
    // "macOS" also appears in the table row's tooltip text, so scope to the
    // actual dropdown option to avoid an ambiguous match.
    await userEvent.click(
      screen.getByText("macOS", { selector: '[data-testid="dropdown-option"]' })
    );

    expect(mockRouter.replace).toHaveBeenCalledWith(
      expect.not.stringContaining("order_key")
    );
    expect(mockRouter.replace).toHaveBeenCalledWith(
      expect.stringContaining("platform=darwin")
    );
  });

  it("resets the sort indicator to the new default when the platform (and its default sort) changes, instead of leaving it on the previous platform's sort", () => {
    const data = createMockOSVersionsResponse({
      count: 1,
      os_versions: [
        createMockOSVersion({
          os_version_id: 1,
          platform: "darwin",
          hosts_count: 10,
        }),
      ],
    });

    const { rerender, container } = render(
      <SoftwareOSTable
        router={mockRouter}
        isSoftwareEnabled
        data={data}
        perPage={20}
        orderDirection="desc"
        orderKey="os_version"
        currentPage={0}
        teamId={1}
        isLoading={false}
        platform="darwin"
      />
    );

    expect(
      container.querySelector(".os_version__header .header-cell")
    ).toHaveClass("descending");
    expect(
      container.querySelector(".hosts_count__header .header-cell")
    ).not.toHaveClass("descending");
    expect(
      container.querySelector(".hosts_count__header .header-cell")
    ).not.toHaveClass("ascending");

    // Simulate SoftwarePage recomputing its platform-dependent default
    // after the platform filter changes (order_key/order_direction reset,
    // a different platform now selected).
    rerender(
      <SoftwareOSTable
        router={mockRouter}
        isSoftwareEnabled
        data={data}
        perPage={20}
        orderDirection="desc"
        orderKey="hosts_count"
        currentPage={0}
        teamId={1}
        isLoading={false}
        platform="windows"
      />
    );

    expect(
      container.querySelector(".hosts_count__header .header-cell")
    ).toHaveClass("descending");
    expect(
      container.querySelector(".os_version__header .header-cell")
    ).not.toHaveClass("descending");
    expect(
      container.querySelector(".os_version__header .header-cell")
    ).not.toHaveClass("ascending");
  });

  it("disables the Version column's sort on 'All platforms', and re-enables it once a specific platform is selected", () => {
    const data = createMockOSVersionsResponse({
      count: 1,
      os_versions: [
        createMockOSVersion({
          os_version_id: 1,
          platform: "darwin",
          hosts_count: 10,
        }),
      ],
    });

    const { rerender, container } = render(
      <SoftwareOSTable
        router={mockRouter}
        isSoftwareEnabled
        data={data}
        perPage={20}
        orderDirection="desc"
        orderKey="hosts_count"
        currentPage={0}
        teamId={1}
        isLoading={false}
        platform="all"
      />
    );

    expect(
      container.querySelector(".os_version__header button.sortable-header")
    ).toBeNull();

    rerender(
      <SoftwareOSTable
        router={mockRouter}
        isSoftwareEnabled
        data={data}
        perPage={20}
        orderDirection="desc"
        orderKey="os_version"
        currentPage={0}
        teamId={1}
        isLoading={false}
        platform="darwin"
      />
    );

    expect(
      container.querySelector(".os_version__header button.sortable-header")
    ).not.toBeNull();
  });

  it("lets the link handle clicks, so a Cmd/Ctrl-click does not navigate the current tab", async () => {
    const router = createMockRouter({ push: jest.fn() });
    render(
      <WithRouterContext router={router}>
        <SoftwareOSTable
          router={router}
          isSoftwareEnabled
          data={createMockOSVersionsResponse({
            count: 1,
            os_versions: [
              createMockOSVersion({ os_version_id: 7, os_name: "macOS" }),
            ],
          })}
          perPage={20}
          orderDirection="desc"
          orderKey="hosts_count"
          currentPage={0}
          teamId={1}
          isLoading={false}
        />
      </WithRouterContext>
    );
    const link = screen.getByText("macOS");

    [{ metaKey: true }, { ctrlKey: true }].forEach((modifier) => {
      fireEvent.click(link, modifier);
    });
    expect(router.push).not.toHaveBeenCalled();

    fireEvent.click(link);
    expect(router.push).toHaveBeenCalledTimes(1);
    expect(router.push).toHaveBeenCalledWith("/software/os/7?fleet_id=1");
  });
});
