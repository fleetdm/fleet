import {
  createMockHostSoftware,
  createMockHostSoftwarePackage,
  DEFAULT_INSTALLED_VERSION,
} from "__mocks__/hostMock";

import {
  compareVersions,
  getStatusInstalledVersions,
  getUiStatus,
  getSoftwareSubheader,
  getHostSoftwareLocationPath,
  getInstallerActionButtonConfig,
  isDefaultTypeSelection,
} from "./helpers";

describe("compareVersions", () => {
  it("correctly compares patch increments", () => {
    expect(compareVersions("1.0.0", "1.0.1")).toBe(-1);
    expect(compareVersions("1.0.1", "1.0.0")).toBe(1);
    expect(compareVersions("1.0.0", "1.0.0")).toBe(0);
  });

  it("handles pre-release after stable", () => {
    expect(compareVersions("1.0.0", "1.0.0-rc.1")).toBe(1);
    expect(compareVersions("1.0.0-rc.1", "1.0.0")).toBe(-1);
  });

  it("orders pre-release tags correctly", () => {
    expect(compareVersions("1.0.0-alpha", "1.0.0-beta")).toBe(-1);
    expect(compareVersions("1.0.0-beta", "1.0.0-rc")).toBe(-1);
    expect(compareVersions("1.0.0-rc", "1.0.0")).toBe(-1);
    expect(compareVersions("1.0.0-alpha", "1.0.0-rc")).toBe(-1);
  });

  it("orders pre-release tags correctly against patch increments", () => {
    expect(compareVersions("1.0", "1.2-beta")).toBe(-1);
  });

  it("compares numeric suffixes after pre-release tags", () => {
    expect(compareVersions("1.0.0-alpha.1", "1.0.0-alpha.2")).toBe(-1);
    expect(compareVersions("1.0.0-rc.1", "1.0.0-rc.2")).toBe(-1);
    expect(compareVersions("1.0.0-rc.4", "1.0.0-rc.3")).toBe(1);
  });

  it("handles alphanumeric suffixes", () => {
    expect(compareVersions("1.0.0a", "1.0.0b")).toBe(-1);
    expect(compareVersions("1.0.0b", "1.0.0a")).toBe(1);
  });

  it("treats shorter and longer versions as equal if trailing zeros", () => {
    expect(compareVersions("1.0", "1.0.0")).toBe(0);
    expect(compareVersions("1.0.0", "1.0")).toBe(0);
    expect(compareVersions("1.0.0", "1.0.0.0")).toBe(0);
  });

  it("compares numeric segments correctly", () => {
    expect(compareVersions("1.0.9", "1.0.10")).toBe(-1);
    expect(compareVersions("1.0.10", "1.0.9")).toBe(1);
  });

  it("handles date-based versioning", () => {
    expect(compareVersions("2023.12.31", "2024.01.01")).toBe(-1);
    expect(compareVersions("2024.01.01", "2023.12.31")).toBe(1);
  });

  it('handles leading "v" in version strings', () => {
    expect(compareVersions("v1.0.0", "v2.0.0")).toBe(-1);
    expect(compareVersions("v2.0.0", "v1.0.0")).toBe(1);
  });

  it("treats build metadata as equal", () => {
    expect(compareVersions("1.0.0+20130313144700", "1.0.0")).toBe(0);
    expect(compareVersions("1.0.0+exp.sha.5114f85", "1.0.0+21AF26D3")).toBe(0);
  });

  it("treats build metadata as equal even with prerelease", () => {
    expect(compareVersions("1.0.0-alpha+001", "1.0.0-alpha+exp.sha")).toBe(0);
  });

  it("orders prerelease regardless of build metadata", () => {
    // same core, prerelease different, builds ignored
    expect(compareVersions("1.0.0-alpha+001", "1.0.0-beta+exp.sha")).toBe(-1);
    expect(compareVersions("1.0.0-rc+build.1", "1.0.0+build.2")).toBe(-1);
  });

  it("is case-insensitive for pre-release tags", () => {
    expect(compareVersions("1.0.0-Alpha", "1.0.0-alpha")).toBe(0);
    expect(compareVersions("1.0.0-BETA", "1.0.0-beta")).toBe(0);
  });

  it("ignores leading zeros in numeric segments", () => {
    expect(compareVersions("1.01.0", "1.1.0")).toBe(0);
    expect(compareVersions("01.1.0", "1.1.0")).toBe(0);
  });

  // Parenthesized build metadata cases
  it("treats parenthesized build number as metadata (same core)", () => {
    expect(compareVersions("8.0 (build 6300)", "8.0")).toBe(0);
    expect(compareVersions("8.0 (build 6300)", "8.0 (build 7000)")).toBe(0);
  });

  it("compares different core versions ignoring parenthesized build", () => {
    expect(compareVersions("8.1 (build 6300)", "8.0")).toBe(1);
    expect(compareVersions("8.0", "8.1 (build 6300)")).toBe(-1);
    expect(compareVersions("6.1.12 (39163)", "6.1.11 (30000)")).toBe(1);
  });

  it("handles mixed +build and parenthesized build metadata", () => {
    expect(compareVersions("1.0.0+20130313144700", "1.0.0 (build 1234)")).toBe(
      0
    );
    expect(
      compareVersions("2.3.4-beta+exp.sha", "2.3.4-beta (build 9999)")
    ).toBe(0);
  });

  it("handles unexpected parenthesis content as build metadata suffix", () => {
    // ignore any trailing `(build ...)` suffix
    expect(compareVersions("1.2.3 (Build 5)", "1.2.3")).toBe(0);
    expect(compareVersions("1.2.3 (build foo-bar)", "1.2.3")).toBe(0);
  });

  // https://github.com/fleetdm/fleet/issues/42673
  it('strips leading "Build " prefix (Sublime Text/Merge)', () => {
    expect(compareVersions("Build 4200", "4200")).toBe(0);
    expect(compareVersions("Build 2123", "2123")).toBe(0);
    expect(compareVersions("Build 4200", "4199")).toBe(1);
    expect(compareVersions("Build 4200", "4201")).toBe(-1);
  });

  it('strips trailing ".CE" edition suffix (MySQL Workbench)', () => {
    expect(compareVersions("8.0.46.CE", "8.0.46")).toBe(0);
    expect(compareVersions("8.0.46", "8.0.46.CE")).toBe(0);
    expect(compareVersions("8.0.46.CE", "8.0.45")).toBe(1);
  });

  it('strips trailing "-latest" channel tag (Lens)', () => {
    expect(compareVersions("2026.3.251250-latest", "2026.3.251250")).toBe(0);
    expect(compareVersions("2026.3.251250", "2026.3.251250-latest")).toBe(0);
    expect(compareVersions("2026.3.251250-latest", "2026.3.251249")).toBe(1);
  });
});

describe("getUiStatus", () => {
  it("returns 'failed_install_update_available' when failed_install and update available", () => {
    const sw = createMockHostSoftware({
      status: "failed_install",
      package: createMockHostSoftwarePackage({ version: "2.0.0" }), // version higher than installed
    });
    expect(getUiStatus(sw, true)).toBe("failed_install_update_available");
  });
  // As of 4.81 shows install details modal with installed status if versions still present #31663
  // Users can hover over installed in InstallStatusCell for more info to see failure logs in host activity
  it("returns 'failed_install_installed' when failed_install and no update available but there's installed versions", () => {
    const sw = createMockHostSoftware({
      status: "failed_install",
      // version equal to installed version
    });
    expect(getUiStatus(sw, true)).toBe("failed_install_installed");
  });

  it("returns 'skipped_install' when the install was a patch-when-closed skip, even if an update would otherwise apply", () => {
    const sw = createMockHostSoftware({
      status: "failed_install",
      skipped_install: true,
      package: createMockHostSoftwarePackage({ version: "2.0.0" }),
    });
    expect(getUiStatus(sw, true)).toBe("skipped_install");
  });

  it("collapses a patch-when-closed skip back into the failed_install family when suppressed (Self-service view)", () => {
    // With an installer version newer than the installed version, the row would
    // otherwise degrade to failed_install_update_available for admin views;
    // Self-service passes suppressSkippedInstall=true to keep that behavior.
    const sw = createMockHostSoftware({
      status: "failed_install",
      skipped_install: true,
      package: createMockHostSoftwarePackage({ version: "2.0.0" }),
    });
    expect(getUiStatus(sw, true, null, undefined, true)).toBe(
      "failed_install_update_available"
    );
  });

  it("returns 'failed_uninstall_update_available' when failed_uninstall and update available", () => {
    const sw = createMockHostSoftware({
      status: "failed_uninstall",
      package: createMockHostSoftwarePackage({ version: "2.0.0" }), // version higher than installed
    });
    expect(getUiStatus(sw, true)).toBe("failed_uninstall_update_available");
  });
  // As of 4.81 shows install details modal with installed status if versions still present #31663
  // Users can hover over installed in InstallStatusCell for more info to see failure logs in host activity
  it("returns 'failed_uninstall_installed' when failed_uninstall and no update available but there's installed versions", () => {
    const sw = createMockHostSoftware({
      status: "failed_uninstall",
      // version equal to installed version
    });
    expect(getUiStatus(sw, true)).toBe("failed_uninstall_installed");
  });

  it("returns 'updating' if pending_install and update is available, host online", () => {
    const sw = createMockHostSoftware({
      status: "pending_install",
      package: createMockHostSoftwarePackage({ version: "2.0.0" }), // version higher than installed
    });
    expect(getUiStatus(sw, true)).toBe("updating");
  });

  it("returns 'pending_update' if pending_install and update is available, host offline", () => {
    const sw = createMockHostSoftware({
      status: "pending_install",
      package: createMockHostSoftwarePackage({ version: "2.0.0" }), // version higher than installed
    });
    expect(getUiStatus(sw, false)).toBe("pending_update");
  });

  it("returns 'installing' if pending_install and reinstalling, host online", () => {
    const sw = createMockHostSoftware({
      status: "pending_install",
    });
    expect(getUiStatus(sw, true)).toBe("installing");
  });

  it("returns 'pending_install' if pending_install and reinstalling, host offline", () => {
    const sw = createMockHostSoftware({
      status: "pending_install",
    });
    expect(getUiStatus(sw, false)).toBe("pending_install");
  });

  it("returns 'installing' if pending_install and nothing installed, host online", () => {
    const sw = createMockHostSoftware({
      status: "pending_install",
      installed_versions: [],
    });
    expect(getUiStatus(sw, true)).toBe("installing");
  });

  it("returns 'pending_install' if pending_install and nothing installed, host offline", () => {
    const sw = createMockHostSoftware({
      status: "pending_install",
      installed_versions: [],
    });
    expect(getUiStatus(sw, false)).toBe("pending_install");
  });

  it("returns 'uninstalling' if pending_uninstall and host online", () => {
    const sw = createMockHostSoftware({
      status: "pending_uninstall",
    });
    expect(getUiStatus(sw, true)).toBe("uninstalling");
  });

  it("returns 'pending_uninstall' if pending_uninstall and host offline", () => {
    const sw = createMockHostSoftware({
      status: "pending_uninstall",
    });
    expect(getUiStatus(sw, false)).toBe("pending_uninstall");
  });

  it("returns 'update_available' if inventory refresh is newer than last install (host software inventory is up to date, but there's still updates available)", () => {
    const now = new Date();
    const hostSoftwareUpdatedAt = new Date(
      now.getTime() + 60 * 1000
    ).toISOString(); // 1 min after install
    const lastInstallDate = now.toISOString();
    const sw = createMockHostSoftware({
      status: "installed",
      package: createMockHostSoftwarePackage({
        version: "2.0.0",
        last_install: { install_uuid: "abc", installed_at: lastInstallDate },
      }), // newer
    });
    // Simulate inventory updated after install
    expect(getUiStatus(sw, true, hostSoftwareUpdatedAt)).toBe(
      "update_available"
    );
  });

  it("returns 'recently_installed' if status is installed, lastInstallDate newer than hostSoftwareUpdatedAt, and no update", () => {
    const now = new Date();
    const lastInstallDate = new Date(now.getTime() + 60 * 1000).toISOString();
    const hostSoftwareUpdatedAt = now.toISOString();

    // Installed version matches installer version ⇒ not an update
    const sw = createMockHostSoftware({
      status: "installed",
      package: createMockHostSoftwarePackage({
        version: "1.0.0",
        last_install: { install_uuid: "abc", installed_at: lastInstallDate },
      }),
      // installed_versions might still be empty if inventory hasn't updated yet
      installed_versions: [],
    });
    expect(getUiStatus(sw, true, hostSoftwareUpdatedAt)).toBe(
      "recently_installed"
    );
  });

  it("returns 'recently_updated' if status is installed, lastInstallDate newer than hostSoftwareUpdatedAt, AND update was applied", () => {
    const now = new Date();
    const lastInstallDate = new Date(now.getTime() + 60 * 1000).toISOString(); // just after inventory
    const hostSoftwareUpdatedAt = now.toISOString();

    // Installer version is higher (update applied)
    const sw = createMockHostSoftware({
      status: "installed",
      package: createMockHostSoftwarePackage({
        version: "2.0.0",
        last_install: { install_uuid: "abc", installed_at: lastInstallDate },
      }),
      // installed_versions might still show lower version since inventory hasn't updated yet
    });
    expect(getUiStatus(sw, true, hostSoftwareUpdatedAt)).toBe(
      "recently_updated"
    );
  });

  it("returns 'recently_uninstalled' if status is null and lastUninstallDate newer than hostSoftwareUpdatedAt", () => {
    const now = new Date();
    const lastUninstallDate = new Date(now.getTime() + 60 * 1000).toISOString();
    const hostSoftwareUpdatedAt = now.toISOString();

    const sw = createMockHostSoftware({
      status: null,
      package: createMockHostSoftwarePackage({
        // last_uninstall must be present
        last_uninstall: {
          script_execution_id: "def",
          uninstalled_at: lastUninstallDate,
        },
      }),
      // installed_versions might still exist if inventory hasn't updated yet
    });
    expect(getUiStatus(sw, true, hostSoftwareUpdatedAt)).toBe(
      "recently_uninstalled"
    );
  });

  it("does not return 'recently_installed' for tgz_packages even when lastInstallDate is newer than hostSoftwareUpdatedAt", () => {
    const now = new Date();
    const lastInstallDate = new Date(now.getTime() + 60 * 1000).toISOString();
    const hostSoftwareUpdatedAt = now.toISOString();

    const sw = createMockHostSoftware({
      status: "installed",
      source: "tgz_packages",
      // Tarballs never return a version in package, and don't participate in inventory-based checks
      package: createMockHostSoftwarePackage({
        version: undefined,
        last_install: {
          install_uuid: "abc",
          installed_at: lastInstallDate,
        },
      }),
      installed_versions: [], // inventory wouldn't show this anyway for tarballs
    });

    // Even though lastInstallDate is newer than hostSoftwareUpdatedAt,
    // tarballs should not show 'recently_installed' and immediately show 'installed' since they don't participate in inventory-based update checks.
    expect(getUiStatus(sw, true, hostSoftwareUpdatedAt)).toBe("installed");
  });

  it("does not return 'recently_uninstalled' for tgz_packages even when lastUninstallDate is newer than hostSoftwareUpdatedAt", () => {
    const now = new Date();
    const lastUninstallDate = new Date(now.getTime() + 60 * 1000).toISOString();
    const hostSoftwareUpdatedAt = now.toISOString();

    const sw = createMockHostSoftware({
      status: null,
      source: "tgz_packages",
      // Tarballs never return a version in package, and don't participate in inventory-based checks
      package: createMockHostSoftwarePackage({
        version: undefined,
        last_uninstall: {
          script_execution_id: "def",
          uninstalled_at: lastUninstallDate,
        },
      }),
      installed_versions: [],
    });

    // Even though lastUninstallDate is newer than hostSoftwareUpdatedAt,
    // tarballs should not show 'recently_uninstalled' and immediately show 'uninstalled' since they don't participate in inventory-based update checks.
    expect(getUiStatus(sw, true, hostSoftwareUpdatedAt)).toBe("uninstalled");
  });

  // Extra verification: recently_uninstalled takes precedence over update_available
  it("does NOT return 'update_available' if status is null and recently uninstalled, even if update available", () => {
    const now = new Date();
    const lastUninstallDate = new Date(now.getTime() + 60 * 1000).toISOString();
    const hostSoftwareUpdatedAt = now.toISOString();

    // installed_versions has older version than installerVersion!
    const sw = createMockHostSoftware({
      status: null,
      package: createMockHostSoftwarePackage({
        version: "2.0.0",
        last_uninstall: {
          script_execution_id: "def",
          uninstalled_at: lastUninstallDate,
        },
      }),
    });
    expect(getUiStatus(sw, true, hostSoftwareUpdatedAt)).toBe(
      "recently_uninstalled"
    );
  });

  // Extra negative case: If uninstalled, but not "recently" compared to inventory, falls back to "uninstalled"
  it("returns 'uninstalled' if status is null, uninstall is older than inventory refresh", () => {
    const now = new Date();
    const lastUninstallDate = now.toISOString();
    const hostSoftwareUpdatedAt = new Date(
      now.getTime() + 60 * 1000
    ).toISOString(); // Inventory more recent

    const sw = createMockHostSoftware({
      status: null,
      package: createMockHostSoftwarePackage({
        last_uninstall: {
          script_execution_id: "def",
          uninstalled_at: lastUninstallDate,
        },
      }),
      installed_versions: [],
    });
    expect(getUiStatus(sw, true, hostSoftwareUpdatedAt)).toBe("uninstalled");
  });

  // Tarball packages (tgz_packages) are not tracked in software inventory
  // so they should return 'installed' if their status is installed.
  it("returns 'installed' for tgz_packages with status installed", () => {
    const sw = createMockHostSoftware({
      status: "installed",
      source: "tgz_packages",
    });
    expect(getUiStatus(sw, true)).toBe("installed");
  });

  it("returns 'installed' for regular package, installed and versions match", () => {
    const sw = createMockHostSoftware({
      status: "installed",
    });
    expect(getUiStatus(sw, true)).toBe("installed");
  });
  it("returns 'installed' for regular package, no installed versions present", () => {
    const sw = createMockHostSoftware({
      status: "installed",
      installed_versions: null,
    });
    expect(getUiStatus(sw, true)).toBe("installed");
  });

  it("returns 'installed' for regular package, installed version higher than library version", () => {
    const sw = createMockHostSoftware({
      status: "installed",
      package: createMockHostSoftwarePackage({ version: "0.1.0" }), // version lower than installed
    });
    expect(getUiStatus(sw, true)).toBe("installed");
  });

  it("returns 'uninstalled' if no conditions match", () => {
    const sw = createMockHostSoftware({
      status: null,
      installed_versions: [],
    });
    expect(getUiStatus(sw, true)).toBe("uninstalled");
  });

  describe("Script packages UI statuses (no uninstall script)", () => {
    const scriptOnlyPackage = createMockHostSoftwarePackage({
      has_uninstall_script: false,
    });

    it("returns 'failed_script' when status is failed_install and isScriptPackage", () => {
      const sw = createMockHostSoftware({
        status: "failed_install",
        source: "sh_packages",
        package: scriptOnlyPackage,
      });
      expect(getUiStatus(sw, true)).toBe("failed_script");
    });

    it("returns 'running_script' when status is pending_install, isScriptPackage and host online", () => {
      const sw = createMockHostSoftware({
        status: "pending_install",
        source: "sh_packages",
        package: scriptOnlyPackage,
      });
      expect(getUiStatus(sw, true)).toBe("running_script");
    });

    it("returns 'pending_script' when status is pending_install, isScriptPackage and host offline", () => {
      const sw = createMockHostSoftware({
        status: "pending_install",
        source: "sh_packages",
        package: scriptOnlyPackage,
      });
      expect(getUiStatus(sw, false)).toBe("pending_script");
    });

    it("returns 'ran_script' when status is installed and isScriptPackage", () => {
      const sw = createMockHostSoftware({
        status: "installed",
        source: "sh_packages",
        package: scriptOnlyPackage,
      });
      expect(getUiStatus(sw, true)).toBe("ran_script");
    });

    it("returns 'never_ran_script' when status is null and isScriptPackage", () => {
      const sw = createMockHostSoftware({
        status: null,
        source: "sh_packages",
        package: scriptOnlyPackage,
      });
      expect(getUiStatus(sw, true)).toBe("never_ran_script");
    });
  });

  describe("Script packages with uninstall script use install statuses", () => {
    const scriptPackageWithUninstall = createMockHostSoftwarePackage({
      has_uninstall_script: true,
    });

    it("returns 'installed' (not 'ran_script') when a script-only package with an uninstall script is installed", () => {
      const sw = createMockHostSoftware({
        status: "installed",
        source: "ps1_packages",
        package: scriptPackageWithUninstall,
        installed_versions: null,
      });
      expect(getUiStatus(sw, true)).toBe("installed");
    });

    it("returns 'failed_install' (not 'failed_script') when a script-only package with an uninstall script fails to install", () => {
      const sw = createMockHostSoftware({
        status: "failed_install",
        source: "ps1_packages",
        package: scriptPackageWithUninstall,
        installed_versions: null,
      });
      expect(getUiStatus(sw, true)).toBe("failed_install");
    });

    it("returns 'installing' (not 'running_script') when a script-only package with an uninstall script is pending on an online host", () => {
      const sw = createMockHostSoftware({
        status: "pending_install",
        source: "ps1_packages",
        package: scriptPackageWithUninstall,
        installed_versions: null,
      });
      expect(getUiStatus(sw, true)).toBe("installing");
    });

    it("returns 'uninstalled' (not 'never_ran_script') when a script-only package with an uninstall script has no install record", () => {
      const sw = createMockHostSoftware({
        status: null,
        source: "sh_packages",
        package: scriptPackageWithUninstall,
        installed_versions: null,
      });
      expect(getUiStatus(sw, true)).toBe("uninstalled");
    });

    it("returns 'failed_install' (not 'failed_install_installed') when installed_versions is an empty array", () => {
      const sw = createMockHostSoftware({
        status: "failed_install",
        source: "ps1_packages",
        package: scriptPackageWithUninstall,
        installed_versions: [],
      });
      expect(getUiStatus(sw, true)).toBe("failed_install");
    });

    it("returns 'failed_uninstall' (not 'failed_uninstall_installed') when installed_versions is an empty array", () => {
      const sw = createMockHostSoftware({
        status: "failed_uninstall",
        source: "ps1_packages",
        package: scriptPackageWithUninstall,
        installed_versions: [],
      });
      expect(getUiStatus(sw, true)).toBe("failed_uninstall");
    });
  });

  describe("fleetd's own copies under /opt/orbit", () => {
    const fmaCopy = {
      version: "3.1.1",
      bundle_identifier: "au.csiro.dialog",
      vulnerabilities: null,
      installed_paths: ["/Library/Application Support/Dialog/Dialog.app"],
    };
    const fleetdCopy = {
      version: "2.5.6",
      bundle_identifier: "au.csiro.dialog",
      vulnerabilities: null,
      installed_paths: ["/opt/orbit/bin/swiftDialog/macos/stable/Dialog.app"],
    };
    const swiftDialog = (
      overrides: Parameters<typeof createMockHostSoftware>[0]
    ) =>
      createMockHostSoftware({
        name: "Dialog.app",
        bundle_identifier: "au.csiro.dialog",
        package: createMockHostSoftwarePackage({
          version: "3.1.1",
          last_install: null,
        }),
        installed_versions: [fmaCopy, fleetdCopy],
        ...overrides,
      });

    it("returns 'installed', not 'update_available', when only fleetd's copy is older", () => {
      expect(getUiStatus(swiftDialog({ status: "installed" }), true)).toBe(
        "installed"
      );
    });

    it("returns 'installed' when the app was installed outside Fleet and only fleetd's copy is older", () => {
      expect(getUiStatus(swiftDialog({ status: null }), true)).toBe(
        "installed"
      );
    });

    it("returns 'installing', not 'updating', when only fleetd's copy is older", () => {
      expect(
        getUiStatus(swiftDialog({ status: "pending_install" }), true)
      ).toBe("installing");
    });

    it("returns 'failed_install_installed' when only fleetd's copy is older", () => {
      expect(getUiStatus(swiftDialog({ status: "failed_install" }), true)).toBe(
        "failed_install_installed"
      );
    });

    it("returns 'uninstalled' when fleetd's copy is the only one", () => {
      expect(
        getUiStatus(
          swiftDialog({ status: null, installed_versions: [fleetdCopy] }),
          true
        )
      ).toBe("uninstalled");
    });

    it("still returns 'update_available' when a copy outside /opt/orbit is older", () => {
      expect(
        getUiStatus(
          swiftDialog({
            status: "installed",
            installed_versions: [{ ...fmaCopy, version: "3.0.0" }, fleetdCopy],
          }),
          true
        )
      ).toBe("update_available");
    });

    it("counts a version found both inside and outside /opt/orbit", () => {
      expect(
        getUiStatus(
          swiftDialog({
            status: "installed",
            installed_versions: [
              {
                ...fleetdCopy,
                installed_paths: [
                  ...fleetdCopy.installed_paths,
                  "/Applications/Dialog.app",
                ],
              },
            ],
          }),
          true
        )
      ).toBe("update_available");
    });
  });
});

describe("getStatusInstalledVersions", () => {
  const withPaths = (installed_paths: string[]) => ({
    ...DEFAULT_INSTALLED_VERSION,
    installed_paths,
  });

  it("keeps null and empty inventory as is", () => {
    expect(
      getStatusInstalledVersions(
        createMockHostSoftware({ installed_versions: null })
      )
    ).toBeNull();
    expect(
      getStatusInstalledVersions(
        createMockHostSoftware({ installed_versions: [] })
      )
    ).toEqual([]);
  });

  it("drops only versions whose paths are all under /opt/orbit/", () => {
    const fleetdOnly = withPaths(["/opt/orbit/bin/app/App.app"]);
    const mixed = withPaths([
      "/opt/orbit/bin/app/App.app",
      "/Applications/App.app",
    ]);
    const sibling = withPaths(["/opt/orbit-other/App.app"]);
    const noPaths = withPaths([]);
    expect(
      getStatusInstalledVersions(
        createMockHostSoftware({
          installed_versions: [fleetdOnly, mixed, sibling, noPaths],
        })
      )
    ).toEqual([mixed, sibling, noPaths]);
  });
});

describe("getSoftwareSubheader", () => {
  test("iOS device, MDM status 'On (personal)', my device page", () => {
    const result = getSoftwareSubheader({
      platform: "ios",
      hostMdmEnrollmentStatus: "On (personal)",
      isMyDevicePage: true,
    });
    expect(result).toBe(
      "Software installed on your work profile (Managed Apple Account)."
    );
  });

  test("iOS device, MDM status 'On (personal)', NOT my device page", () => {
    const result = getSoftwareSubheader({
      platform: "ios",
      hostMdmEnrollmentStatus: "On (personal)",
      isMyDevicePage: false,
    });
    expect(result).toBe(
      "Software installed on work profile (Managed Apple Account)."
    );
  });

  test("iOS device, MDM status 'On (manual - personal)'", () => {
    const result = getSoftwareSubheader({
      platform: "ios",
      hostMdmEnrollmentStatus: "On (manual - personal)",
      isMyDevicePage: false,
    });
    expect(result).toBe(
      "Software installed by Fleet. Built-in apps (e.g. Calculator) and apps installed by the end user aren't included."
    );
  });

  test("iOS device, MDM status 'On (manual)', my device page", () => {
    const result = getSoftwareSubheader({
      platform: "ios",
      hostMdmEnrollmentStatus: "On (manual)",
      isMyDevicePage: true,
    });
    expect(result).toBe(
      "Software installed by Fleet. Built-in apps (e.g. Calculator) and apps installed by the end user aren't included."
    );
  });

  test("iOS device, MDM status 'On (manual)', NOT my device page", () => {
    const result = getSoftwareSubheader({
      platform: "ios",
      hostMdmEnrollmentStatus: "On (manual)",
      isMyDevicePage: false,
    });
    expect(result).toBe(
      "Software installed by Fleet. Built-in apps (e.g. Calculator) and apps installed by the end user aren't included."
    );
  });

  test("iOS device, MDM status not special, my device page", () => {
    const result = getSoftwareSubheader({
      platform: "ios",
      hostMdmEnrollmentStatus: "Off",
      isMyDevicePage: true,
    });
    expect(result).toBe("Software installed on your device.");
  });

  test("iOS device, MDM status not special, NOT my device page", () => {
    const result = getSoftwareSubheader({
      platform: "ios",
      hostMdmEnrollmentStatus: "Off",
      isMyDevicePage: false,
    });
    expect(result).toBe("Software installed on this host.");
  });

  test("default (NOT iOS device) my device page", () => {
    const result = getSoftwareSubheader({
      platform: "windows",
      hostMdmEnrollmentStatus: "Off",
      isMyDevicePage: true,
    });
    expect(result).toBe("Software installed on your device.");
  });

  test("default (NOT iOS device) NOT my device page", () => {
    const result = getSoftwareSubheader({
      platform: "windows",
      hostMdmEnrollmentStatus: "Off",
      isMyDevicePage: false,
    });
    expect(result).toBe("Software installed on this host.");
  });
});

describe("getHostSoftwareLocationPath", () => {
  const base = {
    pathname: "/hosts/1/software",
    query: "",
    orderKey: "name",
    orderDirection: "asc",
    page: 0,
  };
  const typesParam = (path: string) =>
    new URL(path, "http://fleet").searchParams.get("types");

  it("writes a cleared selection on a macOS host as types=none", () => {
    expect(
      typesParam(
        getHostSoftwareLocationPath({
          ...base,
          platform: "darwin",
          filters: { types: [] },
        })
      )
    ).toBe("none");
  });

  it("omits types for a cleared selection on other platforms", () => {
    expect(
      typesParam(
        getHostSoftwareLocationPath({
          ...base,
          platform: "windows",
          filters: { types: [] },
        })
      )
    ).toBeNull();
  });

  it("writes selected types sorted", () => {
    expect(
      typesParam(
        getHostSoftwareLocationPath({
          ...base,
          platform: "darwin",
          filters: { types: ["macos_app", "chrome_extension"] },
        })
      )
    ).toBe("chrome_extension,macos_app");
  });
});

describe("isDefaultTypeSelection", () => {
  it("is true for a macOS host with only macOS app selected", () => {
    expect(isDefaultTypeSelection("darwin", { types: ["macos_app"] })).toBe(
      true
    );
  });

  it("is false once another type is selected", () => {
    expect(
      isDefaultTypeSelection("darwin", {
        types: ["macos_app", "chrome_extension"],
      })
    ).toBe(false);
  });

  it.each([
    { name: "vulnerable", filter: { vulnerable: true } },
    { name: "AI tools", filter: { aiTool: true } },
  ])("is false when the $name filter is on", ({ filter }) => {
    expect(
      isDefaultTypeSelection("darwin", { types: ["macos_app"], ...filter })
    ).toBe(false);
  });

  it("is false when the selection was cleared", () => {
    expect(isDefaultTypeSelection("darwin", { types: [] })).toBe(false);
    expect(isDefaultTypeSelection("darwin", {})).toBe(false);
  });

  it("is false on other platforms", () => {
    expect(isDefaultTypeSelection("windows", { types: ["macos_app"] })).toBe(
      false
    );
  });
});

describe("getInstallerActionButtonConfig", () => {
  it("returns 'Update' for a skipped_install row (a deferred update)", () => {
    expect(
      getInstallerActionButtonConfig("install", "skipped_install")
    ).toEqual({ text: "Update", icon: "update" });
  });

  it.each([
    { status: "failed_script" as const, text: "Retry" },
    { status: "ran_script" as const, text: "Rerun" },
  ])("returns the retry icon for $status", ({ status, text }) => {
    expect(getInstallerActionButtonConfig("install", status)).toEqual({
      text,
      icon: "retry",
    });
  });
});
