import validate from "./helpers";
import { ISoftwareMsStoreFormData } from "./SoftwareMsStoreForm";

const baseFormData = (
  overrides: Partial<ISoftwareMsStoreFormData> = {}
): ISoftwareMsStoreFormData => ({
  applicationID: "9nrx63209r7b",
  selfService: false,
  automaticInstall: false,
  targetType: "All hosts",
  customTarget: "labelsIncludeAny",
  labelTargets: {},
  preInstallQuery: "",
  installScript: "",
  postInstallScript: "",
  uninstallScript: "",
  platform: "windows",
  ...overrides,
});

describe("SoftwareMsStoreForm validate", () => {
  it("returns no errors for a valid All-hosts submission", () => {
    expect(validate(baseFormData())).toEqual({});
  });

  it("flags a missing application ID", () => {
    expect(validate(baseFormData({ applicationID: "" }))).toEqual({
      applicationID: "Enter an application ID",
    });
  });

  it("treats a whitespace-only application ID as missing", () => {
    expect(validate(baseFormData({ applicationID: "   " }))).toEqual({
      applicationID: "Enter an application ID",
    });
  });

  it("flags Custom target with no labels selected", () => {
    const data = baseFormData({ targetType: "Custom", labelTargets: {} });
    expect(validate(data)).toEqual({
      labelTargets: "Select at least one label",
    });
  });

  it("does not flag Custom target when at least one label is selected", () => {
    const data = baseFormData({
      targetType: "Custom",
      labelTargets: { "pilot-label": true },
    });
    expect(validate(data)).toEqual({});
  });

  it("ignores unselected label entries when checking Custom target", () => {
    const data = baseFormData({
      targetType: "Custom",
      labelTargets: { a: false, b: false, c: true },
    });
    expect(validate(data)).toEqual({});
  });
});
