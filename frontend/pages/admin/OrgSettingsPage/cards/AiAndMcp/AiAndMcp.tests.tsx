import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import React from "react";
import { QueryClient, QueryClientProvider } from "react-query";

import createMockConfig from "__mocks__/configMock";
import { notify } from "components/ToastNotification";
import { IConfigAIProvider } from "interfaces/config";
import configAPI from "services/entities/config";
import { createCustomRenderer, createMockRouter } from "test/test-utils";
import { UNCHANGED_PASSWORD_API_RESPONSE } from "utilities/constants";

import AiAndMcp from "./AiAndMcp";

jest.mock("services/entities/config");
jest.mock("components/ToastNotification", () => ({
  notify: {
    success: jest.fn(),
    error: jest.fn(),
    batch: jest.fn(),
    dismiss: jest.fn(),
  },
}));

const savedAnthropic: IConfigAIProvider = {
  provider: "anthropic",
  api_key: UNCHANGED_PASSWORD_API_RESPONSE,
  low_model: "claude-haiku-5-5",
  high_model: "claude-sonnet-5-5",
};

const renderAiAndMcp = (
  overrides: {
    gitOpsModeEnabled?: boolean;
    tier?: string;
    mcpDisabled?: boolean;
    aiFeaturesDisabled?: boolean;
    aiProvider?: IConfigAIProvider;
    client?: QueryClient;
  } = {}
) => {
  const baseConfig = createMockConfig();
  const isPremiumTier = (overrides.tier ?? "premium") === "premium";
  const config = {
    ...baseConfig,
    license: { ...baseConfig.license, tier: overrides.tier ?? "premium" },
    server_settings: {
      ...baseConfig.server_settings,
      mcp_disabled: overrides.mcpDisabled ?? false,
      ai_features_disabled: overrides.aiFeaturesDisabled ?? false,
    },
    ai_provider: overrides.aiProvider ?? baseConfig.ai_provider,
    gitops: {
      ...baseConfig.gitops,
      gitops_mode_enabled: !!overrides.gitOpsModeEnabled,
      repository_url: overrides.gitOpsModeEnabled
        ? "https://github.com/example/fleet-gitops"
        : baseConfig.gitops.repository_url,
    },
  };
  const render = createCustomRenderer({
    withBackendMock: true,
    context: { app: { isPremiumTier, config } },
  });
  const page = (
    <AiAndMcp
      appConfig={config}
      handleSubmit={jest.fn()}
      isPremiumTier={isPremiumTier}
      isUpdatingSettings={false}
      router={createMockRouter()}
    />
  );
  // The renderer makes its own query client, so a test that inspects the cache passes one in.
  return render(
    overrides.client ? (
      <QueryClientProvider client={overrides.client}>
        {page}
      </QueryClientProvider>
    ) : (
      page
    )
  );
};

const updateMock = configAPI.update as jest.Mock;
const sentUpdate = () => updateMock.mock.calls[0][0];
const saveButton = () => screen.getByRole("button", { name: /^save$/i });

beforeEach(() => {
  updateMock.mockResolvedValue(createMockConfig());
});

afterEach(() => {
  jest.clearAllMocks();
});

describe("AI and MCP settings — Generative AI", () => {
  it("shows the Generative AI checkbox checked by default", () => {
    renderAiAndMcp();
    expect(screen.getByLabelText(/Generative AI/)).toBeChecked();
  });

  it("starts unchecked when AI features are disabled in config", () => {
    renderAiAndMcp({ aiFeaturesDisabled: true });
    expect(screen.getByLabelText(/Generative AI/)).not.toBeChecked();
  });

  it("sends ai_features_disabled true after unchecking it", async () => {
    const { user } = renderAiAndMcp();
    await user.click(
      screen.getByRole("checkbox", { name: "disableAIFeatures" })
    );
    await user.click(saveButton());
    expect(updateMock).toHaveBeenCalledWith({
      server_settings: { ai_features_disabled: true, mcp_disabled: false },
    });
  });

  it("shows on Fleet Free", () => {
    renderAiAndMcp({ tier: "free" });
    expect(screen.getByLabelText(/Generative AI/)).toBeInTheDocument();
  });
});

describe("AI and MCP settings — MCP server", () => {
  it("shows the MCP server checkbox checked by default on Premium", () => {
    renderAiAndMcp();
    expect(screen.getByLabelText(/MCP server/)).toBeChecked();
  });

  it("links the MCP server help text to the guide", () => {
    renderAiAndMcp();
    expect(screen.getByText(/ask questions about your fleet/)).toBeVisible();
    const guideLinks = screen
      .getAllByRole("link", { name: /learn more/i })
      .filter(
        (link) =>
          link.getAttribute("href") === "https://fleetdm.com/guides/fleet-mcp"
      );
    expect(guideLinks).toHaveLength(1);
  });

  it("sends mcp_disabled true after unchecking it", async () => {
    const { user } = renderAiAndMcp();
    await user.click(screen.getByRole("checkbox", { name: "disableMCP" }));
    await user.click(saveButton());
    expect(sentUpdate().server_settings.mcp_disabled).toBe(true);
  });

  it("starts unchecked when the MCP server is disabled in config", () => {
    renderAiAndMcp({ mcpDisabled: true });
    expect(screen.getByLabelText(/MCP server/)).not.toBeChecked();
  });

  it("hides the MCP server checkbox on Fleet Free", () => {
    renderAiAndMcp({ tier: "free" });
    expect(screen.queryByLabelText(/MCP server/)).not.toBeInTheDocument();
  });
});

describe("AI and MCP settings — layout", () => {
  it("lists MCP server before Generative AI, as in Figma", () => {
    renderAiAndMcp();
    const mcp = screen.getByLabelText(/MCP server/);
    const generativeAI = screen.getByLabelText(/Generative AI/);
    expect(
      // eslint-disable-next-line no-bitwise
      mcp.compareDocumentPosition(generativeAI) &
        Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy();
  });
});

describe("AI and MCP settings — AI models", () => {
  it("defaults to Fleet's native AI, linking to the AI guide", () => {
    renderAiAndMcp();
    expect(screen.getByLabelText("Fleet's native AI")).toBeChecked();
    expect(screen.queryByLabelText(/API key/)).not.toBeInTheDocument();
    expect(
      screen
        .getAllByRole("link", { name: /learn more/i })
        .map((link) => link.getAttribute("href"))
    ).toContain(
      "https://fleetdm.com/learn-more-about/build-configuration-profiles-with-ai"
    );
  });

  it("shows on Fleet Free", () => {
    renderAiAndMcp({ tier: "free" });
    expect(screen.getByLabelText("Custom")).toBeInTheDocument();
  });

  it("shows the custom fields with Anthropic placeholders and the guide links", async () => {
    const { user } = renderAiAndMcp();
    await user.click(screen.getByLabelText("Custom"));
    expect(screen.getByText("Anthropic")).toBeInTheDocument();
    expect(screen.getByLabelText("Low")).toHaveAttribute(
      "placeholder",
      "claude-haiku-5-5"
    );
    expect(screen.getByLabelText("High")).toHaveAttribute(
      "placeholder",
      "claude-sonnet-5-5"
    );
    expect(screen.getByRole("link", { name: /learn how/i })).toHaveAttribute(
      "href",
      "https://fleetdm.com/learn-more-about/ai-provider-api-key"
    );
    expect(
      screen
        .getAllByRole("link", { name: /learn more/i })
        .map((link) => link.getAttribute("href"))
    ).toContain("https://fleetdm.com/learn-more-about/ai-provider-models");
  });

  it("sends the whole custom provider on save, and shows the key masked after", async () => {
    updateMock.mockResolvedValue(
      createMockConfig({ ai_provider: savedAnthropic })
    );
    const { user } = renderAiAndMcp();
    await user.click(screen.getByLabelText("Custom"));
    await user.type(screen.getByLabelText("API key"), "sk-ant-test");
    await user.type(screen.getByLabelText("Low"), "claude-haiku-5-5");
    await user.type(screen.getByLabelText("High"), "claude-sonnet-5-5");
    await user.click(saveButton());

    expect(updateMock).toHaveBeenCalledWith({
      server_settings: { ai_features_disabled: false, mcp_disabled: false },
      ai_provider: {
        provider: "anthropic",
        base_url: "",
        api_key: "sk-ant-test",
        low_model: "claude-haiku-5-5",
        high_model: "claude-sonnet-5-5",
      },
    });
    expect(notify.success).toHaveBeenCalledWith(
      "Successfully updated AI model settings."
    );
    expect(screen.getByLabelText("API key")).toHaveValue(
      UNCHANGED_PASSWORD_API_RESPONSE
    );
  });

  it("sends the API key as typed, without trimming it", async () => {
    const { user } = renderAiAndMcp();
    await user.click(screen.getByLabelText("Custom"));
    await user.type(screen.getByLabelText("API key"), " sk-ant-test ");
    await user.type(screen.getByLabelText("Low"), " claude-haiku-5-5 ");
    await user.type(screen.getByLabelText("High"), "claude-sonnet-5-5");
    await user.click(saveButton());
    expect(sentUpdate().ai_provider).toMatchObject({
      api_key: " sk-ant-test ",
      low_model: "claude-haiku-5-5",
    });
  });

  it("keeps the masked key when only a model changes", async () => {
    const { user } = renderAiAndMcp({ aiProvider: savedAnthropic });
    expect(screen.getByLabelText("Custom")).toBeChecked();
    await user.clear(screen.getByLabelText("High"));
    await user.type(screen.getByLabelText("High"), "claude-opus-5-5");
    await user.click(saveButton());
    expect(sentUpdate().ai_provider).toEqual({
      ...savedAnthropic,
      base_url: "",
      high_model: "claude-opus-5-5",
    });
  });

  it("requires a fresh key when changing the Bedrock URL on Fleet Free", async () => {
    const { user } = renderAiAndMcp({
      tier: "free",
      aiProvider: savedAnthropic,
    });
    const baseUrl = "https://bedrock-runtime.us-east-1.amazonaws.com";
    fireEvent.change(screen.getByLabelText(/Bedrock base URL/), {
      target: { value: baseUrl },
    });
    const apiKey = screen.getByLabelText("API key");
    expect(apiKey).toHaveValue("");
    await user.click(saveButton());
    expect(updateMock).not.toHaveBeenCalled();
    await user.type(apiKey, "new-bedrock-key");
    await user.click(saveButton());
    expect(sentUpdate().ai_provider).toMatchObject({
      base_url: baseUrl,
      api_key: "new-bedrock-key",
    });
  });

  it("loads a saved Bedrock URL and clears it on a provider switch", async () => {
    const baseUrl = "https://bedrock-mantle.us-east-1.api.aws";
    const { user } = renderAiAndMcp({
      aiProvider: { ...savedAnthropic, base_url: baseUrl },
    });
    expect(screen.getByLabelText(/Bedrock base URL/)).toHaveValue(baseUrl);
    await user.click(screen.getByText("Anthropic"));
    await user.click(screen.getByText("OpenAI"));
    expect(screen.getByLabelText(/Bedrock base URL/)).toHaveValue("");
    expect(screen.getByLabelText("API key")).toHaveValue("");
  });

  it("empties the key and models and uses OpenAI placeholders when the provider changes", async () => {
    const { user } = renderAiAndMcp({ aiProvider: savedAnthropic });
    await user.click(screen.getByText("Anthropic"));
    await user.click(screen.getByText("OpenAI"));
    expect(screen.getByLabelText("API key")).toHaveValue("");
    expect(screen.getByLabelText("Low")).toHaveValue("");
    expect(screen.getByLabelText("High")).toHaveValue("");
    expect(screen.getByLabelText("Low")).toHaveAttribute(
      "placeholder",
      "gpt-6-luna"
    );
    expect(screen.getByLabelText("High")).toHaveAttribute(
      "placeholder",
      "gpt-6.2-sol"
    );

    await user.click(saveButton());
    expect(screen.getByText("Enter API key")).toBeInTheDocument();
    expect(screen.getByText("Enter a model ID for Low")).toBeInTheDocument();
    expect(screen.getByText("Enter a model ID for High")).toBeInTheDocument();
    expect(updateMock).not.toHaveBeenCalled();
  });

  it("puts the saved config in the config query instead of refetching it", async () => {
    const savedConfig = createMockConfig({ ai_provider: savedAnthropic });
    updateMock.mockResolvedValue(savedConfig);
    const client = new QueryClient();
    client.setQueryData(["config"], createMockConfig());
    const invalidate = jest.spyOn(client, "invalidateQueries");
    const { user } = renderAiAndMcp({ client, aiProvider: savedAnthropic });
    await user.click(saveButton());
    await waitFor(() =>
      expect(client.getQueryData(["config"])).toEqual(savedConfig)
    );
    expect(invalidate).not.toHaveBeenCalled();
  });

  it("shows the label errors for empty fields and doesn't save", async () => {
    const { user } = renderAiAndMcp();
    await user.click(screen.getByLabelText("Custom"));
    await user.click(saveButton());
    expect(screen.getByText("Enter API key")).toBeInTheDocument();
    expect(screen.getByText("Enter a model ID for Low")).toBeInTheDocument();
    expect(screen.getByText("Enter a model ID for High")).toBeInTheDocument();
    expect(updateMock).not.toHaveBeenCalled();
  });

  it("clears the custom provider when Fleet's native AI is saved", async () => {
    const { user } = renderAiAndMcp({ aiProvider: savedAnthropic });
    await user.click(screen.getByLabelText("Fleet's native AI"));
    await user.click(saveButton());
    expect(sentUpdate().ai_provider).toEqual({
      provider: "",
      api_key: "",
      low_model: "",
      high_model: "",
    });
  });

  it("shows a rejected Bedrock URL inline and in the save toast", async () => {
    const reason =
      "Enter the regional HTTPS URL of Amazon Bedrock Runtime or Mantle without a path.";
    const response = {
      status: 422,
      data: {
        message: "Validation Failed",
        errors: [{ name: "ai_provider.base_url", reason }],
      },
    };
    updateMock.mockRejectedValueOnce(response);
    const { user } = renderAiAndMcp({ aiProvider: savedAnthropic });
    const url = screen.getByLabelText(/Bedrock base URL/);
    fireEvent.change(url, {
      target: { value: "http://bedrock-runtime.us-east-1.amazonaws.com" },
    });
    await user.type(screen.getByLabelText("API key"), "fresh-key");
    await user.click(saveButton());

    const message = `Couldn't update AI model settings. ${reason}`;
    expect(notify.error).toHaveBeenCalledWith(message, { response });
    await user.click(screen.getByLabelText("High"));
    expect(screen.getByText(reason)).toBeInTheDocument();
    await user.clear(url);
    expect(screen.queryByText(reason)).not.toBeInTheDocument();
  });

  it("shows the failed save as a toast naming the model", async () => {
    const response = {
      status: 422,
      data: {
        message: "Validation Failed",
        errors: [
          {
            name: "ai_provider.high_model",
            reason: "Model not found. Check the model ID.",
          },
        ],
      },
    };
    updateMock.mockRejectedValue(response);
    const { user } = renderAiAndMcp({ aiProvider: savedAnthropic });
    await user.clear(screen.getByLabelText("High"));
    await user.type(screen.getByLabelText("High"), "fake-id");
    await user.click(saveButton());

    expect(notify.success).not.toHaveBeenCalled();
    const [message, options] = (notify.error as jest.Mock).mock.calls[0];
    expect(options).toEqual({ response });
    const { container } = createCustomRenderer()(<>{message}</>);
    expect(container).toHaveTextContent(
      "Couldn't update AI model settings. fake-id was not found."
    );
  });

  it("disables AI models with a tooltip when Generative AI is off, and leaves them out of the save", async () => {
    const { user } = renderAiAndMcp({
      aiFeaturesDisabled: true,
      aiProvider: savedAnthropic,
    });
    expect(screen.getByLabelText("Fleet's native AI")).toBeDisabled();
    expect(screen.getByLabelText("Custom")).toBeDisabled();
    expect(screen.getByLabelText("High")).toBeDisabled();

    await user.hover(screen.getByLabelText("Custom"));
    const tooltip = await screen.findByText(/To customize AI models,/);
    expect(tooltip).toHaveTextContent(
      "To customize AI models, enable Generative AI."
    );

    await user.click(saveButton());
    expect(sentUpdate()).not.toHaveProperty("ai_provider");
  });
});

describe("AI and MCP settings — while saving", () => {
  it("disables the form and ignores a second submit until the save settles", async () => {
    let settle: (config: unknown) => void = () => undefined;
    updateMock.mockImplementation(
      () =>
        new Promise((resolve) => {
          settle = resolve;
        })
    );
    const { user, container } = renderAiAndMcp({
      aiProvider: savedAnthropic,
    });
    const save = container.querySelector("button[type='submit']");
    const form = container.querySelector("form");
    if (!save || !form) {
      throw new Error("form not rendered");
    }

    await user.click(save);
    expect(screen.getByLabelText(/Generative AI/)).toBeDisabled();
    expect(screen.getByLabelText(/MCP server/)).toBeDisabled();
    expect(screen.getByLabelText("Custom")).toBeDisabled();
    expect(screen.getByLabelText("API key")).toBeDisabled();
    expect(save).toBeDisabled();

    fireEvent.submit(form);
    expect(updateMock).toHaveBeenCalledTimes(1);

    await act(async () =>
      settle(createMockConfig({ ai_provider: savedAnthropic }))
    );
    expect(screen.getByLabelText(/Generative AI/)).toBeEnabled();
    expect(screen.getByLabelText(/MCP server/)).toBeEnabled();
    expect(screen.getByLabelText("API key")).toBeEnabled();
    expect(save).toBeEnabled();
  });
});

describe("AI and MCP settings — GitOps mode", () => {
  it("is read-only", () => {
    renderAiAndMcp({ gitOpsModeEnabled: true, aiProvider: savedAnthropic });
    expect(screen.getByLabelText(/Bedrock base URL/)).toBeDisabled();
    expect(screen.getByLabelText(/Generative AI/)).toBeDisabled();
    expect(screen.getByLabelText(/MCP server/)).toBeDisabled();
    expect(screen.getByLabelText("Fleet's native AI")).toBeDisabled();
    expect(screen.getByLabelText("Custom")).toBeDisabled();
    expect(screen.getByLabelText("API key")).toBeDisabled();
    expect(screen.getByRole("button", { name: /^save$/i })).toBeDisabled();
  });
});
