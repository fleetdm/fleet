import { generateFormValidation } from "./helpers";
import { IPackageFormData } from "./PackageForm";

const baseFormData = (
  overrides: Partial<IPackageFormData> = {}
): IPackageFormData => ({
  software: new File(["installer"], "Maccy.zip"),
  installScript: "",
  uninstallScript: "",
  selfService: false,
  targetType: "All hosts",
  customTarget: "labelsIncludeAny",
  labelTargets: {},
  automaticInstall: false,
  categories: [],
  ...overrides,
});

describe("PackageForm generateFormValidation", () => {
  it("flags empty scripts on a custom .zip package", () => {
    const validation = generateFormValidation(baseFormData());
    expect(validation.isValid).toBe(false);
    expect(validation.installScript).toEqual({
      isValid: false,
      message: "Install script is required for .zip packages.",
    });
    expect(validation.uninstallScript).toEqual({
      isValid: false,
      message: "Uninstall script is required for .zip packages.",
    });
  });

  it("allows empty scripts on a Fleet-maintained .zip package", () => {
    const validation = generateFormValidation(
      baseFormData({ isFleetMaintainedApp: true })
    );
    expect(validation.isValid).toBe(true);
    expect(validation.installScript).toEqual({ isValid: true });
    expect(validation.uninstallScript).toEqual({ isValid: true });
  });
});
