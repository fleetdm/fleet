import { screen } from "@testing-library/react";
import React from "react";

import { createMockLabel } from "__mocks__/labelsMock";
import { renderWithSetup } from "test/test-utils";

import ConfigProfilesFilterModal from "./ConfigProfilesFilterModal";

const labels = [
  createMockLabel({ id: 7, name: "Engineering", label_type: "regular" }),
  createMockLabel({ id: 8, name: "Contractors", label_type: "regular" }),
];

const renderModal = (
  filters = { labelIds: [] as number[], excludeLabelIds: [] as number[] }
) => {
  const onApply = jest.fn();
  const onCancel = jest.fn();
  const results = renderWithSetup(
    <ConfigProfilesFilterModal
      labels={labels}
      filters={filters}
      onApply={onApply}
      onCancel={onCancel}
    />
  );
  return { ...results, onApply, onCancel };
};

const pickLabel = async (
  user: ReturnType<typeof renderWithSetup>["user"],
  fieldLabel: string,
  labelName: string
) => {
  const field = screen.getByText(fieldLabel).closest(".form-field");
  await user.type(field?.querySelector("input") as HTMLInputElement, labelName);
  await user.click(
    screen.getByText(labelName, {
      selector: ".Select-option, .Select-option *",
    })
  );
};

describe("ConfigProfilesFilterModal", () => {
  it("applies included and excluded labels", async () => {
    const { user, onApply } = renderModal();

    await pickLabel(user, "Include labels", "Engineering");
    await pickLabel(user, "Exclude labels", "Contractors");
    await user.click(screen.getByRole("button", { name: "Apply" }));

    expect(onApply).toHaveBeenCalledWith({
      labelIds: [7],
      excludeLabelIds: [8],
    });
  });

  it("starts from the current filters and clears them all", async () => {
    const { user, onApply } = renderModal({
      labelIds: [7],
      excludeLabelIds: [8],
    });

    expect(screen.getByText("Engineering")).toBeInTheDocument();
    expect(screen.getByText("Contractors")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Clear all" }));
    expect(
      screen.queryByRole("button", { name: "Clear all" })
    ).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Apply" }));

    expect(onApply).toHaveBeenCalledWith({ labelIds: [], excludeLabelIds: [] });
  });

  it("doesn't offer a label in both fields", async () => {
    const { user } = renderModal({ labelIds: [7], excludeLabelIds: [] });

    const excludeField = screen
      .getByText("Exclude labels")
      .closest(".form-field");
    await user.type(
      excludeField?.querySelector("input") as HTMLInputElement,
      "n"
    );

    // Both names contain "n", but only Contractors is offered; the one
    // Engineering on screen is the include pick.
    expect(
      screen.getByText("Contractors", {
        selector: ".Select-option, .Select-option *",
      })
    ).toBeInTheDocument();
    expect(screen.getAllByText("Engineering")).toHaveLength(1);
  });

  it("cancels without applying", async () => {
    const { user, onApply, onCancel } = renderModal();

    await pickLabel(user, "Include labels", "Engineering");
    await user.click(screen.getByRole("button", { name: "Cancel" }));

    expect(onCancel).toHaveBeenCalled();
    expect(onApply).not.toHaveBeenCalled();
  });
});
