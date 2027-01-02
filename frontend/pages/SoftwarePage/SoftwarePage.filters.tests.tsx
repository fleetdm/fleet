import { screen } from "@testing-library/react";
import React from "react";

import createMockConfig from "__mocks__/configMock";
import createMockUser from "__mocks__/userMock";
import PATHS from "router/paths";
import { createCustomRenderer, createMockRouter } from "test/test-utils";

import SoftwarePage from "./SoftwarePage";

const FiltersOpener = ({
  onAddFiltersClick,
}: {
  onAddFiltersClick?: () => void;
}) => (
  <button type="button" onClick={onAddFiltersClick}>
    Open filters
  </button>
);

describe("Software inventory fleet selection", () => {
  it.each(["7", "0", null])(
    "preserves fleet_id %s when applying a filter",
    async (fleetId) => {
      const replace = jest.fn();
      const router = createMockRouter({ replace });
      const render = createCustomRenderer({
        withBackendMock: true,
        context: {
          app: {
            currentUser: createMockUser(),
            config: createMockConfig(),
            isPremiumTier: true,
            isGlobalAdmin: true,
            isOnGlobalTeam: true,
            availableTeams: [
              { id: -1, name: "All fleets" },
              { id: 7, name: "Workstations" },
              { id: 0, name: "Unassigned" },
            ],
            setCurrentTeam: jest.fn(),
          },
        },
      });
      const query = fleetId === null ? {} : { fleet_id: fleetId };
      const { user } = render(
        <SoftwarePage
          router={router}
          location={{
            pathname: PATHS.SOFTWARE_INVENTORY,
            search: fleetId === null ? "" : `?fleet_id=${fleetId}`,
            query,
            hash: "",
          }}
        >
          <FiltersOpener />
        </SoftwarePage>
      );

      await user.click(screen.getByRole("button", { name: "Open filters" }));
      await user.click(screen.getByRole("switch", { name: "AI tools" }));
      await user.click(screen.getByRole("button", { name: "Apply" }));

      const path = replace.mock.calls[replace.mock.calls.length - 1][0];
      const { searchParams } = new URL(path, window.location.origin);
      expect(searchParams.get("ai_tool")).toBe("true");
      expect(searchParams.get("fleet_id")).toBe(fleetId);
      expect(searchParams.has("team_id")).toBe(false);
    }
  );
});
