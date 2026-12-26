import { Meta, StoryObj } from "@storybook/react";
import React, { useState } from "react";

import TableFilterDropdown from "./TableFilterDropdown";

const meta: Meta<typeof TableFilterDropdown> = {
  title: "Components/Table/TableFilterDropdown",
  component: TableFilterDropdown,
};

export default meta;

type Story = StoryObj<typeof TableFilterDropdown>;

const PLATFORM_OPTIONS = [
  { label: "All platforms", value: "all" },
  { label: "macOS", value: "darwin" },
  { label: "Windows", value: "windows" },
  { label: "Linux", value: "linux" },
  { label: "ChromeOS", value: "chrome" },
];

export const Platform: Story = {
  render: () => {
    const [value, setValue] = useState("all");
    return (
      <TableFilterDropdown
        label="Platform"
        value={value}
        options={PLATFORM_OPTIONS}
        onChange={setValue}
      />
    );
  },
};

export const Disabled: Story = {
  render: () => (
    <TableFilterDropdown
      label="Platform"
      value="all"
      options={PLATFORM_OPTIONS}
      onChange={() => undefined}
      isDisabled
    />
  ),
};
