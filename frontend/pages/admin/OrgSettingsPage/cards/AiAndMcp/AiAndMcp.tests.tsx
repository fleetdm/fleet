import { act, fireEvent, screen } from "@testing-library/react";
import React from "react";

import createMockConfig from "__mocks__/configMock";
import { createCustomRenderer, createMockRouter } from "test/test-utils";

import AiAndMcp from "./AiAndMcp";

const renderAiAndMcp = (
  overrides: {
    handleSubmit?: jest.Mock;
    gitOpsModeEnabled?: boolean;
    tier?: string;
    mcpDisabled?: boolean;
    aiFeaturesDisabled?: boolean;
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
    gitops: {
      ...baseConfig.gitops,
      gitops_mode_enabled: !!overrides.gitOpsModeEnabled,
      repository_url: overrides.gitOpsModeEnabled
        ? "https://github.com/example/fleet-gitops"
        : baseConfig.gitops.repository_url,
    },
  };
  const handleSubmit =
    overrides.handleSubmit ?? jest.fn().mockResolvedValue(true);
  const render = createCustomRenderer({
    context: { app: { isPremiumTier, config } },
  });
  const utils = render(
    <AiAndMcp
      appConfig={config}
      handleSubmit={handleSubmit}
      isPremiumTier={isPremiumTier}
      isUpdatingSettings={false}
      router={createMockRouter()}
    />
  );
  return { ...utils, handleSubmit };
};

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
    const { user, handleSubmit } = renderAiAndMcp();
    await user.click(
      screen.getByRole("checkbox", { name: "disableAIFeatures" })
    );
    await user.click(screen.getByRole("button", { name: /^save$/i }));
    expect(handleSubmit).toHaveBeenCalledWith({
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
    const { user, handleSubmit } = renderAiAndMcp();
    await user.click(screen.getByRole("checkbox", { name: "disableMCP" }));
    await user.click(screen.getByRole("button", { name: /^save$/i }));
    expect(handleSubmit.mock.calls[0][0].server_settings.mcp_disabled).toBe(
      true
    );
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

describe("AI and MCP settings — while saving", () => {
  it("disables the form and ignores a second submit until the save settles", async () => {
    let settle: (saved: boolean) => void = () => undefined;
    const handleSubmit = jest.fn(
      () =>
        new Promise<boolean>((resolve) => {
          settle = resolve;
        })
    );
    const { user, container } = renderAiAndMcp({ handleSubmit });
    const save = container.querySelector("button[type='submit']");
    const form = container.querySelector("form");
    if (!save || !form) {
      throw new Error("form not rendered");
    }

    await user.click(save);
    expect(screen.getByLabelText(/Generative AI/)).toBeDisabled();
    expect(screen.getByLabelText(/MCP server/)).toBeDisabled();
    expect(save).toBeDisabled();

    fireEvent.submit(form);
    expect(handleSubmit).toHaveBeenCalledTimes(1);

    await act(async () => settle(true));
    expect(screen.getByLabelText(/Generative AI/)).toBeEnabled();
    expect(screen.getByLabelText(/MCP server/)).toBeEnabled();
    expect(save).toBeEnabled();
  });
});

describe("AI and MCP settings — GitOps mode", () => {
  it("is read-only", () => {
    renderAiAndMcp({ gitOpsModeEnabled: true });
    expect(screen.getByLabelText(/Generative AI/)).toBeDisabled();
    expect(screen.getByLabelText(/MCP server/)).toBeDisabled();
    expect(screen.getByRole("button", { name: /^save$/i })).toBeDisabled();
  });
});
