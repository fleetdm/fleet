import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import React from "react";

import createMockHost from "__mocks__/hostMock";
import createMockLicense from "__mocks__/licenseMock";
import { notify } from "components/ToastNotification";
import {
  IDeviceDiskEncryptionSetting,
  IDUPDetails,
  IHostDevice,
} from "interfaces/host";
import { HostPlatform } from "interfaces/platform";
import { IHostPolicy } from "interfaces/policy";
import { SetupStepStatus, WindowsZeroTouchStatus } from "interfaces/setup";
import PATHS from "router/paths";
import deviceUserAPI, {
  IGetSetupExperienceStatusesResponse,
} from "services/entities/device_user";
import diskEncryptionAPI from "services/entities/disk_encryption";
import {
  createDefaultDeviceResponse,
  customDeviceHandler,
  defaultDeviceCertificatesHandler,
  defaultDeviceHandler,
  defaultMacAdminsHandler,
  deviceSetupExperienceHandler,
  emptySetupExperienceHandler,
  googleConditionalAccessHandler,
  microsoftConditionalAccessHandler,
  ssoRequiredDeviceCertificatesHandler,
  ssoRequiredDeviceHandler,
  unauthorizedDeviceHandler,
} from "test/handlers/device-handler";
import { emptyDeviceSelfServiceCategoriesHandler } from "test/handlers/self-service-categories-handlers";
import mockServer from "test/mock-server";
import {
  baseUrl,
  createCustomRenderer,
  createMockRouter,
} from "test/test-utils";

import PolicyDetailsModal from "../cards/Policies/HostPoliciesTable/PolicyDetailsModal";

import DeviceUserPage from "./DeviceUserPage";
import { assignLocation, reloadPage, replaceLocation } from "./helpers";

jest.mock("./helpers", () => ({
  ...jest.requireActual("./helpers"),
  assignLocation: jest.fn(),
  replaceLocation: jest.fn(),
  reloadPage: jest.fn(),
}));

jest.mock("components/ToastNotification", () => ({
  notify: {
    success: jest.fn(),
    error: jest.fn(),
    batch: jest.fn(),
    dismiss: jest.fn(),
  },
}));

const mockRouter = createMockRouter();

const mockLocation = {
  pathname: "",
  query: {
    vulnerable: undefined,
    page: undefined,
    query: undefined,
    order_key: undefined,
    order_direction: undefined,
    setup_only: "",
  },
  search: undefined,
};

// The page loads both of these alongside the device details.
beforeEach(() => {
  mockServer.use(
    defaultMacAdminsHandler,
    emptyDeviceSelfServiceCategoriesHandler
  );
});

describe("Device User Page", () => {
  it("hides the software tab if the device has no software", async () => {
    mockServer.use(defaultDeviceHandler);
    mockServer.use(defaultDeviceCertificatesHandler);
    mockServer.use(emptySetupExperienceHandler);

    const render = createCustomRenderer({
      withBackendMock: true,
    });

    render(
      <DeviceUserPage
        router={mockRouter}
        params={{ device_auth_token: "testToken" }}
        location={mockLocation}
      />
    );

    // waiting for the device data to render
    await screen.findByText(/Details/);

    expect(screen.queryByText(/Software/)).not.toBeInTheDocument();
  });

  it("hides the certificates card if the device has no certificates", async () => {
    mockServer.use(defaultDeviceHandler);
    mockServer.use(defaultDeviceCertificatesHandler);
    mockServer.use(emptySetupExperienceHandler);

    const render = createCustomRenderer({
      withBackendMock: true,
    });

    render(
      <DeviceUserPage
        router={mockRouter}
        params={{ device_auth_token: "testToken" }}
        location={mockLocation}
      />
    );

    // waiting for the device data to render
    await screen.findByText(/Details/);

    expect(screen.queryByText(/Certificates/)).not.toBeInTheDocument();
  });

  it("hides the certificates card if the device is not an apple device (mac, iphone, ipad)", async () => {
    const host = createMockHost() as IHostDevice;
    host.mdm.enrollment_status = "On (manual)";
    host.platform = "windows";
    host.dep_assigned_to_fleet = false;

    mockServer.use(customDeviceHandler({ host }));
    mockServer.use(defaultDeviceCertificatesHandler);
    mockServer.use(emptySetupExperienceHandler);

    const render = createCustomRenderer({
      withBackendMock: true,
    });

    render(
      <DeviceUserPage
        router={mockRouter}
        params={{ device_auth_token: "testToken" }}
        location={mockLocation}
      />
    );

    // waiting for the device data to render
    await screen.findByText(/Details/);

    expect(screen.queryByText(/Certificates/)).not.toBeInTheDocument();
  });

  it("hides the user card if the device is not apple or android device", async () => {
    const host = createMockHost() as IHostDevice;
    host.platform = "windows";
    host.end_users = [];

    mockServer.use(customDeviceHandler({ host }));
    mockServer.use(defaultDeviceCertificatesHandler);
    mockServer.use(emptySetupExperienceHandler);

    const render = createCustomRenderer({
      withBackendMock: true,
    });

    render(
      <DeviceUserPage
        router={mockRouter}
        params={{ device_auth_token: "testToken" }}
        location={mockLocation}
      />
    );

    // waiting for the device data to render
    await screen.findByText(/Details/);

    expect(screen.queryByText(/User/)).not.toBeInTheDocument();
  });

  describe("Setup experience software installation", () => {
    const REGULAR_DUP_MATCHER = /Last fetched/i;
    const SETTING_UP_YOUR_DEVICE_MATCHER = /Setting up your device/i;
    const CONFIG_COMPLETE_MATCHER = /Configuration complete/i;
    const SETUP_FAILED_MATCHER = /Device setup failed/i;

    const setupTest = async (
      dupDetailsOverrides?: Partial<IDUPDetails>,
      setupExperienceOverrides?: Partial<IGetSetupExperienceStatusesResponse>,
      mockLocationOverrides = {}
    ) => {
      mockServer.use(customDeviceHandler(dupDetailsOverrides));
      mockServer.use(defaultDeviceCertificatesHandler);
      mockServer.use(deviceSetupExperienceHandler(setupExperienceOverrides));

      const render = createCustomRenderer({
        withBackendMock: true,
      });

      const { user } = render(
        <DeviceUserPage
          router={mockRouter}
          params={{ device_auth_token: "testToken" }}
          location={{
            ...(mockLocation || {}),
            ...(mockLocationOverrides || {}),
          }}
        />
      );

      return user;
    };

    const setupInstall = ({
      platform,
      mdm,
      signInScreen,
      stepStatus = "failure",
      zeroTouchStatus,
    }: {
      platform: HostPlatform;
      mdm: Partial<IDUPDetails["global_config"]["mdm"]>;
      signInScreen: boolean;
      stepStatus?: SetupStepStatus;
      zeroTouchStatus?: WindowsZeroTouchStatus;
    }) => {
      const host = createMockHost() as IHostDevice;
      host.platform = platform;

      return setupTest(
        {
          host,
          global_config: {
            features: {
              enable_software_inventory: true,
              enable_conditional_access: false,
              enable_conditional_access_bypass: false,
            },
            mdm: {
              enabled_and_configured: true,
              macos_require_all_software: false,
              windows_require_all_software: false,
              only_allow_apple_business_enrollment: false,
              ...mdm,
            },
          },
        },
        {
          setup_experience_results: {
            software: [
              {
                type: "software_installer",
                name: "step 1",
                status: stepStatus,
                error: "error message",
              },
            ],
            scripts: [],
            zero_touch_status: zeroTouchStatus,
          },
        },
        {
          query: signInScreen
            ? { setup_only: "1", sign_in_screen: "1" }
            : { setup_only: "1" },
        }
      );
    };

    it("does not check for setup experience software on Fleet Free", async () => {
      const host = createMockHost() as IHostDevice;
      host.platform = "linux";

      await setupTest({ host, license: createMockLicense({ tier: "free" }) });

      await waitFor(() => {
        expect(screen.getByText(REGULAR_DUP_MATCHER)).toBeInTheDocument();
      });
    });

    it("checks for setup experience steps on Fleet Premium, and renders Setting Up Your Device if there are such steps", async () => {
      const host = createMockHost() as IHostDevice;
      host.platform = "linux";

      await setupTest({ host });

      await waitFor(() => {
        expect(
          screen.getByText(SETTING_UP_YOUR_DEVICE_MATCHER)
        ).toBeInTheDocument();
        expect(screen.getAllByText(/Install/i).length).toBeGreaterThan(0);
        expect(screen.getAllByText(/Run/i).length).toBeGreaterThan(0);
      });

      expect(screen.queryByText(REGULAR_DUP_MATCHER)).toBeNull();
    });
    it("checks for setup experience steps on Fleet Premium, and renders the normal device user page if there are such steps", async () => {
      const host = createMockHost() as IHostDevice;
      host.platform = "linux";

      await setupTest(
        { host },
        { setup_experience_results: { software: [], scripts: [] } }
      );

      await waitFor(() => {
        expect(screen.getByText(REGULAR_DUP_MATCHER)).toBeInTheDocument();
      });

      expect(screen.queryByText(SETTING_UP_YOUR_DEVICE_MATCHER)).toBeNull();
    });
    it("checks for setup experience steps on Fleet Premium, and renders Setting Up Your Device even if there are no such steps if setup_only=1 is in the query", async () => {
      const host = createMockHost() as IHostDevice;
      host.platform = "linux";

      await setupTest(
        { host },
        { setup_experience_results: { software: [], scripts: [] } },
        { query: { setup_only: "1" } }
      );
      await waitFor(() => {
        expect(screen.getByText(CONFIG_COMPLETE_MATCHER)).toBeInTheDocument();
      });

      expect(screen.queryByText(REGULAR_DUP_MATCHER)).toBeNull();
    });
    it("checks for setup experience items on Fleet Premium, and renders Setting Up Your Device when all steps are complete if setup_only=1 is in the query", async () => {
      const host = createMockHost() as IHostDevice;
      host.platform = "linux";

      await setupTest(
        { host },
        {
          setup_experience_results: {
            software: [
              { name: "step 1.sh", status: "success", type: "script_run" },
            ],
            scripts: [
              { name: "step 2.sh", status: "failure", type: "script_run" },
            ],
          },
        },
        { query: { setup_only: "1" } }
      );
      await waitFor(() => {
        expect(screen.getByText(CONFIG_COMPLETE_MATCHER)).toBeInTheDocument();
      });

      expect(screen.queryByText(REGULAR_DUP_MATCHER)).toBeNull();
    });
    it.each([
      [{ setup_only: "1" }, true],
      [{ setup_only: "1", sign_in_screen: "1" }, false],
    ])(
      "shows the info button on a Windows setup page with query %o: %s",
      async (query, showsInfo) => {
        const host = createMockHost() as IHostDevice;
        host.platform = "windows";

        await setupTest(
          { host },
          {
            setup_experience_results: {
              software: [
                {
                  name: "step 1.msi",
                  status: "pending",
                  type: "software_installer",
                },
              ],
              scripts: [],
            },
          },
          { query }
        );
        await waitFor(() => {
          expect(
            screen.getByText(SETTING_UP_YOUR_DEVICE_MATCHER)
          ).toBeInTheDocument();
        });

        expect(!!screen.queryByRole("button", { name: /Info/ })).toBe(
          showsInfo
        );
      }
    );
    it("shows no links on the sign-in screen's setup page, even in a narrow window", async () => {
      const originalMatchMedia = window.matchMedia;
      window.matchMedia = jest.fn().mockImplementation((query) => ({
        matches: true,
        media: query,
        addEventListener: jest.fn(),
        removeEventListener: jest.fn(),
        addListener: jest.fn(),
        removeListener: jest.fn(),
        onchange: null,
        dispatchEvent: jest.fn(),
      })) as typeof window.matchMedia;
      try {
        const host = createMockHost() as IHostDevice;
        host.platform = "windows";

        await setupTest(
          { host },
          {
            setup_experience_results: {
              software: [
                {
                  name: "step 1.msi",
                  status: "pending",
                  type: "software_installer",
                },
              ],
              scripts: [],
            },
          },
          { query: { setup_only: "1", sign_in_screen: "1" } }
        );
        await waitFor(() => {
          expect(
            screen.getByText(SETTING_UP_YOUR_DEVICE_MATCHER)
          ).toBeInTheDocument();
        });

        expect(screen.queryAllByRole("link")).toHaveLength(0);
      } finally {
        window.matchMedia = originalMatchMedia;
      }
    });
    it("renders the regular setup experience page if some software failed and macos_require_all_software is not true", async () => {
      const host = createMockHost() as IHostDevice;
      host.platform = "darwin";

      await setupTest(
        { host },
        {
          setup_experience_results: {
            software: [
              {
                type: "software_installer",
                name: "step 1",
                status: "success",
              },
              {
                type: "software_installer",
                name: "step 2",
                status: "failure",
                error: "error message",
              },
              {
                type: "software_installer",
                name: "step 3",
                status: "pending",
              },
            ],
            scripts: [],
          },
        }
      );
      await waitFor(() => {
        expect(
          screen.getByText(SETTING_UP_YOUR_DEVICE_MATCHER)
        ).toBeInTheDocument();
      });

      expect(screen.queryByText(REGULAR_DUP_MATCHER)).toBeNull();
    });
    it("renders the regular setup experience page if some software failed and macos_require_all_software is true but the device is not on macos", async () => {
      const host = createMockHost() as IHostDevice;
      host.platform = "linux";

      await setupTest(
        {
          host,
          global_config: {
            features: {
              enable_software_inventory: true,
              enable_conditional_access: false,
              enable_conditional_access_bypass: false,
            },
            mdm: {
              enabled_and_configured: true,
              macos_require_all_software: true,
              windows_require_all_software: false,
              only_allow_apple_business_enrollment: false,
            },
          },
        },
        {
          setup_experience_results: {
            software: [
              {
                type: "software_installer",
                name: "step 1",
                status: "success",
              },
              {
                type: "software_installer",
                name: "step 2",
                status: "failure",
                error: "error message",
              },
              {
                type: "software_installer",
                name: "step 3",
                status: "pending",
              },
            ],
            scripts: [],
          },
        }
      );
      await waitFor(() => {
        expect(
          screen.getByText(SETTING_UP_YOUR_DEVICE_MATCHER)
        ).toBeInTheDocument();
      });

      expect(screen.queryByText(REGULAR_DUP_MATCHER)).toBeNull();
    });
    it("renders the setup experience failure page if some software failed and macos_require_all_software is true and the host is a mac", async () => {
      const host = createMockHost() as IHostDevice;
      host.platform = "darwin";

      await setupTest(
        {
          host,
          global_config: {
            features: {
              enable_software_inventory: true,
              enable_conditional_access: false,
              enable_conditional_access_bypass: false,
            },
            mdm: {
              enabled_and_configured: true,
              macos_require_all_software: true,
              windows_require_all_software: false,
              only_allow_apple_business_enrollment: false,
            },
          },
        },
        {
          setup_experience_results: {
            software: [
              {
                type: "software_installer",
                name: "step 1",
                status: "success",
              },
              {
                type: "software_installer",
                name: "step 2",
                status: "failure",
                error: "error message",
              },
              {
                type: "software_installer",
                name: "step 3",
                status: "pending",
              },
            ],
            scripts: [],
          },
        }
      );
      await waitFor(() => {
        expect(screen.getByText(SETUP_FAILED_MATCHER)).toBeInTheDocument();
        const detailsButton = screen.getByRole("button", { name: /details/i });
        expect(detailsButton).toBeInTheDocument();
        // CLick the details button to show the error message
        detailsButton.click();
        expect(screen.getByText(/error message/i)).toBeInTheDocument();
      });

      expect(screen.queryByText(REGULAR_DUP_MATCHER)).toBeNull();
    });
    it.each([
      {
        platform: "windows" as HostPlatform,
        mdm: { windows_require_all_software: true },
        signInScreen: true,
        title: SETUP_FAILED_MATCHER,
        shows: /Please contact your IT admin/i,
        hides: /Restart your device/i,
      },
      {
        platform: "windows" as HostPlatform,
        mdm: { windows_require_all_software: true },
        signInScreen: false,
        title: CONFIG_COMPLETE_MATCHER,
        shows: /successfully configured/i,
        hides: SETUP_FAILED_MATCHER,
      },
      {
        platform: "windows" as HostPlatform,
        mdm: { macos_require_all_software: true },
        signInScreen: true,
        title: CONFIG_COMPLETE_MATCHER,
        shows: /successfully configured/i,
        hides: SETUP_FAILED_MATCHER,
      },
      {
        platform: "darwin" as HostPlatform,
        mdm: { windows_require_all_software: true },
        signInScreen: false,
        title: CONFIG_COMPLETE_MATCHER,
        shows: /successfully configured/i,
        hides: SETUP_FAILED_MATCHER,
      },
      {
        platform: "darwin" as HostPlatform,
        mdm: { macos_require_all_software: true },
        signInScreen: true,
        title: SETUP_FAILED_MATCHER,
        shows: /Restart your device/i,
        hides: CONFIG_COMPLETE_MATCHER,
      },
      {
        platform: "ubuntu" as HostPlatform,
        mdm: { windows_require_all_software: true },
        signInScreen: false,
        title: CONFIG_COMPLETE_MATCHER,
        shows: /successfully configured/i,
        hides: SETUP_FAILED_MATCHER,
      },
    ])(
      "renders $title for a failed install on $platform with $mdm, sign-in screen $signInScreen",
      async ({ platform, mdm, signInScreen, title, shows, hides }) => {
        await setupInstall({ platform, mdm, signInScreen });

        await waitFor(() => {
          expect(screen.getByText(title)).toBeInTheDocument();
        });
        expect(screen.getByText(shows)).toBeInTheDocument();
        expect(screen.queryByText(hides)).toBeNull();
      }
    );

    it.each([
      {
        zeroTouchStatus: "failed" as const,
        signInScreen: true,
        title: SETUP_FAILED_MATCHER,
        hides: CONFIG_COMPLETE_MATCHER,
      },
      {
        zeroTouchStatus: "failed" as const,
        signInScreen: false,
        title: CONFIG_COMPLETE_MATCHER,
        hides: SETUP_FAILED_MATCHER,
      },
      {
        zeroTouchStatus: "setting_up" as const,
        signInScreen: true,
        title: SETTING_UP_YOUR_DEVICE_MATCHER,
        hides: CONFIG_COMPLETE_MATCHER,
      },
      {
        zeroTouchStatus: "setting_up" as const,
        signInScreen: false,
        title: CONFIG_COMPLETE_MATCHER,
        hides: SETTING_UP_YOUR_DEVICE_MATCHER,
      },
    ])(
      "renders $title on Windows when zero-touch is $zeroTouchStatus with every step done, sign-in screen $signInScreen",
      async ({ zeroTouchStatus, signInScreen, title, hides }) => {
        await setupInstall({
          platform: "windows",
          mdm: { windows_require_all_software: true },
          signInScreen,
          stepStatus: "success",
          zeroTouchStatus,
        });

        await waitFor(() => {
          expect(screen.getByText(title)).toBeInTheDocument();
        });
        expect(screen.queryByText(hides)).toBeNull();
      }
    );

    describe("on the Windows sign-in screen", () => {
      beforeEach(() => {
        // Fake from before the render, since the setup status poll is scheduled on first load.
        jest.useFakeTimers({ doNotFake: ["Date"] });
      });

      afterEach(() => {
        jest.useRealTimers();
      });

      it("keeps checking after the steps finish until zero-touch setup ends", async () => {
        await setupInstall({
          platform: "windows",
          mdm: { windows_require_all_software: true },
          signInScreen: true,
          stepStatus: "success",
          zeroTouchStatus: "setting_up",
        });
        await waitFor(() => {
          expect(
            screen.getByText(SETTING_UP_YOUR_DEVICE_MATCHER)
          ).toBeInTheDocument();
        });

        mockServer.use(
          deviceSetupExperienceHandler({
            setup_experience_results: {
              software: [
                { type: "software_install", name: "step 1", status: "success" },
              ],
              scripts: [],
              zero_touch_status: "failed",
            },
          })
        );
        act(() => {
          jest.advanceTimersByTime(5000);
        });

        await waitFor(() => {
          expect(screen.getByText(SETUP_FAILED_MATCHER)).toBeInTheDocument();
        });
      });
    });
  });

  describe("issues count", () => {
    it("counts only unhidden failing policies", async () => {
      const host = createMockHost() as IHostDevice;
      host.issues = {
        total_issues_count: 3,
        critical_vulnerabilities_count: 0,
        failing_policies_count: 3,
        failing_unhidden_policies_count: 1,
      };
      mockServer.use(customDeviceHandler({ host }));
      mockServer.use(defaultDeviceCertificatesHandler);
      mockServer.use(emptySetupExperienceHandler);

      const render = createCustomRenderer({ withBackendMock: true });
      render(
        <DeviceUserPage
          router={mockRouter}
          params={{ device_auth_token: "testToken" }}
          location={{
            ...mockLocation,
            pathname: PATHS.DEVICE_USER_DETAILS("testToken"),
          }}
        />
      );

      // The tooltip breakdown is covered by the toEndUserIssues unit test; hovering
      // is viewport-dependent (mobile view opens tooltips on click) and flaky here.
      const issuesTitle = await screen.findByText("Issues");
      expect(issuesTitle.nextElementSibling).toHaveTextContent(/^1$/);
    });
  });

  describe("hidden policies toggle", () => {
    it("requests hidden policies only after the toggle is switched on", async () => {
      const requestedUrls: string[] = [];
      // With software inventory off, the Software tab is not rendered but its
      // path stays in the tab list, so deep-linking to Policies selects no tab.
      const response = createDefaultDeviceResponse();
      response.global_config.features.enable_software_inventory = true;
      const devicePolicy = (id: number, name: string) =>
        (({
          id,
          name,
          description: "",
          resolution: "",
          platform: "darwin",
          critical: false,
          conditional_access_enabled: false,
          response: "fail",
        } as unknown) as IHostPolicy);
      const visible = [devicePolicy(1, "Visible policy")];
      const withHidden = [
        ...visible,
        devicePolicy(2, "Hidden policy A"),
        devicePolicy(3, "Hidden policy B"),
      ];
      let releaseHiddenResponse!: () => void;
      const hiddenResponseGate = new Promise<void>((resolve) => {
        releaseHiddenResponse = resolve;
      });
      mockServer.use(
        http.get(baseUrl("/device/:token"), async ({ request }) => {
          requestedUrls.push(request.url);
          const includeHidden = request.url.includes(
            "include_hidden_policies=true"
          );
          if (includeHidden) {
            await hiddenResponseGate;
          }
          return HttpResponse.json({
            ...response,
            host: {
              ...response.host,
              issues: { ...response.host.issues, hidden_policies_count: 2 },
              policies: includeHidden ? withHidden : visible,
            },
          });
        })
      );
      mockServer.use(defaultDeviceCertificatesHandler);
      mockServer.use(emptySetupExperienceHandler);

      // Tabs are route-driven, so land directly on the Policies tab.
      const render = createCustomRenderer({ withBackendMock: true });
      const { user } = render(
        <DeviceUserPage
          router={mockRouter}
          params={{ device_auth_token: "testToken" }}
          location={{
            ...mockLocation,
            pathname: PATHS.DEVICE_USER_DETAILS_POLICIES("testToken"),
          }}
        />
      );
      await screen.findByText(/Details/);
      expect(
        requestedUrls.some((url) => url.includes("include_hidden_policies"))
      ).toBe(false);
      // The tab count follows the list that is shown.
      const policiesTab = screen.getByRole("tab", { name: /policies/i });
      expect(policiesTab).toHaveTextContent(/Policies\s*1$/);

      await user.click(
        await screen.findByRole("switch", { name: "Show hidden policies" })
      );

      await waitFor(() => {
        expect(
          requestedUrls.some((url) =>
            url.includes("include_hidden_policies=true")
          )
        ).toBe(true);
      });
      expect(screen.getAllByText("Visible policy").length).toBeGreaterThan(0);
      expect(policiesTab).toHaveTextContent(/Policies\s*1$/);

      releaseHiddenResponse();
      await waitFor(() => {
        expect(policiesTab).toHaveTextContent(/Policies\s*3$/);
      });
      expect(screen.getAllByText("Hidden policy A").length).toBeGreaterThan(0);
    });

    it("does not render the toggle when the device has no hidden policies", async () => {
      const response = createDefaultDeviceResponse();
      response.global_config.features.enable_software_inventory = true;
      const policy = ({
        id: 1,
        name: "Visible policy",
        description: "",
        resolution: "",
        platform: "darwin",
        critical: false,
        conditional_access_enabled: false,
        response: "pass",
      } as unknown) as IHostPolicy;
      mockServer.use(
        http.get(baseUrl("/device/:token"), () =>
          HttpResponse.json({
            ...response,
            host: {
              ...response.host,
              issues: { ...response.host.issues, hidden_policies_count: 0 },
              policies: [policy],
            },
          })
        )
      );
      mockServer.use(defaultDeviceCertificatesHandler);
      mockServer.use(emptySetupExperienceHandler);

      const render = createCustomRenderer({ withBackendMock: true });
      render(
        <DeviceUserPage
          router={mockRouter}
          params={{ device_auth_token: "testToken" }}
          location={{
            ...mockLocation,
            pathname: PATHS.DEVICE_USER_DETAILS_POLICIES("testToken"),
          }}
        />
      );

      expect(
        (await screen.findAllByText("Visible policy")).length
      ).toBeGreaterThan(0);
      expect(
        screen.queryByRole("switch", { name: "Show hidden policies" })
      ).not.toBeInTheDocument();
    });
  });

  describe("MDM enrollment", () => {
    const setupTest = async (overrides: Partial<IDUPDetails>) => {
      mockServer.use(customDeviceHandler(overrides));
      mockServer.use(defaultDeviceCertificatesHandler);
      mockServer.use(emptySetupExperienceHandler);

      const render = createCustomRenderer({
        withBackendMock: true,
      });

      const { user } = await render(
        <DeviceUserPage
          router={mockRouter}
          params={{ device_auth_token: "testToken" }}
          location={mockLocation}
        />
      );

      // waiting for the device data to render
      await screen.findByText(/Details/);

      return user;
    };

    it("shows a banner when MDM is configured and the device is unenrolled", async () => {
      const host = createMockHost() as IHostDevice;
      host.mdm.enrollment_status = "Off";
      host.platform = "darwin";
      host.dep_assigned_to_fleet = false;

      const user = await setupTest({
        host,
        global_config: {
          mdm: {
            enabled_and_configured: true,
            macos_require_all_software: false,
            windows_require_all_software: false,
            only_allow_apple_business_enrollment: false,
          },
          features: {
            enable_software_inventory: true,
            enable_conditional_access: false,
            enable_conditional_access_bypass: false,
          },
        },
      });

      await user.click(screen.getByRole("button", { name: "Turn on MDM" }));
    });

    it("shows a banner when MDM is configured and the device doesn't have MDM info", async () => {
      const host = createMockHost() as IHostDevice;
      host.mdm.enrollment_status = null;
      host.platform = "darwin";
      host.dep_assigned_to_fleet = false;

      const user = await setupTest({
        host,
        global_config: {
          mdm: {
            enabled_and_configured: true,
            macos_require_all_software: false,
            windows_require_all_software: false,
            only_allow_apple_business_enrollment: false,
          },
          features: {
            enable_software_inventory: true,
            enable_conditional_access: false,
            enable_conditional_access_bypass: false,
          },
        },
      });

      await user.click(screen.getByRole("button", { name: "Turn on MDM" }));
    });

    it("doesn't  show a banner when MDM is not configured", async () => {
      const host = createMockHost() as IHostDevice;
      host.mdm.enrollment_status = null;
      host.platform = "darwin";
      host.dep_assigned_to_fleet = false;

      await setupTest({
        host,
        global_config: {
          mdm: {
            enabled_and_configured: false,
            macos_require_all_software: false,
            windows_require_all_software: false,
            only_allow_apple_business_enrollment: false,
          },
          features: {
            enable_software_inventory: true,
            enable_conditional_access: false,
            enable_conditional_access_bypass: false,
          },
        },
      });

      const btn = screen.queryByRole("button", { name: "Turn on MDM" });
      expect(btn).toBeNull();
    });

    it("doesn't  show a banner when the host already has MDM enabled", async () => {
      const host = createMockHost() as IHostDevice;
      host.mdm.enrollment_status = "On (manual)";
      host.platform = "darwin";
      host.dep_assigned_to_fleet = false;

      await setupTest({
        host,
        global_config: {
          mdm: {
            enabled_and_configured: true,
            macos_require_all_software: false,
            windows_require_all_software: false,
            only_allow_apple_business_enrollment: false,
          },
          features: {
            enable_software_inventory: true,
            enable_conditional_access: false,
            enable_conditional_access_bypass: false,
          },
        },
      });

      const btn = screen.queryByRole("button", { name: "Turn on MDM" });
      expect(btn).toBeNull();
    });
  });

  describe("Conditional access feature flags", () => {
    // Test PolicyDetailsModal directly to verify the onResolveLater behavior
    // which is controlled by enable_conditional_access and enable_conditional_access_bypass flags
    const createFailingConditionalAccessPolicy = (): IHostPolicy => ({
      id: 1,
      name: "Test Policy",
      query: "SELECT 1",
      description: "Test description",
      author_id: 1,
      author_name: "Test Author",
      author_email: "test@example.com",
      resolution: "Fix the issue",
      platform: "darwin",
      fleet_id: null,
      created_at: "2022-01-01T12:00:00Z",
      updated_at: "2022-01-02T12:00:00Z",
      critical: false,
      calendar_events_enabled: false,
      conditional_access_enabled: true,
      type: "dynamic",
      response: "fail",
    });

    it("shows 'Resolve later' button when onResolveLater is provided and policy is failing conditional access", () => {
      createCustomRenderer({})(
        <PolicyDetailsModal
          onCancel={jest.fn()}
          policy={createFailingConditionalAccessPolicy()}
          onResolveLater={jest.fn()}
        />
      );

      expect(
        screen.getByRole("button", { name: "Resolve later" })
      ).toBeInTheDocument();
    });

    it("does not show 'Resolve later' button when onResolveLater is not provided", () => {
      createCustomRenderer({})(
        <PolicyDetailsModal
          onCancel={jest.fn()}
          policy={createFailingConditionalAccessPolicy()}
        />
      );

      expect(
        screen.queryByRole("button", { name: "Resolve later" })
      ).not.toBeInTheDocument();
    });

    it("does not show 'Resolve later' button when policy is passing", () => {
      const passingPolicy = {
        ...createFailingConditionalAccessPolicy(),
        response: "pass" as const,
      };

      createCustomRenderer({})(
        <PolicyDetailsModal
          onCancel={jest.fn()}
          policy={passingPolicy}
          onResolveLater={jest.fn()}
        />
      );

      expect(
        screen.queryByRole("button", { name: "Resolve later" })
      ).not.toBeInTheDocument();
    });

    it("does not show 'Resolve later' button when policy does not have conditional_access_enabled", () => {
      const nonConditionalPolicy = {
        ...createFailingConditionalAccessPolicy(),
        conditional_access_enabled: false,
      };

      createCustomRenderer({})(
        <PolicyDetailsModal
          onCancel={jest.fn()}
          policy={nonConditionalPolicy}
          onResolveLater={jest.fn()}
        />
      );

      expect(
        screen.queryByRole("button", { name: "Resolve later" })
      ).not.toBeInTheDocument();
    });
  });

  describe("Vitals device identity", () => {
    beforeEach(() => {
      mockServer.use(defaultDeviceCertificatesHandler);
      mockServer.use(emptySetupExperienceHandler);
    });

    const renderMac = (mdm: Partial<IHostDevice["mdm"]>) => {
      const defaultHost = createMockHost();
      const host = createMockHost({
        platform: "darwin",
        mdm: { ...defaultHost.mdm, ...mdm },
      }) as IHostDevice;
      mockServer.use(customDeviceHandler({ host }));
      createCustomRenderer({ withBackendMock: true })(
        <DeviceUserPage
          router={mockRouter}
          params={{ device_auth_token: "testToken" }}
          location={{
            ...mockLocation,
            pathname: PATHS.DEVICE_USER_DETAILS("testToken"),
          }}
        />
      );
    };

    it("shows Enrollment ID, not UUID or Serial number, for a personal Mac", async () => {
      renderMac({
        enrollment_status: "On (personal)",
        is_personal_enrollment: true,
      });
      expect(await screen.findByText("Enrollment ID")).toBeInTheDocument();
      expect(screen.queryByText("UUID")).not.toBeInTheDocument();
      expect(screen.queryByText("Serial number")).not.toBeInTheDocument();
    });

    it("shows UUID and Serial number for a company-owned Mac", async () => {
      renderMac({
        enrollment_status: "On (automatic)",
        is_personal_enrollment: false,
      });
      expect(await screen.findByText("UUID")).toBeInTheDocument();
      expect(screen.getByText("Serial number")).toBeInTheDocument();
      expect(screen.queryByText("Enrollment ID")).not.toBeInTheDocument();
    });
  });

  describe("Vitals refetch toasts", () => {
    const OFFLINE_MESSAGE =
      "This host is offline. Please try refetching host vitals later.";
    const TIMEOUT_MESSAGE =
      "Refetch sent but vitals are taking longer than expected to load. You’ll see an update when the host responds.";
    const REPORTED = "2025-12-31T00:00:00Z";
    const NEVER_REPORTED = "2000-01-01T00:00:00Z";
    const REAL_NOW = new Date("2026-01-01T00:00:00Z").getTime();
    let mockNow = REAL_NOW;
    let dateNowSpy: jest.SpyInstance;
    let refetchSpy: jest.SpyInstance;

    beforeEach(() => {
      // Fake from before the render, since the refetch poll is scheduled on
      // first load. Date stays real: these tests move the clock through the spy.
      jest.useFakeTimers({ doNotFake: ["Date"] });
      mockNow = REAL_NOW;
      dateNowSpy = jest.spyOn(Date, "now").mockImplementation(() => mockNow);
      refetchSpy = jest.spyOn(deviceUserAPI, "refetch").mockResolvedValue({});
      mockServer.use(defaultDeviceCertificatesHandler);
      mockServer.use(emptySetupExperienceHandler);
    });

    afterEach(() => {
      jest.useRealTimers();
      dateNowSpy.mockRestore();
      refetchSpy.mockRestore();
    });

    const mockHost = (overrides: Partial<IHostDevice>) =>
      createMockHost({ platform: "windows", ...overrides }) as IHostDevice;

    const renderWithHost = (host: IHostDevice) => {
      mockServer.use(customDeviceHandler({ host }));
      return createCustomRenderer({ withBackendMock: true })(
        <DeviceUserPage
          router={mockRouter}
          params={{ device_auth_token: "testToken" }}
          location={mockLocation}
        />
      );
    };

    it.each([
      {
        name: "doesn't report a host that has reported vitals as offline",
        detailUpdatedAt: REPORTED,
        expectedErrors: [],
      },
      {
        name: "doesn't report a host that has never reported vitals as offline",
        detailUpdatedAt: NEVER_REPORTED,
        expectedErrors: [],
      },
    ])("$name", async ({ detailUpdatedAt, expectedErrors }) => {
      renderWithHost(
        mockHost({
          refetch_requested: true,
          status: "offline",
          detail_updated_at: detailUpdatedAt,
        })
      );
      await screen.findByText(/Details/);
      expect((notify.error as jest.Mock).mock.calls).toEqual(expectedErrors);
    });

    it.each([
      {
        name: "shows no timeout message for a host that has reported vitals",
        detailUpdatedAt: REPORTED,
        expectedErrors: [],
      },
      {
        name:
          "shows no timeout message for a host that has never reported vitals",
        detailUpdatedAt: NEVER_REPORTED,
        expectedErrors: [],
      },
    ])("$name", async ({ detailUpdatedAt, expectedErrors }) => {
      renderWithHost(
        mockHost({
          refetch_requested: true,
          status: "online",
          detail_updated_at: detailUpdatedAt,
        })
      );
      // The first load starts the refetch timer and schedules the next poll.
      await screen.findByText(/refetching\.\.\./i);
      // Jump past the 3-minute give-up window before that poll re-evaluates elapsed time.
      mockNow += 200000;
      await waitFor(
        () =>
          expect(
            screen.queryByText(/refetching\.\.\./i)
          ).not.toBeInTheDocument(),
        { timeout: 4000 }
      );
      expect((notify.error as jest.Mock).mock.calls).toEqual(expectedErrors);
    });

    it.each([
      { status: "offline" as const, elapsed: 0, message: OFFLINE_MESSAGE },
      { status: "online" as const, elapsed: 200000, message: TIMEOUT_MESSAGE },
    ])(
      "shows '$message' for a refetch the user asked for",
      async ({ status, elapsed, message }) => {
        renderWithHost(
          mockHost({ status: "online", detail_updated_at: NEVER_REPORTED })
        );
        const user = userEvent.setup({
          advanceTimers: jest.advanceTimersByTime,
        });

        await user.click(
          await screen.findByRole("button", { name: /refetch/i })
        );
        await waitFor(() => expect(refetchSpy).toHaveBeenCalled());
        mockServer.use(
          customDeviceHandler({
            host: mockHost({
              refetch_requested: true,
              status,
              detail_updated_at: NEVER_REPORTED,
            }),
          })
        );
        // The refetch start is stamped once the refetch call resolves, so move the clock only after that.
        await refetchSpy.mock.results[0].value;
        mockNow += elapsed;

        await waitFor(
          () => expect(notify.error).toHaveBeenCalledWith(message),
          { timeout: 5000 }
        );
      }
    );
  });
});

describe("Device User Page - Fleet Desktop SSO", () => {
  let initiateDeviceSSO: jest.SpyInstance;

  const pendingInitiation = () => new Promise<{ url: string }>(() => undefined);

  const renderPage = (
    query: Record<string, string> = {},
    token = "testToken"
  ) => {
    const render = createCustomRenderer({ withBackendMock: true });
    return render(
      <DeviceUserPage
        router={mockRouter}
        params={{ device_auth_token: token }}
        location={{
          ...mockLocation,
          query: { ...mockLocation.query, ...query },
        }}
      />
    );
  };

  const expectRedirectingToIdP = async () =>
    expect(
      await screen.findByText(/Redirecting to your organization/)
    ).toBeInTheDocument();

  const expectManualRetry = async () =>
    expect(
      await screen.findByRole("button", { name: "Sign in again" })
    ).toBeInTheDocument();

  beforeEach(() => {
    window.sessionStorage.clear();
    mockServer.use(defaultDeviceCertificatesHandler);
    mockServer.use(emptySetupExperienceHandler);
    initiateDeviceSSO = jest
      .spyOn(deviceUserAPI, "initiateDeviceSSO")
      .mockImplementation(pendingInitiation);
  });

  afterEach(() => {
    jest.restoreAllMocks();
  });

  it("initiates SSO when a device call reports sso_required", async () => {
    mockServer.use(ssoRequiredDeviceHandler);

    renderPage();

    await expectRedirectingToIdP();
    expect(initiateDeviceSSO).toHaveBeenCalledWith("testToken");
  });

  it("initiates when a query other than the details call is the one refused", async () => {
    mockServer.use(defaultDeviceHandler);
    mockServer.use(ssoRequiredDeviceCertificatesHandler);

    renderPage();

    await expectRedirectingToIdP();
    expect(initiateDeviceSSO).toHaveBeenCalledWith("testToken");
  });

  it("renders the invalid URL error, and starts no SSO flow, for a 401 with no marker", async () => {
    mockServer.use(unauthorizedDeviceHandler);

    renderPage();

    expect(
      await screen.findByText("This URL is invalid or expired.")
    ).toBeInTheDocument();
    expect(initiateDeviceSSO).not.toHaveBeenCalled();
  });

  it("does not initiate a second time after a round-trip that left no session", async () => {
    mockServer.use(ssoRequiredDeviceHandler);
    window.sessionStorage.setItem("fleet-device-sso-attempt:testToken", "1");

    renderPage();

    await expectManualRetry();
    expect(initiateDeviceSSO).not.toHaveBeenCalled();
  });

  it("does not auto-initiate when the attempt cannot be remembered", async () => {
    mockServer.use(ssoRequiredDeviceHandler);
    jest.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("blocked");
    });
    jest.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("blocked");
    });

    const { user } = renderPage();

    const retry = await screen.findByRole("button", { name: "Sign in again" });
    expect(initiateDeviceSSO).not.toHaveBeenCalled();

    await user.click(retry);

    await expectRedirectingToIdP();
    expect(initiateDeviceSSO).toHaveBeenCalledWith("testToken");
  });

  it("does not auto-initiate when the callback reported a failure", async () => {
    mockServer.use(ssoRequiredDeviceHandler);

    renderPage({ sso_error: "server_error" });

    await expectManualRetry();
    expect(initiateDeviceSSO).not.toHaveBeenCalled();
  });

  it("does not auto-initiate during Setup Experience", async () => {
    mockServer.use(ssoRequiredDeviceHandler);

    renderPage({ setup_only: "1" });

    await expectManualRetry();
    expect(initiateDeviceSSO).not.toHaveBeenCalled();
  });

  it("renders a retryable error when the initiate call fails", async () => {
    mockServer.use(ssoRequiredDeviceHandler);
    initiateDeviceSSO.mockRejectedValueOnce(new Error("nope"));

    const { user } = renderPage();

    const retry = await screen.findByRole("button", { name: "Sign in again" });
    expect(initiateDeviceSSO).toHaveBeenCalledTimes(1);

    await user.click(retry);

    await expectRedirectingToIdP();
    expect(initiateDeviceSSO).toHaveBeenCalledTimes(2);
  });

  describe("in the Fleet Desktop macOS app", () => {
    const idpURL = "https://idp.example.com/sso?SAMLRequest=abc";
    let postMessage: jest.Mock;
    let exchangeDeviceSSOCode: jest.SpyInstance;

    /** Answers `waitForWindow` at once and `signIn` with `signInResult`. */
    const answerSignIn = (signInResult: () => Promise<unknown>) =>
      postMessage.mockImplementation(({ action }: { action: string }) =>
        action === "signIn" ? signInResult() : Promise.resolve({})
      );

    beforeEach(() => {
      postMessage = jest.fn();
      (window as { webkit?: unknown }).webkit = {
        messageHandlers: { fleetDesktopSSO: { postMessage } },
      };
      mockServer.use(ssoRequiredDeviceHandler);
      initiateDeviceSSO.mockResolvedValue({ url: idpURL });
      exchangeDeviceSSOCode = jest
        .spyOn(deviceUserAPI, "exchangeDeviceSSOCode")
        .mockResolvedValue(undefined);
      (reloadPage as jest.Mock).mockClear();
    });

    afterEach(() => {
      delete (window as { webkit?: unknown }).webkit;
    });

    it("hands the IdP sign-in to the app and exchanges the code it returns", async () => {
      answerSignIn(() => Promise.resolve({ code: "one-time-code" }));

      renderPage();

      await waitFor(() => expect(reloadPage).toHaveBeenCalledTimes(1));
      expect(initiateDeviceSSO).toHaveBeenCalledWith("testToken", true);
      expect(postMessage).toHaveBeenCalledWith({
        action: "signIn",
        url: idpURL,
      });
      expect(exchangeDeviceSSOCode).toHaveBeenCalledWith(
        "testToken",
        "one-time-code"
      );
    });

    it("renders a retryable error when the app reports a failed sign-in", async () => {
      answerSignIn(() => Promise.resolve({ error: "session_expired" }));

      renderPage();

      await expectManualRetry();
      expect(exchangeDeviceSSOCode).not.toHaveBeenCalled();
      expect(reloadPage).not.toHaveBeenCalled();
    });

    it("renders a retryable error when the end user closes the sign-in window", async () => {
      answerSignIn(() => Promise.reject(new Error("cancelled")));

      const { user } = renderPage();

      const retry = await screen.findByRole("button", {
        name: "Sign in again",
      });
      expect(reloadPage).not.toHaveBeenCalled();

      answerSignIn(() => Promise.resolve({ code: "one-time-code" }));
      await user.click(retry);

      await waitFor(() => expect(reloadPage).toHaveBeenCalledTimes(1));
    });

    it("starts no sign-in until the app's window is open", async () => {
      let openWindow: (value: unknown) => void = () => undefined;
      postMessage.mockImplementation(({ action }: { action: string }) =>
        action === "signIn"
          ? Promise.resolve({ code: "one-time-code" })
          : new Promise((resolve) => {
              openWindow = resolve;
            })
      );

      renderPage();

      await waitFor(() =>
        expect(postMessage).toHaveBeenCalledWith({ action: "waitForWindow" })
      );
      await expectRedirectingToIdP();
      expect(initiateDeviceSSO).not.toHaveBeenCalled();
      // The app can reload the page during the wait; the reloaded page must
      // still get its automatic attempt.
      expect(
        window.sessionStorage.getItem("fleet-device-sso-attempt:testToken")
      ).toBeNull();

      openWindow({});

      await waitFor(() => expect(reloadPage).toHaveBeenCalledTimes(1));
      expect(initiateDeviceSSO).toHaveBeenCalledTimes(1);
      // Coming back from the reload still signed out must not start over.
      expect(
        window.sessionStorage.getItem("fleet-device-sso-attempt:testToken")
      ).not.toBeNull();
    });

    it("renders a retryable error when the app answers with something other than a code", async () => {
      answerSignIn(() => Promise.resolve(undefined));

      renderPage();

      await expectManualRetry();
      expect(exchangeDeviceSSOCode).not.toHaveBeenCalled();
    });

    it("renders a retryable error when the code is refused", async () => {
      answerSignIn(() => Promise.resolve({ code: "one-time-code" }));
      exchangeDeviceSSOCode.mockRejectedValue(new Error("400"));

      renderPage();

      await expectManualRetry();
      expect(reloadPage).not.toHaveBeenCalled();
    });
  });
});

describe("Device User Page - MDM check-in ping", () => {
  let apnsPingSpy: jest.SpyInstance;
  let refetchSpy: jest.SpyInstance;

  beforeEach(() => {
    apnsPingSpy = jest.spyOn(deviceUserAPI, "apnsPing").mockResolvedValue({});
    refetchSpy = jest.spyOn(deviceUserAPI, "refetch").mockResolvedValue({});
    mockServer.use(defaultDeviceCertificatesHandler);
    mockServer.use(emptySetupExperienceHandler);
  });

  afterEach(() => {
    apnsPingSpy.mockRestore();
    refetchSpy.mockRestore();
  });

  const renderDevicePage = (
    platform: HostPlatform,
    enrollmentStatus: IHostDevice["mdm"]["enrollment_status"]
  ) => {
    const host = createMockHost({
      platform,
      status: "online",
    }) as IHostDevice;
    host.mdm.enrollment_status = enrollmentStatus;
    host.mdm.connected_to_fleet = true;

    mockServer.use(customDeviceHandler({ host }));

    const render = createCustomRenderer({ withBackendMock: true });

    return render(
      <DeviceUserPage
        router={mockRouter}
        params={{ device_auth_token: "testToken" }}
        location={mockLocation}
      />
    );
  };

  it("pings APNS alongside the refetch for an MDM-enrolled Apple host", async () => {
    const { user } = renderDevicePage("darwin", "On (manual)");

    await user.click(await screen.findByRole("button", { name: /refetch/i }));

    await waitFor(() => {
      expect(apnsPingSpy).toHaveBeenCalledWith("testToken");
    });
    expect(refetchSpy).toHaveBeenCalledWith("testToken");
  });

  it("does not ping APNS when refetching a non-Apple host", async () => {
    const { user } = renderDevicePage("ubuntu", "On (manual)");

    await user.click(await screen.findByRole("button", { name: /refetch/i }));

    // The ping is fired before the refetch, so a completed refetch means the
    // ping decision has already been made.
    await waitFor(() => {
      expect(refetchSpy).toHaveBeenCalledWith("testToken");
    });
    expect(apnsPingSpy).not.toHaveBeenCalled();
  });

  it("does not ping APNS when the host's MDM enrollment is off", async () => {
    const { user } = renderDevicePage("darwin", "Off");

    await user.click(await screen.findByRole("button", { name: /refetch/i }));

    await waitFor(() => {
      expect(refetchSpy).toHaveBeenCalledWith("testToken");
    });
    expect(apnsPingSpy).not.toHaveBeenCalled();
  });

  it("does not ping APNS when the host's MDM enrollment is still pending", async () => {
    const { user } = renderDevicePage("darwin", "Pending");

    await user.click(await screen.findByRole("button", { name: /refetch/i }));

    await waitFor(() => {
      expect(refetchSpy).toHaveBeenCalledWith("testToken");
    });
    expect(apnsPingSpy).not.toHaveBeenCalled();
  });

  it("surfaces an error but still refetches when the APNS ping fails", async () => {
    apnsPingSpy.mockRejectedValue(new Error("ping failed"));

    const { user } = renderDevicePage("darwin", "On (manual)");

    await user.click(await screen.findByRole("button", { name: /refetch/i }));

    await waitFor(() => {
      expect(notify.error).toHaveBeenCalledWith(
        "Failed to send APNS ping",
        expect.anything()
      );
    });
    expect(refetchSpy).toHaveBeenCalledWith("testToken");
  });
});

describe("Device User Page - Linux disk encryption key escrow", () => {
  let triggerEscrowSpy: jest.SpyInstance;

  beforeEach(() => {
    triggerEscrowSpy = jest.spyOn(
      diskEncryptionAPI,
      "triggerLinuxDiskEncryptionKeyEscrow"
    );
    mockServer.use(defaultDeviceCertificatesHandler);
    mockServer.use(emptySetupExperienceHandler);

    // encrypted Ubuntu host with no escrowed key, which is what shows the Create key banner
    const host = createMockHost({
      platform: "ubuntu",
      status: "online",
    }) as IHostDevice;
    host.disk_encryption_enabled = true;
    host.mdm.encryption_key_available = false;
    host.mdm.os_settings = {
      ...host.mdm.os_settings,
      certificates: host.mdm.os_settings?.certificates ?? [],
      disk_encryption: { status: "action_required", detail: "" },
    };
    mockServer.use(customDeviceHandler({ host }));
  });

  afterEach(() => {
    triggerEscrowSpy.mockRestore();
    (notify.error as jest.Mock).mockClear();
  });

  const renderDevicePage = () => {
    const render = createCustomRenderer({ withBackendMock: true });
    return render(
      <DeviceUserPage
        router={mockRouter}
        params={{ device_auth_token: "testToken" }}
        location={mockLocation}
      />
    );
  };

  it("tells the end user to expect a pop-up when the request is queued", async () => {
    triggerEscrowSpy.mockResolvedValue(undefined);
    const { user } = renderDevicePage();

    await user.click(
      await screen.findByRole("button", { name: /create key/i })
    );

    expect(await screen.findByText(/Wait 30 seconds/i)).toBeInTheDocument();
    expect(screen.queryByText(/already asking/i)).toBeNull();
    expect(notify.error).not.toHaveBeenCalled();
  });

  it("points the end user at the open pop-up when the escrow is already in flight", async () => {
    triggerEscrowSpy.mockRejectedValue({ status: 409 });
    const { user } = renderDevicePage();

    await user.click(
      await screen.findByRole("button", { name: /create key/i })
    );

    expect(await screen.findByText(/already asking/i)).toBeInTheDocument();
    expect(screen.queryByText(/Wait 30 seconds/i)).toBeNull();
    expect(notify.error).not.toHaveBeenCalled();
  });

  it("shows an error and closes the modal on any other failure", async () => {
    triggerEscrowSpy.mockRejectedValue({ status: 500 });
    const { user } = renderDevicePage();

    await user.click(
      await screen.findByRole("button", { name: /create key/i })
    );

    await waitFor(() => {
      expect(notify.error).toHaveBeenCalledWith(
        "Failed to trigger key creation.",
        expect.anything()
      );
    });
    expect(screen.queryByText(/Wait 30 seconds/i)).toBeNull();
    expect(screen.queryByText(/already asking/i)).toBeNull();
  });
});

describe("BitLocker PIN deep link", () => {
  const INSTRUCTIONS = /Type .Manage BitLocker. and launch/;

  /** What the device endpoint reports for a Windows host still waiting on a PIN. */
  const needsPIN = (
    fleetdCanSetPIN: boolean
  ): IDeviceDiskEncryptionSetting => ({
    status: "action_required",
    detail: "",
    action_required: "create_pin",
    fleetd_can_set_pin: fleetdCanSetPIN,
  });

  const windowsHost = (diskEncryption: IDeviceDiskEncryptionSetting) => {
    const host = createMockHost() as IHostDevice;
    host.platform = "windows";
    host.mdm.os_settings = {
      certificates: [],
      disk_encryption: diskEncryption,
    };
    return host;
  };

  const renderWithCreatePINLink = async (host: IHostDevice) => {
    mockServer.use(customDeviceHandler({ host }));
    mockServer.use(defaultDeviceCertificatesHandler);
    mockServer.use(emptySetupExperienceHandler);

    const router = createMockRouter();
    const render = createCustomRenderer({ withBackendMock: true });
    render(
      <DeviceUserPage
        router={router}
        params={{ device_auth_token: "testToken" }}
        location={{
          ...mockLocation,
          pathname: "/device/testToken",
          query: { ...mockLocation.query, create_pin: "1" },
        }}
      />
    );

    await screen.findByText(/Details/);
    return router;
  };

  /** The parameter is always consumed, so a reload never reopens the modal. */
  const expectParamDropped = (router: ReturnType<typeof createMockRouter>) =>
    waitFor(() => {
      expect(router.replace).toHaveBeenCalledWith("/device/testToken");
    });

  it("opens the Create PIN form and drops only its own parameter", async () => {
    const router = await renderWithCreatePINLink(windowsHost(needsPIN(true)));

    expect(await screen.findByLabelText("BitLocker PIN")).toBeVisible();
    await expectParamDropped(router);
  });

  it("opens the instructions when the host's fleetd cannot be handed a PIN", async () => {
    await renderWithCreatePINLink(windowsHost(needsPIN(false)));

    expect(await screen.findByText(INSTRUCTIONS)).toBeVisible();
    expect(screen.queryByLabelText("BitLocker PIN")).toBeNull();
  });

  it("ignores the parameter when the host does not need a PIN", async () => {
    const router = await renderWithCreatePINLink(
      windowsHost({ status: "verified", detail: "" })
    );

    expect(screen.queryByLabelText("BitLocker PIN")).toBeNull();
    expect(screen.queryByText(INSTRUCTIONS)).toBeNull();
    await expectParamDropped(router);
  });
});

describe("Mobile UI gating", () => {
  const originalMatchMedia = window.matchMedia;

  afterEach(() => {
    window.matchMedia = originalMatchMedia;
  });

  it("does not render the mobile UI on a non-iOS host when the viewport is narrow", async () => {
    // Simulate a shrunk desktop browser: matchMedia reports the mobile breakpoint matches.
    window.matchMedia = jest.fn().mockImplementation((query) => ({
      matches: true,
      media: query,
      addEventListener: jest.fn(),
      removeEventListener: jest.fn(),
      addListener: jest.fn(),
      removeListener: jest.fn(),
      onchange: null,
      dispatchEvent: jest.fn(),
    })) as typeof window.matchMedia;

    const host = createMockHost() as IHostDevice;
    host.platform = "darwin";
    mockServer.use(customDeviceHandler({ host }));
    mockServer.use(defaultDeviceCertificatesHandler);
    mockServer.use(emptySetupExperienceHandler);

    const render = createCustomRenderer({ withBackendMock: true });
    const { container } = render(
      <DeviceUserPage
        router={mockRouter}
        params={{ device_auth_token: "testToken" }}
        location={mockLocation}
      />
    );

    await screen.findByText(/Details/);
    expect(container.querySelector(".device-user-mobile")).toBeNull();
  });

  it("renders the unsupported-screen overlay on a narrow desktop viewport over a device path", async () => {
    window.matchMedia = jest.fn().mockImplementation((query) => ({
      matches: true,
      media: query,
      addEventListener: jest.fn(),
      removeEventListener: jest.fn(),
      addListener: jest.fn(),
      removeListener: jest.fn(),
      onchange: null,
      dispatchEvent: jest.fn(),
    })) as typeof window.matchMedia;

    const host = createMockHost() as IHostDevice;
    host.platform = "darwin";
    mockServer.use(customDeviceHandler({ host }));
    mockServer.use(defaultDeviceCertificatesHandler);
    mockServer.use(emptySetupExperienceHandler);

    const render = createCustomRenderer({ withBackendMock: true });
    render(
      <DeviceUserPage
        router={mockRouter}
        params={{ device_auth_token: "testToken" }}
        location={{
          ...mockLocation,
          pathname: PATHS.DEVICE_USER_DETAILS_SELF_SERVICE("testToken"),
        }}
      />
    );

    expect(
      await screen.findByText(/This screen size is not supported yet/i)
    ).toBeInTheDocument();
  });

  it("renders the mobile UI when ?mobile=1 is present (dev override)", async () => {
    const host = createMockHost() as IHostDevice;
    host.platform = "darwin";
    mockServer.use(customDeviceHandler({ host }));
    mockServer.use(defaultDeviceCertificatesHandler);
    mockServer.use(emptySetupExperienceHandler);

    const render = createCustomRenderer({ withBackendMock: true });
    const { container } = render(
      <DeviceUserPage
        router={mockRouter}
        params={{ device_auth_token: "testToken" }}
        location={{
          ...mockLocation,
          pathname: PATHS.DEVICE_USER_DETAILS_SELF_SERVICE("testToken"),
          query: { ...mockLocation.query, mobile: "1" },
        }}
      />
    );

    await waitFor(() => {
      expect(container.querySelector(".device-user-mobile")).not.toBeNull();
    });
  });

  it("keeps the mobile UI when a SelfService navigation drops ?mobile=1 from the URL", async () => {
    const host = createMockHost() as IHostDevice;
    host.platform = "darwin";
    mockServer.use(customDeviceHandler({ host }));
    mockServer.use(defaultDeviceCertificatesHandler);
    mockServer.use(emptySetupExperienceHandler);

    const render = createCustomRenderer({ withBackendMock: true });
    const { container, rerender } = render(
      <DeviceUserPage
        router={mockRouter}
        params={{ device_auth_token: "testToken" }}
        location={{
          ...mockLocation,
          pathname: PATHS.DEVICE_USER_DETAILS_SELF_SERVICE("testToken"),
          query: { ...mockLocation.query, mobile: "1" },
        }}
      />
    );

    await waitFor(() => {
      expect(container.querySelector(".device-user-mobile")).not.toBeNull();
    });

    rerender(
      <DeviceUserPage
        router={mockRouter}
        params={{ device_auth_token: "testToken" }}
        location={{
          ...mockLocation,
          pathname: PATHS.DEVICE_USER_DETAILS_SELF_SERVICE("testToken"),
          query: { ...mockLocation.query, query: "chrome" },
        }}
      />
    );

    expect(container.querySelector(".device-user-mobile")).not.toBeNull();
  });
});

describe("Device User Page - Google conditional access sign-in", () => {
  const SIGN_IN_URL =
    "https://fleetdm.com/api/v1/google-conditional-access/sign-in?token=abc";
  const SIGN_IN_STATUS = { sign_in_url: SIGN_IN_URL };

  const renderPage = (platform: HostPlatform, isSignInRequired = true) => {
    const host = createMockHost() as IHostDevice;
    host.platform = platform;
    mockServer.use(
      customDeviceHandler({
        host,
        self_service: true,
        google_conditional_access_sign_in_required: isSignInRequired,
      })
    );
    mockServer.use(defaultDeviceCertificatesHandler);
    mockServer.use(emptySetupExperienceHandler);

    const render = createCustomRenderer({ withBackendMock: true });
    return render(
      <DeviceUserPage
        router={mockRouter}
        params={{ device_auth_token: "testToken" }}
        location={{
          ...mockLocation,
          pathname: PATHS.DEVICE_USER_DETAILS_SELF_SERVICE("testToken"),
        }}
      />
    );
  };

  const expectSelfService = async (container: HTMLElement) =>
    waitFor(() => {
      expect(container.querySelector(".device-user-mobile")).not.toBeNull();
    });

  afterEach(() => {
    jest.clearAllMocks();
  });

  it.each<HostPlatform>(["ios", "ipados"])(
    "redirects an %s host that should sign in and never renders Self-service",
    async (platform) => {
      mockServer.use(googleConditionalAccessHandler(SIGN_IN_STATUS));

      const { container } = renderPage(platform);

      await waitFor(() =>
        expect(replaceLocation).toHaveBeenCalledWith(SIGN_IN_URL)
      );
      expect(await screen.findByTestId("spinner")).toBeInTheDocument();
      expect(screen.queryByText(/Redirecting to Google sign-in/)).toBeNull();
      expect(container.querySelector(".device-user-mobile")).toBeNull();
    }
  );

  it("renders Self-service for an iOS host that gets no sign-in URL", async () => {
    // Registered in the meantime, or too many sign-ins started.
    mockServer.use(googleConditionalAccessHandler());

    const { container } = renderPage("ios");

    await expectSelfService(container);
    expect(replaceLocation).not.toHaveBeenCalled();
  });

  it("renders Self-service when the page is shown again after the redirect", async () => {
    const signInStarted = jest.fn();
    mockServer.use(
      http.post(baseUrl("/device/:token/conditional_access/google"), () => {
        signInStarted();
        return HttpResponse.json(SIGN_IN_STATUS);
      })
    );

    const { container } = renderPage("ios");

    await waitFor(() =>
      expect(replaceLocation).toHaveBeenCalledWith(SIGN_IN_URL)
    );
    act(() => {
      window.dispatchEvent(
        Object.assign(new Event("pageshow"), { persisted: true })
      );
    });

    await expectSelfService(container);
    expect(replaceLocation).toHaveBeenCalledTimes(1);
    // Each start mints a token and counts an attempt.
    expect(signInStarted).toHaveBeenCalledTimes(1);
  });

  it("renders Self-service when the status request fails", async () => {
    mockServer.use(
      http.post(baseUrl("/device/:token/conditional_access/google"), () =>
        HttpResponse.json({ message: "nope" }, { status: 500 })
      )
    );

    const { container } = renderPage("ios");

    await expectSelfService(container);
    expect(replaceLocation).not.toHaveBeenCalled();
  });

  it("never calls the status route when the device details don't ask for a sign-in", async () => {
    const statusCalled = jest.fn();
    mockServer.use(
      http.post(baseUrl("/device/:token/conditional_access/google"), () => {
        statusCalled();
        return HttpResponse.json(SIGN_IN_STATUS);
      })
    );

    const { container } = renderPage("ios", false);

    await expectSelfService(container);
    expect(statusCalled).not.toHaveBeenCalled();
    expect(replaceLocation).not.toHaveBeenCalled();
  });
});

describe("Device User Page - Microsoft conditional access sign-in", () => {
  const SIGN_IN_URL =
    "https://fleetdm.com/api/v1/microsoft-compliance-partner/device-sign-in?token=abc";
  const PROMPT_BUTTON = { name: "Sign in to Microsoft" };

  const serveDeviceDetails = (
    platform: HostPlatform,
    isSignInRequired: boolean
  ) => {
    const host = createMockHost() as IHostDevice;
    host.platform = platform;
    mockServer.use(
      customDeviceHandler({
        host,
        self_service: true,
        microsoft_conditional_access_sign_in_required: isSignInRequired,
      })
    );
  };

  const pageAt = (hash: string) => (
    <DeviceUserPage
      router={mockRouter}
      params={{ device_auth_token: "testToken" }}
      location={{
        ...mockLocation,
        pathname: PATHS.DEVICE_USER_DETAILS_SELF_SERVICE("testToken"),
        search: "?mobile=1",
        hash,
      }}
    />
  );

  const renderPage = (
    platform: HostPlatform,
    isSignInRequired = true,
    hash = "#entra_sign_in_secret=s3cret"
  ) => {
    serveDeviceDetails(platform, isSignInRequired);
    mockServer.use(defaultDeviceCertificatesHandler);
    mockServer.use(emptySetupExperienceHandler);

    const render = createCustomRenderer({ withBackendMock: true });
    return render(pageAt(hash));
  };

  afterEach(() => {
    jest.clearAllMocks();
    sessionStorage.clear();
  });

  it("takes the secret out of the URL and still signs in after the page loads again", async () => {
    const signInStarted = jest.fn();
    mockServer.use(
      http.post(
        baseUrl("/device/:token/conditional_access/microsoft"),
        async ({ request }) => {
          signInStarted(await request.json());
          return HttpResponse.json({ sign_in_url: SIGN_IN_URL });
        }
      )
    );

    const { unmount } = renderPage("ios");
    expect(mockRouter.replace).toHaveBeenCalledWith(
      `${PATHS.DEVICE_USER_DETAILS_SELF_SERVICE("testToken")}?mobile=1`
    );
    unmount();

    renderPage("ios", true, "");
    await userEvent.click(await screen.findByRole("button", PROMPT_BUTTON));
    await waitFor(() =>
      expect(signInStarted).toHaveBeenCalledWith({ secret: "s3cret" })
    );
  });

  it("signs in with the new secret when a new link is opened on the same page", async () => {
    mockServer.use(
      http.post(
        baseUrl("/device/:token/conditional_access/microsoft"),
        async ({ request }) => {
          const { secret } = (await request.json()) as { secret: string };
          return HttpResponse.json(
            secret === "new" ? { sign_in_url: SIGN_IN_URL } : {}
          );
        }
      )
    );

    const { rerender } = renderPage("ios", true, "#entra_sign_in_secret=old");
    rerender(pageAt(""));
    await userEvent.click(await screen.findByRole("button", PROMPT_BUTTON));
    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(assignLocation).not.toHaveBeenCalled();

    rerender(pageAt("#entra_sign_in_secret=new"));
    rerender(pageAt(""));
    await userEvent.click(screen.getByRole("button", PROMPT_BUTTON));
    await waitFor(() =>
      expect(assignLocation).toHaveBeenCalledWith(SIGN_IN_URL)
    );
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it.each<[HostPlatform, string]>([
    ["ios", "iPhone"],
    ["ipados", "iPad"],
  ])(
    "shows the prompt above Self-service on an %s host that should sign in",
    async (platform, deviceName) => {
      const { container } = renderPage(platform);

      expect(
        await screen.findByRole("button", PROMPT_BUTTON)
      ).toBeInTheDocument();
      expect(
        screen.getByText(
          `Sign in to Microsoft to get access to work apps on this ${deviceName}.`
        )
      ).toBeInTheDocument();
      expect(container.querySelector(".device-user-mobile")).not.toBeNull();
    }
  );

  it("doesn't show the prompt or start a sign-in when none is required", async () => {
    const signInStarted = jest.fn();
    mockServer.use(
      http.post(baseUrl("/device/:token/conditional_access/microsoft"), () => {
        signInStarted();
        return HttpResponse.json({ sign_in_url: SIGN_IN_URL });
      })
    );

    const { container } = renderPage("ios", false);

    await waitFor(() => {
      expect(container.querySelector(".device-user-mobile")).not.toBeNull();
    });
    expect(screen.queryByRole("button", PROMPT_BUTTON)).toBeNull();
    expect(signInStarted).not.toHaveBeenCalled();
  });

  it("opens the sign-in URL only when the button is selected", async () => {
    const signInStarted = jest.fn();
    mockServer.use(
      http.post(
        baseUrl("/device/:token/conditional_access/microsoft"),
        async ({ request }) => {
          signInStarted(await request.json());
          return HttpResponse.json({ sign_in_url: SIGN_IN_URL });
        }
      )
    );

    renderPage("ios");

    const button = await screen.findByRole("button", PROMPT_BUTTON);
    expect(signInStarted).not.toHaveBeenCalled();
    await userEvent.click(button);

    await waitFor(() =>
      expect(assignLocation).toHaveBeenCalledWith(SIGN_IN_URL)
    );
    expect(signInStarted).toHaveBeenCalledTimes(1);
    expect(signInStarted).toHaveBeenCalledWith({ secret: "s3cret" });
    expect(replaceLocation).not.toHaveBeenCalled();
  });

  it("shows an error when there's no sign-in URL", async () => {
    mockServer.use(microsoftConditionalAccessHandler());

    renderPage("ios");

    await userEvent.click(await screen.findByRole("button", PROMPT_BUTTON));

    expect(
      await screen.findByText(
        "Couldn't start the sign-in. Try again later or contact your IT department."
      )
    ).toBeInTheDocument();
    expect(assignLocation).not.toHaveBeenCalled();
  });

  it("shows an error when the request fails", async () => {
    mockServer.use(
      http.post(baseUrl("/device/:token/conditional_access/microsoft"), () =>
        HttpResponse.json({ message: "nope" }, { status: 500 })
      )
    );

    renderPage("ios");

    await userEvent.click(await screen.findByRole("button", PROMPT_BUTTON));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Try again later or contact your IT department."
    );
  });

  it("reloads the device details when the web clip becomes visible again", async () => {
    mockServer.use(
      microsoftConditionalAccessHandler({ sign_in_url: SIGN_IN_URL })
    );

    renderPage("ipados");

    await userEvent.click(await screen.findByRole("button", PROMPT_BUTTON));
    await waitFor(() =>
      expect(assignLocation).toHaveBeenCalledWith(SIGN_IN_URL)
    );

    serveDeviceDetails("ipados", false);
    act(() => {
      document.dispatchEvent(new Event("visibilitychange"));
    });

    await waitFor(() =>
      expect(screen.queryByRole("button", PROMPT_BUTTON)).toBeNull()
    );
  });

  it("doesn't reload the device details on a page show that isn't a return", async () => {
    let detailsRequests = 0;
    mockServer.use(
      microsoftConditionalAccessHandler({ sign_in_url: SIGN_IN_URL })
    );

    renderPage("ios");
    await userEvent.click(await screen.findByRole("button", PROMPT_BUTTON));
    await waitFor(() =>
      expect(assignLocation).toHaveBeenCalledWith(SIGN_IN_URL)
    );

    mockServer.use(
      http.get(baseUrl("/device/:token"), () => {
        detailsRequests += 1;
        return HttpResponse.json({});
      })
    );
    act(() => {
      window.dispatchEvent(
        Object.assign(new Event("pageshow"), { persisted: false })
      );
    });

    expect(
      await screen.findByRole("button", PROMPT_BUTTON)
    ).toBeInTheDocument();
    expect(detailsRequests).toBe(0);
  });

  it("reloads the device details and hides the prompt when the end user comes back", async () => {
    mockServer.use(
      microsoftConditionalAccessHandler({ sign_in_url: SIGN_IN_URL })
    );

    renderPage("ios");

    await userEvent.click(await screen.findByRole("button", PROMPT_BUTTON));
    await waitFor(() =>
      expect(assignLocation).toHaveBeenCalledWith(SIGN_IN_URL)
    );

    // The sign-in finished on fleetdm.com while the page was away.
    serveDeviceDetails("ios", false);
    act(() => {
      window.dispatchEvent(
        Object.assign(new Event("pageshow"), { persisted: true })
      );
    });

    await waitFor(() =>
      expect(screen.queryByRole("button", PROMPT_BUTTON)).toBeNull()
    );
  });
});

describe("Device User Page - Microsoft conditional access non-compliant banner", () => {
  const renderPage = (platform: HostPlatform, isNonCompliant: boolean) => {
    const host = createMockHost() as IHostDevice;
    host.platform = platform;
    mockServer.use(
      customDeviceHandler({
        host,
        self_service: true,
        microsoft_conditional_access_non_compliant: isNonCompliant,
      })
    );
    mockServer.use(defaultDeviceCertificatesHandler);
    mockServer.use(emptySetupExperienceHandler);

    const render = createCustomRenderer({ withBackendMock: true });
    return render(
      <DeviceUserPage
        router={mockRouter}
        params={{ device_auth_token: "testToken" }}
        location={{
          ...mockLocation,
          pathname: PATHS.DEVICE_USER_DETAILS_SELF_SERVICE("testToken"),
        }}
      />
    );
  };

  it.each<[HostPlatform, string]>([
    ["ios", "iPhone"],
    ["ipados", "iPad"],
  ])(
    "tells the end user of an %s host why work apps are blocked",
    async (platform, deviceName) => {
      renderPage(platform, true);

      expect(
        await screen.findByText(
          `This ${deviceName} can't access work apps because it doesn't meet your organization's requirements.`
        )
      ).toBeInTheDocument();
      const link = screen.getByRole("link", { name: /Learn how to fix it/ });
      expect(link).toHaveAttribute(
        "href",
        "https://fleetdm.com/learn-more-about/entra-conditional-access-ios-blocked"
      );
      expect(link).toHaveAttribute("target", "_blank");
    }
  );

  it("doesn't show the banner when the host isn't reported as non-compliant", async () => {
    const { container } = renderPage("ios", false);

    await waitFor(() => {
      expect(container.querySelector(".device-user-mobile")).not.toBeNull();
    });
    expect(screen.queryByText(/can't access work apps/)).toBeNull();
  });
});
