import { render, screen } from "@testing-library/react";
import React from "react";

import SettingUpYourDevice from "./SettingUpYourDevice";

describe("SettingUpYourDevice", () => {
  it("shows the in-progress message with a spinner before the steps are known", () => {
    render(<SettingUpYourDevice />);

    expect(screen.getByText("Setting up your device...")).toBeInTheDocument();
    expect(screen.getByTestId("spinner")).toBeInTheDocument();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });
});
