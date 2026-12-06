import { screen, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import React from "react";

import { createMockConfig, createMockMdmConfig } from "__mocks__/configMock";
import { createMockLabel } from "__mocks__/labelsMock";
import { getLabelsSummaryHandler } from "test/handlers/label-handlers";
import mockServer from "test/mock-server";
import {
  baseUrl,
  createCustomRenderer,
  createMockRouter,
} from "test/test-utils";

import ConfigurationProfiles from "./ConfigurationProfiles";

const emptyProfilesHandler = http.get(baseUrl("/configuration_profiles"), () =>
  HttpResponse.json({
    profiles: [],
    meta: { has_next_results: false, has_previous_results: false },
  })
);

const emptyAssetsHandler = http.get(baseUrl("/assets"), () =>
  HttpResponse.json({ assets: [] })
);

const asset = {
  asset_uuid: "a-123",
  name: "Wi-Fi certificate",
  identifier: "com.example.asset1",
  created_at: "2024-01-01T00:00:00Z",
  uploaded_at: "2024-01-01T00:00:00Z",
  checksum: "abc",
};

const mdmEnabledConfig = createMockConfig({
  mdm: createMockMdmConfig({ enabled_and_configured: true }),
});

const mdmDisabledConfig = createMockConfig({
  mdm: createMockMdmConfig({
    enabled_and_configured: false,
    windows_mdm_enabled: false,
    android_enabled_and_configured: false,
  }),
});

const baseProps = {
  currentTeamId: 0,
  router: createMockRouter(),
  onMutation: jest.fn(),
};

describe("ConfigurationProfiles header", () => {
  it("renders the description and Add profile button when MDM is enabled", async () => {
    mockServer.use(emptyProfilesHandler);

    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          isGlobalAdmin: true,
          config: mdmEnabledConfig,
        },
      },
    });

    render(<ConfigurationProfiles {...baseProps} />);

    expect(
      await screen.findByText(/Create and upload configuration profiles/i)
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /Add profile$/i })
    ).toBeInTheDocument();
  });

  it("keeps the description visible but hides Add profile when MDM is disabled", async () => {
    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          isGlobalAdmin: true,
          config: mdmDisabledConfig,
        },
      },
    });

    render(<ConfigurationProfiles {...baseProps} />);

    expect(
      await screen.findByText(/Create and upload configuration profiles/i)
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /Add profile$/i })
    ).not.toBeInTheDocument();
    // The EmptyState below the tab-header still explains why the button is
    // gone, and reads "MDM must be turned on".
    expect(screen.getByText(/MDM must be turned on/i)).toBeInTheDocument();
  });

  it("swaps to the technician description and hides Add profile for technicians", async () => {
    mockServer.use(emptyProfilesHandler);

    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          isGlobalTechnician: true,
          config: mdmEnabledConfig,
        },
      },
    });

    render(<ConfigurationProfiles {...baseProps} />);

    expect(
      await screen.findByText(/View configuration profiles\./i)
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /Add profile$/i })
    ).not.toBeInTheDocument();
  });

  it("renders the EmptyState heading without Add profile for technicians when there are no profiles", async () => {
    mockServer.use(emptyProfilesHandler);

    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          isGlobalTechnician: true,
          config: mdmEnabledConfig,
        },
      },
    });

    render(<ConfigurationProfiles {...baseProps} />);

    expect(
      await screen.findByRole("heading", { name: /No configuration profiles/i })
    ).toBeInTheDocument();
    expect(
      screen.getByText(/No configuration profiles have been added\./i)
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /Add profile$/i })
    ).not.toBeInTheDocument();
  });
});

describe("ConfigurationProfiles add and edit", () => {
  const profile = {
    profile_uuid: "w-123",
    fleet_id: 2,
    name: "Firewall",
    platform: "windows",
    identifier: null,
    created_at: "2024-01-01T00:00:00Z",
    updated_at: "2024-01-01T00:00:00Z",
    checksum: null,
  };

  const renderList = () => {
    const router = createMockRouter();
    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          isPremiumTier: true,
          isGlobalAdmin: true,
          config: mdmEnabledConfig,
        },
      },
    });
    const results = render(
      <ConfigurationProfiles {...baseProps} currentTeamId={2} router={router} />
    );
    return { ...results, router };
  };

  it("opens the add page for the current fleet", async () => {
    mockServer.use(emptyProfilesHandler, emptyAssetsHandler);
    const { user, router } = renderList();

    await user.click(
      await screen.findByRole("button", { name: /Add profile$/i })
    );

    expect(router.push).toHaveBeenCalledTimes(1);
    expect(router.push).toHaveBeenCalledWith(
      "/controls/os-settings/configuration-profiles/new?fleet_id=2"
    );
  });

  it("opens a profile's edit page for the current fleet", async () => {
    mockServer.use(
      http.get(baseUrl("/configuration_profiles"), () =>
        HttpResponse.json({
          profiles: [profile],
          meta: { has_next_results: false, has_previous_results: false },
        })
      ),
      emptyAssetsHandler
    );
    const { user, router } = renderList();

    await user.click(await screen.findByLabelText("Edit Firewall"));

    expect(router.push).toHaveBeenCalledTimes(1);
    expect(router.push).toHaveBeenCalledWith(
      "/controls/os-settings/configuration-profiles/w-123?fleet_id=2"
    );
  });
});

describe("ConfigurationProfiles assets", () => {
  const renderPremium = (app: Record<string, unknown> = {}) => {
    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          isPremiumTier: true,
          isGlobalAdmin: true,
          config: mdmEnabledConfig,
          ...app,
        },
      },
    });
    return render(<ConfigurationProfiles {...baseProps} />);
  };

  it("lists assets alongside profiles in a single list", async () => {
    mockServer.use(
      http.get(baseUrl("/configuration_profiles"), () =>
        HttpResponse.json({
          profiles: [
            {
              profile_uuid: "p-1",
              fleet_id: 0,
              name: "Firewall",
              platform: "windows",
              identifier: null,
              created_at: "2024-01-01T00:00:00Z",
              updated_at: "2024-01-01T00:00:00Z",
              checksum: null,
            },
          ],
          meta: { has_next_results: false, has_previous_results: false },
        })
      ),
      http.get(baseUrl("/assets"), () => HttpResponse.json({ assets: [asset] }))
    );

    renderPremium();

    expect(await screen.findByText("com.example.asset1")).toBeInTheDocument();
    expect(screen.getByText("Asset")).toBeInTheDocument();
    expect(screen.getByText("Firewall")).toBeInTheDocument();
    expect(screen.queryByRole("tab")).not.toBeInTheDocument();
  });

  it("opens the Add asset modal from the Advanced button", async () => {
    mockServer.use(emptyProfilesHandler, emptyAssetsHandler);

    const { user } = renderPremium();

    await user.click(await screen.findByRole("button", { name: "Advanced" }));

    expect(
      screen.getByText(/Assets are reusable data or credentials/i)
    ).toBeInTheDocument();
  });

  it("hides the Advanced button on Fleet Free", async () => {
    mockServer.use(emptyProfilesHandler);

    renderPremium({ isPremiumTier: false });

    expect(
      await screen.findByRole("button", { name: /Add profile$/i })
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Advanced" })
    ).not.toBeInTheDocument();
  });

  it("hides the Advanced button for technicians", async () => {
    mockServer.use(emptyProfilesHandler, emptyAssetsHandler);

    renderPremium({ isGlobalAdmin: false, isGlobalTechnician: true });

    expect(
      await screen.findByText(/View configuration profiles\./i)
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Advanced" })
    ).not.toBeInTheDocument();
  });
});

describe("ConfigurationProfiles search and filters", () => {
  const firewall = {
    profile_uuid: "w-1",
    fleet_id: 0,
    name: "Firewall",
    platform: "windows",
    identifier: null,
    created_at: "2024-01-01T00:00:00Z",
    updated_at: "2024-01-01T00:00:00Z",
    checksum: null,
  };

  const LIST_PATH = "/controls/os-settings/configuration-profiles";

  // Records each profiles request's query params and answers with Firewall
  // unless the request is filtered.
  const setupProfilesHandler = ({ hasNextResults = false } = {}) => {
    const requests: URLSearchParams[] = [];
    mockServer.use(
      http.get(baseUrl("/configuration_profiles"), ({ request }) => {
        const params = new URL(request.url).searchParams;
        requests.push(params);
        const filtered =
          params.has("query") ||
          params.has("label_ids") ||
          params.has("exclude_label_ids");
        return HttpResponse.json({
          profiles: filtered ? [] : [firewall],
          meta: {
            has_next_results: hasNextResults,
            has_previous_results: false,
          },
        });
      }),
      http.get(baseUrl("/assets"), () =>
        HttpResponse.json({ assets: [asset] })
      ),
      getLabelsSummaryHandler([
        createMockLabel({ id: 7, name: "Engineering", label_type: "regular" }),
      ])
    );
    return requests;
  };

  const renderPremium = (props: Record<string, unknown> = {}) => {
    const router = createMockRouter();
    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          isPremiumTier: true,
          isGlobalAdmin: true,
          config: mdmEnabledConfig,
        },
      },
    });
    const results = render(
      <ConfigurationProfiles {...baseProps} router={router} {...props} />
    );
    return { ...results, router };
  };

  it("sends the URL's filters to the API and hides assets for label filters", async () => {
    const requests = setupProfilesHandler();
    renderPremium({
      locationQuery: {
        query: "wi-fi",
        label_ids: "7,9",
        exclude_label_ids: "20",
      },
    });

    expect(
      await screen.findByText("No items match the current search criteria")
    ).toBeInTheDocument();
    const params = requests[requests.length - 1];
    expect(params.get("query")).toBe("wi-fi");
    expect(params.get("label_ids")).toBe("7,9");
    expect(params.get("exclude_label_ids")).toBe("20");
    expect(screen.queryByText("Wi-Fi certificate")).not.toBeInTheDocument();
    expect(screen.getByText("Custom label filter")).toBeInTheDocument();
  });

  it("filters assets by the URL's search query", async () => {
    setupProfilesHandler();
    renderPremium({ locationQuery: { query: "wi-fi" } });

    expect(await screen.findByText("Wi-Fi certificate")).toBeInTheDocument();
    expect(screen.queryByText("Firewall")).not.toBeInTheDocument();
  });

  it("shows the URL's single label in the label dropdown", async () => {
    setupProfilesHandler();
    renderPremium({ locationQuery: { label_ids: "7" } });

    expect(await screen.findByText("Engineering")).toBeInTheDocument();
  });

  it("filters by the URL's type", async () => {
    setupProfilesHandler();
    const { unmount } = renderPremium({ locationQuery: { type: "asset" } });

    expect(await screen.findByText("Wi-Fi certificate")).toBeInTheDocument();
    expect(screen.queryByText("Firewall")).not.toBeInTheDocument();
    unmount();

    renderPremium({ locationQuery: { type: "profile" } });

    expect(await screen.findByText("Firewall")).toBeInTheDocument();
    expect(screen.queryByText("Wi-Fi certificate")).not.toBeInTheDocument();
  });

  it("puts the search query in the URL and returns to the first page", async () => {
    setupProfilesHandler();
    const { user, router } = renderPremium({
      currentPage: 2,
      locationQuery: { type: "profile" },
    });

    await user.type(
      await screen.findByPlaceholderText("Search by name"),
      "fire"
    );

    await waitFor(() =>
      expect(router.replace).toHaveBeenCalledWith(
        `${LIST_PATH}?fleet_id=0&query=fire&type=profile`
      )
    );
  });

  it("puts the picked label in the URL, replacing other label filters", async () => {
    setupProfilesHandler();
    const { user, router } = renderPremium({
      locationQuery: { label_ids: "1,2", exclude_label_ids: "3" },
    });

    expect(
      await screen.findByText("No items match the current search criteria")
    ).toBeInTheDocument();
    await user.click(screen.getByRole("combobox", { name: "Filter by label" }));
    await user.click(await screen.findByText("Engineering"));

    expect(router.replace).toHaveBeenCalledWith(
      `${LIST_PATH}?fleet_id=0&label_ids=7`
    );
  });

  it("puts the type in the URL", async () => {
    setupProfilesHandler();
    const { user, router } = renderPremium();

    expect(await screen.findByText("Firewall")).toBeInTheDocument();
    await user.click(screen.getByRole("combobox", { name: "Filter by type" }));
    await user.click(await screen.findByText("Assets"));

    expect(router.replace).toHaveBeenCalledWith(
      `${LIST_PATH}?fleet_id=0&type=asset`
    );
  });

  it("keeps the filters when paging", async () => {
    setupProfilesHandler({ hasNextResults: true });
    const { user, router } = renderPremium({
      locationQuery: { type: "profile" },
    });

    await user.click(await screen.findByRole("button", { name: /next/i }));

    expect(router.push).toHaveBeenCalledWith(
      `${LIST_PATH}?fleet_id=0&type=profile&page=1`
    );
  });

  it("shows assets when profiles fail to load", async () => {
    mockServer.use(
      http.get(baseUrl("/configuration_profiles"), () => HttpResponse.error()),
      http.get(baseUrl("/assets"), () => HttpResponse.json({ assets: [asset] }))
    );
    renderPremium({ locationQuery: { type: "asset" } });

    expect(await screen.findByText("Wi-Fi certificate")).toBeInTheDocument();
  });

  it("hides the filters when there are no profiles or assets", async () => {
    mockServer.use(emptyProfilesHandler, emptyAssetsHandler);
    renderPremium();

    expect(
      await screen.findByRole("heading", { name: /No configuration profiles/i })
    ).toBeInTheDocument();
    expect(
      screen.queryByPlaceholderText("Search by name")
    ).not.toBeInTheDocument();
  });
});
