import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import React from "react";

import { HostPlatform } from "interfaces/platform";

import MicrosoftSignInPrompt from "./MicrosoftSignInPrompt";

describe("MicrosoftSignInPrompt", () => {
  it.each<[HostPlatform, string]>([
    ["ios", "iPhone"],
    ["ipados", "iPad"],
  ])("names the device of an %s host", (platform, deviceName) => {
    render(
      <MicrosoftSignInPrompt
        platform={platform}
        onSignIn={jest.fn()}
        isStarting={false}
        isError={false}
      />
    );

    expect(
      screen.getByText(
        `Sign in to Microsoft to get access to work apps on this ${deviceName}.`
      )
    ).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("calls onSignIn when the button is selected", async () => {
    const onSignIn = jest.fn();
    render(
      <MicrosoftSignInPrompt
        platform="ios"
        onSignIn={onSignIn}
        isStarting={false}
        isError={false}
      />
    );

    await userEvent.click(
      screen.getByRole("button", { name: "Sign in to Microsoft" })
    );

    expect(onSignIn).toHaveBeenCalledTimes(1);
  });

  it("shows the error", () => {
    render(
      <MicrosoftSignInPrompt
        platform="ios"
        onSignIn={jest.fn()}
        isStarting={false}
        isError
      />
    );

    expect(screen.getByRole("alert")).toHaveTextContent(
      "Couldn't start the sign-in. Try again later or contact your IT department."
    );
  });
});
