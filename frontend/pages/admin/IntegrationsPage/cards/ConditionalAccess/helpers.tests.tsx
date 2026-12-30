import { getConditionalAccessErrorMessage } from "./helpers";

describe("getConditionalAccessErrorMessage", () => {
  it("includes the action and the server's reason", () => {
    const message = getConditionalAccessErrorMessage(
      "load Apple profile",
      "missing SCEP challenge"
    );

    expect(message).toEqual(expect.stringContaining("load Apple profile"));
    expect(message).toEqual(expect.stringContaining("missing SCEP challenge"));
  });

  it("falls back to a generic message when there's no reason", () => {
    expect(getConditionalAccessErrorMessage("download", "")).toBe(
      "Something's gone wrong. Please try again."
    );
  });
});
