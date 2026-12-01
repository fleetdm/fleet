import { render, screen } from "@testing-library/react";
import React from "react";

import MsStoreLatestVersionWithTooltip from "./MsStoreLatestVersionWithTooltip";

describe("MsStoreLatestVersionWithTooltip", () => {
  it("renders 'Latest' as the trigger text", () => {
    render(<MsStoreLatestVersionWithTooltip />);
    expect(screen.getByText("Latest")).toBeInTheDocument();
  });
});
