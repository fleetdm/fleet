import { screen, waitFor, within } from "@testing-library/react";
import { noop } from "lodash";
import { http, HttpResponse } from "msw";
import React from "react";

import createMockConfig from "__mocks__/configMock";
import { notify } from "components/ToastNotification";
import { IConfig } from "interfaces/config";
import { IGlobalIntegrations } from "interfaces/integration";
import { createGetConfigHandler } from "test/handlers/config-handlers";
import mockServer from "test/mock-server";
import {
  baseUrl,
  createCustomRenderer,
  createMockRouter,
} from "test/test-utils";
import { UNCHANGED_PASSWORD_API_RESPONSE } from "utilities/constants";

import IntegrationsPage from "../../IntegrationsPage";

jest.mock("components/ToastNotification", () => ({
  notify: {
    success: jest.fn(),
    error: jest.fn(),
    batch: jest.fn(),
    dismiss: jest.fn(),
  },
}));

const SERVICENOW_URL = "https://example.service-now.com";
const NEW_SERVICENOW_URL = "https://other.service-now.com";
const API_KEY = "now-api-key";
const VALIDATION_REASON =
  "ServiceNow rejected the API key. Check the key, and that the Table API has an access policy that allows API keys";

// The truncating URL cell repeats its value in a tooltip.
const CELL_TEXT = { selector: ".data-table__tooltip-truncated-text" };

const GITOPS_ON = {
  gitops_mode_enabled: true,
  repository_url: "https://github.com/example/fleet-gitops",
  exceptions: { labels: false, software: false, secrets: true },
};

const createServiceNowConfig = (
  servicenow: IGlobalIntegrations["servicenow"],
  overrides?: Partial<IConfig>
) =>
  createMockConfig({
    integrations: { ...createMockConfig().integrations, servicenow },
    ...overrides,
  });

const CONNECTED_CONFIG = createServiceNowConfig({
  url: SERVICENOW_URL,
  api_key: UNCHANGED_PASSWORD_API_RESPONSE,
});

// Answers like the server: the saved integration with its key masked.
const createPatchConfigHandler = (
  spy: jest.Mock,
  release: Promise<void> = Promise.resolve()
) =>
  http.patch(baseUrl("/config"), async ({ request }) => {
    const body = (await request.json()) as {
      integrations: IGlobalIntegrations;
    };
    spy(body);
    await release;
    const { servicenow } = body.integrations;
    return HttpResponse.json(
      createServiceNowConfig(
        servicenow && {
          url: servicenow.url,
          api_key: UNCHANGED_PASSWORD_API_RESPONSE,
        }
      )
    );
  });

const failedPatchConfigHandler = http.patch(baseUrl("/config"), () =>
  HttpResponse.json(
    {
      message: "Validation Failed",
      errors: [{ name: "integrations.servicenow", reason: VALIDATION_REASON }],
    },
    { status: 422 }
  )
);

const renderPage = (
  config: IConfig = createMockConfig(),
  { isPremiumTier = true } = {}
) => {
  mockServer.use(createGetConfigHandler(config));
  const render = createCustomRenderer({
    withBackendMock: true,
    context: { app: { isPremiumTier, config, setConfig: jest.fn() } },
  });
  return render(
    <IntegrationsPage
      router={createMockRouter()}
      params={{ section: "asset-management" }}
    />
  );
};

describe("Asset management", () => {
  beforeEach(() => {
    jest.clearAllMocks();
  });

  it("is listed right after MDM in the settings nav", async () => {
    renderPage();

    await screen.findByText("No asset management tools");
    const navTitles = within(
      screen.getByRole("navigation", { name: "settings" })
    )
      .getAllByRole("listitem")
      .map((item) => item.textContent);

    expect(navTitles.slice(0, 4)).toEqual([
      "Ticketing",
      "MDM",
      "Asset management",
      "Calendar events",
    ]);
  });

  describe("Fleet Free (isPremiumTier: false)", () => {
    it("shows the Premium feature message instead of the section", async () => {
      renderPage(CONNECTED_CONFIG, { isPremiumTier: false });

      expect(
        await screen.findByText("This feature is included in Fleet Premium.")
      ).toBeInTheDocument();
      expect(screen.queryByText("ServiceNow")).not.toBeInTheDocument();
      expect(
        screen.queryByRole("button", { name: "Add tool" })
      ).not.toBeInTheDocument();
    });
  });

  describe("Not connected", () => {
    it("renders the empty state with the Add tool button", async () => {
      renderPage();

      expect(
        await screen.findByText("No asset management tools")
      ).toBeInTheDocument();
      expect(
        screen.getByText("Sync host vitals every hour.")
      ).toBeInTheDocument();
      expect(
        screen.getByText(
          "Add or edit integrations to sync host vitals (e.g. end user, hardware, and software inventory) with your asset management tool."
        )
      ).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Add tool" })).toBeEnabled();
    });

    it("opens the add modal with ServiceNow preselected", async () => {
      const { user } = renderPage();

      await user.click(await screen.findByRole("button", { name: "Add tool" }));

      expect(screen.getByText("Add asset management tool")).toBeInTheDocument();
      expect(screen.getByRole("combobox", { name: "Tool" })).toBeEnabled();
      expect(screen.getByText("ServiceNow")).toBeInTheDocument();
      expect(screen.getByLabelText("URL")).toHaveValue("");
      expect(screen.getByLabelText("API key")).toHaveValue("");
      expect(screen.getByLabelText("API key")).toHaveAttribute(
        "type",
        "password"
      );
    });

    it("adds ServiceNow and shows it in the table", async () => {
      const patchSpy = jest.fn();
      mockServer.use(createPatchConfigHandler(patchSpy));
      const { user } = renderPage();

      await user.click(await screen.findByRole("button", { name: "Add tool" }));
      await user.type(screen.getByLabelText("URL"), SERVICENOW_URL);
      await user.type(screen.getByLabelText("API key"), API_KEY);
      await user.click(screen.getByRole("button", { name: "Add" }));

      expect(
        await screen.findByText(SERVICENOW_URL, CELL_TEXT)
      ).toBeInTheDocument();
      expect(patchSpy).toHaveBeenCalledTimes(1);
      expect(patchSpy).toHaveBeenCalledWith({
        integrations: {
          servicenow: { url: SERVICENOW_URL, api_key: API_KEY },
        },
      });
      expect(notify.success).toHaveBeenCalledWith(
        "Successfully added ServiceNow."
      );
      expect(
        screen.queryByText("Add asset management tool")
      ).not.toBeInTheDocument();
      expect(
        screen.queryByRole("button", { name: "Add tool" })
      ).not.toBeInTheDocument();
    });

    it("shows the saved tool without a toast when the modal was cancelled mid-save", async () => {
      let releaseSave: () => void = noop;
      const saveReleased = new Promise<void>((resolve) => {
        releaseSave = resolve;
      });
      const patchSpy = jest.fn();
      mockServer.use(createPatchConfigHandler(patchSpy, saveReleased));
      const { user } = renderPage();

      await user.click(await screen.findByRole("button", { name: "Add tool" }));
      await user.type(screen.getByLabelText("URL"), SERVICENOW_URL);
      await user.type(screen.getByLabelText("API key"), API_KEY);
      await user.click(screen.getByRole("button", { name: "Add" }));
      await user.click(screen.getByRole("button", { name: "Cancel" }));

      expect(
        screen.queryByText("Add asset management tool")
      ).not.toBeInTheDocument();
      releaseSave();
      expect(
        await screen.findByText(SERVICENOW_URL, CELL_TEXT)
      ).toBeInTheDocument();
      expect(patchSpy).toHaveBeenCalledTimes(1);
      expect(notify.success).not.toHaveBeenCalled();
    });

    it("keeps a reopened modal and its draft when a cancelled save finishes", async () => {
      let releaseSave: () => void = noop;
      const saveReleased = new Promise<void>((resolve) => {
        releaseSave = resolve;
      });
      mockServer.use(createPatchConfigHandler(jest.fn(), saveReleased));
      const { user } = renderPage();

      await user.click(await screen.findByRole("button", { name: "Add tool" }));
      await user.type(screen.getByLabelText("URL"), SERVICENOW_URL);
      await user.type(screen.getByLabelText("API key"), API_KEY);
      await user.click(screen.getByRole("button", { name: "Add" }));
      await user.click(screen.getByRole("button", { name: "Cancel" }));
      await user.click(screen.getByRole("button", { name: "Add tool" }));
      await user.type(screen.getByLabelText("URL"), NEW_SERVICENOW_URL);

      releaseSave();
      expect(
        await screen.findByText(SERVICENOW_URL, CELL_TEXT)
      ).toBeInTheDocument();
      expect(screen.getByLabelText("URL")).toHaveValue(NEW_SERVICENOW_URL);
      expect(notify.success).not.toHaveBeenCalled();
    });

    it("shows every field error on submit without calling the API", async () => {
      const patchSpy = jest.fn();
      mockServer.use(createPatchConfigHandler(patchSpy));
      const { user } = renderPage();

      await user.click(await screen.findByRole("button", { name: "Add tool" }));
      await user.click(screen.getByRole("button", { name: "Add" }));

      expect(screen.getByText("Enter a URL")).toBeInTheDocument();
      expect(screen.getByText("Enter an API key")).toBeInTheDocument();
      expect(patchSpy).not.toHaveBeenCalled();
    });

    it("rejects a URL that isn't HTTPS", async () => {
      const patchSpy = jest.fn();
      mockServer.use(createPatchConfigHandler(patchSpy));
      const { user } = renderPage();

      await user.click(await screen.findByRole("button", { name: "Add tool" }));
      await user.type(
        screen.getByLabelText("URL"),
        "http://example.service-now.com"
      );
      await user.type(screen.getByLabelText("API key"), API_KEY);
      await user.click(screen.getByRole("button", { name: "Add" }));

      expect(screen.getByText("Enter a valid HTTPS URL")).toBeInTheDocument();
      expect(patchSpy).not.toHaveBeenCalled();
    });

    it("surfaces the server's validation reason and keeps the modal open", async () => {
      mockServer.use(failedPatchConfigHandler);
      const { user } = renderPage();

      await user.click(await screen.findByRole("button", { name: "Add tool" }));
      await user.type(screen.getByLabelText("URL"), SERVICENOW_URL);
      await user.type(screen.getByLabelText("API key"), API_KEY);
      await user.click(screen.getByRole("button", { name: "Add" }));

      await waitFor(() => {
        expect(notify.error).toHaveBeenCalledWith(
          VALIDATION_REASON,
          expect.objectContaining({
            response: expect.objectContaining({ status: 422 }),
          })
        );
      });
      expect(notify.success).not.toHaveBeenCalled();
      expect(screen.getByText("Add asset management tool")).toBeInTheDocument();
      expect(screen.getByLabelText("URL")).toHaveValue(SERVICENOW_URL);
    });
  });

  describe("Connected", () => {
    it("renders ServiceNow and its URL with edit and delete actions", async () => {
      renderPage(CONNECTED_CONFIG);

      expect(await screen.findByText("ServiceNow")).toBeInTheDocument();
      expect(screen.getByText(SERVICENOW_URL, CELL_TEXT)).toBeInTheDocument();
      expect(
        screen.getByRole("button", { name: "Edit ServiceNow" })
      ).toBeEnabled();
      expect(
        screen.getByRole("button", { name: "Delete ServiceNow" })
      ).toBeEnabled();
    });

    it("hides Add tool, since only one tool can be connected", async () => {
      renderPage(CONNECTED_CONFIG);

      await screen.findByText(SERVICENOW_URL, CELL_TEXT);

      expect(
        screen.queryByRole("button", { name: "Add tool" })
      ).not.toBeInTheDocument();
      expect(
        screen.queryByText("No asset management tools")
      ).not.toBeInTheDocument();
    });

    it("opens the edit modal with the saved URL and the masked API key", async () => {
      const { user } = renderPage(CONNECTED_CONFIG);

      await user.click(
        await screen.findByRole("button", { name: "Edit ServiceNow" })
      );

      expect(
        screen.getByText("Edit asset management tool")
      ).toBeInTheDocument();
      expect(screen.getByLabelText("URL")).toHaveValue(SERVICENOW_URL);
      expect(screen.getByLabelText("API key")).toHaveValue(
        UNCHANGED_PASSWORD_API_RESPONSE
      );
    });

    it("saves an unchanged URL with the masked key to keep the stored one", async () => {
      const patchSpy = jest.fn();
      mockServer.use(createPatchConfigHandler(patchSpy));
      const { user } = renderPage(CONNECTED_CONFIG);

      await user.click(
        await screen.findByRole("button", { name: "Edit ServiceNow" })
      );
      await user.click(screen.getByRole("button", { name: "Save" }));

      await waitFor(() => {
        expect(notify.success).toHaveBeenCalledWith(
          "Successfully edited ServiceNow."
        );
      });
      expect(patchSpy).toHaveBeenCalledTimes(1);
      expect(patchSpy).toHaveBeenCalledWith({
        integrations: {
          servicenow: {
            url: SERVICENOW_URL,
            api_key: UNCHANGED_PASSWORD_API_RESPONSE,
          },
        },
      });
      expect(
        screen.queryByText("Edit asset management tool")
      ).not.toBeInTheDocument();
    });

    it("doesn't treat a trailing slash as a changed URL", async () => {
      const patchSpy = jest.fn();
      mockServer.use(createPatchConfigHandler(patchSpy));
      const { user } = renderPage(CONNECTED_CONFIG);

      await user.click(
        await screen.findByRole("button", { name: "Edit ServiceNow" })
      );
      await user.type(screen.getByLabelText("URL"), "/");
      await user.click(screen.getByRole("button", { name: "Save" }));

      await waitFor(() => {
        expect(patchSpy).toHaveBeenCalledWith({
          integrations: {
            servicenow: {
              url: `${SERVICENOW_URL}/`,
              api_key: UNCHANGED_PASSWORD_API_RESPONSE,
            },
          },
        });
      });
    });

    it("asks for the API key again when the URL changes, without calling the API", async () => {
      const patchSpy = jest.fn();
      mockServer.use(createPatchConfigHandler(patchSpy));
      const { user } = renderPage(CONNECTED_CONFIG);

      await user.click(
        await screen.findByRole("button", { name: "Edit ServiceNow" })
      );
      const urlField = screen.getByLabelText("URL");
      await user.clear(urlField);
      await user.type(urlField, NEW_SERVICENOW_URL);
      await user.click(screen.getByRole("button", { name: "Save" }));

      expect(
        screen.getByText("Enter the API key again to change the URL")
      ).toBeInTheDocument();
      expect(patchSpy).not.toHaveBeenCalled();
      expect(
        screen.getByText("Edit asset management tool")
      ).toBeInTheDocument();
      expect(urlField).toHaveValue(NEW_SERVICENOW_URL);
    });

    it("edits the URL once the API key is entered again", async () => {
      const patchSpy = jest.fn();
      mockServer.use(createPatchConfigHandler(patchSpy));
      const { user } = renderPage(CONNECTED_CONFIG);

      await user.click(
        await screen.findByRole("button", { name: "Edit ServiceNow" })
      );
      const urlField = screen.getByLabelText("URL");
      await user.clear(urlField);
      await user.type(urlField, NEW_SERVICENOW_URL);
      await user.type(screen.getByLabelText("API key"), API_KEY);
      await user.click(screen.getByRole("button", { name: "Save" }));

      expect(
        await screen.findByText(NEW_SERVICENOW_URL, CELL_TEXT)
      ).toBeInTheDocument();
      expect(patchSpy).toHaveBeenCalledTimes(1);
      expect(patchSpy).toHaveBeenCalledWith({
        integrations: {
          servicenow: { url: NEW_SERVICENOW_URL, api_key: API_KEY },
        },
      });
      expect(notify.success).toHaveBeenCalledWith(
        "Successfully edited ServiceNow."
      );
      expect(
        screen.queryByText("Edit asset management tool")
      ).not.toBeInTheDocument();
      expect(
        screen.queryByText(SERVICENOW_URL, CELL_TEXT)
      ).not.toBeInTheDocument();
    });

    it("sends only the new key when it's typed over the masked one", async () => {
      const patchSpy = jest.fn();
      mockServer.use(createPatchConfigHandler(patchSpy));
      const { user } = renderPage(CONNECTED_CONFIG);

      await user.click(
        await screen.findByRole("button", { name: "Edit ServiceNow" })
      );
      await user.type(screen.getByLabelText("API key"), "rotated-key");
      await user.click(screen.getByRole("button", { name: "Save" }));

      await waitFor(() => {
        expect(patchSpy).toHaveBeenCalledWith({
          integrations: {
            servicenow: { url: SERVICENOW_URL, api_key: "rotated-key" },
          },
        });
      });
    });

    it("shows the mask again when the key field is left empty", async () => {
      const { user } = renderPage(CONNECTED_CONFIG);

      await user.click(
        await screen.findByRole("button", { name: "Edit ServiceNow" })
      );
      const keyField = screen.getByLabelText("API key");
      await user.type(keyField, "abc");
      expect(keyField).toHaveValue("abc");
      await user.clear(keyField);
      await user.tab();

      expect(keyField).toHaveValue(UNCHANGED_PASSWORD_API_RESPONSE);
      expect(screen.queryByText("Enter an API key")).not.toBeInTheDocument();
    });

    it("doesn't show a key error when tabbing past the key after changing the URL", async () => {
      const { user } = renderPage(CONNECTED_CONFIG);

      await user.click(
        await screen.findByRole("button", { name: "Edit ServiceNow" })
      );
      const urlField = screen.getByLabelText("URL");
      await user.clear(urlField);
      await user.type(urlField, NEW_SERVICENOW_URL);
      await user.tab();
      expect(screen.getByLabelText("API key")).toHaveValue("");
      await user.tab();

      expect(
        screen.queryByText("Enter the API key again to change the URL")
      ).not.toBeInTheDocument();
    });

    it("keeps the stored key when Enter is pressed in the emptied key field", async () => {
      const patchSpy = jest.fn();
      mockServer.use(createPatchConfigHandler(patchSpy));
      const { user } = renderPage(CONNECTED_CONFIG);

      await user.click(
        await screen.findByRole("button", { name: "Edit ServiceNow" })
      );
      await user.click(screen.getByLabelText("API key"));
      await user.keyboard("{Enter}");

      await waitFor(() => {
        expect(patchSpy).toHaveBeenCalledWith({
          integrations: {
            servicenow: {
              url: SERVICENOW_URL,
              api_key: UNCHANGED_PASSWORD_API_RESPONSE,
            },
          },
        });
      });
    });

    it("deletes ServiceNow and returns to the empty state", async () => {
      const patchSpy = jest.fn();
      mockServer.use(createPatchConfigHandler(patchSpy));
      const { user } = renderPage(CONNECTED_CONFIG);

      await user.click(
        await screen.findByRole("button", { name: "Delete ServiceNow" })
      );

      expect(
        screen.getByText("Delete asset management tool")
      ).toBeInTheDocument();
      expect(patchSpy).not.toHaveBeenCalled();

      await user.click(screen.getByRole("button", { name: "Delete" }));

      expect(
        await screen.findByText("No asset management tools")
      ).toBeInTheDocument();
      expect(patchSpy).toHaveBeenCalledTimes(1);
      expect(patchSpy).toHaveBeenCalledWith({
        integrations: { servicenow: null },
      });
      expect(notify.success).toHaveBeenCalledWith(
        "Successfully deleted ServiceNow."
      );
      expect(
        screen.queryByText("Delete asset management tool")
      ).not.toBeInTheDocument();
    });

    it("keeps ServiceNow when deleting fails", async () => {
      mockServer.use(failedPatchConfigHandler);
      const { user } = renderPage(CONNECTED_CONFIG);

      await user.click(
        await screen.findByRole("button", { name: "Delete ServiceNow" })
      );
      await user.click(screen.getByRole("button", { name: "Delete" }));

      await waitFor(() => {
        expect(notify.error).toHaveBeenCalledWith(
          "Could not delete ServiceNow. Please try again.",
          expect.objectContaining({
            response: expect.objectContaining({ status: 422 }),
          })
        );
      });
      expect(screen.getByText(SERVICENOW_URL, CELL_TEXT)).toBeInTheDocument();
    });
  });

  describe("GitOps mode", () => {
    it("disables Add tool", async () => {
      renderPage(createMockConfig({ gitops: GITOPS_ON }));

      expect(
        await screen.findByRole("button", { name: "Add tool" })
      ).toBeDisabled();
    });

    it("disables edit and delete", async () => {
      renderPage(
        createServiceNowConfig(CONNECTED_CONFIG.integrations.servicenow, {
          gitops: GITOPS_ON,
        })
      );

      expect(
        await screen.findByRole("button", { name: "Edit ServiceNow" })
      ).toBeDisabled();
      expect(
        screen.getByRole("button", { name: "Delete ServiceNow" })
      ).toBeDisabled();
    });
  });
});
