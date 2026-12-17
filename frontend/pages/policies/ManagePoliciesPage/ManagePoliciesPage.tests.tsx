import { screen, waitFor, within } from "@testing-library/react";
import { UserEvent } from "@testing-library/user-event";
import { http, HttpResponse, RequestHandler } from "msw";
import React from "react";
import { QueryClient, QueryClientProvider } from "react-query";

import createMockConfig from "__mocks__/configMock";
import createMockPolicy from "__mocks__/policyMock";
import createMockUser from "__mocks__/userMock";
import { notify } from "components/ToastNotification";
import { IAppContext } from "context/app";
import mockServer from "test/mock-server";
import {
  createCustomRenderer,
  createMockRouter,
  baseUrl,
} from "test/test-utils";

import ManagePoliciesPage from "./ManagePoliciesPage";

const FLEET_WITH_POLICIES_ID = 1;
const FLEET_WITHOUT_POLICIES_ID = 2;

const getConfigHandler = () =>
  http.get(baseUrl("/config"), () => HttpResponse.json(createMockConfig()));

const getFleetHandler = () =>
  http.get(baseUrl("/fleets/:id"), ({ params }) => {
    const fleetId = Number(params.id);
    const fleet = {
      ...createMockConfig(),
      id: fleetId,
      name: `Fleet ${fleetId}`,
    };
    return HttpResponse.json({ team: fleet, fleet });
  });

const getFleetId = (request: Request) => {
  const fleetId = new URL(request.url).searchParams.get("fleet_id");
  return fleetId === null ? undefined : Number(fleetId);
};

const getFleetPoliciesHandler = () =>
  http.get(baseUrl("/policies"), ({ request }) => {
    const fleetId = getFleetId(request);
    if (fleetId === undefined) {
      return HttpResponse.json({ policies: [] });
    }
    const policies =
      fleetId === FLEET_WITH_POLICIES_ID
        ? [
            createMockPolicy({
              id: 1,
              name: "Software policy",
              fleet_id: fleetId,
              install_software: { name: "Zoom", software_title_id: 1 },
            }),
          ]
        : [];
    return HttpResponse.json({ policies });
  });

const getFleetPoliciesCountHandler = () =>
  http.get(baseUrl("/policies/count"), ({ request }) => {
    const fleetId = getFleetId(request);
    return HttpResponse.json({
      count: fleetId === FLEET_WITH_POLICIES_ID ? 1 : 0,
    });
  });

const getAutomationFilterControl = (): HTMLElement => {
  const control = document.querySelector(
    ".manage-policies-page__filter-automation-dropdown .react-select__control"
  );
  if (!control) {
    throw new Error("Automations filter control not found");
  }
  return control as HTMLElement;
};

const setupHandlers = () => {
  mockServer.use(
    getConfigHandler(),
    getFleetHandler(),
    getFleetPoliciesHandler(),
    getFleetPoliciesCountHandler()
  );
};

describe("ManagePoliciesPage - automations filter", () => {
  const renderPage = (fleetId: string, automationType?: string) => {
    setupHandlers();

    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          currentUser: createMockUser({ global_role: "admin" }),
          isGlobalAdmin: true,
          isOnGlobalTeam: true,
          isPremiumTier: true,
          availableTeams: [
            { id: -1, name: "All fleets" },
            { id: 0, name: "Unassigned" },
            { id: FLEET_WITH_POLICIES_ID, name: "Fleet with policies" },
            { id: FLEET_WITHOUT_POLICIES_ID, name: "Fleet without policies" },
          ],
          config: createMockConfig(),
          setCurrentTeam: jest.fn(),
          setFilteredPoliciesPath: jest.fn(),
          setConfig: jest.fn(),
        },
      },
    });

    const query: Record<string, string> = { fleet_id: fleetId };
    if (automationType) {
      query.automation_type = automationType;
    }

    return render(
      <ManagePoliciesPage
        router={createMockRouter()}
        location={{
          action: "PUSH",
          hash: "",
          key: "",
          pathname: "/policies/manage",
          query,
          search: `?${new URLSearchParams(query).toString()}`,
        }}
      />
    );
  };

  it("keeps the automations filter dropdown visible and enabled for a fleet with no policies when a filter is present in the URL", async () => {
    renderPage(FLEET_WITHOUT_POLICIES_ID.toString(), "software");

    await waitFor(() => {
      expect(
        screen.getByText("No policies match the current filters.")
      ).toBeInTheDocument();
    });

    // Per the fix for #44624: when a filter is present in the query params,
    // the automations filter dropdown must remain visible and enabled (and
    // reflect the selected filter) even though this fleet has zero policies.
    expect(screen.getByText("Software")).toBeInTheDocument();
    expect(getAutomationFilterControl()).not.toHaveClass(
      "react-select__control--is-disabled"
    );
  });

  it("offers software/scripts/conditional access automation types for the 'Unassigned' fleet, but not calendar", async () => {
    const { user } = renderPage("0", "software");

    await waitFor(() => {
      expect(
        screen.getByText("No policies match the current filters.")
      ).toBeInTheDocument();
    });

    // The selected filter persists (sticky), matching what's in the URL.
    expect(screen.getByText("Software")).toBeInTheDocument();

    // "Unassigned" is a real, policy-bearing fleet (unlike "All fleets", which
    // is restricted to webhook/ticket-only automations) -- it should offer
    // every automation type EXCEPT calendar events, which
    // PolicyAutomationsFields hardcodes as fleet-only (never available for
    // "All fleets" or "Unassigned").
    await user.click(getAutomationFilterControl());

    expect(screen.getByText("Scripts")).toBeInTheDocument();
    expect(screen.getByText("Conditional access")).toBeInTheDocument();
    expect(screen.queryByText("Calendar")).not.toBeInTheDocument();
  });

  it("rejects an automation_type=calendar query param for the 'Unassigned' fleet, since calendar isn't a valid option there", async () => {
    renderPage("0", "calendar");

    await waitFor(() => {
      expect(
        screen.getByText("No policies for this fleet")
      ).toBeInTheDocument();
    });

    // "calendar" isn't a valid filter for "Unassigned", so it must not stick
    // as the selected value -- the filter should fall back to its default.
    expect(screen.getByText("All automations")).toBeInTheDocument();
    expect(screen.queryByText("Calendar")).not.toBeInTheDocument();
  });
});

describe("ManagePoliciesPage - fleet's own policies", () => {
  const INHERITED_ONLY_FLEET_ID = 3;
  const MIXED_FLEET_ID = 4;

  const inheritedPolicies = [
    createMockPolicy({ id: 10, name: "Inherited one", fleet_id: null }),
    createMockPolicy({ id: 11, name: "Inherited two", fleet_id: null }),
  ];
  const ownPolicies: Record<number, ReturnType<typeof createMockPolicy>[]> = {
    0: [createMockPolicy({ id: 30, name: "Unassigned one", fleet_id: 0 })],
    [INHERITED_ONLY_FLEET_ID]: [],
    [MIXED_FLEET_ID]: [
      createMockPolicy({
        id: 20,
        name: "Own policy",
        fleet_id: MIXED_FLEET_ID,
      }),
    ],
  };

  // The count has to differ with merge_inherited, or a page that used the
  // merged count wouldn't be caught.
  let deletedIds = new Set<number>();
  beforeEach(() => {
    deletedIds = new Set();
  });

  const policiesFor = (request: Request) => {
    const params = new URL(request.url).searchParams;
    if (!params.has("fleet_id")) {
      return inheritedPolicies.filter((policy) => !deletedIds.has(policy.id));
    }
    const own = ownPolicies[Number(params.get("fleet_id"))] ?? [];
    return (params.get("merge_inherited") === "true"
      ? [...own, ...inheritedPolicies]
      : own
    ).filter((policy) => !deletedIds.has(policy.id));
  };

  /** `fleetId` undefined is "All fleets". `handlers` override the defaults.
   *  `keepCache` keeps inactive queries cached like the app does; the test
   *  renderer drops them at once. `app` overrides the global admin context. */
  const renderPage = (
    fleetId: number | undefined,
    isPrimo = false,
    handlers: RequestHandler[] = [],
    keepCache = false,
    app: Partial<IAppContext> = {}
  ) => {
    const config = createMockConfig({
      partnerships: { enable_primo: isPrimo },
      conditional_access: undefined,
    });
    mockServer.use(
      // The first matching handler wins, so overrides go first.
      ...handlers,
      http.get(baseUrl("/config"), () => HttpResponse.json(config)),
      getFleetHandler(),
      http.get(baseUrl("/policies"), ({ request }) =>
        HttpResponse.json({ policies: policiesFor(request) })
      ),
      http.get(baseUrl("/policies/count"), ({ request }) =>
        HttpResponse.json({ count: policiesFor(request).length })
      ),
      http.post(baseUrl("/policies/delete"), async ({ request }) => {
        const { ids } = (await request.json()) as { ids: number[] };
        ids.forEach((id) => deletedIds.add(id));
        return HttpResponse.json({ deleted: ids });
      })
    );

    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          currentUser: createMockUser({ global_role: "admin" }),
          isGlobalAdmin: true,
          isOnGlobalTeam: true,
          isPremiumTier: true,
          availableTeams: [
            { id: -1, name: "All fleets" },
            { id: 0, name: "Unassigned" },
            { id: INHERITED_ONLY_FLEET_ID, name: "Inherited only" },
            { id: MIXED_FLEET_ID, name: "Mixed" },
          ],
          config,
          setCurrentTeam: jest.fn(),
          setFilteredPoliciesPath: jest.fn(),
          setConfig: jest.fn(),
          ...app,
        },
      },
    });

    const router = createMockRouter();
    const cacheClient = keepCache
      ? new QueryClient({ defaultOptions: { queries: { retry: false } } })
      : undefined;
    const page = (id: number | undefined) => {
      const query: Record<string, string> =
        id === undefined ? {} : { fleet_id: id.toString() };
      const element = (
        <ManagePoliciesPage
          router={router}
          location={{
            action: "PUSH",
            hash: "",
            key: "",
            pathname: "/policies/manage",
            query,
            search: `?${new URLSearchParams(query).toString()}`,
          }}
        />
      );
      return cacheClient ? (
        <QueryClientProvider client={cacheClient}>
          {element}
        </QueryClientProvider>
      ) : (
        element
      );
    };
    const result = render(page(fleetId));
    /** Changes the fleet in the URL without onTeamChange, like browser Back. */
    const showFleet = (id: number | undefined) => result.rerender(page(id));
    return { ...result, showFleet };
  };

  const rowCheckbox = async (name: string) =>
    within(
      (await screen.findAllByText(name))[0].closest("tr") as HTMLElement
    ).getByRole("checkbox");

  const confirmDelete = async (user: UserEvent) => {
    await user.click(screen.getByRole("button", { name: /Delete/ }));
    await screen.findByText("Delete policies");
    // The modal's Delete renders after the table's.
    const deleteButtons = screen.getAllByRole("button", { name: "Delete" });
    await user.click(deleteButtons[deleteButtons.length - 1]);
  };

  const ownCountRequest = (fleetId: number) => (request: Request) => {
    const params = new URL(request.url).searchParams;
    return (
      params.get("fleet_id") === String(fleetId) &&
      params.get("merge_inherited") !== "true"
    );
  };

  it("disables Manage automations and delete for a fleet with only inherited policies", async () => {
    renderPage(INHERITED_ONLY_FLEET_ID);

    await screen.findAllByText("Inherited one");
    // The button starts disabled, so wait for the merged count; a page using
    // it would enable the button once it arrives.
    await screen.findByText(/2 policies/);
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: /Manage automations/i })
      ).toBeDisabled()
    );
    expect(screen.queryAllByRole("checkbox")).toHaveLength(0);
  });

  it("opens mobile checks for Entra without any fleet policies", async () => {
    const { user } = renderPage(INHERITED_ONLY_FLEET_ID, false, [
      getConfigHandler(), // Microsoft Entra connected
      http.get(baseUrl("/policies"), () => HttpResponse.json({ policies: [] })),
      http.get(baseUrl("/policies/count"), () =>
        HttpResponse.json({ count: 0 })
      ),
    ]);

    const button = () =>
      screen.getByRole("button", { name: /Manage automations/i });
    await waitFor(() => expect(button()).toBeEnabled());
    await user.click(button());
    await user.click(
      await screen.findByRole("switch", {
        name: "iOS and iPadOS conditional access",
      })
    );
    expect(
      await screen.findByRole("checkbox", { name: /minimum OS version/ })
    ).toBeVisible();
  });

  it("enables Manage automations and delete for a fleet with its own policies", async () => {
    renderPage(MIXED_FLEET_ID);

    await screen.findAllByText("Own policy");
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: /Manage automations/i })
      ).toBeEnabled()
    );
    expect(screen.queryAllByRole("checkbox").length).toBeGreaterThan(0);
  });

  it("lets a fleet admin turn on the webhook for the fleet's policies but not inherited ones", async () => {
    const { user } = renderPage(MIXED_FLEET_ID, false, [], false, {
      currentUser: createMockUser({
        global_role: null,
        fleets: [{ id: MIXED_FLEET_ID, name: "Mixed", role: "admin" }],
      }),
      isGlobalAdmin: false,
      isOnGlobalTeam: false,
    });

    const getWebhookOption = async (policyName: string) => {
      const row = (await screen.findAllByText(policyName))[0].closest(
        "tr"
      ) as HTMLElement;
      await user.click(
        within(row).getByRole("button", { name: "Add automation" })
      );
      await user.click(
        await screen.findByRole("combobox", { name: "Automation" })
      );
      return Array.from(
        document.querySelectorAll(".react-select__option")
      ).find((o) => o.textContent?.startsWith("Send webhook"));
    };

    expect(await getWebhookOption("Own policy")).not.toHaveAttribute(
      "aria-disabled",
      "true"
    );
    await user.click(screen.getByRole("button", { name: "Cancel" }));

    expect(await getWebhookOption("Inherited one")).toHaveAttribute(
      "aria-disabled",
      "true"
    );
  });

  it("still lets Primo mode delete inherited policies", async () => {
    const deleteRequests: number[][] = [];
    // Primo mode has no fleets; its policies view is "Unassigned".
    const { user } = renderPage(0, true, [
      http.post(baseUrl("/policies/delete"), async ({ request }) => {
        const { ids } = (await request.json()) as { ids: number[] };
        deleteRequests.push(ids);
        ids.forEach((id) => deletedIds.add(id));
        return HttpResponse.json({ deleted: ids });
      }),
    ]);

    await user.click(await rowCheckbox("Inherited one"));
    await user.click(await rowCheckbox("Unassigned one"));
    await confirmDelete(user);

    await waitFor(() =>
      expect(screen.queryByText("Unassigned one")).not.toBeInTheDocument()
    );
    expect(screen.queryAllByText("Inherited one")).toHaveLength(0);
    expect(deleteRequests).toEqual([[10, 30]]);
  });

  it("refreshes and clears the selection when a delete fails partway", async () => {
    const notifyErrorSpy = jest.spyOn(notify, "error");
    const { user } = renderPage(0, true, [
      // The inherited policy is deleted before the request fails.
      http.post(baseUrl("/policies/delete"), () => {
        deletedIds.add(10);
        return HttpResponse.json({ message: "failed" }, { status: 500 });
      }),
    ]);

    await user.click(await rowCheckbox("Inherited one"));
    await user.click(await rowCheckbox("Unassigned one"));
    await confirmDelete(user);

    await waitFor(() =>
      expect(screen.queryByText("Inherited one")).not.toBeInTheDocument()
    );
    expect(await rowCheckbox("Unassigned one")).not.toBeChecked();
    expect(notifyErrorSpy).toHaveBeenCalledWith(
      expect.stringContaining("Some may have been deleted"),
      expect.anything()
    );
    notifyErrorSpy.mockRestore();
  });

  it("closes the delete confirmation when the fleet changes", async () => {
    const { user, showFleet } = renderPage(MIXED_FLEET_ID);

    await user.click(await rowCheckbox("Own policy"));
    await user.click(screen.getByRole("button", { name: /Delete/ }));
    await screen.findByText("Delete policies");

    showFleet(INHERITED_ONLY_FLEET_ID);

    await waitFor(() =>
      expect(screen.queryByText("Delete policies")).not.toBeInTheDocument()
    );
  });

  it("doesn't use the previous fleet's count while the new one loads", async () => {
    const { showFleet } = renderPage(MIXED_FLEET_ID, false, [
      http.get(baseUrl("/policies/count"), ({ request }) =>
        ownCountRequest(INHERITED_ONLY_FLEET_ID)(request)
          ? new Promise<never>(() => undefined)
          : undefined
      ),
    ]);
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: /Manage automations/i })
      ).toBeEnabled()
    );

    showFleet(INHERITED_ONLY_FLEET_ID);

    await screen.findByText(/2 policies/);
    expect(
      screen.getByRole("button", { name: /Manage automations/i })
    ).toBeDisabled();
  });

  it("keeps the fleet's own policies actionable when their count fails", async () => {
    renderPage(MIXED_FLEET_ID, false, [
      http.get(baseUrl("/policies/count"), ({ request }) =>
        ownCountRequest(MIXED_FLEET_ID)(request)
          ? HttpResponse.json({ message: "failed" }, { status: 500 })
          : undefined
      ),
    ]);

    await screen.findAllByText("Own policy");
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: /Manage automations/i })
      ).toBeEnabled()
    );
  });

  it("doesn't show a deleted policy from another fleet's cached list", async () => {
    const { user, showFleet } = renderPage(MIXED_FLEET_ID, false, [], true);
    await screen.findAllByText("Inherited one");

    showFleet(undefined);
    await user.click(await rowCheckbox("Inherited one"));
    await confirmDelete(user);
    await waitFor(() =>
      expect(screen.queryByText("Inherited one")).not.toBeInTheDocument()
    );

    showFleet(MIXED_FLEET_ID);

    expect(screen.queryByText("Inherited one")).not.toBeInTheDocument();
    await screen.findAllByText("Own policy");
    expect(screen.queryByText("Inherited one")).not.toBeInTheDocument();
  });
});
