import { screen } from "@testing-library/react";
import React from "react";

import { IOS_CONFIG_SCAFFOLD } from "pages/SoftwarePage/helpers";
import { createCustomRenderer } from "test/test-utils";

import VersionFormFields, {
  DEFAULT_VERSION_FORM_DATA,
  EMPTY_JSON_SCAFFOLD,
  EMPTY_XML_SCAFFOLD,
  getEmptyConfigScaffold,
  getMsStoreVersionDefaults,
  IVersionFormData,
  validateVersionForm,
} from "./VersionFormFields";

const buildProps = (
  overrides: Partial<React.ComponentProps<typeof VersionFormFields>> = {}
): React.ComponentProps<typeof VersionFormFields> => ({
  formData: { ...DEFAULT_VERSION_FORM_DATA },
  getTextFieldProps: () =>
    ({
      value: "",
      error: undefined,
      onBlur: jest.fn(),
      onChange: jest.fn(),
      onFocus: jest.fn(),
      name: "field",
    } as never),
  commitFields: jest.fn(),
  getError: () => undefined,
  platform: "windows",
  appDisplayName: "Paint.NET",
  labels: [],
  teamId: 1,
  onClickPreviewEndUserExperience: jest.fn(),
  ...overrides,
});

describe("VersionFormFields — Windows store branch", () => {
  it("hides Configuration editor and Auto updates for Windows store apps", () => {
    const render = createCustomRenderer({
      context: { app: { isPremiumTier: true } },
    });
    render(<VersionFormFields {...buildProps()} />);

    expect(screen.queryByLabelText(/Configuration/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/Auto updates/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/Enable auto updates/i)).not.toBeInTheDocument();
  });

  it("shows the Self-service slider and the Advanced options reveal for Windows", () => {
    const render = createCustomRenderer({
      context: { app: { isPremiumTier: true } },
    });
    render(<VersionFormFields {...buildProps()} />);

    expect(screen.getByText(/Self-service/i)).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /Advanced options/i })
    ).toBeVisible();
    // Advanced panel stays collapsed until the reveal is clicked.
    expect(screen.queryByText(/Pre-install query/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/Install script/i)).not.toBeInTheDocument();
  });

  it("reveals all four script/query editors when Advanced options opens", async () => {
    const render = createCustomRenderer({
      context: { app: { isPremiumTier: true } },
    });
    const { user } = render(<VersionFormFields {...buildProps()} />);

    await user.click(screen.getByRole("button", { name: /Advanced options/i }));

    // Use anchored exact-text matchers so "Install script" doesn't collide
    // with "Post-install script" / "Uninstall script".
    expect(screen.getByText(/^Pre-install query$/)).toBeVisible();
    expect(screen.getByText(/^Install script$/)).toBeVisible();
    expect(screen.getByText(/^Post-install script$/)).toBeVisible();
    expect(screen.getByText(/^Uninstall script$/)).toBeVisible();
  });

  it("shows Categories only when Self-service is on", () => {
    // Categories renders a React Query that reads self-service categories;
    // withBackendMock provides the QueryClient the hook needs.
    const render = createCustomRenderer({
      withBackendMock: true,
      context: { app: { isPremiumTier: true } },
    });
    const selfServiceOnFormData: IVersionFormData = {
      ...DEFAULT_VERSION_FORM_DATA,
      selfService: true,
    };
    render(
      <VersionFormFields {...buildProps({ formData: selfServiceOnFormData })} />
    );

    expect(screen.getByText(/Category/i)).toBeInTheDocument();
  });
});

describe("getMsStoreVersionDefaults", () => {
  it("returns non-empty install and uninstall script defaults", () => {
    // Jest stubs .ps1 imports to "test-file-stub" (see frontend/__mocks__/
    // fileMock.js); content is validated in-browser instead.
    const defaults = getMsStoreVersionDefaults();
    expect(defaults.installScript).toBeTruthy();
    expect(defaults.uninstallScript).toBeTruthy();
  });
});

const configError = (configuration: string, platform: string) =>
  validateVersionForm(
    { ...DEFAULT_VERSION_FORM_DATA, name: "Production", configuration },
    () => true,
    platform
  ).configuration;

describe("getEmptyConfigScaffold", () => {
  it.each([
    ["ios", IOS_CONFIG_SCAFFOLD],
    ["ipados", IOS_CONFIG_SCAFFOLD],
    ["tvos", EMPTY_XML_SCAFFOLD],
    ["android", EMPTY_JSON_SCAFFOLD],
    ["windows", ""],
  ])("returns the %s scaffold", (platform, scaffold) => {
    expect(getEmptyConfigScaffold(platform)).toBe(scaffold);
  });
});

describe("validateVersionForm configuration", () => {
  it.each(["ios", "ipados"])("accepts the %s scaffold", (platform) => {
    expect(configError(IOS_CONFIG_SCAFFOLD, platform)).toBeUndefined();
  });

  it.each(["ios", "ipados"])("asks for valid XML on %s", (platform) => {
    expect(configError("<dict><key>k</key>", platform)).toBe("Enter valid XML");
  });

  it("asks for a <dict> root on iOS", () => {
    expect(configError("<array/>", "ios")).toBe(
      "Enter a configuration with a <dict> root"
    );
  });

  it("leaves tvOS XML to the server", () => {
    expect(configError("<array/>", "tvos")).toBeUndefined();
  });

  it("asks for valid JSON on Android", () => {
    expect(configError("{ invalid", "android")).toBe("Enter valid JSON");
  });
});
