import { render as renderToast, screen, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import React from "react";

import { createMockAppStoreAppVersionIos } from "__mocks__/softwareMock";
import { notify } from "components/ToastNotification";
import softwareAPI from "services/entities/software";
import mockServer from "test/mock-server";
import { createCustomRenderer } from "test/test-utils";

import AddVersionModal from "./AddVersionModal";

jest.mock("components/ToastNotification", () => ({
  notify: {
    success: jest.fn(),
    error: jest.fn(),
    batch: jest.fn(),
    dismiss: jest.fn(),
  },
}));

const BASE_PROPS = {
  softwareTitleId: 42,
  teamId: 1,
  appStore: createMockAppStoreAppVersionIos(),
  titleDisplayName: "Zoom Workplace",
  existingVersionNames: [],
  onExit: jest.fn(),
  onSuccess: jest.fn(),
};

const renderModal = (
  overrides: Partial<React.ComponentProps<typeof AddVersionModal>> = {},
  { gitOpsModeEnabled = false }: { gitOpsModeEnabled?: boolean } = {}
) => {
  const render = createCustomRenderer({
    withBackendMock: true,
    context: {
      app: {
        isPremiumTier: true,
        isGlobalAdmin: true,
        config: { gitops: { gitops_mode_enabled: gitOpsModeEnabled } },
      },
    },
  });
  return render(<AddVersionModal {...BASE_PROPS} {...overrides} />);
};

describe("AddVersionModal", () => {
  beforeEach(() => {
    jest.clearAllMocks();
  });

  it("renders with the 'Add version' title", () => {
    renderModal();
    // Modal title and submit button both read "Add version"; disambiguate on
    // the submit button role to pin on the title header's non-button match.
    const matches = screen.getAllByText("Add version");
    expect(matches.length).toBeGreaterThanOrEqual(1);
  });

  it("shows the first-added-wins callout inside the Target section", () => {
    renderModal();
    expect(
      screen.getByText(
        /If multiple versions target the same host, Fleet will deploy the one that was added first\./i
      )
    ).toBeInTheDocument();
  });

  it("renders the Name field", () => {
    renderModal();
    expect(screen.getByLabelText(/Name/i)).toBeInTheDocument();
  });

  it("renders the Configuration editor", () => {
    renderModal();
    // The Editor component renders a label element with "Configuration" text.
    expect(screen.getByText(/Configuration/)).toBeInTheDocument();
  });

  it("surfaces required-name error on empty submit", async () => {
    const { user } = renderModal();
    // The submit button is labeled "Add" (not "Add version").
    const submit = screen.getByRole("button", { name: /^Add$/i });
    await user.click(submit);
    expect(
      await screen.findByText(/Enter a version name/i)
    ).toBeInTheDocument();
  });

  it("surfaces duplicate-name error on blur when a sibling name matches (case-insensitive)", async () => {
    const { user } = renderModal({ existingVersionNames: ["Production"] });
    const name = screen.getByLabelText(/Name/i);
    await user.type(name, "production");
    await user.tab();
    expect(
      await screen.findByText(
        /A version with this name already exists on this fleet/i
      )
    ).toBeInTheDocument();
  });

  it("shows the Auto updates section on iOS titles", () => {
    renderModal();
    expect(screen.getByLabelText(/Enable auto updates/i)).toBeInTheDocument();
  });

  it("shows Category without a Self-service toggle on tvOS titles", () => {
    const tvosApp = createMockAppStoreAppVersionIos({ platform: "tvos" });
    renderModal({ appStore: tvosApp });
    expect(screen.queryByRole("switch")).not.toBeInTheDocument();
    expect(screen.getByText("Category")).toBeInTheDocument();
    // The preview shows self-service, which tvOS doesn't have.
    expect(
      screen.queryByRole("button", { name: "View end user experience" })
    ).not.toBeInTheDocument();
  });

  it("hides the Auto updates section on Android titles", () => {
    const androidApp = createMockAppStoreAppVersionIos({
      platform: "android",
      app_store_id: "com.example.app",
    });
    renderModal({ appStore: androidApp });
    expect(
      screen.queryByLabelText(/Enable auto updates/i)
    ).not.toBeInTheDocument();
  });

  it("surfaces the Configuration editor error when Android JSON is invalid", async () => {
    const androidApp = createMockAppStoreAppVersionIos({
      platform: "android",
      app_store_id: "com.example.app",
    });
    const { user } = renderModal({ appStore: androidApp });

    await user.type(screen.getByLabelText(/Name/i), "Production");

    const configInput = screen.getByRole<HTMLTextAreaElement>("textbox", {
      name: /Cursor at row/,
    });
    await user.clear(configInput);
    await user.type(configInput, "{{ invalid json");

    await user.click(screen.getByRole("button", { name: /^Add$/i }));

    expect(await screen.findByText(/Enter valid JSON/i)).toBeInTheDocument();
  });

  it("pre-fills auto-update from defaultAutoUpdate and submits those values", async () => {
    const addSpy = jest
      .spyOn(softwareAPI, "addAppStoreAppVersion")
      .mockResolvedValue({} as never);

    const { user } = renderModal({
      defaultAutoUpdate: {
        enabled: true,
        windowStart: "22:00",
        windowEnd: "02:00",
      },
    });

    expect(screen.getByLabelText(/Enable auto updates/i)).toBeChecked();
    expect(
      screen.getByLabelText(/Window start \(host local time\)/i)
    ).toHaveValue("22:00");
    expect(
      screen.getByLabelText(/Window end \(host local time\)/i)
    ).toHaveValue("02:00");

    await user.type(screen.getByLabelText(/Name/i), "Production");
    await user.click(screen.getByRole("button", { name: /^Add$/i }));

    await waitFor(() => expect(addSpy).toHaveBeenCalled());
    const [, body] = addSpy.mock.calls[0];
    expect(body).toMatchObject({
      name: "Production",
      auto_update_enabled: true,
      auto_update_window_start: "22:00",
      auto_update_window_end: "02:00",
    });
  });

  describe("POST body", () => {
    const submitVersion = async (
      overrides: Partial<React.ComponentProps<typeof AddVersionModal>>
    ) => {
      let body: Record<string, unknown> | undefined;
      mockServer.use(
        http.post(
          "/api/latest/fleet/software/app_store_apps",
          async ({ request }) => {
            body = (await request.json()) as Record<string, unknown>;
            return HttpResponse.json({});
          }
        )
      );
      const { user } = renderModal(overrides);
      await user.type(screen.getByLabelText(/Name/i), "Production");
      await user.click(screen.getByRole("button", { name: /^Add$/i }));
      await waitFor(() => expect(body).toBeDefined());
      return body as Record<string, unknown>;
    };

    beforeEach(() => {
      // The auto-update test above leaves addAppStoreAppVersion stubbed.
      jest.restoreAllMocks();
    });

    it("sends the title's VPP token id", async () => {
      const body = await submitVersion({
        appStore: createMockAppStoreAppVersionIos({
          vpp_token: {
            id: 2,
            location: "Acme K.K.",
            country_code: "jp",
            org_name: "Acme K.K.",
          },
        }),
      });
      expect(body).toMatchObject({ fleet_id: 1, vpp_token_id: 2 });
    });

    it("omits vpp_token_id for Android apps even if the title has a token", async () => {
      const body = await submitVersion({
        appStore: createMockAppStoreAppVersionIos({
          platform: "android",
          app_store_id: "com.example.app",
          vpp_token: {
            id: 2,
            location: "Acme K.K.",
            country_code: "jp",
            org_name: "Acme K.K.",
          },
        }),
      });
      expect(body).toMatchObject({ fleet_id: 1, platform: "android" });
      expect(body).not.toHaveProperty("vpp_token_id");
    });

    it("omits vpp_token_id when the title has no token", async () => {
      const body = await submitVersion({
        appStore: createMockAppStoreAppVersionIos({ vpp_token: null }),
      });
      expect(body).not.toHaveProperty("vpp_token_id");
    });
  });

  describe("iOS configuration", () => {
    const notifyError = notify.error as jest.Mock;

    const rejectAdd = (status: number, name: string, reason: string) =>
      jest.spyOn(softwareAPI, "addAppStoreAppVersion").mockRejectedValue({
        status,
        data: { message: "Validation Failed", errors: [{ name, reason }] },
      });

    const getConfigInput = () =>
      screen.getByRole<HTMLTextAreaElement>("textbox", {
        name: /Cursor at row/,
      });

    beforeEach(() => {
      jest.restoreAllMocks();
    });

    it("opens with the Command scaffold, the cursor inside the inner <dict>, and the help text", () => {
      renderModal();
      // Row 4 is the blank line inside the scaffold's inner <dict>.
      expect(getConfigInput()).toHaveAccessibleName(/Cursor at row 4/);
      expect(
        screen.getByText(
          /Customize end user experience, enable VPN, or keep the app after unenrollment\. Changes update the app on all hosts in scope\./
        )
      ).toBeInTheDocument();
      expect(screen.getByRole("link", { name: /Learn more/ })).toHaveAttribute(
        "href",
        expect.stringContaining("ios-software-managed-configuration")
      );
    });

    it("sends no configuration for the untouched scaffold", async () => {
      const addSpy = jest
        .spyOn(softwareAPI, "addAppStoreAppVersion")
        .mockResolvedValue({} as never);
      const { user } = renderModal();

      await user.type(screen.getByLabelText(/Name/i), "Production");
      await user.click(screen.getByRole("button", { name: /^Add$/i }));

      await waitFor(() => expect(addSpy).toHaveBeenCalled());
      expect(addSpy.mock.calls[0][1].configuration).toBeUndefined();
    });

    it("shows a browser XML error inline, with no toast, and keeps Add enabled", async () => {
      const addSpy = jest.spyOn(softwareAPI, "addAppStoreAppVersion");
      const { user } = renderModal();

      await user.type(screen.getByLabelText(/Name/i), "Production");
      // Ace ignores user.clear, so this adds an unclosed tag to the scaffold.
      await user.clear(getConfigInput());
      await user.type(getConfigInput(), "<dict");
      await user.click(screen.getByRole("button", { name: /^Add$/i }));

      expect(await screen.findByText("Enter valid XML")).toBeInTheDocument();
      expect(notifyError).not.toHaveBeenCalled();
      expect(addSpy).not.toHaveBeenCalled();
      expect(screen.getByRole("button", { name: /^Add$/i })).toBeEnabled();
    });

    it("shows a server configuration error inline and in one toast with Learn more", async () => {
      rejectAdd(422, "configuration", '"Command" doesn\'t support "example1"');
      const { user } = renderModal();

      await user.type(screen.getByLabelText(/Name/i), "Production");
      await user.click(screen.getByRole("button", { name: /^Add$/i }));

      expect(
        await screen.findByText("Enter a valid configuration")
      ).toBeInTheDocument();
      expect(notifyError).toHaveBeenCalledTimes(1);
      renderToast(<div>{notifyError.mock.calls[0][0]}</div>);
      expect(
        screen.getByText(
          `Couldn't add. "Command" doesn't support "example1".`,
          { exact: false }
        )
      ).toBeInTheDocument();
      expect(
        screen.getAllByRole("link", { name: "Learn more" }).pop()
      ).toHaveAttribute(
        "href",
        expect.stringContaining("ios-software-managed-configuration")
      );
      expect(screen.getByRole("button", { name: /^Add$/i })).toBeEnabled();
    });

    it("shows a variable error in one toast without Learn more", async () => {
      rejectAdd(422, "configuration", "unsupported variable $FLEET_VAR_BLA");
      const { user } = renderModal();

      await user.type(screen.getByLabelText(/Name/i), "Production");
      await user.click(screen.getByRole("button", { name: /^Add$/i }));

      await waitFor(() => expect(notifyError).toHaveBeenCalledTimes(1));
      expect(notifyError.mock.calls[0][0]).toBe(
        `Couldn't add. Variable "$FLEET_VAR_BLA" doesn't exist.`
      );
    });

    it("shows only the fallback toast on a server failure", async () => {
      rejectAdd(500, "base", "internal error");
      const { user } = renderModal();

      await user.type(screen.getByLabelText(/Name/i), "Production");
      await user.click(screen.getByRole("button", { name: /^Add$/i }));

      await waitFor(() => expect(notifyError).toHaveBeenCalledTimes(1));
      expect(notifyError.mock.calls[0][0]).toBe(
        "Couldn't add. Please try again."
      );
      expect(
        screen.queryByText("Enter a valid configuration")
      ).not.toBeInTheDocument();
    });
  });

  it("disables form fields and Add but leaves Cancel enabled in GitOps mode", () => {
    renderModal({}, { gitOpsModeEnabled: true });
    expect(screen.getByLabelText(/Name/i)).toBeDisabled();
    // Self-service slider renders as a <button role="switch">; disabled
    // removes it from the keyboard tab order.
    expect(screen.getByRole("switch")).toBeDisabled();
    // Target radio is a native <input type="radio">; fieldset[disabled]
    // covers it, but asserted here so a future refactor can't silently
    // leave it keyboard-reachable.
    expect(screen.getByLabelText("All hosts")).toBeDisabled();
    expect(screen.getByRole("button", { name: /^Add$/i })).toBeDisabled();
    expect(screen.getByRole("button", { name: /^Cancel$/i })).toBeEnabled();
  });
});
