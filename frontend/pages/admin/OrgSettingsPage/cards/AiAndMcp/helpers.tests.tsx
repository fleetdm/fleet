import { render, screen } from "@testing-library/react";
import React from "react";

import {
  AI_PROVIDER_MODELS_LEARN_MORE_URL,
  GENERIC_ERROR_MESSAGE,
  getSaveErrorMessage,
} from "./helpers";

const models = { lowModel: "low-id", highModel: "high-id" };

const failure = (errors: { name: string; reason: string }[], status = 422) => ({
  status,
  data: { message: "Validation Failed", errors },
});

const renderMessage = (response: unknown) =>
  render(<>{getSaveErrorMessage(response, models)}</>).container;

describe("getSaveErrorMessage", () => {
  it("names the model that wasn't found, linking to the models guide", () => {
    const container = renderMessage(
      failure([
        {
          name: "ai_provider.low_model",
          reason: "Model not found. Check the model ID.",
        },
      ])
    );
    expect(container).toHaveTextContent(
      "Couldn't update AI model settings. low-id was not found. Check the model ID and try again. Learn more"
    );
    expect(screen.getByText("low-id").tagName).toBe("B");
    expect(screen.getByRole("link", { name: /learn more/i })).toHaveAttribute(
      "href",
      AI_PROVIDER_MODELS_LEARN_MORE_URL
    );
  });

  it("names the model that isn't a text model", () => {
    const container = renderMessage(
      failure([
        {
          name: "ai_provider.high_model",
          reason: "Not a text model. Choose a supported text model.",
        },
      ])
    );
    expect(container).toHaveTextContent(
      "Couldn't update AI model settings. high-id is not a text model. Choose a supported text model and try again. Learn more"
    );
  });

  it("shows the first error when both models fail", () => {
    const container = renderMessage(
      failure([
        {
          name: "ai_provider.low_model",
          reason: "Model not found. Check the model ID.",
        },
        {
          name: "ai_provider.high_model",
          reason: "Not a text model. Choose a supported text model.",
        },
      ])
    );
    expect(container).toHaveTextContent("low-id was not found.");
    expect(container).not.toHaveTextContent("high-id");
  });

  it.each([
    [
      "The API key isn't valid.",
      "Couldn't update AI model settings. The API key isn't valid. Please try again.",
    ],
    [
      "The API key doesn't have access or is restricted.",
      "Couldn't update AI model settings. The API key doesn't have access or is restricted. Please try again.",
    ],
    [
      "The provider is rate limiting requests.",
      "Couldn't update AI model settings. The provider is rate limiting requests. Please try again later.",
    ],
    ["Couldn't connect to the provider.", GENERIC_ERROR_MESSAGE],
    ["The provider returned an unexpected response.", GENERIC_ERROR_MESSAGE],
    [
      "API key is required.",
      "Couldn't update AI model settings. API key is required.",
    ],
  ])("maps %p to its toast", (reason, want) => {
    expect(
      getSaveErrorMessage(
        failure([{ name: "ai_provider.api_key", reason }]),
        models
      )
    ).toBe(want);
  });

  it("shows the generic toast for a server error or an unreadable failure", () => {
    expect(
      getSaveErrorMessage(
        failure([{ name: "base", reason: "boom" }], 500),
        models
      )
    ).toBe(GENERIC_ERROR_MESSAGE);
    expect(getSaveErrorMessage(undefined, models)).toBe(GENERIC_ERROR_MESSAGE);
    expect(getSaveErrorMessage({ status: 422 }, models)).toBe(
      GENERIC_ERROR_MESSAGE
    );
  });
});
