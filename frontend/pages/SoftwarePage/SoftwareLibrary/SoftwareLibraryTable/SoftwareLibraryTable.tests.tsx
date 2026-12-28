import { screen } from "@testing-library/react";
import React from "react";

import { createMockSoftwareTitlesResponse } from "__mocks__/softwareMock";
import createMockUser from "__mocks__/userMock";
import { createCustomRenderer, createMockRouter } from "test/test-utils";

import SoftwareLibraryTable from "./SoftwareLibraryTable";

const mockRouter = createMockRouter();

describe("Software library table", () => {
  it("Renders the page-wide disabled state when software inventory is disabled", () => {
    const render = createCustomRenderer({
      context: {
        app: {
          isGlobalAdmin: true,
          currentUser: createMockUser(),
        },
      },
    });

    render(
      <SoftwareLibraryTable
        router={mockRouter}
        isSoftwareEnabled={false}
        data={createMockSoftwareTitlesResponse({
          counts_updated_at: null,
          software_titles: [],
        })}
        query=""
        perPage={50}
        orderDirection="asc"
        orderKey="hosts_count"
        selfServiceOnly={false}
        currentPage={0}
        teamId={1}
        isLoading={false}
      />
    );

    expect(screen.getByText("Software inventory disabled")).toBeInTheDocument();
  });

  it("Renders the page-wide empty state when no software are present, hiding search", () => {
    const render = createCustomRenderer({
      context: {
        app: {
          isGlobalAdmin: true,
          currentUser: createMockUser(),
        },
      },
    });

    render(
      <SoftwareLibraryTable
        router={mockRouter}
        isSoftwareEnabled
        data={createMockSoftwareTitlesResponse({
          count: 0,
          counts_updated_at: null,
          software_titles: [],
        })}
        query=""
        perPage={50}
        orderDirection="asc"
        orderKey="hosts_count"
        selfServiceOnly={false}
        currentPage={0}
        teamId={1}
        isLoading={false}
      />
    );

    expect(screen.getByText("No software available")).toBeInTheDocument();
    expect(
      screen.getByText("Add software to your library to get started.")
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Add software" })
    ).toBeInTheDocument();
    expect(screen.getByText("0 items")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Search by name")).toBeDisabled();
    expect(screen.getByText("Self service only")).toBeInTheDocument();
  });

  describe("when a search or filter has no matches", () => {
    const renderNoMatches = (
      filters: { query: string; selfServiceOnly: boolean },
      isGlobalAdmin = true
    ) => {
      const router = createMockRouter();
      const render = createCustomRenderer({
        context: {
          app: {
            isGlobalAdmin,
            currentUser: createMockUser({
              global_role: isGlobalAdmin ? "admin" : "observer",
            }),
          },
        },
      });

      const { user } = render(
        <SoftwareLibraryTable
          router={router}
          isSoftwareEnabled
          data={createMockSoftwareTitlesResponse({
            count: 0,
            counts_updated_at: null,
            software_titles: [],
          })}
          perPage={50}
          orderDirection="asc"
          orderKey="hosts_count"
          currentPage={0}
          teamId={4}
          isLoading={false}
          {...filters}
        />
      );

      return { router, user };
    };

    it.each([
      ["a search", { query: "zzz", selfServiceOnly: false }],
      ["the self-service filter", { query: "", selfServiceOnly: true }],
      ["both", { query: "zzz", selfServiceOnly: true }],
    ])(
      "Prompts to add software when nothing matches %s",
      async (_, filters) => {
        const { router, user } = renderNoMatches(filters);

        expect(
          screen.getByText("No software matches your filters")
        ).toBeInTheDocument();
        expect(
          screen.getByText("Software added to your library shows up here.")
        ).toBeInTheDocument();
        expect(screen.getByText("Self service only")).toBeInTheDocument();

        await user.click(screen.getByRole("button", { name: "Add software" }));
        expect(router.push).toHaveBeenCalledWith(
          "/software/add/fleet-maintained?fleet_id=4"
        );
      }
    );

    it("Hides the Add software button from users who can't add software", () => {
      renderNoMatches({ query: "zzz", selfServiceOnly: false }, false);

      expect(
        screen.getByText("No software matches your filters")
      ).toBeInTheDocument();
      expect(
        screen.getByText("Software added to your library shows up here.")
      ).toBeInTheDocument();
      expect(
        screen.queryByRole("button", { name: "Add software" })
      ).not.toBeInTheDocument();
    });
  });

  it("Navigates to the settings page when the Settings button is clicked", async () => {
    const router = createMockRouter();
    const render = createCustomRenderer({
      context: {
        app: {
          isGlobalAdmin: true,
          currentUser: createMockUser(),
        },
      },
    });

    const { user } = render(
      <SoftwareLibraryTable
        router={router}
        isSoftwareEnabled
        data={createMockSoftwareTitlesResponse({
          counts_updated_at: null,
          software_titles: [],
        })}
        query=""
        perPage={50}
        orderDirection="asc"
        orderKey="hosts_count"
        selfServiceOnly={false}
        currentPage={0}
        teamId={4}
        isLoading={false}
      />
    );

    await user.click(screen.getByRole("button", { name: /Settings/ }));
    expect(router.push).toHaveBeenCalledWith(
      "/software/library/settings?fleet_id=4"
    );
  });

  it("Renders the empty state without Add software button for observers", () => {
    const render = createCustomRenderer({
      context: {
        app: {
          isGlobalAdmin: false,
          isGlobalMaintainer: false,
          isTeamAdmin: false,
          isTeamMaintainer: false,
          currentUser: createMockUser({ global_role: "observer" }),
        },
      },
    });

    render(
      <SoftwareLibraryTable
        router={mockRouter}
        isSoftwareEnabled
        data={createMockSoftwareTitlesResponse({
          count: 0,
          counts_updated_at: null,
          software_titles: [],
        })}
        query=""
        perPage={50}
        orderDirection="asc"
        orderKey="hosts_count"
        selfServiceOnly={false}
        currentPage={0}
        teamId={1}
        isLoading={false}
      />
    );

    expect(screen.getByText("No software available")).toBeInTheDocument();
    expect(
      screen.getByText(
        "Software added to this fleet's library will appear here."
      )
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Add software" })
    ).not.toBeInTheDocument();
  });
});
