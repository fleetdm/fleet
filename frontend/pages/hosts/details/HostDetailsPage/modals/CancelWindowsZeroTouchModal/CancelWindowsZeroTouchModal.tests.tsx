import { screen } from "@testing-library/react";
import React from "react";

import hostAPI from "services/entities/hosts";
import { renderWithSetup } from "test/test-utils";

import CancelWindowsZeroTouchModal from "./CancelWindowsZeroTouchModal";

describe("CancelWindowsZeroTouchModal", () => {
  afterEach(() => {
    jest.restoreAllMocks();
  });

  it("cancels setup for the host and reports success", async () => {
    const cancel = jest
      .spyOn(hostAPI, "cancelWindowsZeroTouch")
      .mockResolvedValue();
    const onSuccess = jest.fn();
    const onExit = jest.fn();
    const { user } = renderWithSetup(
      <CancelWindowsZeroTouchModal
        hostId={42}
        hostName="DESKTOP-1"
        onExit={onExit}
        onSuccess={onSuccess}
      />
    );

    expect(screen.getByText("DESKTOP-1")).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Cancel setup" }));

    expect(cancel).toHaveBeenCalledWith(42);
    expect(onSuccess).toHaveBeenCalled();
    expect(onExit).toHaveBeenCalled();
  });

  it("doesn't report success when Fleet refuses", async () => {
    jest
      .spyOn(hostAPI, "cancelWindowsZeroTouch")
      .mockRejectedValue(new Error("400"));
    const onSuccess = jest.fn();
    const onExit = jest.fn();
    const { user } = renderWithSetup(
      <CancelWindowsZeroTouchModal
        hostId={42}
        hostName="DESKTOP-1"
        onExit={onExit}
        onSuccess={onSuccess}
      />
    );

    await user.click(screen.getByRole("button", { name: "Cancel setup" }));

    expect(onSuccess).not.toHaveBeenCalled();
    expect(onExit).toHaveBeenCalled();
  });

  it("closes without canceling on Back", async () => {
    const cancel = jest.spyOn(hostAPI, "cancelWindowsZeroTouch");
    const onExit = jest.fn();
    const { user } = renderWithSetup(
      <CancelWindowsZeroTouchModal
        hostId={42}
        hostName="DESKTOP-1"
        onExit={onExit}
        onSuccess={jest.fn()}
      />
    );

    await user.click(screen.getByRole("button", { name: "Back" }));

    expect(cancel).not.toHaveBeenCalled();
    expect(onExit).toHaveBeenCalled();
  });
});
