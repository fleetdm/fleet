import { render } from "@testing-library/react";
import React from "react";

import Textarea from "./Textarea";

const renderedText = (output: string) => {
  const { container } = render(<Textarea variant="code">{output}</Textarea>);
  return container.querySelector(".textarea")?.textContent;
};

describe("Textarea", () => {
  it("renders Windows CRLF output with single line breaks", () => {
    // Server prefix uses LF; PowerShell stdout captured by fleetd uses CRLF.
    const output =
      "Installing software...\nSuccess\nDevice license: Succeeded\r\nClosed the open app.\r\nOpenAI.Codex_2p2nqsd0c76g0: Starting 0%\r\n";
    expect(renderedText(output)).toBe(
      "Installing software...\nSuccess\nDevice license: Succeeded\nClosed the open app.\nOpenAI.Codex_2p2nqsd0c76g0: Starting 0%\n"
    );
  });

  it("still breaks lines on a lone carriage return", () => {
    expect(renderedText("10%\r20%\r100%\n")).toBe("10%\n20%\n100%\n");
  });
});
