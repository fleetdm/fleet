import React from "react";

import { getErrorReason } from "interfaces/errors";

/** The field Fleet reports a failure at the customer's AI provider on. */
const AI_PROVIDER_ERROR_FIELD = "ai_provider";

const SETTINGS_PATH = <b>Organization settings &gt; AI and MCP</b>;

/** The server's fixed reasons (server/fleet/ai_provider.go), mapped to the text
 * Figma shows after "Couldn't generate profile." or "Couldn't autofill policy."
 * A reason missing here falls back to the server's text. */
const AI_PROVIDER_ERROR_MESSAGES: Record<string, React.ReactNode> = {
  "Your AI provider's API key isn't valid.": (
    <>
      Your AI provider&apos;s API key isn&apos;t valid. Check your AI provider
      settings in {SETTINGS_PATH}.
    </>
  ),
  "Your AI provider account has no available credits.":
    "Your AI provider account has no available credits. Add credits in your provider's console.",
  "Couldn't connect to your AI provider.":
    "Couldn't connect to your AI provider. Please try again later.",
  "Your AI provider is rate limiting requests.":
    "Your AI provider is rate limiting requests. Please try again later.",
  "The model wasn't found.": (
    <>
      The model wasn&apos;t found. Check your AI provider settings in{" "}
      {SETTINGS_PATH}.
    </>
  ),
};

/** The reason of a failure at the customer's AI provider, or undefined for any
 * other error. */
export const getAIProviderErrorReason = (e: unknown): string | undefined =>
  getErrorReason(e, { nameEquals: AI_PROVIDER_ERROR_FIELD }) || undefined;

/** Figma's text for a provider failure reason. A reason it doesn't know shows
 * as the server sent it. */
export const getAIProviderErrorMessage = (reason: string): React.ReactNode =>
  AI_PROVIDER_ERROR_MESSAGES[reason] ?? reason;
