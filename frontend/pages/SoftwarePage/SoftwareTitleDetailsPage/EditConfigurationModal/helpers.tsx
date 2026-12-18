import { getErrorReason } from "interfaces/errors";
import { isServerFailure } from "pages/SoftwarePage/helpers";

/** Toast for an error `routeConfigurationError` didn't handle. A server
 * failure's reason is internal, so it gets the generic message. */
export const getErrorMessage = (err: unknown, isApplePlatform: boolean) =>
  (!isServerFailure(err) && getErrorReason(err)) ||
  (isApplePlatform
    ? "Couldn't update. Please try again."
    : "Couldn't update configuration. Please try again.");

// Used to surface error.message in UI of unknown error type
type ErrorWithMessage = {
  message: string;
  [key: string]: unknown;
};

export const isErrorWithMessage = (
  error: unknown
): error is ErrorWithMessage => {
  return (
    typeof error === "object" &&
    error !== null &&
    "message" in error &&
    typeof (error as ErrorWithMessage).message === "string"
  );
};

/** Validates a JSON string. Returns an error message or null if valid. */
export const validateJson = (value: string): string | null => {
  if (!value) {
    return null;
  }
  try {
    JSON.parse(value);
  } catch (e: unknown) {
    if (isErrorWithMessage(e)) {
      return e.message.toString();
    }
    throw e;
  }
  return null;
};

/** Returns display label for a platform value. */
export const getPlatformLabel = (platform: string): string => {
  switch (platform) {
    case "ios":
      return "iOS";
    case "ipados":
      return "iPadOS";
    case "tvos":
      return "tvOS";
    case "android":
      return "Android";
    default:
      return platform;
  }
};
