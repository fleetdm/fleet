import { render } from "@testing-library/react";
import React from "react";

import {
  getAIProviderErrorMessage,
  getAIProviderErrorReason,
} from "./ai_provider_errors";

const failure = (name: string, reason: string) => ({
  status: 422,
  data: {
    message: "Couldn't generate configuration profile",
    errors: [{ name, reason }],
  },
});

describe("getAIProviderErrorReason", () => {
  it("returns the reason of an ai_provider error", () => {
    expect(
      getAIProviderErrorReason(
        failure("ai_provider", "The model wasn't found.")
      )
    ).toBe("The model wasn't found.");
  });

  it("returns undefined for any other error", () => {
    expect(
      getAIProviderErrorReason(
        failure("base", "The AI service is unavailable.")
      )
    ).toBeUndefined();
    expect(getAIProviderErrorReason("Network Error")).toBeUndefined();
    expect(getAIProviderErrorReason(undefined)).toBeUndefined();
  });
});

describe("getAIProviderErrorMessage", () => {
  it.each([
    [
      "Your AI provider's API key isn't valid.",
      "Your AI provider's API key isn't valid. Check your AI provider settings in Organization settings > AI and MCP.",
    ],
    [
      "Your AI provider account has no available credits.",
      "Your AI provider account has no available credits. Add credits in your provider's console.",
    ],
    [
      "Couldn't connect to your AI provider.",
      "Couldn't connect to your AI provider. Please try again later.",
    ],
    [
      "Your AI provider is rate limiting requests.",
      "Your AI provider is rate limiting requests. Please try again later.",
    ],
    [
      "The model wasn't found.",
      "The model wasn't found. Check your AI provider settings in Organization settings > AI and MCP.",
    ],
  ])("shows Figma's text for %p", (reason, want) => {
    const { container } = render(<>{getAIProviderErrorMessage(reason)}</>);
    expect(container).toHaveTextContent(want, { normalizeWhitespace: true });
  });

  it("bolds the settings path", () => {
    const { container } = render(
      <>{getAIProviderErrorMessage("The model wasn't found.")}</>
    );
    expect(container.querySelector("b")).toHaveTextContent(
      "Organization settings > AI and MCP"
    );
  });

  it("shows a reason it doesn't know as the server sent it", () => {
    expect(getAIProviderErrorMessage("Something new.")).toBe("Something new.");
  });
});
