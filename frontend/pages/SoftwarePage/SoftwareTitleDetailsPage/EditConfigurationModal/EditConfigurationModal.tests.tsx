import { render as renderToast, screen, waitFor } from "@testing-library/react";
import React from "react";

import {
  createMockAppStoreAppAndroid,
  createMockAppStoreAppIos,
  createMockSoftwarePackageIos,
} from "__mocks__/softwareMock";
import { notify } from "components/ToastNotification";
import softwareAPI from "services/entities/software";
import { createCustomRenderer } from "test/test-utils";

import EditConfigurationModal from "./EditConfigurationModal";

jest.mock("components/ToastNotification", () => ({
  notify: {
    success: jest.fn(),
    error: jest.fn(),
    batch: jest.fn(),
    dismiss: jest.fn(),
  },
}));

// Fire the debounced validator synchronously so tests don't wait 3s for the
// on-type validation pass.
jest.mock("use-debounce", () => ({
  useDebouncedCallback: <T extends (...args: unknown[]) => unknown>(fn: T) => {
    const callback = (...args: Parameters<T>) => fn(...args);
    callback.cancel = () => undefined;
    callback.flush = () => undefined;
    return callback;
  },
}));

const androidInstaller = createMockAppStoreAppAndroid();
const iosVppInstaller = createMockAppStoreAppIos();
const iosInHouseInstaller = createMockSoftwarePackageIos();

const ANDROID_PROPS = {
  softwareId: 123,
  teamId: 456,
  softwareInstaller: androidInstaller,
  isApplePlatform: false,
  onExit: jest.fn(),
  refetchSoftwareTitle: jest.fn(),
};

const IOS_VPP_PROPS = {
  softwareId: 789,
  teamId: 456,
  softwareInstaller: iosVppInstaller,
  isApplePlatform: true,
  onExit: jest.fn(),
  refetchSoftwareTitle: jest.fn(),
};

const IOS_IN_HOUSE_PROPS = {
  softwareId: 101,
  teamId: 456,
  softwareInstaller: iosInHouseInstaller,
  isApplePlatform: true,
  onExit: jest.fn(),
  refetchSoftwareTitle: jest.fn(),
};

const renderWithGitOps = (
  props: React.ComponentProps<typeof EditConfigurationModal>,
  { gitOpsModeEnabled }: { gitOpsModeEnabled: boolean }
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
  return render(<EditConfigurationModal {...props} />);
};

describe("EditConfigurationModal", () => {
  beforeEach(() => {
    jest.clearAllMocks();
  });

  it("disables Save in GitOps mode", async () => {
    renderWithGitOps(IOS_VPP_PROPS, { gitOpsModeEnabled: true });
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    });
    expect(screen.getByRole("button", { name: "Cancel" })).toBeEnabled();
  });

  it("leaves Save enabled when the software exception is on in GitOps mode", async () => {
    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          isPremiumTier: true,
          isGlobalAdmin: true,
          config: {
            gitops: {
              gitops_mode_enabled: true,
              exceptions: { software: true },
            },
          },
        },
      },
    });
    render(<EditConfigurationModal {...IOS_VPP_PROPS} />);
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
    });
  });

  describe("Android (JSON)", () => {
    it("renders modal title, configuration editor, help text, and save button", () => {
      const render = createCustomRenderer({ withBackendMock: true });
      render(<EditConfigurationModal {...ANDROID_PROPS} />);

      expect(screen.getByText("Edit configuration")).toBeInTheDocument();
      expect(screen.getByText("Configuration")).toBeInTheDocument();
      expect(
        screen.getByText(
          /Customize end user experience, grant permissions, or enable auto updates/i
        )
      ).toBeInTheDocument();
      expect(screen.getByText("Learn more")).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Save" })).toBeInTheDocument();
    });

    it("shows the installer details widget with Android label", () => {
      const render = createCustomRenderer({ withBackendMock: true });
      render(<EditConfigurationModal {...ANDROID_PROPS} />);

      expect(
        screen.getAllByText(
          androidInstaller.display_name || androidInstaller.name
        ).length
      ).toBeGreaterThan(0);
      expect(screen.getByText("Android")).toBeInTheDocument();
    });

    it("does not render description text or Cancel button", () => {
      const render = createCustomRenderer({ withBackendMock: true });
      render(<EditConfigurationModal {...ANDROID_PROPS} />);

      expect(
        screen.queryByText(/applied during future installs/i)
      ).not.toBeInTheDocument();
      expect(
        screen.queryByRole("button", { name: "Cancel" })
      ).not.toBeInTheDocument();
    });

    it("initializes the configuration editor with valid JSON (Save enabled)", async () => {
      const render = createCustomRenderer({ withBackendMock: true });
      render(<EditConfigurationModal {...ANDROID_PROPS} />);

      const saveButton = screen.getByRole("button", { name: "Save" });
      await waitFor(() => {
        expect(saveButton).toBeEnabled();
      });
    });

    it("surfaces the parse error and keeps Save enabled when configuration JSON is invalid", async () => {
      const render = createCustomRenderer({ withBackendMock: true });
      const { user } = render(<EditConfigurationModal {...ANDROID_PROPS} />);

      const configInput = screen.getByRole<HTMLTextAreaElement>("textbox", {
        name: /Cursor at row/,
      });
      const saveButton = screen.getByRole("button", { name: "Save" });

      await user.clear(configInput);
      await user.type(configInput, "{{ invalid json");

      await waitFor(() => {
        expect(
          screen.getByText(/Expected property name or '}'/i)
        ).toBeInTheDocument();
      });
      expect(saveButton).toBeEnabled();
    });

    it("links to Android learn more URL", () => {
      const render = createCustomRenderer({ withBackendMock: true });
      render(<EditConfigurationModal {...ANDROID_PROPS} />);

      const learnMore = screen.getByText("Learn more").closest("a");
      expect(learnMore).toHaveAttribute(
        "href",
        expect.stringContaining("android-software-managed-configuration")
      );
    });
  });

  describe("iOS/iPadOS VPP (XML)", () => {
    it("renders modal with XML help text and description", () => {
      const render = createCustomRenderer({ withBackendMock: true });
      render(<EditConfigurationModal {...IOS_VPP_PROPS} />);

      expect(screen.getByText("Edit configuration")).toBeInTheDocument();
      expect(
        screen.getByText(
          /^Customize end user experience, enable VPN, or keep the app after unenrollment\.$/
        )
      ).toBeInTheDocument();
      expect(
        screen.getByText(/applied during future installs and updates/i)
      ).toBeInTheDocument();
    });

    it("shows App Store (VPP) installer details", () => {
      const render = createCustomRenderer({ withBackendMock: true });
      render(<EditConfigurationModal {...IOS_VPP_PROPS} />);

      expect(
        screen.getAllByText(
          iosVppInstaller.display_name || iosVppInstaller.name
        ).length
      ).toBeGreaterThan(0);
      expect(screen.getByText(/App Store \(VPP\)/)).toBeInTheDocument();
    });

    it("shows Cancel and Save buttons", () => {
      const render = createCustomRenderer({ withBackendMock: true });
      render(<EditConfigurationModal {...IOS_VPP_PROPS} />);

      expect(
        screen.getByRole("button", { name: "Cancel" })
      ).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Save" })).toBeInTheDocument();
    });

    it("initializes with valid XML (Save enabled)", async () => {
      const render = createCustomRenderer({ withBackendMock: true });
      render(<EditConfigurationModal {...IOS_VPP_PROPS} />);

      const saveButton = screen.getByRole("button", { name: "Save" });
      await waitFor(() => {
        expect(saveButton).toBeEnabled();
      });
    });

    it("links to iOS/iPadOS learn more URL", () => {
      const render = createCustomRenderer({ withBackendMock: true });
      render(<EditConfigurationModal {...IOS_VPP_PROPS} />);

      const learnMore = screen.getByText("Learn more").closest("a");
      expect(learnMore).toHaveAttribute(
        "href",
        expect.stringContaining("ios-software-managed-configuration")
      );
    });
  });

  describe("iOS/iPadOS in-house .ipa (XML)", () => {
    it("renders modal with XML help text and description", () => {
      const render = createCustomRenderer({ withBackendMock: true });
      render(<EditConfigurationModal {...IOS_IN_HOUSE_PROPS} />);

      expect(screen.getByText("Edit configuration")).toBeInTheDocument();
      expect(
        screen.getByText(
          /^Customize end user experience, enable VPN, or keep the app after unenrollment\.$/
        )
      ).toBeInTheDocument();
      expect(
        screen.getByText(/applied during future installs and updates/i)
      ).toBeInTheDocument();
    });

    it("shows installer details with package type", () => {
      const render = createCustomRenderer({ withBackendMock: true });
      render(<EditConfigurationModal {...IOS_IN_HOUSE_PROPS} />);

      expect(
        screen.getAllByText(
          iosInHouseInstaller.display_name || iosInHouseInstaller.name
        ).length
      ).toBeGreaterThan(0);
    });

    it("shows Cancel and Save buttons", () => {
      const render = createCustomRenderer({ withBackendMock: true });
      render(<EditConfigurationModal {...IOS_IN_HOUSE_PROPS} />);

      expect(
        screen.getByRole("button", { name: "Cancel" })
      ).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Save" })).toBeInTheDocument();
    });

    it("initializes with valid XML (Save enabled)", async () => {
      const render = createCustomRenderer({ withBackendMock: true });
      render(<EditConfigurationModal {...IOS_IN_HOUSE_PROPS} />);

      const saveButton = screen.getByRole("button", { name: "Save" });
      await waitFor(() => {
        expect(saveButton).toBeEnabled();
      });
    });

    it("initializes with empty configuration and Save enabled", async () => {
      const render = createCustomRenderer({ withBackendMock: true });
      const emptyInstaller = createMockSoftwarePackageIos({
        configuration: "",
      });
      render(
        <EditConfigurationModal
          {...IOS_IN_HOUSE_PROPS}
          softwareInstaller={emptyInstaller}
        />
      );

      const saveButton = screen.getByRole("button", { name: "Save" });
      await waitFor(() => {
        expect(saveButton).toBeEnabled();
      });
    });

    describe("configuration errors and scaffold", () => {
      const notifyError = notify.error as jest.Mock;

      const renderInHouse = (configuration = "") => {
        const customRender = createCustomRenderer({ withBackendMock: true });
        return customRender(
          <EditConfigurationModal
            {...IOS_IN_HOUSE_PROPS}
            softwareInstaller={createMockSoftwarePackageIos({ configuration })}
          />
        );
      };

      const rejectEdit = (status: number, name: string, reason: string) =>
        jest.spyOn(softwareAPI, "editSoftwarePackage").mockRejectedValue({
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

      it("opens on the Command scaffold and saves it as no configuration", async () => {
        const editSpy = jest
          .spyOn(softwareAPI, "editSoftwarePackage")
          .mockResolvedValue({} as never);
        const { user } = renderInHouse();

        expect(getConfigInput()).toHaveAccessibleName(/Cursor at row 4/);
        await user.click(screen.getByRole("button", { name: "Save" }));

        await waitFor(() => expect(editSpy).toHaveBeenCalled());
        expect(editSpy.mock.calls[0][0].data).toEqual({ configuration: "" });
      });

      it("shows a browser XML error inline, with no toast, and keeps Save enabled", async () => {
        const editSpy = jest.spyOn(softwareAPI, "editSoftwarePackage");
        const { user } = renderInHouse();

        // Ace ignores user.clear, so this adds an unclosed tag to the scaffold.
        await user.clear(getConfigInput());
        await user.type(getConfigInput(), "<dict");
        await user.click(screen.getByRole("button", { name: "Save" }));

        expect(await screen.findByText("Enter valid XML")).toBeInTheDocument();
        expect(notifyError).not.toHaveBeenCalled();
        expect(editSpy).not.toHaveBeenCalled();
        expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
      });

      it("shows a non-<dict> root inline with no toast", async () => {
        const { user } = renderInHouse("<array/>");

        await user.click(screen.getByRole("button", { name: "Save" }));

        expect(
          screen.getByText("Enter a configuration with a <dict> root")
        ).toBeInTheDocument();
        expect(notifyError).not.toHaveBeenCalled();
      });

      it("shows a server configuration error inline and in one toast with Learn more", async () => {
        rejectEdit(
          422,
          "configuration",
          '"AssociatedDomains" must be an <array> of <string>'
        );
        const { user } = renderInHouse(
          "<dict><key>Command</key><dict/></dict>"
        );

        await user.click(screen.getByRole("button", { name: "Save" }));

        expect(
          await screen.findByText("Enter a valid configuration")
        ).toBeInTheDocument();
        expect(notifyError).toHaveBeenCalledTimes(1);
        renderToast(<div>{notifyError.mock.calls[0][0]}</div>);
        expect(
          screen.getByText(
            `Couldn't update configuration. "AssociatedDomains" must be an <array> of <string>.`,
            { exact: false }
          )
        ).toBeInTheDocument();
        expect(
          screen.getAllByRole("link", { name: "Learn more" }).pop()
        ).toHaveAttribute(
          "href",
          expect.stringContaining("ios-software-managed-configuration")
        );
        expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
      });

      it("shows a variable error in one toast without Learn more", async () => {
        rejectEdit(
          422,
          "configuration",
          'Couldn\'t add. Secret variable "$FLEET_SECRET_BLA" missing from database'
        );
        const { user } = renderInHouse(
          "<dict><key>k</key><string>$FLEET_SECRET_BLA</string></dict>"
        );

        await user.click(screen.getByRole("button", { name: "Save" }));

        await waitFor(() => expect(notifyError).toHaveBeenCalledTimes(1));
        expect(notifyError.mock.calls[0][0]).toBe(
          `Couldn't update configuration. Variable "$FLEET_SECRET_BLA" doesn't exist.`
        );
      });

      it("shows only the fallback toast on a server failure, replacing an earlier server error", async () => {
        rejectEdit(422, "configuration", '"Command" must be a <dict>');
        const { user } = renderInHouse();
        await user.click(screen.getByRole("button", { name: "Save" }));
        expect(
          await screen.findByText("Enter a valid configuration")
        ).toBeInTheDocument();
        notifyError.mockClear();

        rejectEdit(500, "base", "internal error");
        await user.click(screen.getByRole("button", { name: "Save" }));

        await waitFor(() => expect(notifyError).toHaveBeenCalledTimes(1));
        expect(notifyError.mock.calls[0][0]).toBe(
          "Couldn't update. Please try again."
        );
        expect(
          screen.queryByText("Enter a valid configuration")
        ).not.toBeInTheDocument();
      });
    });

    it("calls onExit when Cancel is clicked", async () => {
      const render = createCustomRenderer({ withBackendMock: true });
      const { user } = render(
        <EditConfigurationModal {...IOS_IN_HOUSE_PROPS} />
      );

      await user.click(screen.getByRole("button", { name: "Cancel" }));

      expect(IOS_IN_HOUSE_PROPS.onExit).toHaveBeenCalled();
    });
  });
});
