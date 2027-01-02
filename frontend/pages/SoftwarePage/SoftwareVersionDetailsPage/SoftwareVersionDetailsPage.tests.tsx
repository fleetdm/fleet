import { screen } from "@testing-library/react";
import React from "react";

import createMockConfig from "__mocks__/configMock";
import { createMockSoftwareVersion } from "__mocks__/softwareMock";
import { createMockTeamSummary } from "__mocks__/teamMock";
import createMockUser from "__mocks__/userMock";
import {
  APP_CONTEXT_ALL_TEAMS_SUMMARY,
  APP_CONTEXT_NO_TEAM_SUMMARY,
} from "interfaces/team";
import hostsCountAPI from "services/entities/host_count";
import softwareAPI from "services/entities/software";
import { createCustomRenderer, createMockRouter } from "test/test-utils";

import SoftwareVersionDetailsPage from "./SoftwareVersionDetailsPage";

type IPageProps = React.ComponentProps<typeof SoftwareVersionDetailsPage>;

const renderPage = (fleetId?: string) => {
  const router = createMockRouter();
  const render = createCustomRenderer({
    withBackendMock: true,
    context: {
      app: {
        isPremiumTier: true,
        isOnGlobalTeam: true,
        currentUser: createMockUser({ global_role: "admin" }),
        availableTeams: [
          APP_CONTEXT_ALL_TEAMS_SUMMARY,
          APP_CONTEXT_NO_TEAM_SUMMARY,
          createMockTeamSummary({ id: 3, name: "Workstations" }),
        ],
        setCurrentTeam: jest.fn(),
        config: createMockConfig(),
      },
    },
  });

  const query = fleetId !== undefined ? { fleet_id: fleetId } : {};
  const search = fleetId !== undefined ? `?fleet_id=${fleetId}` : "";
  const pageProps = ({
    router,
    routeParams: { id: "10" },
    params: { id: "10" },
    route: {},
    routes: [],
    location: {
      pathname: "/software/versions/10",
      search,
      query,
      hash: "",
    },
  } as unknown) as IPageProps;

  return {
    router,
    ...render(<SoftwareVersionDetailsPage {...pageProps} />),
  };
};

describe("SoftwareVersionDetailsPage", () => {
  beforeEach(() => {
    jest.spyOn(hostsCountAPI, "load").mockResolvedValue({ count: 3 });
  });

  afterEach(() => jest.restoreAllMocks());

  it.each([
    {
      label: "All fleets",
      fleetId: undefined,
      expectedPath: "/software/titles/42",
    },
    {
      label: "fleet_id=0",
      fleetId: "0",
      expectedPath: "/software/titles/42?fleet_id=0",
    },
    {
      label: "positive fleet ID",
      fleetId: "3",
      expectedPath: "/software/titles/42?fleet_id=3",
    },
  ])(
    "navigates to the software title page with $label when clicking View software",
    async ({ fleetId, expectedPath }) => {
      jest.spyOn(softwareAPI, "getSoftwareVersion").mockResolvedValue({
        software: createMockSoftwareVersion({
          id: 10,
          software_title_id: 42,
          name: "Firefox",
          display_name: "",
          version: "117.0",
        }),
      });

      const { router, user } = renderPage(fleetId);

      const button = await screen.findByRole("button", {
        name: "View software",
      });
      await user.click(button);

      expect(router.push).toHaveBeenCalledWith(expectedPath);
    }
  );

  it("hides View software when software_title_id is absent", async () => {
    jest.spyOn(softwareAPI, "getSoftwareVersion").mockResolvedValue({
      software: createMockSoftwareVersion({
        id: 10,
        software_title_id: undefined,
        name: "Firefox",
        display_name: "",
        version: "117.0",
      }),
    });

    renderPage("3");

    expect(
      await screen.findByRole("heading", { level: 1, name: "Firefox, 117.0" })
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "View software" })
    ).not.toBeInTheDocument();
  });
});
