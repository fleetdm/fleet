import { Meta, StoryObj } from "@storybook/react";
import React from "react";

import Tag from "components/Tag";

import LinkCell from "./LinkCell";

const meta: Meta<typeof LinkCell> = {
  title: "Components/Table/LinkCell",
  component: LinkCell,
};

export default meta;

type Story = StoryObj<typeof LinkCell>;

// Hover styling only lights up when this cell is a descendant of
// `<tr role="link">` inside a `.fleet-table`. Previewed standalone, it reads
// as plain text — that's correct; row navigation lives on the Table itself.

export const Basic: Story = {
  args: { value: "Primary identifier" },
};

export const WithSuffix: Story = {
  args: {
    value: "Policy name",
    suffix: (
      <Tag size="small" tooltip="Example">
        Example
      </Tag>
    ),
  },
};
