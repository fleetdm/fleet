import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import React from "react";

import { COLORS } from "styles/var/colors";

import DropdownWrapper, {
  CustomOptionType,
  generateCustomDropdownStyles,
  getOptionBackgroundColor,
} from "./DropdownWrapper";

const sampleOptions: CustomOptionType[] = [
  {
    label: "Option 1",
    value: "option1",
    tooltipContent: "Tooltip 1",
    helpText: "Help text 1",
  },
  {
    label: "Option 2",
    value: "option2",
    tooltipContent: "Tooltip 2",
    helpText: "Help text 2",
  },
];

describe("DropdownWrapper Component", () => {
  const mockOnChange = jest.fn();

  beforeEach(() => {
    jest.clearAllMocks();
  });

  test("renders with help text", () => {
    render(
      <DropdownWrapper
        options={sampleOptions}
        value="option1"
        onChange={mockOnChange}
        name="test-dropdown"
        label="Test Dropdown"
        helpText="This is a help text."
      />
    );

    expect(screen.getByText(/test dropdown/i)).toBeInTheDocument();
    expect(screen.getByText(/this is a help text/i)).toBeInTheDocument();
  });

  test("calls onChange when an option is selected", async () => {
    render(
      <DropdownWrapper
        options={sampleOptions}
        value="option1"
        onChange={mockOnChange}
        name="test-dropdown"
        label="Test Dropdown"
        placeholder="Choose option"
      />
    );

    // Open the dropdown
    await userEvent.click(screen.getByText(/option 1/i));

    // Select Option 2
    await userEvent.click(screen.getByText(/option 2/i));

    expect(mockOnChange).toHaveBeenCalledWith({
      helpText: "Help text 2",
      label: "Option 2",
      tooltipContent: "Tooltip 2",
      value: "option2",
    });
  });

  test("renders error message when provided", () => {
    render(
      <DropdownWrapper
        options={sampleOptions}
        value="option1"
        onChange={mockOnChange}
        name="test-dropdown"
        label="Test Dropdown"
        error="This is an error message."
      />
    );

    expect(screen.getByText(/this is an error message/i)).toBeInTheDocument();
  });

  test("displays no options message when no options are available", async () => {
    render(
      <DropdownWrapper
        options={[]}
        value=""
        onChange={mockOnChange}
        name="test-dropdown"
        label="Test Dropdown"
        placeholder="Choose option"
      />
    );

    // Open dropdown
    await userEvent.click(screen.getByText(/choose option/i));

    expect(screen.getByText(/no results found/i)).toBeInTheDocument();
  });

  test("shows the disabled tooltip on hover when disabled with content provided", async () => {
    const { container } = render(
      <DropdownWrapper
        options={sampleOptions}
        value="option1"
        onChange={mockOnChange}
        name="test-dropdown"
        label="Test Dropdown"
        isDisabled
        disabledTooltipContent="Reason it is disabled"
      />
    );

    const tooltipAnchor = container.querySelector(
      ".dropdown-wrapper__disabled-tooltip .component__tooltip-wrapper__element"
    );
    expect(tooltipAnchor).toBeInTheDocument();

    // react-tooltip only mounts the tip content once the anchor is hovered
    await userEvent.hover(tooltipAnchor as Element);
    expect(
      await screen.findByText(/reason it is disabled/i)
    ).toBeInTheDocument();
  });

  // The tooltip wraps the control only when isDisabled and disabledTooltipContent are both set.
  // Each case below drops one of those two operands, so neither can be removed from the condition.
  test.each([
    {
      caseName: "enabled",
      props: { disabledTooltipContent: "Reason it is disabled" },
    },
    { caseName: "disabled without content", props: { isDisabled: true } },
  ])("does not render the disabled tooltip when $caseName", ({ props }) => {
    const { container } = render(
      <DropdownWrapper
        options={sampleOptions}
        value="option1"
        onChange={mockOnChange}
        name="test-dropdown"
        label="Test Dropdown"
        {...props}
      />
    );

    expect(
      container.querySelector(".dropdown-wrapper__disabled-tooltip")
    ).not.toBeInTheDocument();
  });

  describe("option states", () => {
    const optionState = (state: { isFocused: boolean; isSelected: boolean }) =>
      state as Parameters<typeof getOptionBackgroundColor>[0];

    test("hovered and selected options share the design system shade", () => {
      [
        { isFocused: true, isSelected: false },
        { isFocused: false, isSelected: true },
        { isFocused: true, isSelected: true },
      ].forEach((state) =>
        expect(getOptionBackgroundColor(optionState(state))).toBe(
          COLORS["ui-fleet-black-5"]
        )
      );
    });

    test("leaves other options transparent", () => {
      expect(
        getOptionBackgroundColor(
          optionState({ isFocused: false, isSelected: false })
        )
      ).toBe("transparent");
    });

    test("marks only the selected option in bold", () => {
      const optionStyles = generateCustomDropdownStyles().option;
      const fontWeight = (state: { isFocused: boolean; isSelected: boolean }) =>
        optionStyles?.({}, optionState(state))?.fontWeight;

      expect(fontWeight({ isFocused: false, isSelected: true })).toBe("600");
      expect(fontWeight({ isFocused: true, isSelected: false })).toBe("normal");
    });

    test("separates neighboring options with a 2px gap", () => {
      const optionStyles = generateCustomDropdownStyles().option;
      expect(
        optionStyles?.({}, optionState({ isFocused: false, isSelected: true }))
      ).toMatchObject({ "&:not(:last-child)": { marginBottom: "2px" } });
    });
  });
});
