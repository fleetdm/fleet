// The callback page needs the start URL to offer a fresh sign-in: the Windows sign-in screen's web view has no back button
// or address bar, and fleetd can take up to a day to reopen the page in a browser. sessionStorage lasts as long as the view
// or tab and survives the round trip to the IdP.
const SIGN_IN_START_KEY = "fleet_sign_in_start";

// Storage that's full or turned off throws. The sign-in goes on without it; the callback page then shows its usual error.
// The error the screen opened with is dropped: a retry checks the IdP again.
export const rememberSignInStart = (url: string) => {
  try {
    const start = new URL(url);
    start.searchParams.delete("sign_in_error");
    sessionStorage.setItem(SIGN_IN_START_KEY, start.toString());
  } catch {
    // ignored, see above
  }
};

export const forgetSignInStart = () => {
  try {
    sessionStorage.removeItem(SIGN_IN_START_KEY);
  } catch {
    // ignored, see above
  }
};

export const getSignInStart = (): string | null => {
  try {
    return sessionStorage.getItem(SIGN_IN_START_KEY);
  } catch {
    return null;
  }
};

/** Only Windows zero-touch's sign-in screen has a sign-in token. The page fleetd opens in a browser on Windows and Linux doesn't. */
export const isSignInScreenStart = (url: string): boolean =>
  !!new URL(url).searchParams.get("sign_in_token");

/** Why the server couldn't start the IdP sign-in: fleetd gets the same values in its config. */
export type SignInStartError = "idp_not_configured" | "idp_unavailable";

const SIGN_IN_START_ERROR_MESSAGES: Record<SignInStartError, string> = {
  idp_not_configured:
    "Your IT team needs to connect an identity provider (IdP) in Fleet before you can sign in. Once they do, select Sign in again.",
  idp_unavailable:
    "There's an issue with your organization's IdP setup. Please contact your IT admin.",
};

const DEFAULT_SIGN_IN_START_ERROR_MESSAGE =
  "Couldn't start signing in. Try again. If this keeps happening, contact your IT team.";

const isSignInStartError = (reason: unknown): reason is SignInStartError =>
  typeof reason === "string" &&
  Object.prototype.hasOwnProperty.call(SIGN_IN_START_ERROR_MESSAGES, reason);

export const getSignInStartErrorMessage = (reason?: string): string =>
  isSignInStartError(reason)
    ? SIGN_IN_START_ERROR_MESSAGES[reason]
    : DEFAULT_SIGN_IN_START_ERROR_MESSAGE;

interface ISignInStartAPIError {
  data?: { sign_in_error?: string };
}

/** The reason a failed sign-in start carries, if any. */
export const getSignInStartErrorReason = (error: unknown): string | undefined =>
  (error as ISignInStartAPIError | null | undefined)?.data?.sign_in_error;
