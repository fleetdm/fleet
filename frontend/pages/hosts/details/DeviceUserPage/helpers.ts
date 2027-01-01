import { AxiosError } from "axios";

import { getErrorReason } from "interfaces/errors";
import { IHostIssues } from "interfaces/host";
import { IDeviceSetupStatus, ISetupStep } from "interfaces/setup";
import { SCRIPT_PACKAGE_SOURCES } from "interfaces/software";

const DEFAULT_ERROR_MESSAGE = "refetch error.";

// eslint-disable-next-line import/prefer-default-export
export const getErrorMessage = (e: unknown, hostName: string) => {
  return `Host "${hostName}" ${DEFAULT_ERROR_MESSAGE}`;
};

export const hasRemainingSetupSteps = (
  statuses: ISetupStep[] | null | undefined
) => {
  if (!statuses || statuses.length === 0) {
    // not configured or no software selected
    return false;
  }

  return statuses.some((s) => ["pending", "running"].includes(s.status));
};

// On the Windows sign-in screen, keep checking until zero-touch setup ends,
// since it can fail with no failed step.
export const shouldPollSetupStatus = (
  status: IDeviceSetupStatus | undefined,
  onSignInScreen: boolean
) =>
  hasRemainingSetupSteps(status?.steps) ||
  (onSignInScreen && status?.zeroTouchStatus === "setting_up");

export const getFailedSoftwareInstall = (
  statuses: ISetupStep[] | null | undefined
): ISetupStep | null => {
  if (!statuses || statuses.length === 0) {
    // not configured or no software selected
    return null;
  }

  const failedSoftware = statuses.filter(
    (s) =>
      (s.type === "software_install" || s.type === "software_script_run") &&
      s.status === "failure"
  );
  if (failedSoftware.length === 0) {
    return null;
  }
  // Find the first one with an error message, otherwise return the first one.
  const firstWithError = failedSoftware.find((s) => s.error);
  return firstWithError ?? failedSoftware[0];
};

/** Checks if the software is a script-only package (sh, ps1, or py)
 * by examining the source field from the API */
export const isSoftwareScriptSetup = (s: ISetupStep) => {
  if (!s.source) return false;

  return SCRIPT_PACKAGE_SOURCES.includes(s.source);
};

// Hosts after enrollment during which we suppress the "host is offline" banner.
// Orbit endpoints do not update host_seen_times, so a freshly enrolled host can appear offline
// until its first osquery distributed-read check-in (typically within 5-10 minutes).
const RECENTLY_ENROLLED_THRESHOLD_MS = 10 * 60 * 1000;

export const isRecentlyEnrolled = (
  lastEnrolledAt: string | undefined
): boolean => {
  if (!lastEnrolledAt) return false;
  const enrolledAt = new Date(lastEnrolledAt).getTime();
  if (isNaN(enrolledAt)) return false;
  // Require a non-negative delta so a future timestamp (e.g. from client/server clock skew) is not
  // treated as "recent" and does not hide a real offline state indefinitely.
  const delta = Date.now() - enrolledAt;
  return delta >= 0 && delta < RECENTLY_ENROLLED_THRESHOLD_MS;
};

// Same solution as defined in /templates/enroll-ota.html (https://github.com/fleetdm/fleet/pull/26592)
export const isIPhone = (navigator: Navigator) =>
  /iPhone/i.test(navigator.userAgent);
export const isIPad = (navigator: Navigator) =>
  /iPad/i.test(navigator.userAgent) ||
  (/Macintosh/i.test(navigator.userAgent) &&
    navigator.maxTouchPoints !== undefined &&
    navigator.maxTouchPoints > 1);
// Android does not have access to this UI
export const isMac = (navigator: Navigator) =>
  (/Macintosh/i.test(navigator.userAgent) && !isIPad) ||
  /Mac OS X/i.test(navigator.userAgent);

interface IDeviceAPIError {
  status?: number;
  data?: { sso_required?: boolean };
}

export const isSSORequiredError = (error: unknown): boolean => {
  const response = error as IDeviceAPIError | null | undefined;
  return response?.status === 401 && response?.data?.sso_required === true;
};

const ssoAttemptKey = (deviceAuthToken: string) =>
  `fleet-device-sso-attempt:${deviceAuthToken}`;

/** One automatic trip to the IdP per token. Coming back still unauthenticated
 * means the session cookie never stuck (blocked cookies, clock skew), and
 * initiating again would bounce the end user between Fleet and the IdP forever.
 *
 * Unreadable storage also answers false, not just a spent attempt: the guard
 * only works if the flag survives a full page navigation, so a browser that
 * won't store it cannot be given automatic attempts at all. Access is guarded
 * because browsers configured to block site data throw on it. That
 * configuration usually blocks the SSO session cookie too, which is exactly
 * when the loop would run. Signing in by hand still works; it just costs a
 * click. */
export const canAutoInitiateDeviceSSO = (deviceAuthToken: string): boolean => {
  try {
    return sessionStorage.getItem(ssoAttemptKey(deviceAuthToken)) === null;
  } catch {
    return false;
  }
};

/** Returns whether the attempt will still be there after the trip to the IdP. */
export const recordDeviceSSOAttempt = (deviceAuthToken: string): boolean => {
  const key = ssoAttemptKey(deviceAuthToken);
  try {
    sessionStorage.setItem(key, "1");
    return sessionStorage.getItem(key) !== null;
  } catch {
    return false;
  }
};

/** Returns whether an automatic attempt is available again, so a browser that
 * cannot store the flag is not handed a fresh automatic attempt by a
 * successful load. */
export const clearDeviceSSOAttempt = (deviceAuthToken: string): boolean => {
  try {
    sessionStorage.removeItem(ssoAttemptKey(deviceAuthToken));
    return true;
  } catch {
    return false;
  }
};

const ENTRA_SECRET_FRAGMENT = "#entra_sign_in_secret=";

const entraSecretKey = (deviceAuthToken: string) =>
  `fleet-entra-sign-in-secret:${deviceAuthToken}`;

const parseEntraSignInSecret = (hash: string): string =>
  hash.startsWith(ENTRA_SECRET_FRAGMENT)
    ? hash.slice(ENTRA_SECRET_FRAGMENT.length)
    : "";

/** Remembers the secret in the web clip's link for the tab, since the page can
 * load again without it after an SSO redirect. Returns whether there was one
 * and it was stored, so it can be taken out of the URL. */
export const storeEntraSignInSecret = (
  deviceAuthToken: string,
  hash: string
): boolean => {
  const secret = parseEntraSignInSecret(hash);
  if (!secret) {
    return false;
  }
  try {
    sessionStorage.setItem(entraSecretKey(deviceAuthToken), secret);
    return true;
  } catch {
    return false;
  }
};

/** Returns the secret the Microsoft sign-in requires, from the URL or the one
 * remembered for the tab, or an empty string. */
export const getEntraSignInSecret = (
  deviceAuthToken: string,
  hash: string
): string => {
  const secret = parseEntraSignInSecret(hash);
  if (secret) {
    return secret;
  }
  try {
    return sessionStorage.getItem(entraSecretKey(deviceAuthToken)) ?? "";
  } catch {
    return "";
  }
};

interface IFleetDesktopSSOResult {
  /** One-time code to trade for the session; absent when sign-in failed. */
  code?: string;
  error?: string;
}

type IFleetDesktopSSOMessage =
  | { action: "waitForWindow" }
  | { action: "signIn"; url: string };

interface IFleetDesktopSSOBridge {
  postMessage: (
    message: IFleetDesktopSSOMessage
  ) => Promise<IFleetDesktopSSOResult>;
}

/** The Fleet Desktop macOS app shows this page in a web view, where an IdP's
 * security key and passkey prompts can't work. When present, this hands the
 * IdP sign-in to the app: `signIn` runs it in the system's web authentication
 * session and resolves with what Fleet's callback sent back.
 *
 * The app loads this page in the background at launch. `waitForWindow`
 * resolves once the end user has the app's window open, so the sign-in isn't
 * started (and left to expire) before anyone is there to complete it. */
export const getFleetDesktopSSOBridge = ():
  | IFleetDesktopSSOBridge
  | undefined =>
  (window as {
    webkit?: {
      messageHandlers?: { fleetDesktopSSO?: IFleetDesktopSSOBridge };
    };
  }).webkit?.messageHandlers?.fleetDesktopSSO;

export const isMismatchedSSOUserError = (error: AxiosError | null): boolean =>
  error?.status === 400 &&
  getErrorReason(error) === "mismatched SSO user for this device";

/** End users never see hidden policies, so their issue counts exclude hidden failures */
export const toEndUserIssues = (issues: IHostIssues): IHostIssues => {
  if (issues.failing_unhidden_policies_count === undefined) {
    return issues;
  }
  const hiddenFailing =
    issues.failing_policies_count - issues.failing_unhidden_policies_count;
  return {
    ...issues,
    failing_policies_count: issues.failing_unhidden_policies_count,
    total_issues_count: issues.total_issues_count - hiddenFailing,
  };
};

/** Replaces the page in history so Back doesn't land on a page that would
 * leave again. A wrapper because jsdom can't stub `window.location`. */
export const replaceLocation = (url: string) => {
  window.location.replace(url);
};

/** A wrapper for the same reason as `replaceLocation`. */
export const assignLocation = (url: string) => {
  window.location.assign(url);
};

/** A wrapper for the same reason as `replaceLocation`. */
export const reloadPage = () => {
  window.location.reload();
};
