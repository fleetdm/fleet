import { screen, waitFor, within } from "@testing-library/react";
import { noop } from "lodash";
import React from "react";

import {
  createMockSoftwarePackage,
  createMockSoftwarePackageIos,
  createMockSoftwareTitle,
} from "__mocks__/softwareMock";
import { createCustomRenderer } from "test/test-utils";

import InstallSoftwareTable from "./InstallSoftwareTable";

const TITLES = [
  createMockSoftwareTitle({
    id: 1,
    name: "coda",
    display_name: "Superhuman Docs",
  }),
  createMockSoftwareTitle({
    id: 2,
    name: "GUI.delta.guard",
    display_name: "Delta Guard",
  }),
  createMockSoftwareTitle({ id: 3, name: "mmm-no-display-name" }),
];

const EXPECTED_ORDER = [
  "Delta Guard",
  "mmm-no-display-name",
  "Superhuman Docs",
];

const renderTable = (
  softwareTitles = TITLES,
  platform: "macos" | "ios" | "windows" = "macos"
) => {
  const render = createCustomRenderer({ withBackendMock: true });
  return render(
    <InstallSoftwareTable
      softwareTitles={softwareTitles}
      onChangeSoftwareSelect={noop}
      platform={platform}
    />
  );
};

const renderedNames = () =>
  screen
    .getAllByRole("row")
    .slice(1)
    .map((row) => EXPECTED_ORDER.find((n) => row.textContent?.includes(n)));

describe("InstallSoftwareTable", () => {
  it("distinguishes script packages beside their selection checkboxes", () => {
    renderTable([
      createMockSoftwareTitle({
        id: 1,
        name: "hello",
        source: "py_packages",
        packages: [createMockSoftwarePackage({ name: "hello.py" })],
      }),
      createMockSoftwareTitle({
        id: 2,
        name: "hello",
        source: "sh_packages",
        packages: [createMockSoftwarePackage({ name: "hello.sh" })],
      }),
    ]);

    expect(
      screen.getByRole("row", { name: /hello \(hello\.py\)/ })
    ).toBeInTheDocument();
    expect(
      screen.getByRole("row", { name: /hello \(hello\.sh\)/ })
    ).toBeInTheDocument();
  });

  it("sorts rows by display name, falling back to the title name", () => {
    renderTable();

    expect(renderedNames()).toEqual(EXPECTED_ORDER);
  });

  it("searches by display name", async () => {
    const { user } = renderTable();
    const search = screen.getByPlaceholderText(/search/i);

    await user.type(search, "Superhuman");
    await waitFor(() => expect(renderedNames()).toEqual(["Superhuman Docs"]));

    await user.clear(search);
    await waitFor(() => expect(renderedNames()).toEqual(EXPECTED_ORDER));
  });

  it("searches by the underlying title name", async () => {
    const { user } = renderTable();

    await user.type(screen.getByPlaceholderText(/search/i), "coda");

    await waitFor(() => expect(renderedNames()).toEqual(["Superhuman Docs"]));
  });

  it("checks a title when a package other than the first installs during setup", () => {
    renderTable([
      createMockSoftwareTitle({
        id: 1,
        name: "hello",
        packages: [
          createMockSoftwarePackage(),
          createMockSoftwarePackage({ install_during_setup: true }),
        ],
      }),
    ]);

    expect(
      within(screen.getByRole("row", { name: /hello/ })).getByRole("checkbox")
    ).toBeChecked();
  });

  it("checks an in-house iOS title that installs during setup", () => {
    renderTable(
      [
        createMockSoftwareTitle({
          id: 1,
          name: "hello",
          packages: [
            createMockSoftwarePackageIos({ install_during_setup: true }),
          ],
        }),
      ],
      "ios"
    );

    expect(
      within(screen.getByRole("row", { name: /hello/ })).getByRole("checkbox")
    ).toBeChecked();
  });

  it("explains that the first-added version installs on Windows", () => {
    renderTable(TITLES, "windows");

    expect(
      screen.getByText(
        "Policies are checked before install for custom packages and Fleet-maintained apps. Currently, custom targets (labels) don't apply during setup experience, so the first-added version will always be installed."
      )
    ).toBeInTheDocument();
  });
});
