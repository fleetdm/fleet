import { screen, within, waitFor } from "@testing-library/react";
import { noop } from "lodash";
import { http, HttpResponse } from "msw";
import React from "react";

import {
  createMockDeviceSoftware,
  createMockDeviceSoftwareResponse,
} from "__mocks__/deviceUserMock";
import {
  DEFAULT_INSTALLED_VERSION,
  DEFAULT_HOST_HOSTNAME,
  createMockHostAppStoreApp,
  createMockHostSoftwarePackage,
} from "__mocks__/hostMock";
import { createMockSoftwareInstallResult } from "__mocks__/softwareMock";
import { notify } from "components/ToastNotification";
import { customDeviceSoftwareHandler } from "test/handlers/device-handler";
import { emptyDeviceSelfServiceCategoriesHandler } from "test/handlers/self-service-categories-handlers";
import mockServer from "test/mock-server";
import {
  createCustomRenderer,
  createMockRouter,
  baseUrl,
} from "test/test-utils";

import SelfService, { ISoftwareSelfServiceProps } from "./SelfService";

jest.mock("components/ToastNotification", () => ({
  notify: {
    success: jest.fn(),
    error: jest.fn(),
    batch: jest.fn(),
    dismiss: jest.fn(),
  },
}));

/**
 * Finds the "More" actions dropdown combobox.
 * Returns the combobox or throws an error if not found.
 */
const getMoreDropdown = () => {
  const combos = screen.getAllByRole("combobox");
  const moreDropdown = combos.find((combo) => {
    const parentText = combo.parentElement && combo.parentElement.textContent;
    return !!parentText && /more/i.test(parentText);
  });
  if (!moreDropdown) {
    throw new Error("Could not find the More actions dropdown");
  }
  return moreDropdown;
};

const TEST_PROPS: ISoftwareSelfServiceProps = {
  contactUrl: "http://example.com",
  deviceToken: "123-456",
  isSoftwareEnabled: true,
  pathname: "/test",
  queryParams: {
    page: 1,
    query: "",
    order_key: "name",
    order_direction: "asc",
    per_page: 10,
    category_id: undefined,
    mobile: undefined,
  },
  router: createMockRouter(),
  refetchHostDetails: noop,
  isHostDetailsPolling: false,
  hostDisplayName: DEFAULT_HOST_HOSTNAME,
  mdmEnrollmentStatus: "Off",
};

// The card loads the device's self-service categories when it renders.
beforeEach(() => {
  mockServer.use(emptyDeviceSelfServiceCategoriesHandler);
});

describe("SelfService", () => {
  it("should render the self service items correctly", async () => {
    mockServer.use(
      customDeviceSoftwareHandler({
        software: [
          createMockDeviceSoftware({ id: 1, name: "test1" }),
          createMockDeviceSoftware({ id: 2, name: "test2" }),
          createMockDeviceSoftware({ id: 3, name: "test3" }),
        ],
        count: 3,
      })
    );

    const render = createCustomRenderer({ withBackendMock: true });

    render(<SelfService {...TEST_PROPS} />);

    // waiting for the device software data to render
    await screen.findAllByText("test1");

    // Truncated tooltip causes multiple text rendering
    expect(screen.getAllByText("test1")).toHaveLength(2);
    expect(screen.getAllByText("test2")).toHaveLength(2);
    expect(screen.getAllByText("test3")).toHaveLength(2);
  });

  it("renders installed status and 'Reinstall' action button and 'More' dropdown with 'installed' status and installed_versions", async () => {
    mockServer.use(
      customDeviceSoftwareHandler({
        software: [
          createMockDeviceSoftware({
            name: "test-software",
            status: "installed",
            installed_versions: [DEFAULT_INSTALLED_VERSION],
          }),
        ],
      })
    );

    const render = createCustomRenderer({ withBackendMock: true });

    render(<SelfService {...TEST_PROPS} />);

    // waiting for the device software data to render
    await screen.findAllByText("test-software");

    expect(
      screen.getByTestId("install-status-cell__status--test")
    ).toHaveTextContent("Installed");

    expect(screen.getByRole("button", { name: "Reinstall" })).toBeEnabled();
    const moreDropdown = getMoreDropdown();
    expect(moreDropdown).toBeEnabled();
  });

  it("renders installed status and 'Reinstall' action button and 'More' dropdown with null status and installed_versions", async () => {
    mockServer.use(
      customDeviceSoftwareHandler({
        software: [
          createMockDeviceSoftware({
            name: "test-software",
            status: null,
            installed_versions: [DEFAULT_INSTALLED_VERSION],
          }),
        ],
      })
    );

    const render = createCustomRenderer({ withBackendMock: true });

    render(<SelfService {...TEST_PROPS} />);

    // waiting for the device software data to render
    await screen.findAllByText("test-software");

    expect(
      screen.getByTestId("install-status-cell__status--test")
    ).toHaveTextContent("Installed");

    expect(screen.getByRole("button", { name: "Reinstall" })).toBeEnabled();
    const moreDropdown = getMoreDropdown();
    expect(moreDropdown).toBeEnabled();
  });

  it("renders failed status, 'Retry' button and hides 'More' dropdown with 'failed_install' and no installed versions detected", async () => {
    mockServer.use(
      customDeviceSoftwareHandler({
        software: [
          createMockDeviceSoftware({
            name: "test-software",
            status: "failed_install",
          }),
        ],
      })
    );

    const render = createCustomRenderer({ withBackendMock: true });
    render(<SelfService {...TEST_PROPS} />);

    // waiting for the device software data to render
    await screen.findAllByText("test-software");

    expect(
      screen.getByTestId("install-status-cell__status--test")
    ).toHaveTextContent("Failed");

    expect(screen.getByRole("button", { name: "Retry" })).toBeEnabled();
    const moreText = screen.queryByText(/more/i);
    expect(moreText).not.toBeInTheDocument();
  });

  it("opens VPP install details for a failed update without a command UUID", async () => {
    mockServer.use(
      customDeviceSoftwareHandler({
        software: [
          createMockDeviceSoftware({
            name: "Keynote",
            status: "failed_install",
            package: null,
            installed_versions: [
              { ...DEFAULT_INSTALLED_VERSION, version: "1.0.0" },
            ],
            app_store_app: createMockHostAppStoreApp({
              platform: "darwin",
              version: "2.0.0",
              last_install: {
                installed_at: "2025-08-10T12:00:00Z",
              },
            }),
          }),
        ],
      })
    );

    const render = createCustomRenderer({ withBackendMock: true });
    const { user } = render(<SelfService {...TEST_PROPS} />);

    const updatesCard = await screen.findByTestId("updates-card");
    await user.click(
      within(updatesCard).getByRole("button", { name: "Failed" })
    );

    await waitFor(() => {
      expect(
        screen.getByText(
          (_, element) =>
            element?.tagName === "SPAN" &&
            element.textContent ===
              "Fleet failed to install Keynote before sending the MDM command."
        )
      ).toBeInTheDocument();
    });
  });

  it("requests script results for a failed Microsoft Store update", async () => {
    const getResults = jest.fn();
    mockServer.use(
      customDeviceSoftwareHandler({
        software: [
          createMockDeviceSoftware({
            name: "Calculator",
            status: "failed_install",
            package: null,
            installed_versions: [DEFAULT_INSTALLED_VERSION],
            app_store_app: createMockHostAppStoreApp({
              platform: "windows",
              version: "2.0.0",
              last_install: {
                install_uuid: "script-id",
                installed_at: "2025-08-10T12:00:00Z",
              },
            }),
          }),
        ],
      }),
      http.get(
        baseUrl("/device/:token/software/install/script-id/results"),
        () => {
          getResults();
          return HttpResponse.json({
            results: createMockSoftwareInstallResult({
              install_uuid: "script-id",
              status: "failed_install",
            }),
          });
        }
      )
    );

    const render = createCustomRenderer({ withBackendMock: true });
    const { user } = render(<SelfService {...TEST_PROPS} />);
    const updatesCard = await screen.findByTestId("updates-card");
    await user.click(
      within(updatesCard).getByRole("button", { name: "Failed" })
    );
    await waitFor(() => expect(getResults).toHaveBeenCalled());
  });

  it("renders installed status and 'Install' action button and 'Retry uninstall' dropdown with 'failed_uninstall' API status and installed_versions detected", async () => {
    mockServer.use(
      customDeviceSoftwareHandler({
        software: [
          createMockDeviceSoftware({
            name: "test-software",
            status: "failed_uninstall",
            installed_versions: [DEFAULT_INSTALLED_VERSION],
          }),
        ],
      })
    );

    const render = createCustomRenderer({ withBackendMock: true });
    const { user } = render(<SelfService {...TEST_PROPS} />);

    // waiting for the device software data to render
    await screen.findAllByText("test-software");

    expect(
      screen.getByTestId("install-status-cell__status--test")
    ).toHaveTextContent("Installed");

    const moreDropdown = getMoreDropdown();
    await user.click(moreDropdown);
    // react-select generates instance-numbered listbox IDs; read aria-controls
    // off the combobox so this stays stable as more react-select instances are
    // added/removed elsewhere on the page.
    const listboxId = moreDropdown.getAttribute("aria-controls");
    const dropdown = listboxId ? document.getElementById(listboxId) : null;
    if (!dropdown) {
      throw new Error("Could not find the dropdown actions");
    }
    const retryOption = within(dropdown).getByText(/Retry uninstall/i);
    expect(retryOption).toBeInTheDocument();
    expect(retryOption).toBeEnabled();
  });

  it("renders no status, 'Install' action, and no 'Uninstall' action with no API status and no installed_versions", async () => {
    mockServer.use(
      customDeviceSoftwareHandler({
        software: [
          createMockDeviceSoftware({
            name: "test-software",
            status: null,
          }),
        ],
      })
    );

    const render = createCustomRenderer({ withBackendMock: true });
    render(<SelfService {...TEST_PROPS} />);

    // waiting for the device software data to render
    await screen.findAllByText("test-software");

    expect(
      screen.queryByTestId("install-status-cell__status--test")
    ).not.toBeInTheDocument();

    expect(screen.getByRole("button", { name: "Install" })).toBeEnabled();
    const moreText = screen.queryByText(/more/i);
    expect(moreText).not.toBeInTheDocument();
  });

  it("renders installing status, disables Install action, and hides 'More' dropdown with 'pending_install' and no installed_version", async () => {
    mockServer.use(
      customDeviceSoftwareHandler({
        software: [
          createMockDeviceSoftware({
            name: "test-software",
            status: "pending_install",
          }),
        ],
      })
    );

    const render = createCustomRenderer({ withBackendMock: true });
    render(<SelfService {...TEST_PROPS} />);

    // waiting for the device software data to render
    await screen.findAllByText("test-software");

    expect(
      screen.getByTestId("install-status-cell__status--test")
    ).toHaveTextContent("Installing...");

    expect(screen.getByRole("button", { name: "Install" })).toBeDisabled();
    const moreText = screen.queryByText(/more/i);
    expect(moreText).not.toBeInTheDocument();
  });

  it("renders uninstalling status and disables 'Reinstall' action button and 'More' dropdown with 'pending_uninstall'", async () => {
    mockServer.use(
      customDeviceSoftwareHandler({
        software: [
          createMockDeviceSoftware({
            name: "test-software",
            status: "pending_uninstall",
            installed_versions: [DEFAULT_INSTALLED_VERSION], // Uninstall requires installed versions
          }),
        ],
      })
    );

    const render = createCustomRenderer({ withBackendMock: true });
    render(<SelfService {...TEST_PROPS} />);

    // waiting for the device software data to render
    await screen.findAllByText("test-software");

    expect(
      screen.getByTestId("install-status-cell__status--test")
    ).toHaveTextContent("Uninstalling...");

    expect(screen.getByRole("button", { name: "Reinstall" })).toBeDisabled(); // TODO: Should this say "Reinstall"?
    const moreDropdown = getMoreDropdown();
    expect(moreDropdown).toBeDisabled();
  });

  it("shows empty cell for installed version and package version for available version when installed_versions is null", async () => {
    mockServer.use(
      customDeviceSoftwareHandler({
        software: [
          createMockDeviceSoftware({
            installed_versions: null,
            package: createMockHostSoftwarePackage({
              version: "1.1.0",
            }),
          }),
        ],
      })
    );

    const render = createCustomRenderer({ withBackendMock: true });
    render(<SelfService {...TEST_PROPS} />);

    await screen.findAllByText("mock software 1.app");

    expect(screen.getAllByText("---")).toHaveLength(2);
    // TooltipTruncatedTextCell renders the value twice (visible + tooltip div)
    expect(screen.getAllByText("1.1.0")).toHaveLength(2);
  });

  it("shows installed version and available version when both are present", async () => {
    mockServer.use(
      customDeviceSoftwareHandler({
        software: [
          createMockDeviceSoftware({
            installed_versions: [DEFAULT_INSTALLED_VERSION], // "1.0.0"
            package: createMockHostSoftwarePackage({
              version: "1.1.0",
            }),
          }),
        ],
      })
    );

    const render = createCustomRenderer({ withBackendMock: true });
    render(<SelfService {...TEST_PROPS} />);

    await screen.findAllByText("mock software 1.app");

    // The update card above the table fetches on its own timeline. Scope the
    // "available version" check to the card (via its data-testid, not its
    // class) rather than counting global "1.1.0" occurrences across tooltip-
    // duplicated row cells.
    const updatesCard = await screen.findByTestId("updates-card");
    await within(updatesCard).findByText("1.1.0");

    // Both versions also appear in the software row
    // (TooltipTruncatedTextCell renders each value twice).
    expect(screen.getAllByText("1.0.0")).toHaveLength(2);
    expect(screen.getAllByText("1.1.0").length).toBeGreaterThanOrEqual(2);
  });

  it("renders the self-service list for BYOD Account-Driven User Enrollment on mobile view", async () => {
    mockServer.use(
      customDeviceSoftwareHandler({
        software: [
          createMockDeviceSoftware({ id: 1, name: "user-enrolled-app" }),
        ],
      })
    );

    const render = createCustomRenderer({ withBackendMock: true });

    render(
      <SelfService
        {...TEST_PROPS}
        isMobileView
        mdmEnrollmentStatus="On (manual - personal)"
      />
    );

    // The "not supported" gate has been removed; the user-enrolled host gets
    // the same self-service list as a manually-enrolled iOS/iPadOS host.
    expect(await screen.findByText("user-enrolled-app")).toBeInTheDocument();
    expect(
      screen.queryByText(/Self-service isn't supported/i)
    ).not.toBeInTheDocument();
  });

  // After a (bulk) update finishes, the host-details refetch surfaces the app as
  // installed while its software inventory is still stale (installer version is
  // still newer than installed_versions). The "Updated" state should hold
  // throughout that refetch window — the "Update" button must not reappear.
  it("keeps the 'Updated' state (not the 'Update' button) while inventory refetch is pending after an update", async () => {
    const LAST_INSTALL_AT = "2022-01-01T12:00:00Z";
    // Host software inventory timestamp is newer than the last install, so the
    // stale-inventory app would otherwise resolve to "update_available".
    const HOST_SOFTWARE_UPDATED_AT = "2022-06-01T12:00:00Z";

    const makeUpdatableSoftware = (status: "installed" | "pending_install") =>
      createMockDeviceSoftware({
        id: 1,
        name: "test-update",
        status,
        // Installed version (1.0.0) is older than the packaged installer (2.0.0).
        installed_versions: [
          { ...DEFAULT_INSTALLED_VERSION, version: "1.0.0" },
        ],
        package: createMockHostSoftwarePackage({
          version: "2.0.0",
          last_install: {
            install_uuid: "abc-123",
            installed_at: LAST_INSTALL_AT,
          },
        }),
      });

    const softwareByPhase = {
      available: makeUpdatableSoftware("installed"),
      pending: makeUpdatableSoftware("pending_install"),
      // Update finished, but inventory still reports the old version.
      completed: makeUpdatableSoftware("installed"),
    };
    let phase: keyof typeof softwareByPhase = "available";

    mockServer.use(
      http.get(baseUrl("/device/:token/software"), () =>
        HttpResponse.json(
          createMockDeviceSoftwareResponse({
            software: [softwareByPhase[phase]],
            count: 1,
          })
        )
      ),
      http.post(baseUrl("/device/:token/software/install/:id"), () =>
        HttpResponse.json({})
      )
    );

    const render = createCustomRenderer({ withBackendMock: true });
    const { user, rerender } = render(
      <SelfService
        {...TEST_PROPS}
        hostSoftwareUpdatedAt={HOST_SOFTWARE_UPDATED_AT}
      />
    );

    // Initial state: an update is available, so the Updates card shows "Update".
    const getUpdatesCard = () =>
      screen.getByText("Updates").closest(".updates-card") as HTMLElement;
    await screen.findByText("Updates");
    expect(
      within(getUpdatesCard()).getByRole("button", { name: /^Update$/ })
    ).toBeEnabled();

    // User triggers the update; the dedicated poll observes it go pending.
    phase = "pending";
    await user.click(screen.getByRole("button", { name: "Update all" }));
    await within(getUpdatesCard()).findByText(/Updating/);

    // Host-details polling completes (the automatic refetch in the bug report),
    // which refetches self-service data and surfaces the completed-but-stale app.
    phase = "completed";
    rerender(
      <SelfService
        {...TEST_PROPS}
        hostSoftwareUpdatedAt={HOST_SOFTWARE_UPDATED_AT}
        isHostDetailsPolling
      />
    );
    rerender(
      <SelfService
        {...TEST_PROPS}
        hostSoftwareUpdatedAt={HOST_SOFTWARE_UPDATED_AT}
        isHostDetailsPolling={false}
      />
    );

    // The card must show "Updated" and must NOT fall back to an "Update" button.
    await waitFor(() => {
      expect(within(getUpdatesCard()).getByText("Updated")).toBeInTheDocument();
    });
    expect(
      within(getUpdatesCard()).queryByRole("button", { name: /^Update$/ })
    ).not.toBeInTheDocument();
  });

  // Pending-install polling refetches host details after installs complete so
  // installed_versions updates for inventory-detectable apps. Failed or skipped
  // installs don't change inventory, so the host-details refetch is wasted work
  // (and compounds on bulk installs where many fail/skip at once).
  it("does not refetch host details when pending installs complete as failed", async () => {
    // Call #1 (main query) returns the pending app, triggering the poll. The
    // immediate poll refetch (call #2) returns the terminal failed status.
    let callCount = 0;
    mockServer.use(
      http.get(baseUrl("/device/:token/software"), () => {
        callCount += 1;
        const app = createMockDeviceSoftware({
          id: 1,
          name: "test-app",
          status: callCount === 1 ? "pending_install" : "failed_install",
        });
        return HttpResponse.json(
          createMockDeviceSoftwareResponse({ software: [app], count: 1 })
        );
      })
    );

    const refetchHostDetails = jest.fn();
    const render = createCustomRenderer({ withBackendMock: true });
    render(
      <SelfService {...TEST_PROPS} refetchHostDetails={refetchHostDetails} />
    );

    await screen.findAllByText("test-app");

    // Await the Failed status rendering so the polling query's onSuccess has
    // completed. callCount increments inside the request handler before the
    // response is processed, so asserting on it alone can run before the gate.
    await waitFor(() =>
      expect(
        screen.getByTestId("install-status-cell__status--test")
      ).toHaveTextContent("Failed")
    );

    expect(refetchHostDetails).not.toHaveBeenCalled();
  });

  it("refetches host details when a pending install completes successfully", async () => {
    let callCount = 0;
    mockServer.use(
      http.get(baseUrl("/device/:token/software"), () => {
        callCount += 1;
        const app =
          callCount === 1
            ? createMockDeviceSoftware({
                id: 1,
                name: "test-app",
                status: "pending_install",
              })
            : createMockDeviceSoftware({
                id: 1,
                name: "test-app",
                status: "installed",
                installed_versions: [DEFAULT_INSTALLED_VERSION],
              });
        return HttpResponse.json(
          createMockDeviceSoftwareResponse({ software: [app], count: 1 })
        );
      })
    );

    const refetchHostDetails = jest.fn();
    const render = createCustomRenderer({ withBackendMock: true });
    render(
      <SelfService {...TEST_PROPS} refetchHostDetails={refetchHostDetails} />
    );

    await screen.findAllByText("test-app");

    await waitFor(() => {
      expect(refetchHostDetails).toHaveBeenCalled();
    });
  });

  it("sorts rows by display name, falling back to the title name", async () => {
    // Served in raw-name order so the assertion fails both if the table sorts by
    // the raw name (a package identifier or script filename) and if it doesn't
    // sort at all.
    mockServer.use(
      customDeviceSoftwareHandler({
        software: [
          createMockDeviceSoftware({ id: 1, name: "bbb-no-display-name" }),
          createMockDeviceSoftware({
            id: 2,
            name: "GUI.delta.guard",
            display_name: "Delta Guard",
          }),
          createMockDeviceSoftware({
            id: 3,
            name: "zzz.aurora.access",
            display_name: "Aurora Access Client",
          }),
        ],
        count: 3,
      })
    );

    const render = createCustomRenderer({ withBackendMock: true });
    render(<SelfService {...TEST_PROPS} />);

    await screen.findAllByText("Aurora Access Client");

    const expected = [
      "Aurora Access Client",
      "bbb-no-display-name",
      "Delta Guard",
    ];
    const rendered = screen
      .getAllByRole("row")
      .slice(1)
      .map((row) => expected.find((n) => row.textContent?.includes(n)));

    expect(rendered).toEqual(expected);
  });

  it("renders the admin display name override in the Uninstall confirmation modal", async () => {
    mockServer.use(
      customDeviceSoftwareHandler({
        software: [
          createMockDeviceSoftware({
            id: 1,
            name: "clipy.app",
            display_name: "Clipy Pro",
            status: "installed",
            installed_versions: [DEFAULT_INSTALLED_VERSION],
          }),
        ],
      })
    );

    const render = createCustomRenderer({ withBackendMock: true });
    const { user } = render(<SelfService {...TEST_PROPS} />);

    await screen.findAllByText("Clipy Pro");

    const moreDropdown = getMoreDropdown();
    await user.click(moreDropdown);
    const listboxId = moreDropdown.getAttribute("aria-controls");
    const dropdown = listboxId ? document.getElementById(listboxId) : null;
    if (!dropdown) {
      throw new Error("Could not find the dropdown actions");
    }
    await user.click(within(dropdown).getByText(/Uninstall/i));

    const body = await screen.findByText(
      /Uninstalling this software will remove it and may remove Clipy Pro data from your device/i
    );
    expect(body).toBeVisible();
    expect(
      screen.queryByText(/may remove clipy\.app data/i)
    ).not.toBeInTheDocument();
  });

  it("renders the display name override in the 'Couldn't update' batch failure toast", async () => {
    const LAST_INSTALL_AT = "2022-01-01T12:00:00Z";
    const HOST_SOFTWARE_UPDATED_AT = "2022-06-01T12:00:00Z";
    mockServer.use(
      customDeviceSoftwareHandler({
        software: [
          createMockDeviceSoftware({
            id: 1,
            name: "vscode.app",
            display_name: "Custom name for VS Code",
            status: "installed",
            installed_versions: [
              { ...DEFAULT_INSTALLED_VERSION, version: "1.0.0" },
            ],
            package: createMockHostSoftwarePackage({
              version: "2.0.0",
              last_install: {
                install_uuid: "abc-123",
                installed_at: LAST_INSTALL_AT,
              },
            }),
          }),
        ],
        count: 1,
      }),
      http.post(baseUrl("/device/:token/software/install/:id"), () =>
        HttpResponse.json({ message: "boom" }, { status: 500 })
      )
    );

    const render = createCustomRenderer({ withBackendMock: true });
    const { user } = render(
      <SelfService
        {...TEST_PROPS}
        hostSoftwareUpdatedAt={HOST_SOFTWARE_UPDATED_AT}
      />
    );

    await screen.findByRole("button", { name: "Update all" });
    await user.click(screen.getByRole("button", { name: "Update all" }));

    await waitFor(() => {
      expect(notify.batch).toHaveBeenCalled();
    });
    const batchArg = (notify.batch as jest.Mock).mock.calls[0][0];
    expect(batchArg[0].message).toContain("Custom name for VS Code");
    expect(batchArg[0].message).not.toContain("vscode.app");
  });
});
