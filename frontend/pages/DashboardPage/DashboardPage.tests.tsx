import { screen, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import React from "react";

import createMockConfig from "__mocks__/configMock";
import { createMockTeamSummary } from "__mocks__/teamMock";
import createMockUser from "__mocks__/userMock";
import { APP_CONTEXT_ALL_TEAMS_SUMMARY } from "interfaces/team";
import mockServer from "test/mock-server";
import { createCustomRenderer, baseUrl } from "test/test-utils";

import DashboardPage from "./DashboardPage";
import { EXPOSURE_CHART_MAX_HOSTS } from "./helpers";

const premiumAdminContext = {
  isGlobalAdmin: true,
  isGlobalMaintainer: false,
  isOnGlobalTeam: true,
  isPremiumTier: true,
  isFreeTier: false,
  currentUser: createMockUser({ global_role: "admin" }),
  config: createMockConfig(),
  availableTeams: [
    APP_CONTEXT_ALL_TEAMS_SUMMARY,
    createMockTeamSummary({ id: 1, name: "Fleet 1" }),
  ],
  setCurrentTeam: jest.fn(),
};

const createMockProps = (query: Record<string, string> = {}) => ({
  router: {
    push: jest.fn(),
    replace: jest.fn(),
    goBack: jest.fn(),
    goForward: jest.fn(),
    go: jest.fn(),
    setRouteLeaveHook: jest.fn(),
    isActive: jest.fn(),
    createHref: jest.fn(),
    createPath: jest.fn(),
  },
  location: { pathname: "/dashboard", search: "", query },
});

/**
 * Serves the dashboard's requests. Host summary returns `fleetHosts` when the
 * request is scoped to a fleet and `instanceHosts` otherwise. Returns the
 * metrics the chart endpoint was asked for.
 */
const setupHandlers = ({
  instanceHosts,
  fleetHosts = 0,
}: {
  instanceHosts: number;
  fleetHosts?: number;
}) => {
  const chartRequests: string[] = [];
  mockServer.use(
    http.get(baseUrl("/config"), () => HttpResponse.json(createMockConfig())),
    http.get(baseUrl("/fleets"), () =>
      HttpResponse.json({
        fleets: [{ id: 1, name: "Fleet 1", description: "" }],
      })
    ),
    http.get(baseUrl("/host_summary"), ({ request }) => {
      const scoped = new URL(request.url).searchParams.has("fleet_id");
      return HttpResponse.json({
        totals_hosts_count: scoped ? fleetHosts : instanceHosts,
        platforms: [],
        online_count: 0,
        offline_count: 0,
        new_count: 0,
        builtin_labels: [],
      });
    }),
    http.get(baseUrl("/charts/:metric"), ({ params }) => {
      chartRequests.push(params.metric as string);
      return HttpResponse.json({
        metric: params.metric,
        visualization: params.metric === "cve" ? "line" : "checkerboard",
        total_hosts: 0,
        resolution: "3-hour",
        days: 31,
        filters: {},
        data: [],
      });
    }),
    // The other cards aren't under test; a 404 puts each in its error state.
    http.get("*", () => HttpResponse.json({}, { status: 404 }))
  );
  return chartRequests;
};

// The exposure card holds its grid slot until the instance host count loads,
// so the slot going away is what shows the count was applied.
const gridCardCount = () =>
  document.querySelectorAll(".dashboard-page__grid-item").length;

const renderDashboard = (query?: Record<string, string>) => {
  const render = createCustomRenderer({
    withBackendMock: true,
    context: { app: premiumAdminContext },
  });
  // The mock router and location only carry what the page reads.
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  return render(<DashboardPage {...(createMockProps(query) as any)} />);
};

describe("DashboardPage Vulnerability exposure chart", () => {
  it("shows the chart at the host limit", async () => {
    const chartRequests = setupHandlers({
      instanceHosts: EXPOSURE_CHART_MAX_HOSTS,
    });
    renderDashboard();

    expect(
      await screen.findByRole("heading", { name: "Vulnerability exposure" })
    ).toBeInTheDocument();
    await waitFor(() => expect(chartRequests).toContain("cve"));
  });

  it("leaves the chart out and never requests it over the host limit", async () => {
    const chartRequests = setupHandlers({
      instanceHosts: EXPOSURE_CHART_MAX_HOSTS + 1,
    });
    renderDashboard();

    // Hosts enrolled, Hosts online and Activity.
    await waitFor(() => expect(gridCardCount()).toBe(3));
    expect(chartRequests).toContain("uptime");
    expect(
      screen.queryByRole("heading", { name: "Vulnerability exposure" })
    ).not.toBeInTheDocument();
    expect(chartRequests).not.toContain("cve");
  });

  it("goes by the instance's host count when a small fleet is selected", async () => {
    const chartRequests = setupHandlers({
      instanceHosts: EXPOSURE_CHART_MAX_HOSTS + 1,
      fleetHosts: 10,
    });
    renderDashboard({ fleet_id: "1" });

    // Hosts enrolled and Hosts online. Activity is for all fleets only.
    await waitFor(() => expect(gridCardCount()).toBe(2));
    expect(chartRequests).toContain("uptime");
    expect(
      screen.queryByRole("heading", { name: "Vulnerability exposure" })
    ).not.toBeInTheDocument();
    expect(chartRequests).not.toContain("cve");
  });
});
