import { render, screen, waitFor, within } from "@testing-library/react";
import { noop } from "lodash";
import React from "react";

import createMockOsqueryTable from "__mocks__/osqueryTableMock";
import { renderWithSetup } from "test/test-utils";

import QuerySidePanel from "./QuerySidePanel";

describe("QuerySidePanel - component", () => {
  it("renders the query side panel with the correct table selected", () => {
    render(
      <QuerySidePanel
        selectedOsqueryTable={createMockOsqueryTable()}
        onOsqueryTableSelect={() => noop}
        onClose={noop}
      />
    );

    // Multiple text saying "users"
    const valueContainer = document.querySelector(
      ".react-select__value-container"
    ) as HTMLElement;
    expect(valueContainer).not.toBeNull();

    const selectedValue = within(valueContainer).getByText(/users/i);
    expect(selectedValue).toBeInTheDocument();
  });

  it("renders platform compatibility", () => {
    const { container } = render(
      <QuerySidePanel
        selectedOsqueryTable={createMockOsqueryTable()}
        onOsqueryTableSelect={() => noop}
        onClose={noop}
      />
    );

    const platformList = container.getElementsByClassName("platform-list-item");
    const platformCompatibility = screen.getByTestId("compatibility");

    expect(platformList.length).toBe(4);
    expect(platformCompatibility).toHaveTextContent(/macos/i);
    expect(platformCompatibility).toHaveTextContent(/windows/i);
    expect(platformCompatibility).toHaveTextContent(/linux/i);
    expect(platformCompatibility).toHaveTextContent(/chromeos/i);
  });

  it("renders the correct number of columns including rendering hidden columns", () => {
    const { container } = render(
      <QuerySidePanel
        selectedOsqueryTable={createMockOsqueryTable()}
        onOsqueryTableSelect={() => noop}
        onClose={noop}
      />
    );

    const platformList = container.getElementsByClassName("column-list-item");
    expect(platformList.length).toBe(13); // 2 of 13 columns are set to hidden but still show
  });
  it("renders the hidden column tooltip", async () => {
    const { user } = renderWithSetup(
      <QuerySidePanel
        selectedOsqueryTable={createMockOsqueryTable()}
        onOsqueryTableSelect={() => noop}
        onClose={noop}
      />
    );
    await user.hover(screen.getByText("type"));

    await waitFor(() => {
      const tooltip = screen.getByText(/Not returned in SELECT */i);
      expect(tooltip).toBeInTheDocument();
    });
  });
  it("names the displayed table in the hidden column tooltip, not the table selected in the query context", async () => {
    const { user } = renderWithSetup(
      <QuerySidePanel
        selectedOsqueryTable={createMockOsqueryTable({ name: "processes" })}
        onOsqueryTableSelect={() => noop}
        onClose={noop}
      />
    );
    await user.hover(screen.getByText("type"));

    await waitFor(() => {
      expect(
        screen.getByText("Not returned in SELECT * FROM processes")
      ).toBeInTheDocument();
    });
  });
  it("renders the platform specific column tooltip", async () => {
    const { user } = renderWithSetup(
      <QuerySidePanel
        selectedOsqueryTable={createMockOsqueryTable()}
        onOsqueryTableSelect={() => noop}
        onClose={noop}
      />
    );
    await user.hover(screen.getByText("email"));

    await waitFor(() => {
      const tooltip = screen.getByText(/only available on chrome/i);
      expect(tooltip).toBeInTheDocument();
    });
  });

  it("render an example", () => {
    render(
      <QuerySidePanel
        selectedOsqueryTable={createMockOsqueryTable()}
        onOsqueryTableSelect={() => noop}
        onClose={noop}
      />
    );

    const exampleHeader = screen.getByText(
      /List users that have interactive access via a shell that isn't false/i
    );
    const example = screen.getByText("Example");

    expect(exampleHeader).toBeInTheDocument();
    expect(example).toBeInTheDocument();
  });
  it("render notes", () => {
    render(
      <QuerySidePanel
        selectedOsqueryTable={createMockOsqueryTable({
          notes: "This table is being used for testing.",
        })}
        onOsqueryTableSelect={() => noop}
        onClose={noop}
      />
    );

    const notesHeader = screen.getByText(/Notes/i);
    const notesText = screen.getByText(/This table is being used for testing/i);

    expect(notesHeader).toBeInTheDocument();
    expect(notesText).toBeInTheDocument();
  });
  it("renders a link to the source", () => {
    render(
      <QuerySidePanel
        selectedOsqueryTable={createMockOsqueryTable()}
        onOsqueryTableSelect={() => noop}
        onClose={noop}
      />
    );

    const text = screen.getByText("Source");
    const icon = screen.queryByTestId("Icon");

    expect(text).toBeInTheDocument();
    expect(icon).toBeNull();
    expect(text.closest("a")).toHaveAttribute(
      "href",
      "https://www.fleetdm.com/tables/users"
    );
    expect(text.closest("a")).toHaveAttribute("target", "_blank");
  });
});
