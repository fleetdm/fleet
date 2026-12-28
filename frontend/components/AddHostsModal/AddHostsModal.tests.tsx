import { screen } from "@testing-library/react";
import { noop } from "lodash";
import React from "react";

import createMockConfig from "__mocks__/configMock";
import { createCustomRenderer } from "test/test-utils";

import AddHostsModal, {
  APPLE_AND_WINDOWS_AUTO_ENROLLING_HOSTS,
  APPLE_AUTO_ENROLLING_HOSTS,
  WINDOWS_AUTO_ENROLLING_HOSTS,
} from "./AddHostsModal";

const ENROLL_SECRET = "abcdefg12345678";

// Joins every path's geometry rather than picking one out, so the comparison
// does not depend on how many paths qrcode.react emits or in what order.
const getQrCodeData = () => {
  const paths = screen.getByTestId("enroll-qr-code").querySelectorAll("path");
  expect(paths.length).toBeGreaterThan(0);
  return Array.from(paths)
    .map((path) => path.getAttribute("d"))
    .join("|");
};

describe("AddHostsModal", () => {
  it("renders loading state", async () => {
    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          isPreviewMode: false,
          config: createMockConfig(),
        },
      },
    });

    render(
      <AddHostsModal isAnyTeamSelected={false} isLoading onCancel={noop} />
    );
    // Spinner has a built-in anti-flash delay, so wait for it to appear.
    const loadingSpinner = await screen.findByTestId("spinner");
    expect(loadingSpinner).toBeVisible();
  });

  it("renders platform tabs", async () => {
    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          isPreviewMode: false,
          config: createMockConfig(),
        },
      },
    });

    const { user } = render(
      <AddHostsModal
        isAnyTeamSelected
        enrollSecret={ENROLL_SECRET}
        isLoading={false}
        onCancel={noop}
      />
    );

    await user.click(screen.getByRole("tab", { name: "macOS" }));
    const macOSText = screen.getByText(/--type=pkg/i);
    expect(macOSText).toBeInTheDocument();
    expect(screen.queryByText(/--enable-scripts/i)).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "Windows" }));
    const windowsText = screen.getByText(/--type=msi/i);
    expect(windowsText).toBeInTheDocument();
    expect(screen.queryByText(/--enable-scripts/i)).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "Linux" }));
    const linuxDebText = screen.getByText(/--type=deb/i);
    expect(linuxDebText).toBeInTheDocument();
    expect(screen.queryByText(/--enable-scripts/i)).toBeInTheDocument();
    expect(screen.queryByText(/--type=rpm/i)).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "ChromeOS" }));
    const extensionId = screen.getByDisplayValue(
      /fleeedmmihkfkeemmipgmhhjemlljidg/i
    );
    expect(extensionId).toBeInTheDocument();
    expect(screen.queryByText(/--enable-scripts/i)).not.toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "iOS & iPadOS" }));
    expect(screen.queryByText(/Turn on Apple MDM/i)).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "tvOS" }));
    expect(
      screen.getByText("Only tvOS hosts in Apple Business can enroll.")
    ).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "Android" }));
    expect(screen.queryByText(/Turn on Android MDM/i)).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "Advanced" }));
    const advancedText = screen.getByText(/--type=YOUR_TYPE/i);
    expect(advancedText).toBeInTheDocument();
    expect(screen.queryByText(/--enable-scripts/i)).toBeInTheDocument();

    await user.click(screen.getByText(/Plain osquery/i));
    const downloadEnrollSecret = screen.getByText(
      /Download your enroll secret/i
    );
    expect(downloadEnrollSecret).toBeInTheDocument();
    const osquerydCommand = screen.getByDisplayValue(
      /osqueryd --flagfile=flagfile.txt --verbose/i
    );
    expect(osquerydCommand).toBeInTheDocument();
    // Plain osquery reveals extra content inside the Advanced tab; the
    // fleetctl command above it (with --enable-scripts) stays on screen.
    expect(screen.queryByText(/--enable-scripts/i)).toBeInTheDocument();
  });

  it.each(["Windows", "Linux"])(
    "switches the %s host type with the arrow keys",
    async (platform) => {
      const render = createCustomRenderer({
        withBackendMock: true,
        context: {
          app: {
            isPreviewMode: false,
            config: createMockConfig(),
          },
        },
      });

      const { user } = render(
        <AddHostsModal
          isAnyTeamSelected
          enrollSecret={ENROLL_SECRET}
          isLoading={false}
          onCancel={noop}
        />
      );

      await user.click(screen.getByRole("tab", { name: platform }));
      await user.click(screen.getByLabelText("Workstation"));
      await user.keyboard("{ArrowDown}");

      expect(screen.getByLabelText("Server")).toBeChecked();
      expect(screen.getByLabelText("Server")).toHaveFocus();
    }
  );

  it("renders enroll url input for macOS if mac mdm is enabled", async () => {
    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          isMacMdmEnabledAndConfigured: true,
          isPreviewMode: false,
          config: createMockConfig(),
        },
      },
    });

    const { user } = render(
      <AddHostsModal
        isAnyTeamSelected
        enrollSecret={ENROLL_SECRET}
        isLoading={false}
        onCancel={noop}
      />
    );

    await user.click(screen.getByRole("tab", { name: "macOS" }));
    expect(screen.getByLabelText("Personal (BYOD)")).toBeInTheDocument();
    expect(
      screen.getByLabelText("Company-owned (fully-managed)")
    ).toBeInTheDocument();
    expect(
      screen.getByText("Share this link with your end users:")
    ).toBeInTheDocument();

    // Company-owned is selected by default — URL has no byod param
    const urlInput = screen.getByDisplayValue(
      new RegExp(`/enroll\\?enroll_secret=${ENROLL_SECRET}$`)
    );
    expect(urlInput).toBeInTheDocument();

    // Switching to Personal (BYOD) appends byod=true
    await user.click(screen.getByLabelText("Personal (BYOD)"));
    const byodUrlInput = screen.getByDisplayValue(
      new RegExp(`/enroll\\?enroll_secret=${ENROLL_SECRET}&byod=true`)
    );
    expect(byodUrlInput).toBeInTheDocument();
  });

  it("renders enroll url input for ios & ipadOS if mac mdm is enabled", async () => {
    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          isMacMdmEnabledAndConfigured: true,
          isPreviewMode: false,
          config: createMockConfig(),
        },
      },
    });

    const { user } = render(
      <AddHostsModal
        isAnyTeamSelected
        enrollSecret={ENROLL_SECRET}
        isLoading={false}
        onCancel={noop}
      />
    );

    await user.click(screen.getByRole("tab", { name: "iOS & iPadOS" }));
    expect(
      screen.getByText("Share this link with your end users:")
    ).toBeInTheDocument();
    expect(screen.getByLabelText("Personal (BYOD)")).toBeInTheDocument();
    expect(
      screen.getByLabelText("Company-owned (fully-managed)")
    ).toBeInTheDocument();
    expect(screen.getByText("To test, scan the QR code:")).toBeInTheDocument();
    expect(screen.getByTestId("enroll-qr-code")).toBeInTheDocument();
  });

  it("renders enroll url input for android if android mdm is enabled", async () => {
    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          isAndroidMdmEnabledAndConfigured: true,
          isPreviewMode: false,
          config: createMockConfig(),
        },
      },
    });

    const { user } = render(
      <AddHostsModal
        isAnyTeamSelected
        enrollSecret={ENROLL_SECRET}
        isLoading={false}
        onCancel={noop}
      />
    );

    await user.click(screen.getByRole("tab", { name: "Android" }));
    expect(
      screen.getByText("Share this link with your end users:")
    ).toBeInTheDocument();
    expect(screen.getByLabelText("Personal (BYOD)")).toBeInTheDocument();
    expect(
      screen.getByLabelText("Company-owned (fully-managed)")
    ).toBeInTheDocument();
    expect(screen.getByText("To test, scan the QR code:")).toBeInTheDocument();
    expect(screen.getByTestId("enroll-qr-code")).toBeInTheDocument();
  });

  it("hides the android qr code when company-owned is selected", async () => {
    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          isAndroidMdmEnabledAndConfigured: true,
          isPreviewMode: false,
          config: createMockConfig(),
        },
      },
    });

    const { user } = render(
      <AddHostsModal
        isAnyTeamSelected
        enrollSecret={ENROLL_SECRET}
        isLoading={false}
        onCancel={noop}
      />
    );

    await user.click(screen.getByRole("tab", { name: "Android" }));

    // Personal (BYOD) is selected by default — URL has no fully_managed param.
    expect(
      screen.getByDisplayValue(
        new RegExp(`/enroll\\?enroll_secret=${ENROLL_SECRET}$`)
      )
    ).toBeInTheDocument();
    expect(getQrCodeData()).toBeTruthy();

    await user.click(screen.getByLabelText("Company-owned (fully-managed)"));

    expect(
      screen.getByDisplayValue(
        new RegExp(
          `/enroll\\?enroll_secret=${ENROLL_SECRET}&fully_managed=true$`
        )
      )
    ).toBeInTheDocument();
    expect(
      screen.queryByText("To test, scan the QR code:")
    ).not.toBeInTheDocument();
    expect(screen.queryByTestId("enroll-qr-code")).not.toBeInTheDocument();
  });

  describe("windows zero-touch help text", () => {
    const renderWindowsTab = async (tier: string) => {
      const baseConfig = createMockConfig();
      const render = createCustomRenderer({
        withBackendMock: true,
        context: {
          app: {
            isPreviewMode: false,
            config: { ...baseConfig, license: { ...baseConfig.license, tier } },
          },
        },
      });
      const { user } = render(
        <AddHostsModal
          isAnyTeamSelected
          enrollSecret={ENROLL_SECRET}
          isLoading={false}
          onCancel={noop}
        />
      );
      await user.click(screen.getByRole("tab", { name: "Windows" }));
      return user;
    };

    it.each(["premium", "trial"])(
      "shows the zero-touch flag for workstations on %s",
      async (tier) => {
        await renderWindowsTab(tier);

        expect(screen.getByText("--zero-touch")).toBeInTheDocument();
        expect(
          screen.getByRole("link", { name: /Learn more/ })
        ).toHaveAttribute(
          "href",
          "https://fleetdm.com/learn-more-about/windows-zero-touch-package"
        );
      }
    );

    it("hides the zero-touch flag for servers", async () => {
      const user = await renderWindowsTab("premium");
      await user.click(screen.getByLabelText("Server"));

      expect(screen.getByText("--arch=arm64")).toBeInTheDocument();
      expect(screen.queryByText("--zero-touch")).not.toBeInTheDocument();
      expect(
        screen.queryByRole("link", { name: /Learn more/ })
      ).not.toBeInTheDocument();
    });

    it("hides the zero-touch flag on Fleet Free", async () => {
      await renderWindowsTab("free");

      expect(screen.getByText("--arch=arm64")).toBeInTheDocument();
      expect(screen.queryByText("--zero-touch")).not.toBeInTheDocument();
      expect(
        screen.queryByRole("link", { name: /Learn more/ })
      ).not.toBeInTheDocument();
    });
  });

  describe("android zero-touch only enrollment", () => {
    const renderAndroidTab = async ({
      zeroTouchOnly = true,
      androidMdmOn = true,
      isGlobalAdmin = true,
      tier = "premium",
    } = {}) => {
      const baseConfig = createMockConfig();
      const render = createCustomRenderer({
        withBackendMock: true,
        context: {
          app: {
            isAndroidMdmEnabledAndConfigured: androidMdmOn,
            isGlobalAdmin,
            isPreviewMode: false,
            config: {
              ...baseConfig,
              license: { ...baseConfig.license, tier },
              mdm: {
                ...baseConfig.mdm,
                android_enabled_and_configured: androidMdmOn,
                only_allow_android_zero_touch_enrollment: zeroTouchOnly,
              },
            },
          },
        },
      });
      const { user } = render(
        <AddHostsModal
          isAnyTeamSelected
          enrollSecret={ENROLL_SECRET}
          isLoading={false}
          onCancel={noop}
        />
      );
      await user.click(screen.getByRole("tab", { name: "Android" }));
    };

    const expectNoEnrollLink = () => {
      expect(
        screen.queryByText("Share this link with your end users:")
      ).not.toBeInTheDocument();
      expect(screen.queryByTestId("enroll-qr-code")).not.toBeInTheDocument();
    };

    it("shows the empty state with turn-off instructions for global admins", async () => {
      await renderAndroidTab();

      expect(
        screen.getByText(
          "Android hosts can only enroll with zero-touch enrollment."
        )
      ).toBeInTheDocument();
      expect(
        screen.getByText("Allow only Android zero-touch enrollments")
      ).toBeInTheDocument();
      expect(
        screen.getByText("Organization settings > Advanced")
      ).toBeInTheDocument();
      expect(
        screen.queryByText(
          "Contact your administrator to allow manual enrollment."
        )
      ).not.toBeInTheDocument();
      expectNoEnrollLink();
    });

    it("tells other users to contact their administrator", async () => {
      await renderAndroidTab({ isGlobalAdmin: false });

      expect(
        screen.getByText(
          "Android hosts can only enroll with zero-touch enrollment."
        )
      ).toBeInTheDocument();
      expect(
        screen.getByText(
          "Contact your administrator to allow manual enrollment."
        )
      ).toBeInTheDocument();
      expect(
        screen.queryByText("Allow only Android zero-touch enrollments")
      ).not.toBeInTheDocument();
      expectNoEnrollLink();
    });

    it("keeps the Android MDM gate when Android MDM is off", async () => {
      await renderAndroidTab({ androidMdmOn: false });

      expect(screen.getByText(/Turn on Android MDM/i)).toBeInTheDocument();
      expect(
        screen.queryByText(
          "Android hosts can only enroll with zero-touch enrollment."
        )
      ).not.toBeInTheDocument();
      expectNoEnrollLink();
    });

    it("shows the enroll link on Fleet Free when the setting was left on", async () => {
      await renderAndroidTab({ tier: "free" });

      expect(
        screen.getByText("Share this link with your end users:")
      ).toBeInTheDocument();
      expect(screen.getByTestId("enroll-qr-code")).toBeInTheDocument();
      expect(
        screen.queryByText(
          "Android hosts can only enroll with zero-touch enrollment."
        )
      ).not.toBeInTheDocument();
    });

    it("keeps the empty state on a trial license", async () => {
      await renderAndroidTab({ tier: "trial" });

      expect(
        screen.getByText(
          "Android hosts can only enroll with zero-touch enrollment."
        )
      ).toBeInTheDocument();
      expectNoEnrollLink();
    });

    it("shows the enroll link when the setting is off", async () => {
      await renderAndroidTab({ zeroTouchOnly: false });

      expect(
        screen.getByText("Share this link with your end users:")
      ).toBeInTheDocument();
      expect(screen.getByTestId("enroll-qr-code")).toBeInTheDocument();
      expect(
        screen.queryByText(
          "Android hosts can only enroll with zero-touch enrollment."
        )
      ).not.toBeInTheDocument();
    });
  });

  it("updates the ios & ipadOS qr code when the enrollment type changes", async () => {
    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          isMacMdmEnabledAndConfigured: true,
          isPreviewMode: false,
          config: createMockConfig(),
        },
      },
    });

    const { user } = render(
      <AddHostsModal
        isAnyTeamSelected
        enrollSecret={ENROLL_SECRET}
        isLoading={false}
        onCancel={noop}
      />
    );

    await user.click(screen.getByRole("tab", { name: "iOS & iPadOS" }));

    // Personal (BYOD) is selected by default — URL carries byod=true.
    expect(
      screen.getByDisplayValue(
        new RegExp(`/enroll\\?enroll_secret=${ENROLL_SECRET}&byod=true$`)
      )
    ).toBeInTheDocument();
    const personalQrData = getQrCodeData();
    expect(personalQrData).toBeTruthy();

    await user.click(screen.getByLabelText("Company-owned (fully-managed)"));

    expect(
      screen.getByDisplayValue(
        new RegExp(`/enroll\\?enroll_secret=${ENROLL_SECRET}$`)
      )
    ).toBeInTheDocument();
    expect(getQrCodeData()).not.toEqual(personalQrData);
  });

  it("renders no qr code while the mdm gate is showing", async () => {
    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          isPreviewMode: false,
          config: createMockConfig(),
        },
      },
    });

    const { user } = render(
      <AddHostsModal
        isAnyTeamSelected
        enrollSecret={ENROLL_SECRET}
        isLoading={false}
        onCancel={noop}
      />
    );

    await user.click(screen.getByRole("tab", { name: "iOS & iPadOS" }));
    expect(screen.getByText(/Turn on Apple MDM/i)).toBeInTheDocument();
    expect(screen.queryByTestId("enroll-qr-code")).not.toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "Android" }));
    expect(screen.getByText(/Turn on Android MDM/i)).toBeInTheDocument();
    expect(screen.queryByTestId("enroll-qr-code")).not.toBeInTheDocument();
  });

  it("renders installer with secret", async () => {
    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          isPreviewMode: false,
          config: createMockConfig(),
        },
      },
    });

    render(
      <AddHostsModal
        isAnyTeamSelected
        enrollSecret={ENROLL_SECRET}
        isLoading={false}
        onCancel={noop}
      />
    );

    const regex = new RegExp(`${ENROLL_SECRET}`);
    const text = screen.getByDisplayValue(regex);

    expect(text).toBeInTheDocument();
  });
  it("renders no enroll secret cta", async () => {
    const onCancel = jest.fn();
    const openEnrollSecretModal = jest.fn();

    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          isPreviewMode: false,
          config: createMockConfig(),
        },
      },
    });

    const { user } = render(
      <AddHostsModal
        isAnyTeamSelected={false}
        isLoading={false}
        onCancel={onCancel}
        openEnrollSecretModal={openEnrollSecretModal}
      />
    );

    expect(
      screen.getByText(/you have no enroll secrets\./i)
    ).toBeInTheDocument();
    expect(
      screen.getByText(
        /new hosts will not enroll until an enroll secret is added to/i
      )
    ).toBeInTheDocument();

    await user.click(
      screen.getByRole("button", { name: /add enroll secret/i })
    );

    expect(onCancel).toHaveBeenCalledTimes(1);
    expect(openEnrollSecretModal).toHaveBeenCalledTimes(1);
  });

  describe("no enroll secret state with one-time enroll secrets on", () => {
    it.each([
      {
        name: "Apple only",
        auth: { mdm_apple_one_time_enroll_secrets: true },
        hosts: APPLE_AUTO_ENROLLING_HOSTS,
      },
      {
        name: "Windows only",
        auth: { mdm_windows_one_time_enroll_secrets: true },
        hosts: WINDOWS_AUTO_ENROLLING_HOSTS,
      },
      {
        name: "Apple and Windows",
        auth: {
          mdm_apple_one_time_enroll_secrets: true,
          mdm_windows_one_time_enroll_secrets: true,
        },
        hosts: APPLE_AND_WINDOWS_AUTO_ENROLLING_HOSTS,
      },
    ])("names the hosts that can still enroll ($name)", ({ auth, hosts }) => {
      const render = createCustomRenderer({
        withBackendMock: true,
        context: {
          app: {
            isPreviewMode: false,
            config: createMockConfig({ auth }),
          },
        },
      });

      render(
        <AddHostsModal
          isAnyTeamSelected={false}
          isLoading={false}
          onCancel={noop}
          openEnrollSecretModal={noop}
        />
      );

      expect(
        screen.getByText(/you have no enroll secrets\./i)
      ).toBeInTheDocument();
      expect(
        screen.getByText(
          (_, element) =>
            element?.tagName === "P" &&
            element.textContent ===
              `Only ${hosts} can enroll to Fleet. Add an enroll secret to enroll other hosts.`
        )
      ).toBeInTheDocument();
      expect(
        screen.queryByText(/new hosts will not enroll/i)
      ).not.toBeInTheDocument();
      expect(
        screen.getByRole("button", { name: /add enroll secret/i })
      ).toBeInTheDocument();
    });
  });
});
