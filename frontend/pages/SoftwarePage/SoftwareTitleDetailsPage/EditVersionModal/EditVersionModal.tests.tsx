import { render as renderToast, screen, waitFor } from "@testing-library/react";
import React from "react";

import { createMockAppStoreAppVersion } from "__mocks__/softwareMock";
import { notify } from "components/ToastNotification";
import softwareAPI from "services/entities/software";
import { createCustomRenderer } from "test/test-utils";

import EditVersionModal from "./EditVersionModal";

jest.mock("components/ToastNotification", () => ({
  notify: {
    success: jest.fn(),
    error: jest.fn(),
    batch: jest.fn(),
    dismiss: jest.fn(),
  },
}));

const mockVersion = createMockAppStoreAppVersion;

const BASE_PROPS = {
  softwareId: 42,
  teamId: 1,
  version: mockVersion({
    id: 41,
    app_store_id: "6443476492",
    version: "2.6.0",
    status: { installed: 10, pending: 0, failed: 0 },
    display_name: "Cloudflare One Agent",
    configuration: "<dict><key>SSO</key><true/></dict>",
    created_at: "2026-01-28T21:49:04.145909Z",
  }),
  titleDisplayName: "Cloudflare One Agent",
  siblingVersionNames: ["Test"],
  onExit: jest.fn(),
  onSuccess: jest.fn(),
};

const renderModal = (
  overrides: Partial<React.ComponentProps<typeof EditVersionModal>> = {},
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
  return render(<EditVersionModal {...BASE_PROPS} {...overrides} />);
};

describe("EditVersionModal", () => {
  beforeEach(() => {
    jest.clearAllMocks();
  });

  it("renders with the 'Edit version' title", () => {
    const { container } = renderModal();
    const header = container.querySelector(".modal__header");
    expect(header).toHaveTextContent("Edit version");
  });

  it("pre-fills Name from the version", () => {
    renderModal();
    expect(screen.getByLabelText(/Name/i)).toHaveValue("Production");
  });

  it("renders the Configuration editor", () => {
    renderModal();
    // Editor label renders synchronously; the ACE content area populates
    // async after mount so we only assert the label is present here.
    expect(screen.getByText(/Configuration/)).toBeInTheDocument();
  });

  it("surfaces duplicate-name error when renaming to a sibling name (case-insensitive)", async () => {
    const { user } = renderModal();
    const name = screen.getByLabelText(/Name/i);
    await user.clear(name);
    await user.type(name, "test");
    await user.tab();
    expect(
      await screen.findByText(
        /A version with this name already exists on this fleet/i
      )
    ).toBeInTheDocument();
  });

  it("pre-fills the Custom target when the version has labels_include_any", () => {
    renderModal({
      version: mockVersion({
        labels_include_any: [{ id: 1, name: "Production" }],
      }),
    });
    // The Custom radio should be selected (vs All hosts).
    expect(screen.getByLabelText(/Custom/i)).toBeChecked();
  });

  it("shows the auto-update checkbox checked when the version has auto_update_enabled", () => {
    renderModal({
      version: mockVersion({
        auto_update_enabled: true,
        auto_update_window_start: "00:00",
        auto_update_window_end: "04:00",
      }),
    });
    const checkbox = screen.getByLabelText(/Enable auto updates/i);
    expect(checkbox).toBeChecked();
  });

  // Android clear = {} (not undefined, which backend reads as "no change"). iOS/iPadOS clear = null.
  it("submits `{}` for Android when the editor holds the empty scaffold", async () => {
    const editSpy = jest
      .spyOn(softwareAPI, "editAppStoreAppVersion")
      .mockResolvedValue({} as never);

    const { user } = renderModal({
      version: mockVersion({
        platform: "android",
        app_store_id: "com.example.app",
        configuration: undefined,
      }),
    });

    await user.click(screen.getByRole("button", { name: /^Save$/i }));

    await waitFor(() => expect(editSpy).toHaveBeenCalled());
    const [, , , body] = editSpy.mock.calls[0];
    expect(body.configuration).toEqual({});
  });

  describe("iOS configuration", () => {
    const notifyError = notify.error as jest.Mock;

    const rejectEdit = (status: number, name: string, reason: string) =>
      jest.spyOn(softwareAPI, "editAppStoreAppVersion").mockRejectedValue({
        status,
        data: { message: "Validation Failed", errors: [{ name, reason }] },
      });

    const clickSave = (user: ReturnType<typeof renderModal>["user"]) =>
      user.click(screen.getByRole("button", { name: /^Save$/i }));

    beforeEach(() => {
      jest.restoreAllMocks();
    });

    it("opens an empty configuration on the Command scaffold and saves it as no configuration", async () => {
      const editSpy = jest
        .spyOn(softwareAPI, "editAppStoreAppVersion")
        .mockResolvedValue({} as never);
      const { user } = renderModal({
        version: mockVersion({ configuration: undefined }),
      });

      expect(
        screen.getByRole("textbox", { name: /Cursor at row/ })
      ).toHaveAccessibleName(/Cursor at row 4/);
      await clickSave(user);

      await waitFor(() => expect(editSpy).toHaveBeenCalled());
      expect(editSpy.mock.calls[0][3].configuration).toBeNull();
    });

    it("shows a non-<dict> root inline, with no toast, and keeps Save enabled", async () => {
      const editSpy = jest.spyOn(softwareAPI, "editAppStoreAppVersion");
      const { user } = renderModal({
        version: mockVersion({ configuration: "<array/>" }),
      });

      await clickSave(user);

      expect(
        await screen.findByText("Enter a configuration with a <dict> root")
      ).toBeInTheDocument();
      expect(notifyError).not.toHaveBeenCalled();
      expect(editSpy).not.toHaveBeenCalled();
      expect(screen.getByRole("button", { name: /^Save$/i })).toBeEnabled();
    });

    it("shows a server configuration error inline and in one toast with Learn more", async () => {
      rejectEdit(
        422,
        "configuration",
        '"ManagementFlags" must be 0, 1, 4, or 5'
      );
      const { user } = renderModal();

      await clickSave(user);

      expect(
        await screen.findByText("Enter a valid configuration")
      ).toBeInTheDocument();
      expect(notifyError).toHaveBeenCalledTimes(1);
      renderToast(<div>{notifyError.mock.calls[0][0]}</div>);
      expect(
        screen.getByText(
          `Couldn't update configuration. "ManagementFlags" must be 0, 1, 4, or 5.`,
          { exact: false }
        )
      ).toBeInTheDocument();
      expect(
        screen.getAllByRole("link", { name: "Learn more" }).pop()
      ).toHaveAttribute(
        "href",
        expect.stringContaining("ios-software-managed-configuration")
      );
    });

    it("keeps the server configuration error when another field changes", async () => {
      rejectEdit(422, "configuration", '"Command" must be a <dict>');
      const { user } = renderModal();

      await clickSave(user);
      expect(
        await screen.findByText("Enter a valid configuration")
      ).toBeInTheDocument();
      await user.click(screen.getByRole("switch"));

      expect(
        screen.getByText("Enter a valid configuration")
      ).toBeInTheDocument();
    });

    it("shows a variable error in one toast without Learn more", async () => {
      rejectEdit(
        422,
        "configuration",
        "unsupported variable $FLEET_VAR_NDES_SCEP_CHALLENGE"
      );
      const { user } = renderModal();

      await clickSave(user);

      await waitFor(() => expect(notifyError).toHaveBeenCalledTimes(1));
      expect(notifyError.mock.calls[0][0]).toBe(
        `Couldn't update configuration. Variable "$FLEET_VAR_NDES_SCEP_CHALLENGE" isn't supported in managed configuration. It can only be used in configuration profiles.`
      );
    });

    it("gives Android variable errors the same prefix", async () => {
      rejectEdit(422, "configuration", "unsupported variable $FLEET_VAR_BLA");
      const { user } = renderModal({
        version: mockVersion({
          platform: "android",
          app_store_id: "com.example.app",
          configuration: undefined,
        }),
      });

      await clickSave(user);

      await waitFor(() => expect(notifyError).toHaveBeenCalledTimes(1));
      expect(notifyError.mock.calls[0][0]).toBe(
        `Couldn't update configuration. Variable "$FLEET_VAR_BLA" doesn't exist.`
      );
    });

    it("shows only the fallback toast on a server failure", async () => {
      rejectEdit(500, "base", "internal error");
      const { user } = renderModal();

      await clickSave(user);

      await waitFor(() => expect(notifyError).toHaveBeenCalledTimes(1));
      expect(notifyError.mock.calls[0][0]).toBe(
        "Couldn't update. Please try again."
      );
      expect(
        screen.queryByText("Enter a valid configuration")
      ).not.toBeInTheDocument();
    });
  });

  it("disables form fields and Save but leaves Cancel enabled in GitOps mode", () => {
    renderModal({}, { gitOpsModeEnabled: true });
    expect(screen.getByLabelText(/Name/i)).toBeDisabled();
    expect(screen.getByRole("button", { name: /^Save$/i })).toBeDisabled();
    expect(screen.getByRole("button", { name: /^Cancel$/i })).toBeEnabled();
  });

  describe("Android web app", () => {
    const webAppVersion = mockVersion({
      platform: "android",
      app_store_id: "com.google.enterprise.webapp.abc123",
      configuration: undefined,
    });

    it("renders as 'Edit targets' without Name or Configuration", () => {
      const { container } = renderModal({
        version: webAppVersion,
        siblingVersionNames: [],
        isWebApp: true,
      });
      expect(container.querySelector(".modal__header")).toHaveTextContent(
        "Edit targets"
      );
      expect(screen.queryByLabelText(/Name/i)).not.toBeInTheDocument();
      expect(screen.queryByText(/Configuration/)).not.toBeInTheDocument();
      expect(screen.getByText("All hosts")).toBeInTheDocument();
    });

    it("omits name and configuration from the save payload", async () => {
      const editSpy = jest
        .spyOn(softwareAPI, "editAppStoreAppVersion")
        .mockResolvedValue({} as never);
      const { user } = renderModal({
        version: webAppVersion,
        siblingVersionNames: [],
        isWebApp: true,
      });

      await user.click(screen.getByRole("button", { name: /^Save$/i }));

      await waitFor(() => expect(editSpy).toHaveBeenCalled());
      const [, , , body] = editSpy.mock.calls[0];
      expect(body).not.toHaveProperty("name");
      expect(body).not.toHaveProperty("configuration");
    });
  });
});
