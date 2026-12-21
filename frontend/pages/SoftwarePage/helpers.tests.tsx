import { render, screen } from "@testing-library/react";
import React from "react";

import {
  createMockHostSoftwarePackage,
  createMockHostAppStoreApp,
  createMockHostSoftware,
} from "__mocks__/hostMock";
import {
  createMockSoftwareTitle,
  createMockSoftwarePackage,
  createMockAppStoreApp,
  createMockAppStoreAppVersion,
} from "__mocks__/softwareMock";
import { notify } from "components/ToastNotification";
import { ISoftwareInstallPolicy } from "interfaces/software";

import {
  getSelfServiceTooltip,
  getAutomaticInstallPoliciesCount,
  getAutoUpdateWindowDurationMinutes,
  getDefaultAutoUpdateFromVersions,
  getDisplayedSoftwareName,
  routeVersionNameError,
  rewriteVariableErrorReason,
  getSoftwareListName,
  IOS_CONFIG_SCAFFOLD,
  placeCursorInIosConfigScaffold,
  routeConfigurationError,
  validateXml,
} from "./helpers";

jest.mock("components/ToastNotification", () => ({
  notify: {
    success: jest.fn(),
    error: jest.fn(),
    batch: jest.fn(),
    dismiss: jest.fn(),
  },
}));

it("keeps custom software names while identifying script filenames", () => {
  const title = createMockSoftwareTitle({
    name: "hello",
    display_name: "Setup script",
    source: "py_packages",
    packages: [createMockSoftwarePackage({ name: "hello.py" })],
  });

  expect(getSoftwareListName(title)).toBe("Setup script (hello.py)");
  expect(getSoftwareListName({ ...title, source: "pkg_packages" })).toBe(
    "Setup script"
  );
});

describe("getSelfServiceTooltip", () => {
  it("returns Play Store tooltip content when isAndroidPlayStoreApp is true", () => {
    const tooltip = getSelfServiceTooltip(false, true);

    render(tooltip as React.ReactElement);

    expect(
      screen.getByText(/End users can install from the/i)
    ).toBeInTheDocument();
    expect(screen.getByText(/Play Store/i)).toBeInTheDocument();
    expect(screen.getByText(/in their work profile\./i)).toBeInTheDocument();
  });

  it("returns iOS self-service tooltip content when isIosOrIpadosApp is true and isAndroidPlayStoreApp is false", () => {
    const tooltip = getSelfServiceTooltip(true, false);

    render(tooltip as React.ReactElement);

    // "self service" is the link text now — the sentence wraps it inline.
    expect(screen.getByText(/End users can install from/i)).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: /self service/i })
    ).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /self service/i })).toHaveAttribute(
      "href",
      expect.stringContaining("/deploy-self-service-to-ios")
    );
  });

  it("returns Fleet Desktop self-service tooltip when both flags are false", () => {
    const tooltip = getSelfServiceTooltip(false, false);

    render(tooltip as React.ReactElement);

    expect(screen.getByText(/End users can install from/i)).toBeInTheDocument();
    expect(screen.getByText(/Fleet Desktop/i)).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: /Self service/i })
    ).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /Self service/i })).toHaveAttribute(
      "href",
      expect.stringContaining("/self-service-software")
    );
  });
});

// Helper to create an array of dummy policies
const makePolicies = (count: number): ISoftwareInstallPolicy[] =>
  Array.from({ length: count }, (_, i) => ({
    id: i + 1,
    name: `Policy ${i + 1}`,
    type: i % 2 === 0 ? "patch" : "dynamic" /* alternate types for variety */,
  }));

describe("getAutomaticInstallPoliciesCount", () => {
  const policyCounts = [0, 1, 3];

  policyCounts.forEach((count) => {
    describe(`when there are ${count} automatic install policies`, () => {
      it(`returns ${count} for packages (ISoftwareTitle)`, () => {
        const softwareTitle = createMockSoftwareTitle({
          packages: [
            {
              ...createMockSoftwarePackage(),
              automatic_install_policies: makePolicies(count),
            },
          ],
          app_store_apps: null,
        });
        expect(getAutomaticInstallPoliciesCount(softwareTitle)).toBe(count);
      });

      it(`returns ${count} for app_store_apps[0] (ISoftwareTitle)`, () => {
        const softwareTitle = createMockSoftwareTitle({
          packages: null,
          app_store_apps: [
            createMockAppStoreAppVersion({
              automatic_install_policies: makePolicies(count),
            }),
          ],
        });
        expect(getAutomaticInstallPoliciesCount(softwareTitle)).toBe(count);
      });

      it(`returns ${count} for package (IHostSoftware)`, () => {
        const hostSoftware = createMockHostSoftware({
          package: {
            ...createMockHostSoftwarePackage(),
            automatic_install_policies: makePolicies(count),
          },
          app_store_app: null,
        });
        expect(getAutomaticInstallPoliciesCount(hostSoftware)).toBe(count);
      });

      it(`returns ${count} for app_store_app (IHostSoftware)`, () => {
        const hostSoftware = createMockHostSoftware({
          package: null,
          app_store_app: {
            ...createMockHostAppStoreApp(),
            automatic_install_policies: makePolicies(count),
          },
        });
        expect(getAutomaticInstallPoliciesCount(hostSoftware)).toBe(count);
      });
    });
  });

  it("returns 0 if neither package nor app_store_app is present (IHostSoftware)", () => {
    const hostSoftware = createMockHostSoftware({
      package: null,
      app_store_app: null,
    });
    expect(getAutomaticInstallPoliciesCount(hostSoftware)).toBe(0);
  });

  it("returns 0 if neither packages nor app_store_apps is present (ISoftwareTitle)", () => {
    const softwareTitle = createMockSoftwareTitle({
      packages: null,
      app_store_apps: null,
    });
    expect(getAutomaticInstallPoliciesCount(softwareTitle)).toBe(0);
  });
});

describe("getDisplayedSoftwareName", () => {
  it("returns display_name when provided (custom name wins)", () => {
    expect(
      getDisplayedSoftwareName("Microsoft.CompanyPortal", "My Custom Portal")
    ).toBe("My Custom Portal");
  });

  it("normalizes a known raw name when display_name is not provided", () => {
    expect(getDisplayedSoftwareName("Microsoft.CompanyPortal", null)).toBe(
      "Company Portal"
    );
  });

  it("normalizes a known raw name case-insensitively", () => {
    expect(getDisplayedSoftwareName("microsoft.companyportal", undefined)).toBe(
      "Company Portal"
    );
  });

  it("returns the raw name when it is not in WELL_KNOWN_SOFTWARE_TITLES", () => {
    expect(getDisplayedSoftwareName("Some Other App", null)).toBe(
      "Some Other App"
    );
  });

  it("returns the raw name when display_name is empty", () => {
    expect(getDisplayedSoftwareName("Some App", "")).toBe("Some App");
  });

  it("treats a whitespace-only display_name as absent and falls back to name", () => {
    expect(getDisplayedSoftwareName("Some App", " ")).toBe("Some App");
  });

  it("returns the default when display_name and name are both whitespace-only", () => {
    expect(getDisplayedSoftwareName(" ", " ")).toBe("Software");
  });

  it("returns a default when neither name nor display_name is provided", () => {
    expect(getDisplayedSoftwareName(undefined, undefined)).toBe("Software");
    expect(getDisplayedSoftwareName(null, null)).toBe("Software");
  });

  // macOS hides helper apps such as MediaRemoteUI by setting CFBundleDisplayName
  // to a lone U+200E LEFT-TO-RIGHT MARK. trim() does not strip it, so the name
  // arrives here as a non-empty but entirely invisible string.
  it.each([
    ["left-to-right mark", "\u200e"],
    ["right-to-left mark", "\u200f"],
    ["zero-width space", "\u200b"],
    ["word joiner", "\u2060"],
    ["right-to-left override", "\u202e"],
    ["byte order mark", "\ufeff"],
    ["non-breaking space", "\u00a0"],
    ["null character", "\u0000"],
    ["delete character", "\u007f"],
    ["mixed invisibles", "\u200e\u00a0\u200b"],
  ])("labels a name of only %s with the bundle identifier", (_label, name) => {
    expect(
      getDisplayedSoftwareName(name, null, "com.apple.MediaRemoteUI")
    ).toBe("com.apple.MediaRemoteUI");
  });

  it("treats an invisible display_name as absent and falls back to name", () => {
    expect(getDisplayedSoftwareName("Some App", "\u200e")).toBe("Some App");
  });

  it("returns the default when the name is invisible and there is no bundle identifier", () => {
    expect(getDisplayedSoftwareName("\u200e", null)).toBe("Software");
  });

  it("returns the default when the bundle identifier is also invisible", () => {
    expect(getDisplayedSoftwareName("\u200e", null, "\u200e")).toBe("Software");
  });

  // Only wholly invisible names fall back; a name with visible characters is
  // left untouched so legitimate titles are not rewritten.
  it("keeps a name that merely contains an invisible character", () => {
    expect(getDisplayedSoftwareName("Foo\u200eBar", null)).toBe("Foo\u200eBar");
  });

  it("prefers display_name over the bundle identifier", () => {
    expect(
      getDisplayedSoftwareName("\u200e", "My App", "com.apple.MediaRemoteUI")
    ).toBe("My App");
  });
});

describe("getAutoUpdateWindowDurationMinutes", () => {
  it("returns same-day duration when end > start", () => {
    expect(getAutoUpdateWindowDurationMinutes("09:00", "10:30")).toBe(90);
  });

  it("returns zero when start equals end", () => {
    expect(getAutoUpdateWindowDurationMinutes("12:00", "12:00")).toBe(0);
  });

  it("wraps overnight when end < start", () => {
    // 23:00 to 00:00 = 60 minutes (the minimum valid overnight window).
    expect(getAutoUpdateWindowDurationMinutes("23:00", "00:00")).toBe(60);
  });

  // The pre-fix regression: 23:30 to 00:15 is 45 minutes overnight but the
  // naive `end >= start && end - start < 60` check skipped the branch, letting
  // the sub-hour window through client-side validation.
  it("catches short overnight windows (23:30 to 00:15 = 45 minutes)", () => {
    expect(getAutoUpdateWindowDurationMinutes("23:30", "00:15")).toBe(45);
  });

  it("handles a full-length overnight window", () => {
    // 22:00 to 02:00 = 240 minutes.
    expect(getAutoUpdateWindowDurationMinutes("22:00", "02:00")).toBe(240);
  });

  it("returns null for malformed inputs", () => {
    expect(getAutoUpdateWindowDurationMinutes("bad", "02:00")).toBeNull();
    expect(getAutoUpdateWindowDurationMinutes("09:00", "25:00")).toBeNull();
    expect(getAutoUpdateWindowDurationMinutes("", "")).toBeNull();
  });
});

describe("getDefaultAutoUpdateFromVersions", () => {
  it("returns undefined when there are no versions", () => {
    expect(getDefaultAutoUpdateFromVersions([])).toBeUndefined();
    expect(getDefaultAutoUpdateFromVersions(null)).toBeUndefined();
    expect(getDefaultAutoUpdateFromVersions(undefined)).toBeUndefined();
  });

  it("returns the shared schedule when all versions agree", () => {
    const a = createMockAppStoreAppVersion({
      auto_update_enabled: true,
      auto_update_window_start: "22:00",
      auto_update_window_end: "02:00",
    });
    const b = createMockAppStoreAppVersion({
      auto_update_enabled: true,
      auto_update_window_start: "22:00",
      auto_update_window_end: "02:00",
    });
    expect(getDefaultAutoUpdateFromVersions([a, b])).toEqual({
      enabled: true,
      windowStart: "22:00",
      windowEnd: "02:00",
    });
  });

  it("returns undefined when siblings disagree on the window", () => {
    const a = createMockAppStoreAppVersion({
      auto_update_enabled: true,
      auto_update_window_start: "22:00",
      auto_update_window_end: "02:00",
    });
    const b = createMockAppStoreAppVersion({
      auto_update_enabled: true,
      auto_update_window_start: "23:00",
      auto_update_window_end: "02:00",
    });
    expect(getDefaultAutoUpdateFromVersions([a, b])).toBeUndefined();
  });

  it("returns undefined when siblings disagree on enabled", () => {
    const a = createMockAppStoreAppVersion({
      auto_update_enabled: true,
      auto_update_window_start: "22:00",
      auto_update_window_end: "02:00",
    });
    const b = createMockAppStoreAppVersion({
      auto_update_enabled: false,
      auto_update_window_start: "22:00",
      auto_update_window_end: "02:00",
    });
    expect(getDefaultAutoUpdateFromVersions([a, b])).toBeUndefined();
  });

  it("normalizes nullish windows to empty strings when all versions agree", () => {
    const a = createMockAppStoreAppVersion({
      auto_update_enabled: false,
      auto_update_window_start: null,
      auto_update_window_end: null,
    });
    expect(getDefaultAutoUpdateFromVersions([a])).toEqual({
      enabled: false,
      windowStart: "",
      windowEnd: "",
    });
  });
});

describe("rewriteVariableErrorReason", () => {
  it("links the guide in a Fleet 5 removed variable error", () => {
    render(
      <div>
        {rewriteVariableErrorReason(
          'The "$FLEET_VAR_HOST_END_USER_EMAIL_IDP" variable is not available anymore. What to use instead: https://fleetdm.com/learn-more-about/fleet-5-upgrade',
          "Couldn't update configuration."
        )}
      </div>
    );

    expect(
      screen.getByText(
        /Couldn't update configuration\. The "\$FLEET_VAR_HOST_END_USER_EMAIL_IDP" variable/
      )
    ).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Learn more" })
    ).toBeInTheDocument();
  });
});

describe("routeVersionNameError", () => {
  const setServerErrors = jest.fn();
  const notifyError = notify.error as jest.Mock;

  beforeEach(() => {
    setServerErrors.mockClear();
    notifyError.mockClear();
  });

  // Regression guard: the duplicate-version-name conflict must land on the
  // Name field, not the toast. Matcher keys on the BE phrase "a version named"
  // (see server/datastore/mysql/vpp.go and ee/server/service/vpp.go — reword
  // those and this test breaks).
  it("routes `A version named ...` to the Name field", () => {
    const err = {
      response: {
        data: {
          errors: [
            {
              name: "base",
              reason:
                'A version named "Production" already exists for this app in this fleet.',
            },
          ],
        },
      },
    };

    routeVersionNameError(err, setServerErrors, "fallback");

    expect(setServerErrors).toHaveBeenCalledWith({
      name:
        'A version named "Production" already exists for this app in this fleet.',
    });
    expect(notifyError).not.toHaveBeenCalled();
  });

  // Regression guard: an unrelated error whose reason happens to contain
  // "name" (e.g. an unsupported FLEET_VAR username) must stay in the toast,
  // not clobber the Name field.
  it("routes an unrelated `name`-containing reason to the toast", () => {
    const err = {
      response: {
        data: {
          errors: [
            {
              name: "base",
              reason: "Unsupported variable $FLEET_VAR_NOT_A_USERNAME",
            },
          ],
        },
      },
    };

    routeVersionNameError(
      err,
      setServerErrors,
      "Couldn't update. Please try again."
    );

    expect(setServerErrors).not.toHaveBeenCalled();
    expect(notifyError).toHaveBeenCalledWith(
      "Unsupported variable $FLEET_VAR_NOT_A_USERNAME",
      {
        response: err,
      }
    );
  });

  // Regression guard: when the backend refuses a configuration (e.g. unknown
  // top-level key in an Android managed config), the toast must name the
  // reason instead of the generic "Please try again."
  it("surfaces the server reason in the toast when present", () => {
    const err = {
      response: {
        data: {
          errors: [
            {
              name: "base",
              reason:
                'Couldn\'t update configuration. Unknown top-level key "pwUnsupportedKey".',
            },
          ],
        },
      },
    };

    routeVersionNameError(
      err,
      setServerErrors,
      "Couldn't update. Please try again."
    );

    expect(setServerErrors).not.toHaveBeenCalled();
    expect(
      notifyError
    ).toHaveBeenCalledWith(
      'Couldn\'t update configuration. Unknown top-level key "pwUnsupportedKey".',
      { response: err }
    );
  });

  // Falls back to the generic message when the server returned no reason
  // (e.g. a network error with no error body).
  it("falls back to the generic message when no reason is returned", () => {
    const err = { response: undefined };

    routeVersionNameError(
      err,
      setServerErrors,
      "Couldn't update. Please try again."
    );

    expect(setServerErrors).not.toHaveBeenCalled();
    expect(notifyError).toHaveBeenCalledWith(
      "Couldn't update. Please try again.",
      {
        response: err,
      }
    );
  });

  it("falls back to the generic message on a server failure", () => {
    const err = {
      status: 500,
      data: { errors: [{ name: "base", reason: "internal: db timeout" }] },
    };

    routeVersionNameError(
      err,
      setServerErrors,
      "Couldn't update. Please try again."
    );

    expect(notifyError).toHaveBeenCalledWith(
      "Couldn't update. Please try again.",
      {
        response: err,
      }
    );
  });
});

describe("routeConfigurationError", () => {
  const setConfigError = jest.fn();
  const notifyError = notify.error as jest.Mock;
  const PREFIX = "Couldn't update configuration.";

  // Shape sendRequest rejects with: the axios response.
  const apiError = (status: number, name: string, reason: string) => ({
    status,
    data: { message: "Validation Failed", errors: [{ name, reason }] },
  });

  const renderToast = () => render(<div>{notifyError.mock.calls[0][0]}</div>);

  beforeEach(() => {
    setConfigError.mockClear();
    notifyError.mockClear();
  });

  it("shows the inline error and one toast with the reason and Learn more for an iOS 422", () => {
    const err = apiError(
      422,
      "configuration",
      '"Command" doesn\'t support "example1"'
    );

    expect(routeConfigurationError(err, PREFIX, true, setConfigError)).toBe(
      true
    );

    expect(setConfigError).toHaveBeenCalledWith("Enter a valid configuration");
    expect(notifyError).toHaveBeenCalledTimes(1);
    renderToast();
    expect(
      screen.getByText(
        `Couldn't update configuration. "Command" doesn't support "example1".`,
        { exact: false }
      )
    ).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Learn more" })).toHaveAttribute(
      "href",
      expect.stringContaining("ios-software-managed-configuration")
    );
  });

  it("keeps a reason's own period", () => {
    routeConfigurationError(
      apiError(422, "configuration", "The configuration isn't valid XML."),
      "Couldn't add.",
      true,
      setConfigError
    );
    renderToast();
    expect(
      screen.getByText("Couldn't add. The configuration isn't valid XML.", {
        exact: false,
      })
    ).toBeInTheDocument();
  });

  it.each([
    [
      "unsupported variable $FLEET_VAR_BLA_BLA",
      `Couldn't add. Variable "$FLEET_VAR_BLA_BLA" doesn't exist.`,
    ],
    [
      "unsupported variable $FLEET_VAR_NDES_SCEP_FOO",
      `Couldn't add. Variable "$FLEET_VAR_NDES_SCEP_FOO" doesn't exist.`,
    ],
    [
      "unsupported variable $FLEET_VAR_NDES_SCEP_CHALLENGE",
      `Couldn't add. Variable "$FLEET_VAR_NDES_SCEP_CHALLENGE" isn't supported in managed configuration. It can only be used in configuration profiles.`,
    ],
    [
      'Couldn\'t add. Secret variable "$FLEET_SECRET_BLA" missing from database',
      `Couldn't add. Variable "$FLEET_SECRET_BLA" doesn't exist.`,
    ],
    [
      'Couldn\'t add. Secret variables "$FLEET_SECRET_A", "$FLEET_SECRET_B" missing from database',
      `Couldn't add. Variables "$FLEET_SECRET_A", "$FLEET_SECRET_B" don't exist.`,
    ],
  ])(
    "rewrites the variable error %s with the prefix and no Learn more",
    (reason, toast) => {
      const err = apiError(422, "configuration", reason);

      routeConfigurationError(err, "Couldn't add.", true, setConfigError);

      expect(setConfigError).toHaveBeenCalledWith(
        "Enter a valid configuration"
      );
      expect(notifyError).toHaveBeenCalledTimes(1);
      expect(notifyError).toHaveBeenCalledWith(toast, { response: err });
    }
  );

  it.each([
    "NDES_SCEP_PROXY_URL",
    "DIGICERT_DATA_myCA",
    "DIGICERT_PASSWORD_myCA",
    "SCEP_WINDOWS_CERTIFICATE_ID",
    "SMALLSTEP_SCEP_CHALLENGE_myCA",
    "SMALLSTEP_SCEP_PROXY_URL_myCA",
    "CUSTOM_SCEP_CHALLENGE_myCA",
    "CUSTOM_SCEP_PROXY_URL_myCA",
    "SCEP_RENEWAL_ID",
  ])("explains that $FLEET_VAR_%s is profile-only", (varSuffix) => {
    const err = apiError(
      422,
      "configuration",
      `unsupported variable $FLEET_VAR_${varSuffix}`
    );
    routeConfigurationError(err, PREFIX, true, setConfigError);
    expect(
      notifyError
    ).toHaveBeenCalledWith(
      `Couldn't update configuration. Variable "$FLEET_VAR_${varSuffix}" isn't supported in managed configuration. It can only be used in configuration profiles.`,
      { response: err }
    );
  });

  it("toasts an Android variable error with the prefix and no inline error", () => {
    const err = apiError(
      422,
      "configuration",
      "unsupported variable $FLEET_VAR_BLA"
    );

    expect(routeConfigurationError(err, PREFIX, false, setConfigError)).toBe(
      true
    );

    expect(setConfigError).not.toHaveBeenCalled();
    expect(
      notifyError
    ).toHaveBeenCalledWith(
      `Couldn't update configuration. Variable "$FLEET_VAR_BLA" doesn't exist.`,
      { response: err }
    );
  });

  it("leaves Android's other configuration errors to the caller", () => {
    const err = apiError(
      422,
      "configuration",
      'Couldn\'t update configuration. Unknown top-level key "pwUnsupportedKey".'
    );

    expect(routeConfigurationError(err, PREFIX, false, setConfigError)).toBe(
      false
    );
    expect(setConfigError).not.toHaveBeenCalled();
    expect(notifyError).not.toHaveBeenCalled();
  });

  it.each([
    ["a server failure", apiError(500, "base", "internal error")],
    ["a non-configuration error", apiError(422, "base", "something else")],
    ["a network error", { response: undefined }],
  ])("leaves %s to the caller", (_label, err) => {
    expect(routeConfigurationError(err, PREFIX, true, setConfigError)).toBe(
      false
    );
    expect(setConfigError).not.toHaveBeenCalled();
    expect(notifyError).not.toHaveBeenCalled();
  });
});

describe("validateXml", () => {
  it.each([
    ["the scaffold", IOS_CONFIG_SCAFFOLD],
    ["an empty string", ""],
    ["a <dict> root", "<dict><key>k</key><string>v</string></dict>"],
    ["an empty <dict>", "<dict/>"],
    [
      "a <plist> wrapping a <dict>",
      "<plist><dict><key>k</key><string>v</string></dict></plist>",
    ],
    [
      "a full plist with XML declaration and DOCTYPE",
      [
        '<?xml version="1.0" encoding="UTF-8"?>',
        '<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">',
        '<plist version="1.0">',
        "<dict>",
        "  <key>ForceLoginWithSSO</key>",
        "  <true/>",
        "</dict>",
        "</plist>",
      ].join("\n"),
    ],
  ])("accepts %s", (_label, xml) => {
    expect(validateXml(xml)).toBeNull();
  });

  it.each([
    ["an unclosed tag", "<dict><unclosed"],
    ["mismatched tags", "<dict><key>k</string></dict>"],
  ])("returns 'Enter valid XML' for %s", (_label, xml) => {
    expect(validateXml(xml)).toBe("Enter valid XML");
  });

  it.each([
    ["an <array> root", "<array><string>hi</string></array>"],
    ["a <string> root", "<string>just a string</string>"],
    [
      "a <plist> wrapping an <array>",
      "<plist><array><string>hi</string></array></plist>",
    ],
  ])("asks for a <dict> root for %s", (_label, xml) => {
    expect(validateXml(xml)).toBe("Enter a configuration with a <dict> root");
  });
});

describe("placeCursorInIosConfigScaffold", () => {
  const fakeEditor = (value: string) => ({
    getValue: () => value,
    moveCursorTo: jest.fn(),
    clearSelection: jest.fn(),
  });

  it("puts the cursor on the blank line inside the inner <dict>", () => {
    const editor = fakeEditor(IOS_CONFIG_SCAFFOLD);
    placeCursorInIosConfigScaffold(
      (editor as unknown) as Parameters<
        typeof placeCursorInIosConfigScaffold
      >[0]
    );
    expect(IOS_CONFIG_SCAFFOLD.split("\n")[3]).toBe("    ");
    expect(editor.moveCursorTo).toHaveBeenCalledWith(3, 4);
  });

  it("leaves the cursor alone on a saved configuration", () => {
    const editor = fakeEditor("<dict><key>k</key><true/></dict>");
    placeCursorInIosConfigScaffold(
      (editor as unknown) as Parameters<
        typeof placeCursorInIosConfigScaffold
      >[0]
    );
    expect(editor.moveCursorTo).not.toHaveBeenCalled();
  });
});
