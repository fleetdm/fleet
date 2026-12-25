import { createMockVppApp } from "__mocks__/appleMdm";
import sendRequest from "services";

import softwareAPI from "./software";

jest.mock("services", () => ({
  __esModule: true,
  default: jest.fn(),
}));

const mockSendRequest = sendRequest as jest.MockedFunction<typeof sendRequest>;

describe("softwareAPI.addAppStoreApp for Android", () => {
  const androidFormData = {
    applicationID: "com.google.android.gm",
    selfService: true,
    automaticInstall: false,
    targetType: "All hosts",
    customTarget: "labelsIncludeAny",
    labelTargets: { "Android pilot": true, "Not selected": false },
    categories: [],
    platform: "android" as const,
  };

  beforeEach(() => {
    mockSendRequest.mockReset();
    mockSendRequest.mockResolvedValue({ software_title_id: 1 });
  });

  it("sends no labels when targeting all hosts", async () => {
    await softwareAPI.addAppStoreApp(3, androidFormData);

    const [, , body] = mockSendRequest.mock.calls[0];
    expect(body).toMatchObject({
      app_store_id: "com.google.android.gm",
      fleet_id: 3,
      platform: "android",
    });
    expect(body).not.toHaveProperty("labels_include_any");
    expect(body).not.toHaveProperty("labels_include_all");
    expect(body).not.toHaveProperty("labels_exclude_any");
  });

  it.each([
    ["labelsIncludeAny", "labels_include_any"],
    ["labelsIncludeAll", "labels_include_all"],
    ["labelsExcludeAny", "labels_exclude_any"],
  ])("sends the selected labels for %s as %s", async (customTarget, key) => {
    await softwareAPI.addAppStoreApp(3, {
      ...androidFormData,
      targetType: "Custom",
      customTarget,
    });

    const [, , body] = mockSendRequest.mock.calls[0];
    expect(body).toMatchObject({ [key]: ["Android pilot"] });
  });
});

describe("softwareAPI.getSoftwarePackageToken", () => {
  beforeEach(() => {
    mockSendRequest.mockReset();
    mockSendRequest.mockResolvedValue({ token: "test-token" });
  });

  it("requests the token for a package from the package's own URL", async () => {
    await softwareAPI.getSoftwarePackageToken(42, 7, 99);

    const [method, path] = mockSendRequest.mock.calls[0];
    expect(method).toBe("POST");
    expect(path).toBe(
      "/latest/fleet/software/titles/42/packages/99/token?alt=media&fleet_id=7"
    );
  });

  it("requests the token for a package on Unassigned with fleet_id 0", async () => {
    await softwareAPI.getSoftwarePackageToken(42, 0, 99);

    const [, path] = mockSendRequest.mock.calls[0];
    expect(path).toBe(
      "/latest/fleet/software/titles/42/packages/99/token?alt=media&fleet_id=0"
    );
  });
});

describe("softwareAPI.addAppStoreApp", () => {
  beforeEach(() => {
    mockSendRequest.mockReset();
    mockSendRequest.mockResolvedValue({ software_title_id: 1 });
  });

  const vppFormData = {
    selfService: false,
    automaticInstall: false,
    targetType: "All hosts",
    customTarget: "labelsIncludeAny",
    labelTargets: {},
    categories: [],
    selectedApp: createMockVppApp({ app_store_id: "123", platform: "ios" }),
  };

  it("sends vpp_token_id for Apple apps", async () => {
    await softwareAPI.addAppStoreApp(7, { ...vppFormData, vppTokenId: 2 });

    const [method, , body] = mockSendRequest.mock.calls[0];
    expect(method).toBe("POST");
    expect(body).toMatchObject({
      app_store_id: "123",
      fleet_id: 7,
      vpp_token_id: 2,
    });
  });

  it("does not send vpp_token_id for Android apps", async () => {
    await softwareAPI.addAppStoreApp(7, {
      applicationID: "com.example.app",
      platform: "android",
      selfService: false,
      automaticInstall: false,
      targetType: "All hosts",
      customTarget: "labelsIncludeAny",
      labelTargets: {},
      categories: [],
    });

    const [, , body] = mockSendRequest.mock.calls[0];
    expect(body).not.toHaveProperty("vpp_token_id");
  });
});
