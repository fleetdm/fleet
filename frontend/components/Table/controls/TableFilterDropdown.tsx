import React from "react";

import DropdownWrapper, {
  CustomOptionType,
} from "components/forms/fields/DropdownWrapper/DropdownWrapper";
import type { IconNames } from "components/icons";

import { baseClass } from "../Table";

interface ITableFilterDropdownProps {
  label?: string;
  value: string;
  options: CustomOptionType[];
  onChange: (value: string) => void;
  isDisabled?: boolean;
  icon?: IconNames;
}

// Shared filter dropdown for the Table's headerControls slot. Wraps Fleet's
// DropdownWrapper with the "table-filter" variant + a standard "filter" icon.
// The dropdown's selected-value chip conveys the current filter; an external
// label is usually redundant, so omit it unless the slot needs disambiguation.
const TableFilterDropdown = ({
  label,
  value,
  options,
  onChange,
  isDisabled,
  icon = "filter",
}: ITableFilterDropdownProps): JSX.Element => {
  const slug = (label ?? icon).toLowerCase().replace(/\s+/g, "-");
  // Fixed min-width so the dropdown doesn't jump when the selected option
  // label changes (e.g. "All platforms" vs "macOS").
  return (
    <div className={`${baseClass}__filter-dropdown`}>
      <DropdownWrapper
        name={slug}
        label={label}
        value={value}
        options={options}
        onChange={(opt) => {
          if (opt) onChange(opt.value);
        }}
        variant="table-filter"
        iconName={icon}
        isDisabled={isDisabled}
      />
    </div>
  );
};

export default TableFilterDropdown;
