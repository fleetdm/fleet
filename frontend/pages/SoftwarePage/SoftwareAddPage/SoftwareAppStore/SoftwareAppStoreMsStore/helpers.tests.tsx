import { getErrorMessage } from "./helpers";

describe("getErrorMessage", () => {
  it("surfaces the invalid Microsoft Store ID message verbatim, without doubling the 'Couldn't add.' prefix", () => {
    const err = {
      response: {
        status: 400,
        data: {
          errors: [
            {
              name: "Error",
              reason:
                "Couldn't add. That doesn't look like a Microsoft Store ID. Store IDs are 12 to 14 letters and numbers, like 9NBLGGH4NNS1.",
            },
          ],
        },
      },
    };

    expect(getErrorMessage(err)).toBe(
      "Couldn't add. That doesn't look like a Microsoft Store ID. Store IDs are 12 to 14 letters and numbers, like 9NBLGGH4NNS1."
    );
  });
});
