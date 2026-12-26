import { isPatchDeadlineSkip } from "../NotifyBeforePatchingDetailsModal/helpers";

import {
  formatPreInstallQueryOutput,
  SKIPPED_PRE_INSTALL_OUTPUT_DEADLINE,
  SKIPPED_PRE_INSTALL_OUTPUT_DEADLINE_API,
} from "./constants";

describe("formatPreInstallQueryOutput", () => {
  it("maps the exact deadline API output to the displayed copy", () => {
    expect(
      formatPreInstallQueryOutput(SKIPPED_PRE_INSTALL_OUTPUT_DEADLINE_API)
    ).toBe(SKIPPED_PRE_INSTALL_OUTPUT_DEADLINE);
    expect(isPatchDeadlineSkip(SKIPPED_PRE_INSTALL_OUTPUT_DEADLINE_API)).toBe(
      true
    );
  });
  it.each([
    "User query output",
    "Custom query mentions patch deadline",
    `${SKIPPED_PRE_INSTALL_OUTPUT_DEADLINE_API}\nCustom output`,
  ])("preserves unrelated output %s", (output) => {
    expect(formatPreInstallQueryOutput(output)).toBe(output);
  });
});
