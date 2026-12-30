import { act, screen, waitFor } from "@testing-library/react";
import React from "react";

import { createMockFleetMaintainedAppDetails } from "__mocks__/softwareMock";
import { notify } from "components/ToastNotification";
import policiesAPI from "services/entities/policies";
import softwareAPI from "services/entities/software";
import { getLabelsSummaryHandler } from "test/handlers/label-handlers";
import { getPatchDeadlineSettingsHandler } from "test/handlers/patch-deadline-settings-handlers";
import mockServer from "test/mock-server";
import { createCustomRenderer, createMockRouter } from "test/test-utils";

import FleetMaintainedAppDetailsPage from "./FleetMaintainedAppDetailsPage";

const renderPage = () => {
  mockServer.use(getLabelsSummaryHandler([]));
  const render = createCustomRenderer({
    withBackendMock: true,
    context: { app: { isPremiumTier: true } },
  });
  const router = createMockRouter({ push: jest.fn() });
  const utils = render(
    <FleetMaintainedAppDetailsPage
      location={
        ({ query: { fleet_id: "3" } } as unknown) as React.ComponentProps<
          typeof FleetMaintainedAppDetailsPage
        >["location"]
      }
      router={router}
      routeParams={{ id: "1" }}
    />
  );
  return { ...utils, router };
};

// Holds the add request open until the test lets it finish.
const holdAddRequest = () => {
  let finishAdd: () => void = () => undefined;
  (softwareAPI.addFleetMaintainedApp as jest.Mock).mockReturnValueOnce(
    new Promise((resolve) => {
      finishAdd = () => resolve({ software_title_id: 99 });
    })
  );
  return () => act(async () => finishAdd());
};

// True while the browser would ask before closing or reloading the tab.
const isLeaveWarningOn = () => {
  const event = new Event("beforeunload", { cancelable: true });
  window.dispatchEvent(event);
  return event.defaultPrevented;
};

describe("FleetMaintainedAppDetailsPage", () => {
  beforeEach(() => {
    jest.spyOn(softwareAPI, "getFleetMaintainedApp").mockResolvedValue({
      fleet_maintained_app: createMockFleetMaintainedAppDetails(),
    });
    jest
      .spyOn(softwareAPI, "addFleetMaintainedApp")
      .mockResolvedValue({ software_title_id: 99 });
    jest.spyOn(policiesAPI, "create").mockResolvedValue({} as never);
  });

  afterEach(() => jest.restoreAllMocks());

  it("adds the FMA before creating its patch policy", async () => {
    const render = createCustomRenderer({
      withBackendMock: true,
      context: { app: { isPremiumTier: true } },
    });
    const router = createMockRouter();
    const { user } = render(
      <FleetMaintainedAppDetailsPage
        location={
          ({ query: { fleet_id: "3" } } as unknown) as React.ComponentProps<
            typeof FleetMaintainedAppDetailsPage
          >["location"]
        }
        router={router}
        routeParams={{ id: "1" }}
      />
    );

    await user.click(await screen.findByRole("checkbox", { name: "patch" }));
    await user.click(screen.getByRole("button", { name: "Add software" }));

    await waitFor(() => {
      expect(softwareAPI.addFleetMaintainedApp).toHaveBeenCalledWith(
        3,
        expect.objectContaining({ patch: true, patchOption: "closed" })
      );
      expect(policiesAPI.create).toHaveBeenCalledWith({
        fleet_id: 3,
        type: "patch",
        software_title_id: 99,
        automation_type: "software",
        force_patch: false,
        patch_when_closed: true,
        notify_before_patching: false,
        patch_deadline: false,
        continuous_automations_enabled: true,
      });
    });

    expect(
      (softwareAPI.addFleetMaintainedApp as jest.Mock).mock
        .invocationCallOrder[0]
    ).toBeLessThan(
      (policiesAPI.create as jest.Mock).mock.invocationCallOrder[0]
    );
  });

  it("creates a deadline patch policy when Force patch is selected on macOS", async () => {
    mockServer.use(getPatchDeadlineSettingsHandler());
    const render = createCustomRenderer({
      withBackendMock: true,
      context: { app: { isPremiumTier: true } },
    });
    const { user } = render(
      <FleetMaintainedAppDetailsPage
        location={
          ({ query: { fleet_id: "3" } } as unknown) as React.ComponentProps<
            typeof FleetMaintainedAppDetailsPage
          >["location"]
        }
        router={createMockRouter()}
        routeParams={{ id: "1" }}
      />
    );

    await user.click(await screen.findByRole("checkbox", { name: "patch" }));
    await user.click(screen.getByRole("radio", { name: "Force patch" }));
    // Force patch on macOS preselects Deadline.
    expect(
      await screen.findByText(
        /Patch silently when app is closed. If it's open, end user is notified and patch is forced on/i
      )
    ).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Add software" }));

    await waitFor(() => {
      expect(policiesAPI.create).toHaveBeenCalledWith({
        fleet_id: 3,
        type: "patch",
        software_title_id: 99,
        automation_type: "software",
        force_patch: false,
        patch_when_closed: false,
        notify_before_patching: false,
        patch_deadline: true,
        continuous_automations_enabled: true,
      });
    });
  });

  it("navigates to the added software when patch policy creation fails", async () => {
    (policiesAPI.create as jest.Mock).mockRejectedValueOnce(
      new Error("Patch failed")
    );
    const render = createCustomRenderer({
      withBackendMock: true,
      context: { app: { isPremiumTier: true } },
    });
    const router = createMockRouter();
    const { user } = render(
      <FleetMaintainedAppDetailsPage
        location={
          ({ query: { fleet_id: "3" } } as unknown) as React.ComponentProps<
            typeof FleetMaintainedAppDetailsPage
          >["location"]
        }
        router={router}
        routeParams={{ id: "1" }}
      />
    );

    await user.click(await screen.findByRole("checkbox", { name: "patch" }));
    await user.click(screen.getByRole("button", { name: "Add software" }));

    await waitFor(() => {
      expect(softwareAPI.addFleetMaintainedApp).toHaveBeenCalledTimes(1);
      expect(policiesAPI.create).toHaveBeenCalledTimes(1);
      expect(router.push).toHaveBeenCalledWith(
        expect.stringMatching(/\/software\/titles\/99.*fleet_id=3/)
      );
    });
  });

  it("goes to the added software when the add finishes on the page", async () => {
    const success = jest.spyOn(notify, "success").mockReturnValue("toast-id");
    const { user, router } = renderPage();

    await user.click(
      await screen.findByRole("button", { name: "Add software" })
    );

    await waitFor(() => {
      expect(router.push).toHaveBeenCalledWith(
        expect.stringMatching(/\/software\/titles\/99.*fleet_id=3/)
      );
    });
    expect(success).toHaveBeenCalledTimes(1);
    // Toast before navigation, so it lands on the destination page.
    expect(success.mock.invocationCallOrder[0]).toBeLessThan(
      (router.push as jest.Mock).mock.invocationCallOrder[0]
    );
  });

  it("stays where the user is when the add finishes after they left the page", async () => {
    const success = jest.spyOn(notify, "success").mockReturnValue("toast-id");
    const finishAdd = holdAddRequest();
    const { user, router, unmount } = renderPage();

    await user.click(
      await screen.findByRole("button", { name: "Add software" })
    );
    await waitFor(() =>
      expect(softwareAPI.addFleetMaintainedApp).toHaveBeenCalledTimes(1)
    );
    unmount();
    await finishAdd();

    await waitFor(() => expect(success).toHaveBeenCalledTimes(1));
    expect(router.push).not.toHaveBeenCalled();
  });

  it("stays where the user is when patch policy creation fails after they left the page", async () => {
    (policiesAPI.create as jest.Mock).mockRejectedValueOnce(
      new Error("Patch failed")
    );
    const error = jest.spyOn(notify, "error").mockReturnValue("toast-id");
    const finishAdd = holdAddRequest();
    const { user, router, unmount } = renderPage();

    await user.click(await screen.findByRole("checkbox", { name: "patch" }));
    await user.click(screen.getByRole("button", { name: "Add software" }));
    await waitFor(() =>
      expect(softwareAPI.addFleetMaintainedApp).toHaveBeenCalledTimes(1)
    );
    unmount();
    await finishAdd();

    await waitFor(() =>
      expect(error).toHaveBeenCalledWith(
        expect.stringContaining("Software was added"),
        expect.anything()
      )
    );
    expect(router.push).not.toHaveBeenCalled();
  });

  it("warns before the tab is closed or reloaded while the add is in progress", async () => {
    const finishAdd = holdAddRequest();
    const { user, router } = renderPage();

    await user.click(
      await screen.findByRole("button", { name: "Add software" })
    );
    await waitFor(() =>
      expect(softwareAPI.addFleetMaintainedApp).toHaveBeenCalledTimes(1)
    );
    expect(isLeaveWarningOn()).toBe(true);

    await finishAdd();
    await waitFor(() => expect(router.push).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(isLeaveWarningOn()).toBe(false));
  });

  it("shows the server's message on the page when Fleet can't reach the Fleet-maintained app manifest", async () => {
    const reason =
      "Fleet couldn't fetch the manifest for Rectangle. Please try again.";
    (softwareAPI.getFleetMaintainedApp as jest.Mock).mockRejectedValueOnce({
      status: 502,
      data: { message: reason, errors: [{ name: "base", reason }] },
    });
    const render = createCustomRenderer({
      withBackendMock: true,
      context: { app: { isPremiumTier: true } },
    });
    render(
      <FleetMaintainedAppDetailsPage
        location={
          ({ query: { fleet_id: "3" } } as unknown) as React.ComponentProps<
            typeof FleetMaintainedAppDetailsPage
          >["location"]
        }
        router={createMockRouter()}
        routeParams={{ id: "1" }}
      />
    );

    expect(await screen.findByText(reason)).toBeInTheDocument();
  });
});
