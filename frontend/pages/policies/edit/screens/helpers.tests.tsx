import { render } from "@testing-library/react";
import React from "react";

import { notify } from "components/ToastNotification";

import { notifyAutofillError } from "./helpers";

jest.mock("components/ToastNotification", () => ({
  notify: { error: jest.fn() },
}));

const failure = (name: string, reason: string) => ({
  status: 422,
  data: { message: "Couldn't autofill policy", errors: [{ name, reason }] },
});

describe("notifyAutofillError", () => {
  afterEach(() => jest.clearAllMocks());

  it("shows Figma's provider text after Couldn't autofill policy.", () => {
    const error = failure(
      "ai_provider",
      "Your AI provider is rate limiting requests."
    );
    notifyAutofillError(error);
    const [message, options] = (notify.error as jest.Mock).mock.calls[0];
    expect(options).toEqual({ response: error });
    const { container } = render(<>{message}</>);
    expect(container).toHaveTextContent(
      "Couldn't autofill policy. Your AI provider is rate limiting requests. Please try again later."
    );
  });

  it("keeps today's toast for any other failure", () => {
    const error = failure("base", "error reading the AI provider's answer");
    notifyAutofillError(error);
    expect(notify.error).toHaveBeenCalledWith(
      "Couldn't autofill policy data.",
      {
        response: error,
      }
    );
  });
});
