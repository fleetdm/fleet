import { screen, waitFor } from "@testing-library/react";
import React from "react";

import { renderWithSetup } from "test/test-utils";

import MsStoreLatestVersionWithTooltip from "./MsStoreLatestVersionWithTooltip";

describe("MsStoreLatestVersionWithTooltip", () => {
  it('renders "Latest" text with the Microsoft Store tooltip on hover', async () => {
    const { user } = renderWithSetup(<MsStoreLatestVersionWithTooltip />);
    user.hover(screen.getByText("Latest"));
    await waitFor(() => {
      expect(
        screen.getByText(
          /Fleet installs the latest version available in the Microsoft Store\./i
        )
      ).toBeInTheDocument();
    });
  });
});
