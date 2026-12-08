import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { noop } from "lodash";
import React from "react";

import createMockHost from "__mocks__/hostMock";
import { HostStatus, IHost } from "interfaces/host";
import { generateTableHeaders as generateLabelTableHeaders } from "pages/labels/components/ManualLabelForm/LabelHostTargetTableConfig";

import TargetsInput from "./TargetsInput";
import {
  generateTableHeaders,
  ITargestInputHostTableConfig,
} from "./TargetsInputHostsTableConfig";

// Selected hosts match the search on the client, so they need a hostname too.
const SELECTED_HOST = createMockHost({
  id: 1,
  hostname: "selectedHost",
  display_name: "selectedHost",
});
const OTHER_SELECTED_HOST = createMockHost({
  id: 2,
  hostname: "otherSelectedMac",
  display_name: "otherSelectedMac",
});
const UNSELECTED_HOST = createMockHost({ id: 3, display_name: "resultHost" });
const OLDER_UNSELECTED_HOST = createMockHost({
  id: 4,
  display_name: "olderResultHost",
});
const LAST_SELECTED_HOST = createMockHost({
  id: 5,
  hostname: "lastSelectedHost",
  display_name: "lastSelectedHost",
});

// Truncating cells repeat their text in a tooltip, so match the cell text only.
const getHostCell = (name: string) =>
  screen.getByText(name, { selector: ".data-table__tooltip-truncated-text" });
const queryHostCell = (name: string) =>
  screen.queryByText(name, { selector: ".data-table__tooltip-truncated-text" });
const getHostRow = (name: string) =>
  getHostCell(name).closest("tr") as HTMLElement;

describe("TargetsInput", () => {
  it("renders the table based on the custom configuration passed in", () => {
    const testHosts: IHost[] = [
      createMockHost({
        display_name: "testHost",
        public_ip: "123.456.789.0",
        computer_name: "testName",
      }),
    ];

    const testTableConfig: ITargestInputHostTableConfig[] = [
      {
        Header: "Name",
        accessor: "display_name",
      },
      {
        Header: "IP Address",
        accessor: "public_ip",
      },
    ];

    render(
      <TargetsInput
        searchText="test"
        searchResults={testHosts}
        isTargetsLoading={false}
        hasFetchError={false}
        targetedHosts={[]}
        tableConfig={testTableConfig}
        setSearchText={noop}
        handleRowSelect={noop}
        handleRowRemove={noop}
      />
    );

    expect(screen.getByText("Name")).toBeInTheDocument();
    expect(screen.getByText("IP Address")).toBeInTheDocument();
    expect(screen.getByText("testHost")).toBeInTheDocument();
    expect(screen.getByText("123.456.789.0")).toBeInTheDocument();
    expect(screen.queryByText("testName")).not.toBeInTheDocument();
  });

  it("shows only the selected hosts, each with a remove button, when not searching", () => {
    render(
      <TargetsInput
        searchText=""
        searchResults={[UNSELECTED_HOST]}
        isTargetsLoading={false}
        hasFetchError={false}
        targetedHosts={[SELECTED_HOST, OTHER_SELECTED_HOST]}
        tableConfig={generateTableHeaders()}
        setSearchText={noop}
        handleRowSelect={noop}
        handleRowRemove={noop}
      />
    );

    expect(getHostCell("selectedHost")).toBeInTheDocument();
    expect(getHostCell("otherSelectedMac")).toBeInTheDocument();
    expect(queryHostCell("resultHost")).not.toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Remove" })).toHaveLength(2);
  });

  it("lists the hosts that can be added, then the selected hosts that match, with a remove button only on selected ones", () => {
    render(
      <TargetsInput
        searchText="host"
        // Server order, newest first. A selected host in the results is
        // listed once, with the selected ones.
        searchResults={[SELECTED_HOST, UNSELECTED_HOST, OLDER_UNSELECTED_HOST]}
        isTargetsLoading={false}
        hasFetchError={false}
        targetedHosts={[SELECTED_HOST, OTHER_SELECTED_HOST, LAST_SELECTED_HOST]}
        tableConfig={generateTableHeaders()}
        setSearchText={noop}
        handleRowSelect={noop}
        handleRowRemove={noop}
      />
    );

    // Selected hosts that don't match the search are left out.
    expect(queryHostCell("otherSelectedMac")).not.toBeInTheDocument();
    expect(
      screen
        .getAllByRole("row")
        .slice(1)
        .map(
          (row) =>
            row.querySelector(".data-table__tooltip-truncated-text")
              ?.textContent
        )
    ).toEqual([
      "olderResultHost",
      "resultHost",
      "lastSelectedHost",
      "selectedHost",
    ]);

    const selectedRow = getHostRow("selectedHost");
    const unselectedRow = getHostRow("resultHost");
    expect(
      within(selectedRow).getByRole("button", { name: "Remove" })
    ).toBeInTheDocument();
    expect(
      within(unselectedRow).queryByRole("button", { name: "Remove" })
    ).not.toBeInTheDocument();
    // Only rows that add a host on Enter are tab stops.
    expect(selectedRow).toHaveAttribute("tabindex", "-1");
    expect(unselectedRow).toHaveAttribute("tabindex", "0");
  });

  it("adds an unselected host on click, and removes a selected one only with its remove button", async () => {
    const handleRowSelect = jest.fn();
    const handleRowRemove = jest.fn();
    render(
      <TargetsInput
        searchText="host"
        searchResults={[UNSELECTED_HOST]}
        isTargetsLoading={false}
        hasFetchError={false}
        targetedHosts={[SELECTED_HOST]}
        tableConfig={generateTableHeaders()}
        setSearchText={noop}
        handleRowSelect={handleRowSelect}
        handleRowRemove={handleRowRemove}
      />
    );

    await userEvent.click(getHostCell("selectedHost"));
    expect(handleRowSelect).not.toHaveBeenCalled();

    await userEvent.click(screen.getByRole("button", { name: "Remove" }));
    expect(handleRowRemove).toHaveBeenCalledTimes(1);
    expect(handleRowRemove).toHaveBeenCalledWith(
      expect.objectContaining({ original: SELECTED_HOST })
    );
    expect(handleRowSelect).not.toHaveBeenCalled();

    await userEvent.click(getHostCell("resultHost"));
    expect(handleRowSelect).toHaveBeenCalledTimes(1);
    expect(handleRowSelect).toHaveBeenCalledWith(
      expect.objectContaining({ original: UNSELECTED_HOST })
    );
  });

  it("starts each search unsorted, and the selected hosts keep their sort", async () => {
    const selected = ["a", "c", "b"].map((letter, i) =>
      createMockHost({
        id: i + 1,
        hostname: `${letter}-selected-host`,
        display_name: `${letter}-selected`,
      })
    );
    const result = createMockHost({ id: 9, display_name: "z-result" });
    const rowNames = () =>
      screen
        .getAllByRole("row")
        .slice(1)
        .map(
          (row) =>
            row.querySelector(".data-table__tooltip-truncated-text")
              ?.textContent
        );
    const renderWithSearch = (searchText: string) => (
      <TargetsInput
        searchText={searchText}
        searchResults={[result]}
        isTargetsLoading={false}
        hasFetchError={false}
        targetedHosts={selected}
        tableConfig={generateTableHeaders()}
        setSearchText={noop}
        handleRowSelect={noop}
        handleRowRemove={noop}
      />
    );
    const { rerender } = render(renderWithSearch(""));
    // Twice, for a descending sort.
    await userEvent.click(screen.getByRole("button", { name: "Host" }));
    await userEvent.click(screen.getByRole("button", { name: "Host" }));
    expect(rowNames()).toEqual(["c-selected", "b-selected", "a-selected"]);

    // Unsorted: a sort carried over would order these by name.
    rerender(renderWithSearch("host"));
    expect(rowNames()).toEqual([
      "z-result",
      "b-selected",
      "c-selected",
      "a-selected",
    ]);

    rerender(renderWithSearch(""));
    expect(rowNames()).toEqual(["c-selected", "b-selected", "a-selected"]);
  });

  it("pages the search rows 20 at a time, and a new search starts on the first page", async () => {
    // Only selected hosts match: the search found nothing to add.
    const noResults: IHost[] = [];
    const selectedHosts = Array.from({ length: 25 }, (_, i) =>
      createMockHost({
        id: i + 1,
        hostname: `match-${i + 1}`,
        display_name: `match-${i + 1}`,
      })
    );
    const renderWithSearch = (
      searchText: string,
      disablePagination = false
    ) => (
      <TargetsInput
        searchText={searchText}
        searchResults={noResults}
        disablePagination={disablePagination}
        isTargetsLoading={false}
        hasFetchError={false}
        targetedHosts={selectedHosts}
        tableConfig={generateTableHeaders()}
        setSearchText={noop}
        handleRowSelect={noop}
        handleRowRemove={noop}
      />
    );
    const { rerender } = render(renderWithSearch("match"));

    expect(screen.queryByText("No matching hosts")).not.toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Remove" })).toHaveLength(20);
    await userEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(screen.getAllByRole("button", { name: "Remove" })).toHaveLength(5);

    // A re-render with the same search keeps the page.
    rerender(renderWithSearch("match"));
    expect(screen.getAllByRole("button", { name: "Remove" })).toHaveLength(5);

    rerender(renderWithSearch("match-"));
    expect(screen.getAllByRole("button", { name: "Remove" })).toHaveLength(20);

    // The live report picker disables paging for both lists.
    rerender(renderWithSearch("match-", true));
    expect(screen.getAllByRole("button", { name: "Remove" })).toHaveLength(25);
    expect(
      screen.queryByRole("button", { name: "Next" })
    ).not.toBeInTheDocument();
  });

  describe("truncated host name tooltip", () => {
    // jsdom has no layout, so report the text as wider than its box.
    beforeEach(() => {
      jest
        .spyOn(HTMLElement.prototype, "scrollWidth", "get")
        .mockReturnValue(500);
    });
    afterEach(() => {
      jest.restoreAllMocks();
    });

    it.each<[string, () => ITargestInputHostTableConfig[], HostStatus]>([
      [
        "report and policy picker, offline host",
        generateTableHeaders,
        "offline",
      ],
      ["report and policy picker, online host", generateTableHeaders, "online"],
      ["label forms", generateLabelTableHeaders, "offline"],
    ])(
      "doesn't add the host when the tooltip is clicked (%s)",
      async (_, columns, status) => {
        const handleRowSelect = jest.fn();
        render(
          <TargetsInput
            searchText="host"
            searchResults={[
              createMockHost({ id: 3, display_name: "resultHost", status }),
            ]}
            isTargetsLoading={false}
            hasFetchError={false}
            targetedHosts={[]}
            tableConfig={columns()}
            setSearchText={noop}
            handleRowSelect={handleRowSelect}
            handleRowRemove={noop}
          />
        );

        await userEvent.hover(getHostCell("resultHost"));
        const tooltip = await screen.findByRole("tooltip");
        expect(tooltip).toHaveTextContent("resultHost");
        await userEvent.click(tooltip);
        expect(handleRowSelect).not.toHaveBeenCalled();
      }
    );
  });

  it("doesn't add a host from the previous results while a new search loads", async () => {
    const handleRowSelect = jest.fn();
    render(
      <TargetsInput
        searchText="host"
        searchResults={[UNSELECTED_HOST]}
        isTargetsLoading
        hasFetchError={false}
        targetedHosts={[]}
        tableConfig={generateTableHeaders()}
        setSearchText={noop}
        handleRowSelect={handleRowSelect}
        handleRowRemove={noop}
      />
    );

    const row = getHostRow("resultHost");
    expect(row).toHaveAttribute("tabindex", "-1");
    row.focus();
    await userEvent.keyboard("{Enter}");
    expect(handleRowSelect).not.toHaveBeenCalled();
  });

  it.each([
    [9, 9, false],
    [10, 2341, true],
  ])(
    "shows the search limit hint only when results are capped (%i of %i hosts)",
    (count, totalHosts, shouldShow) => {
      const hosts = Array.from({ length: count }, (_, i) =>
        createMockHost({ id: i + 1, display_name: `Host ${i + 1}` })
      );
      render(
        <TargetsInput
          searchText="Host"
          searchResults={hosts}
          searchResultsTotal={totalHosts}
          isTargetsLoading={false}
          hasFetchError={false}
          targetedHosts={[]}
          tableConfig={[{ Header: "Name", accessor: "display_name" }]}
          setSearchText={noop}
          handleRowSelect={noop}
          handleRowRemove={noop}
        />
      );
      expect(
        Boolean(
          screen.queryByText(
            `Showing ${count} of ${totalHosts.toLocaleString(
              "en-US"
            )} hosts. Refine your search or use a label instead.`
          )
        )
      ).toBe(shouldShow);
    }
  );

  it("includes matching selected hosts in the search limit hint counts", () => {
    const hosts = Array.from({ length: 10 }, (_, i) =>
      createMockHost({ id: i + 10, display_name: `Host ${i + 1}` })
    );
    render(
      <TargetsInput
        searchText="host"
        searchResults={hosts}
        searchResultsTotal={2341}
        isTargetsLoading={false}
        hasFetchError={false}
        targetedHosts={[SELECTED_HOST]}
        tableConfig={[{ Header: "Name", accessor: "display_name" }]}
        setSearchText={noop}
        handleRowSelect={noop}
        handleRowRemove={noop}
      />
    );

    expect(
      screen.getByText(
        "Showing 11 of 2,342 hosts. Refine your search or use a label instead."
      )
    ).toBeInTheDocument();
  });

  it("sorts the OS column by the name and version it shows", async () => {
    const testHosts: IHost[] = [
      createMockHost({ id: 1, os_name: "Ubuntu", os_version: "22.04" }),
      createMockHost({ id: 2, os_name: "Fedora Linux", os_version: "40" }),
    ];

    render(
      <TargetsInput
        searchText=""
        searchResults={[]}
        isTargetsLoading={false}
        hasFetchError={false}
        targetedHosts={testHosts}
        tableConfig={generateTableHeaders()}
        setSearchText={noop}
        handleRowSelect={noop}
        handleRowRemove={noop}
      />
    );

    await userEvent.click(screen.getByRole("button", { name: "OS" }));

    const osCells = screen.getAllByText(/^(Ubuntu 22\.04|Fedora Linux 40)$/, {
      selector: ".data-table__tooltip-truncated-text",
    });
    expect(osCells.map((cell) => cell.textContent)).toEqual([
      "Fedora Linux 40",
      "Ubuntu 22.04",
    ]);
  });

  it("shows the loading state instead of the search error while a new search loads", async () => {
    render(
      <TargetsInput
        searchText="test"
        searchResults={[]}
        isTargetsLoading
        hasFetchError
        targetedHosts={[]}
        tableConfig={generateTableHeaders()}
        setSearchText={noop}
        handleRowSelect={noop}
        handleRowRemove={noop}
      />
    );

    // The spinner shows after a short delay.
    expect(await screen.findByTestId("spinner")).toBeInTheDocument();
    expect(
      screen.queryByText(/something's gone wrong/i)
    ).not.toBeInTheDocument();
  });

  it("shows the search error once loading ends", () => {
    render(
      <TargetsInput
        searchText="test"
        searchResults={[]}
        isTargetsLoading={false}
        hasFetchError
        targetedHosts={[]}
        tableConfig={generateTableHeaders()}
        setSearchText={noop}
        handleRowSelect={noop}
        handleRowRemove={noop}
      />
    );

    expect(screen.getByText(/something's gone wrong/i)).toBeInTheDocument();
  });
});
