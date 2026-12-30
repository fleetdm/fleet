import { fireEvent, screen, waitFor } from "@testing-library/react";
import React, { useState } from "react";

import Modal from "components/Modal";
import TableLayoutContext from "components/TableContainer/TableLayoutContext";
import { renderWithSetup } from "test/test-utils";

import ActionsDropdown from "./ActionsDropdown";

const DROPDOWN_OPTIONS = [
  { disabled: false, label: "Edit", value: "edit-query" },
  { disabled: false, label: "Show query", value: "show-query" },
  { disabled: true, label: "Delete", value: "delete-query" },
];
const PLACEHOLDER = "Actions";
const ON_CHANGE = (value: string) => {
  console.log(value);
};

describe("Actions dropdown", () => {
  it("renders dropdown placeholder and options", async () => {
    const { user } = renderWithSetup(
      <ActionsDropdown
        options={DROPDOWN_OPTIONS} // Test
        placeholder={PLACEHOLDER}
        onChange={ON_CHANGE}
      />
    );

    await user.click(screen.getByText("Actions"));

    expect(screen.queryAllByText(/edit/i)[1]).toBeInTheDocument(); // Aria shows Edit twice since it's focused
    expect(screen.queryByText(/show query/i)).toBeInTheDocument();
    expect(screen.queryByText(/delete/i)).toBeInTheDocument();
  });

  it("opens the icon-trigger menu with Enter (single toggle)", async () => {
    const { user } = renderWithSetup(
      <ActionsDropdown
        options={DROPDOWN_OPTIONS}
        placeholder={PLACEHOLDER}
        onChange={ON_CHANGE}
        triggerIcon="settings"
      />
    );

    const trigger = screen.getByRole("button", { name: PLACEHOLDER });
    expect(trigger).toHaveAttribute("aria-expanded", "false");

    trigger.focus();
    // Button fires onClick from its Enter-keydown handler AND the native
    // click; a double toggle would leave the menu closed.
    await user.keyboard("{Enter}");

    expect(trigger).toHaveAttribute("aria-expanded", "true");
    expect(screen.queryByText(/show query/i)).toBeInTheDocument();
  });

  it.each(["icon", "primary"])(
    "closes the keyboard-opened %s menu on one trigger click",
    async (triggerType) => {
      const onChange = jest.fn();
      const { user } = renderWithSetup(
        <ActionsDropdown
          options={DROPDOWN_OPTIONS}
          placeholder={PLACEHOLDER}
          onChange={onChange}
          variant={triggerType === "primary" ? "primary" : undefined}
          triggerIcon={triggerType === "icon" ? "settings" : undefined}
        />
      );

      const trigger = screen.getByRole("button", { name: PLACEHOLDER });
      await user.tab();
      expect(trigger).toHaveFocus();
      await user.keyboard("{Enter}");
      expect(screen.getByRole("combobox")).toHaveFocus();
      expect(trigger).toHaveAttribute("aria-expanded", "true");

      await user.click(trigger);

      expect(trigger).toHaveAttribute("aria-expanded", "false");
      expect(screen.queryByText("Show query")).not.toBeInTheDocument();
      expect(trigger).toHaveFocus();
      expect(onChange).not.toHaveBeenCalled();
    }
  );

  it("supports keyboard selection with the primary trigger", async () => {
    const mockOnChange = jest.fn();

    const { user } = renderWithSetup(
      <ActionsDropdown
        options={DROPDOWN_OPTIONS}
        placeholder={PLACEHOLDER}
        onChange={mockOnChange}
        variant="primary"
      />
    );

    const trigger = screen.getByRole("button", {
      name: PLACEHOLDER,
    });

    trigger.focus();

    await user.keyboard("{Enter}");

    expect(screen.getByRole("combobox", { name: PLACEHOLDER })).toHaveFocus();

    await user.keyboard("{ArrowDown}{Enter}");

    expect(mockOnChange).toHaveBeenCalledWith("show-query");
    expect(trigger).toHaveFocus();
  });

  it("supports keyboard activation after mouse interaction", async () => {
    const { user } = renderWithSetup(
      <ActionsDropdown
        options={DROPDOWN_OPTIONS}
        placeholder={PLACEHOLDER}
        onChange={ON_CHANGE}
        triggerIcon="settings"
      />
    );

    const trigger = screen.getByRole("button", {
      name: PLACEHOLDER,
    });

    await user.click(trigger);
    await user.click(trigger);

    expect(trigger).toHaveFocus();

    await user.keyboard("{Enter}");

    expect(screen.getByRole("combobox")).toHaveFocus();

    await user.keyboard("{Escape}");
    expect(trigger).toHaveFocus();
  });

  it.each(["icon", "primary"])(
    "supports keyboard navigation after mouse-opening the %s menu",
    async (triggerType) => {
      const onChange = jest.fn();
      const { user } = renderWithSetup(
        <ActionsDropdown
          options={DROPDOWN_OPTIONS}
          placeholder={PLACEHOLDER}
          onChange={onChange}
          variant={triggerType === "primary" ? "primary" : undefined}
          triggerIcon={triggerType === "icon" ? "settings" : undefined}
        />
      );
      const trigger = screen.getByRole("button", { name: PLACEHOLDER });

      await user.click(trigger);
      expect(trigger).toHaveFocus();
      await user.keyboard("{ArrowDown}");
      expect(screen.getByRole("combobox")).toHaveFocus();
      await user.keyboard("{Enter}");

      expect(onChange).toHaveBeenCalledWith("show-query");
      expect(trigger).toHaveFocus();
    }
  );

  it.each(["icon", "primary"])(
    "closes a mouse-opened %s menu on Escape or Tab from its trigger",
    async (triggerType) => {
      const { user } = renderWithSetup(
        <>
          <ActionsDropdown
            options={DROPDOWN_OPTIONS}
            placeholder={PLACEHOLDER}
            onChange={ON_CHANGE}
            variant={triggerType === "primary" ? "primary" : undefined}
            triggerIcon={triggerType === "icon" ? "settings" : undefined}
          />
          <button type="button">Next control</button>
        </>
      );
      const trigger = screen.getByRole("button", { name: PLACEHOLDER });
      await user.click(trigger);
      await user.keyboard("{Escape}");
      expect(trigger).toHaveAttribute("aria-expanded", "false");
      expect(trigger).toHaveFocus();

      await user.click(trigger);
      await user.tab();
      expect(trigger).toHaveAttribute("aria-expanded", "false");
      expect(
        screen.getByRole("button", { name: "Next control" })
      ).toHaveFocus();
    }
  );

  it.each(["icon", "primary"])(
    "moves focus into a mouse-opened %s menu on ArrowUp",
    async (triggerType) => {
      const { user } = renderWithSetup(
        <ActionsDropdown
          options={DROPDOWN_OPTIONS}
          placeholder={PLACEHOLDER}
          onChange={ON_CHANGE}
          variant={triggerType === "primary" ? "primary" : undefined}
          triggerIcon={triggerType === "icon" ? "settings" : undefined}
        />
      );
      const trigger = screen.getByRole("button", { name: PLACEHOLDER });
      await user.click(trigger);
      await user.keyboard("{ArrowUp}");
      expect(screen.getByRole("combobox")).toHaveFocus();
      await user.keyboard("{Escape}");
      expect(trigger).toHaveFocus();
    }
  );

  it.each(["icon", "primary"])(
    "restores focus after keyboard selection in a mouse-opened %s menu",
    async (triggerType) => {
      const onChange = jest.fn();
      const { user } = renderWithSetup(
        <ActionsDropdown
          options={DROPDOWN_OPTIONS}
          placeholder={PLACEHOLDER}
          onChange={onChange}
          variant={triggerType === "primary" ? "primary" : undefined}
          triggerIcon={triggerType === "icon" ? "settings" : undefined}
        />
      );
      const trigger = screen.getByRole("button", { name: PLACEHOLDER });
      await user.click(trigger);
      const menu = screen
        .getByText("Show query")
        .closest(".actions-dropdown-select__menu");
      expect(menu).not.toBeNull();
      await user.click(menu as HTMLElement);
      expect(screen.getByRole("combobox")).toHaveFocus();

      await user.keyboard("{ArrowDown}{Enter}");

      expect(onChange).toHaveBeenCalledWith("show-query");
      expect(trigger).toHaveFocus();
    }
  );

  it("allows Tab to exit without selecting an action", async () => {
    const mockOnChange = jest.fn();

    const { user } = renderWithSetup(
      <>
        <ActionsDropdown
          options={DROPDOWN_OPTIONS}
          placeholder={PLACEHOLDER}
          onChange={mockOnChange}
          triggerIcon="settings"
        />
        <button type="button">Next control</button>
      </>
    );

    await user.tab();
    await user.keyboard("{Enter}");

    expect(screen.getByRole("combobox", { name: PLACEHOLDER })).toHaveFocus();

    await user.keyboard("{ArrowDown}");
    await user.tab();

    expect(mockOnChange).not.toHaveBeenCalled();

    expect(screen.getByRole("button", { name: "Next control" })).toHaveFocus();

    expect(screen.getByRole("button", { name: PLACEHOLDER })).toHaveAttribute(
      "aria-expanded",
      "false"
    );
  });

  it("moves keyboard focus into the icon-trigger menu and selects with arrows", async () => {
    const mockOnChange = jest.fn();
    const { user } = renderWithSetup(
      <ActionsDropdown
        options={DROPDOWN_OPTIONS}
        placeholder={PLACEHOLDER}
        onChange={mockOnChange}
        triggerIcon="settings"
      />
    );

    const trigger = screen.getByRole("button", { name: PLACEHOLDER });
    await user.tab();
    expect(trigger).toHaveFocus();
    await user.keyboard("{Enter}");

    const input = screen.getByRole("combobox");
    expect(input).toHaveFocus();

    await user.keyboard("{ArrowDown}{Enter}");
    expect(mockOnChange).toHaveBeenCalledWith("show-query");
    expect(trigger).toHaveFocus();
  });

  it("closes on Escape and restores focus to the icon trigger", async () => {
    const { user } = renderWithSetup(
      <ActionsDropdown
        options={DROPDOWN_OPTIONS}
        placeholder={PLACEHOLDER}
        onChange={ON_CHANGE}
        triggerIcon="settings"
      />
    );

    const trigger = screen.getByRole("button", { name: PLACEHOLDER });
    await user.tab();
    expect(trigger).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(screen.getByRole("combobox")).toHaveFocus();

    await user.keyboard("{Escape}");
    expect(screen.queryByText("Show query")).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
  });

  it("restores focus to the trigger after a selection's modal closes", async () => {
    const ModalHost = () => {
      const [modalOpen, setModalOpen] = useState(false);
      return (
        <>
          <ActionsDropdown
            options={DROPDOWN_OPTIONS}
            placeholder={PLACEHOLDER}
            onChange={() => setModalOpen(true)}
            triggerIcon="settings"
          />
          {modalOpen && (
            <Modal
              title="Manage enroll secrets"
              onExit={() => setModalOpen(false)}
            >
              <div>modal content</div>
            </Modal>
          )}
        </>
      );
    };

    const { user } = renderWithSetup(<ModalHost />);

    const trigger = screen.getByRole("button", { name: PLACEHOLDER });
    await user.tab();
    expect(trigger).toHaveFocus();

    await user.keyboard("{Enter}");
    expect(screen.getByRole("combobox")).toHaveFocus();

    // Selecting an option opens the modal; the modal's focus trap takes over.
    await user.keyboard("{ArrowDown}{Enter}");
    expect(screen.getByText("Manage enroll secrets")).toBeVisible();

    // Closing the modal must land back on the trigger, not on the dropdown's
    // hidden react-select input (#62840).
    await user.click(screen.getByRole("button", { name: "Close dialog" }));
    await waitFor(() => expect(trigger).toHaveFocus());
  });

  it("renders dropdown as disabled when disabled prop is true", () => {
    renderWithSetup(
      <ActionsDropdown
        options={DROPDOWN_OPTIONS}
        placeholder={PLACEHOLDER}
        onChange={ON_CHANGE}
        disabled // Test
      />
    );
    expect(screen.getByRole("combobox")).toBeDisabled();
  });

  it("calls onChange with correct value when an option is selected", async () => {
    const mockOnChange = jest.fn();
    const { user } = renderWithSetup(
      <ActionsDropdown
        options={DROPDOWN_OPTIONS}
        placeholder={PLACEHOLDER}
        onChange={mockOnChange}
      />
    );

    await user.click(screen.getByText("Actions"));
    await user.click(screen.getByText("Edit"));

    expect(mockOnChange).toHaveBeenCalledWith("edit-query");
  });

  it("renders disabled option as non-selectable", async () => {
    const { user } = renderWithSetup(
      <ActionsDropdown
        options={DROPDOWN_OPTIONS}
        placeholder={PLACEHOLDER}
        onChange={ON_CHANGE}
      />
    );

    await user.click(screen.getByText("Actions"));
    const deleteOption = screen.getByText("Delete");

    expect(deleteOption).toHaveAttribute("aria-disabled", "true");
  });

  it("portals menu and fires onChange on option click when insideTable", async () => {
    const mockOnChange = jest.fn();
    const { user } = renderWithSetup(
      <TableLayoutContext.Provider value={{ insideTable: true }}>
        <ActionsDropdown
          options={DROPDOWN_OPTIONS}
          placeholder={PLACEHOLDER}
          onChange={mockOnChange}
        />
      </TableLayoutContext.Provider>
    );

    await user.click(screen.getByText("Actions"));
    // Menu portals to a sibling of body, not inside the wrapper div.
    expect(
      document.querySelector(".actions-dropdown-select__menu-portal")
    ).not.toBeNull();
    await user.click(screen.getByText("Edit"));

    expect(mockOnChange).toHaveBeenCalledWith("edit-query");
  });

  it("closes the portaled menu when an ancestor scroll container scrolls", async () => {
    const { user } = renderWithSetup(
      <div data-testid="scroll-container" style={{ overflow: "auto" }}>
        <TableLayoutContext.Provider value={{ insideTable: true }}>
          <ActionsDropdown
            options={DROPDOWN_OPTIONS}
            placeholder={PLACEHOLDER}
            onChange={ON_CHANGE}
          />
        </TableLayoutContext.Provider>
      </div>
    );

    await user.click(screen.getByText("Actions"));
    expect(
      document.querySelector(".actions-dropdown-select__menu-portal")
    ).not.toBeNull();

    fireEvent.scroll(screen.getByTestId("scroll-container"));

    expect(
      document.querySelector(".actions-dropdown-select__menu-portal")
    ).toBeNull();
  });

  it("closes the dropdown when clicking outside", async () => {
    const { user } = renderWithSetup(
      <ActionsDropdown
        options={DROPDOWN_OPTIONS}
        placeholder={PLACEHOLDER}
        onChange={ON_CHANGE}
      />
    );

    await user.click(screen.getByText("Actions"));
    expect(screen.getByText("Edit")).toBeVisible();

    await user.click(document.body);
    expect(screen.queryByText(/edit/i)).not.toBeInTheDocument();
  });
});
