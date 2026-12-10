import { screen, waitFor } from "@testing-library/react";
import React from "react";

import createMockConfig from "__mocks__/configMock";
import { createMockLabel } from "__mocks__/labelsMock";
import labelsAPI from "services/entities/labels";
import {
  getLabelHandler,
  getLabelHostsHandler,
} from "test/handlers/label-handlers";
import mockServer from "test/mock-server";
import { createCustomRenderer } from "test/test-utils";

import EditLabelPage from "./EditLabelPage";

// TODO: make this a utility for other tests.
const generateMockRouterProps = (overrides?: any) => {
  return {
    location: {},
    params: {},
    route: {},
    router: [],
    routeParams: {},
    ...overrides,
  };
};

describe("EditLabelPage", () => {
  it("renders a message for build in labels", async () => {
    mockServer.use(getLabelHandler({ label_type: "builtin" }));
    const render = createCustomRenderer({ withBackendMock: true });

    const routerProps = generateMockRouterProps({
      routeParams: { label_id: "1" },
    });
    render(<EditLabelPage {...routerProps} />);

    // waiting for the message to render
    const builtinMessage = await screen.findByText(
      "Built in labels cannot be edited"
    );

    expect(builtinMessage).toBeInTheDocument();
  });

  it("renders the DynamicLabelForm when the label is dynamic", async () => {
    mockServer.use(getLabelHandler({ label_membership_type: "dynamic" }));
    const render = createCustomRenderer({ withBackendMock: true });

    const routerProps = generateMockRouterProps({
      routeParams: { label_id: "1" },
    });
    render(<EditLabelPage {...routerProps} />);

    // waiting for the message to render
    const queryLabel = await screen.findByText("Query");
    const platformLabel = await screen.findByText("Platform");

    expect(queryLabel).toBeInTheDocument();
    expect(platformLabel).toBeInTheDocument();
    expect(
      screen.getByText(/Label queries and platforms are immutable/)
    ).toBeInTheDocument();
  });

  it("renders the ManualLabelForm when the label is manual", async () => {
    mockServer.use(getLabelHandler({ label_membership_type: "manual" }));
    mockServer.use(
      getLabelHostsHandler([
        {
          id: 1,
          hostname: "hosty numero uno",
          display_name: "Test host #1",
          fleet_id: 2,
          fleet_name: "Mobile",
          platform: "ios",
          os_name: "iOS",
          os_version: "14.7.1",
          hardware_serial: "test-serial-1",
        },
        {
          id: 2,
          hostname: "hosty numero dos",
          display_name: "Test host #2",
          fleet_id: 2,
          fleet_name: "Mobile",
          platform: "ios",
          os_name: "iOS",
          os_version: "14.7.1",
          hardware_serial: "test-serial-2",
        },
      ])
    );
    const render = createCustomRenderer({ withBackendMock: true });

    const routerProps = generateMockRouterProps({
      routeParams: { label_id: "1" },
    });
    render(<EditLabelPage {...routerProps} />);

    // waiting for the message to render
    const selectHostsLabel = await screen.findByText("Select hosts");

    expect(selectHostsLabel).toBeInTheDocument();

    // expect host info to be on the page
    // Truncating cells repeat their text in a tooltip, so match the cell text only.
    expect(
      await screen.findByText("Test host #1", {
        selector: ".data-table__tooltip-truncated-text",
      })
    ).toBeInTheDocument();
    expect(
      await screen.findByText("Test host #2", {
        selector: ".data-table__tooltip-truncated-text",
      })
    ).toBeInTheDocument();
  });

  describe("saving a manual label", () => {
    const gitOpsContext = {
      app: {
        config: createMockConfig({
          gitops: {
            gitops_mode_enabled: true,
            repository_url: "https://github.com/example/fleet-gitops",
            exceptions: { labels: false, software: false, secrets: false },
          },
        }),
      },
    };

    const noGitOpsContext = {
      app: { config: createMockConfig() },
    };

    const renderManualLabelPage = (context: typeof gitOpsContext) => {
      mockServer.use(getLabelHandler({ label_membership_type: "manual" }));
      mockServer.use(getLabelHostsHandler([]));
      const render = createCustomRenderer({ withBackendMock: true, context });
      return render(
        <EditLabelPage
          {...generateMockRouterProps({ routeParams: { label_id: "1" } })}
        />
      );
    };

    beforeEach(() => {
      jest
        .spyOn(labelsAPI, "update")
        .mockResolvedValue({ label: createMockLabel() });
    });

    afterEach(() => {
      jest.restoreAllMocks();
    });

    it("sends a membership-only update for a GitOps-managed manual label", async () => {
      const { user } = renderManualLabelPage(gitOpsContext);

      await screen.findByText("Select hosts");
      await user.click(screen.getByRole("button", { name: "Save" }));

      await waitFor(() => {
        expect(labelsAPI.update).toHaveBeenCalledWith(
          1,
          expect.anything(),
          expect.objectContaining({ membershipOnly: true })
        );
      });
    });

    it("sends the full update when GitOps mode is off", async () => {
      const { user } = renderManualLabelPage(noGitOpsContext);

      await screen.findByText("Select hosts");
      await user.click(screen.getByRole("button", { name: "Save" }));

      await waitFor(() => {
        expect(labelsAPI.update).toHaveBeenCalledWith(
          1,
          expect.anything(),
          expect.objectContaining({ membershipOnly: false })
        );
      });
    });
  });
});
