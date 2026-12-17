import React from "react";

import DropdownWrapper, {
  CustomOptionType,
} from "components/forms/fields/DropdownWrapper/DropdownWrapper";
import type { IconNames } from "components/icons";

interface ITableFilterDropdownProps {
  label: string;
  value: string;
  options: CustomOptionType[];
  onChange: (value: string) => void;
  isDisabled?: boolean;
  icon?: IconNames;
}

// Shared filter dropdown for the Table's headerControls slot. Wraps Fleet's
// DropdownWrapper with the "table-filter" variant + a standard "filter" icon.
// Pages pass label + options + value + onChange; widget hides all chrome.
const TableFilterDropdown = ({
  label,
  value,
  options,
  onChange,
  isDisabled,
  icon = "filter",
}: ITableFilterDropdownProps): JSX.Element => (
  <DropdownWrapper
    name={label.toLowerCase().replace(/\s+/g, "-")}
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
);

export default TableFilterDropdown;
