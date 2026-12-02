import {
  createMockSoftwareTitle,
  createMockSoftwarePackage,
  createMockAppStoreAppVersion,
} from "__mocks__/softwareMock";

import { generateSoftwareOptionHelpText } from "./helpers";

describe("generateSoftwareOptionHelpText", () => {
  it("builds the platform/extension and version subtitle for a package", () => {
    const title = createMockSoftwareTitle({
      source: "programs",
      app_store_apps: null,
      packages: [
        createMockSoftwarePackage({
          name: "Notepad++.exe",
          version: "8.9.6.4",
        }),
      ],
    });

    expect(generateSoftwareOptionHelpText(title)).toBe(
      "Windows (.exe) • 8.9.6.4"
    );
  });

  it("maps the source to its platform display name (macOS package)", () => {
    const title = createMockSoftwareTitle({
      source: "apps",
      app_store_apps: null,
      packages: [
        createMockSoftwarePackage({
          name: "TestPackage-1.2.3.pkg",
          version: "1.2.3",
        }),
      ],
    });

    expect(generateSoftwareOptionHelpText(title)).toBe("macOS (.pkg) • 1.2.3");
  });

  it("shows the pluralized version count when a custom title has multiple packages", () => {
    // The outer "Select software" dropdown swaps the version string for a
    // count on multi-package titles — the per-package picker below the
    // outer dropdown carries the actual version.
    const title = createMockSoftwareTitle({
      source: "apps",
      app_store_apps: null,
      packages: [
        createMockSoftwarePackage({
          installer_id: 1,
          name: "TestPackage-1.2.3.pkg",
          version: "1.2.3",
        }),
        createMockSoftwarePackage({
          installer_id: 2,
          name: "TestPackage-2.0.0.pkg",
          version: "2.0.0",
        }),
        createMockSoftwarePackage({
          installer_id: 3,
          name: "TestPackage-3.0.0.pkg",
          version: "3.0.0",
        }),
      ],
    });

    expect(generateSoftwareOptionHelpText(title)).toBe(
      "macOS (.pkg) • 3 versions"
    );
  });

  it("keeps the single-version treatment when a title has exactly one package", () => {
    const title = createMockSoftwareTitle({
      source: "apps",
      app_store_apps: null,
      packages: [
        createMockSoftwarePackage({
          installer_id: 1,
          name: "TestPackage-1.2.3.pkg",
          version: "1.2.3",
        }),
      ],
    });

    expect(generateSoftwareOptionHelpText(title)).toBe("macOS (.pkg) • 1.2.3");
  });

  it("labels App Store (VPP) apps and uses the first app_store_apps entry's version", () => {
    const title = createMockSoftwareTitle({
      source: "apps",
      app_store_apps: [createMockAppStoreAppVersion({ version: "5.0.0" })],
    });

    expect(generateSoftwareOptionHelpText(title)).toBe(
      "macOS (App Store) • 5.0.0"
    );
  });

  it("omits the version for a VPP app that has none", () => {
    const title = createMockSoftwareTitle({
      source: "apps",
      app_store_apps: [createMockAppStoreAppVersion({ version: "" })],
    });

    expect(generateSoftwareOptionHelpText(title)).toBe("macOS (App Store)");
  });

  it("reads 'Windows (Microsoft Store)' for a Microsoft Store app", () => {
    const title = createMockSoftwareTitle({
      source: "programs",
      app_store_apps: [
        createMockAppStoreAppVersion({ platform: "windows", version: "" }),
      ],
      packages: null,
    });

    expect(generateSoftwareOptionHelpText(title)).toBe(
      "Windows (Microsoft Store)"
    );
  });

  it("omits the version when the package has none", () => {
    const title = createMockSoftwareTitle({
      source: "programs",
      app_store_apps: null,
      packages: [
        createMockSoftwarePackage({
          name: "MyApp.exe",
          version: "",
        }),
      ],
    });

    expect(generateSoftwareOptionHelpText(title)).toBe("Windows (.exe)");
  });

  it("omits the leading separator when there is a version but no platform string", () => {
    const title = createMockSoftwareTitle({
      // null-platform source -> empty platform string, but the package has a version
      source: "go_binaries",
      app_store_apps: null,
      packages: [
        createMockSoftwarePackage({
          name: "mytool",
          version: "1.2.3",
        }),
      ],
    });

    expect(generateSoftwareOptionHelpText(title)).toBe("1.2.3");
  });

  it("returns an empty string when neither platform nor version is available", () => {
    const title = createMockSoftwareTitle({
      source: "programs",
      app_store_apps: null,
      packages: null,
    });

    expect(generateSoftwareOptionHelpText(title)).toBe("");
  });
});
