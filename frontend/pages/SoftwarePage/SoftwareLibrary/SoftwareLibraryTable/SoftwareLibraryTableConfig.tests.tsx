import { screen } from "@testing-library/react";
import React from "react";

import {
  createMockAppStoreAppVersionAndroid,
  createMockAppStoreAppVersionIos,
  createMockAppStoreAppVersionMsStore,
  createMockSoftwarePackage,
  createMockSoftwareTitle,
} from "__mocks__/softwareMock";
import { createCustomRenderer, createMockRouter } from "test/test-utils";

import generateTableHeaders from "./SoftwareLibraryTableConfig";

const mockRouter = createMockRouter();

describe("SoftwareLibraryTableConfig", () => {
  const headers = generateTableHeaders(mockRouter, 1);

  it("generates the correct column headers", () => {
    const headerNames = headers.map((h) => {
      if (typeof h.Header === "string") return h.Header;
      return h.accessor;
    });

    expect(headerNames).toEqual([
      "name",
      "Installed version",
      "Library version",
      "Type",
      "hosts_count",
      "",
    ]);
  });

  it("has 'Installed version' instead of 'Version'", () => {
    const installedVersionCol = headers.find(
      (h) => typeof h.Header === "string" && h.Header === "Installed version"
    );
    const plainVersionCol = headers.find(
      (h) => typeof h.Header === "string" && h.Header === "Version"
    );

    expect(installedVersionCol).toBeDefined();
    expect(plainVersionCol).toBeUndefined();
  });

  it("has a Library version column", () => {
    const libraryVersionCol = headers.find((h) => h.id === "library_version");
    expect(libraryVersionCol).toBeDefined();
  });

  it("does not have a Vulnerabilities column", () => {
    const vulnCol = headers.find(
      (h) => typeof h.Header === "string" && h.Header === "Vulnerabilities"
    );
    expect(vulnCol).toBeUndefined();
  });

  it("disables sorting on Installed version, Library version, and Type", () => {
    const nonSortable = headers.filter((h) => h.disableSortBy === true);
    const nonSortableKeys = nonSortable.map(
      (h) => (typeof h.Header === "string" ? h.Header : h.id) || h.accessor
    );

    expect(nonSortableKeys).toContain("Installed version");
    expect(nonSortableKeys).toContain("Library version");
    expect(nonSortableKeys).toContain("Type");
  });

  describe("Library version column", () => {
    const render = createCustomRenderer({ withBackendMock: true });
    // The Library version column is identified by `id` (not `accessor`), so
    // its union-type doesn't expose `Cell` directly — cast through `unknown`
    // to pull the render function out for a focused unit test.
    const libraryVersionCol = (headers.find(
      (h) => h.id === "library_version"
    ) as unknown) as {
      Cell: React.ComponentType<{
        row: { original: ReturnType<typeof createMockSoftwareTitle> };
      }>;
    };
    const LibraryVersionCell = libraryVersionCol.Cell;

    it("renders 'Latest' for Microsoft Store (Windows) app store titles", () => {
      const title = createMockSoftwareTitle({
        packages: null,
        app_store_apps: [
          createMockAppStoreAppVersionMsStore({ version: "ignored-by-ui" }),
        ],
      });
      render(<LibraryVersionCell row={{ original: title }} />);
      expect(screen.getByText("Latest")).toBeInTheDocument();
    });

    it("renders the raw store version for Apple VPP titles", () => {
      const title = createMockSoftwareTitle({
        packages: null,
        app_store_apps: [createMockAppStoreAppVersionIos({ version: "1.2.3" })],
      });
      render(<LibraryVersionCell row={{ original: title }} />);
      expect(screen.getByText("1.2.3")).toBeInTheDocument();
    });

    it("renders the raw store version for Android Play Store titles", () => {
      const title = createMockSoftwareTitle({
        packages: null,
        app_store_apps: [
          createMockAppStoreAppVersionAndroid({ version: "7.8.9" }),
        ],
      });
      render(<LibraryVersionCell row={{ original: title }} />);
      expect(screen.getByText("7.8.9")).toBeInTheDocument();
    });
  });

  it("shows the automatic install indicator when only a later package has automatic_install_policies", () => {
    const title = createMockSoftwareTitle({
      app_store_apps: null,
      packages: [
        createMockSoftwarePackage({
          installer_id: 1,
          automatic_install_policies: null,
        }),
        createMockSoftwarePackage({
          installer_id: 2,
          automatic_install_policies: [
            { id: 1, name: "Install it", type: "dynamic" },
          ],
        }),
      ],
    });
    const nameColumn = headers.find((h) => h.accessor === "name");
    const NameCell = nameColumn?.Cell as React.ComponentType<{
      row: { original: typeof title };
    }>;
    const render = createCustomRenderer({ withBackendMock: true });

    render(<NameCell row={{ original: title }} />);

    expect(screen.getByTestId("install-auto-icon")).toBeInTheDocument();
  });
});
