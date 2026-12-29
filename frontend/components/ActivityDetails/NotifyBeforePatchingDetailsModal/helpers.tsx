import React from "react";

import {
  INotifyActivityStatus,
  INotifySoftwareTitle,
} from "interfaces/activity";
import { getDisplayedSoftwareName } from "pages/SoftwarePage/helpers";

// Loose input — details.status is typed as `string | undefined` on
// IActivityDetails; the string comparison is safe for any input.
export const isNotifyFailure = (status: string | undefined): boolean =>
  status === "failed";

export const DEFERRED_EXIT_CODE = 50;

// Titles inlined into the intro sentence; past this we truncate to
// "..., and N more apps" and move the full list to the Apps row.
export const INLINE_APP_LIMIT = 4;
const TRUNCATED_INLINE_COUNT = 3;

export const DEFERRED_SENTENCE =
  "Another notification was displayed. Fleet will try again on the next policy run.";

// Reused across exit codes with the same retry cadence. Short-retry codes
// re-fire on the next policy run (~2 minutes); no-retry codes come from
// Fleet-side misconfiguration that won't clear on its own.
const RETRY_NEXT_RUN = "Fleet will try again on the next policy run.";
const RETRY_LATER = "Fleet will try again later.";
const NO_RETRY = "Fleet won't try again.";

// Shown for any failure exit code the notification script can return but that
// isn't enumerated below (server-side default is EndUserNotificationReasonUnexpectedFailure,
// short-retry).
export const UNEXPECTED_FAILURE_COPY = `The notification failed unexpectedly. ${RETRY_NEXT_RUN}`;

// Keyed by script exit code. The 0 entry is the offline caveat shown on
// success; non-zero entries are failure reasons. Keep in sync with the
// server-side map in server/notifications/internal/service/record_outcome.go.
export const COPY_BY_EXIT_CODE: Record<number, string> = {
  0: "If the host is offline when the patch is forced, Fleet skips the patch. When the host comes back online Fleet notifies the end user again and the patch is forced 1 hour later.",
  2: `The notification command was invalid. ${NO_RETRY}`,
  20: `The notification couldn't be sent because of an internal configuration error. ${NO_RETRY}`,
  30: `The notification couldn't load. ${RETRY_NEXT_RUN}`,
  31: `The notification couldn't load. ${RETRY_NEXT_RUN}`,
  40: `The end user wasn't logged in. ${RETRY_NEXT_RUN}`,
  41: `The screen was locked so the end user couldn't see the notification. ${RETRY_NEXT_RUN}`,
  42: `No display was connected. ${RETRY_NEXT_RUN}`,
  [DEFERRED_EXIT_CODE]: DEFERRED_SENTENCE,
  70: `Fleet Desktop had an internal error. ${RETRY_NEXT_RUN}`,
  [-2]: `Scripts are disabled on the host. ${RETRY_LATER}`,
  [-5]: `Fleet couldn't build the notification URL. ${RETRY_LATER}`,
  100: "The Fleet Desktop app is required to notify end users. Add the app from the Fleet-maintained catalog and deploy to all your hosts.",
  101: "The Fleet Desktop app v1.5.0 is required to notify end users. Add the app from the Fleet-maintained catalog and deploy to all your hosts.",
};

export const EARLY_NOTICE_NOTIFIED_MESSAGE =
  "End user was notified about the patch deadline.";

// Covers both success (exit 0 caveat) and failure sentences.
export const getCaveatMessage = (
  status: INotifyActivityStatus,
  scriptExecutionId?: string,
  exitCode?: number | null,
  timeBefore?: number | null
): string | null => {
  const isFailure = status === "failed";
  // Absence of script_execution_id signals a server-side deferral, which the
  // BE only emits as a failure. Guard against showing a caveat next to a
  // success icon if the invariant ever slips.
  if (!scriptExecutionId) return isFailure ? DEFERRED_SENTENCE : null;
  if (exitCode === null || exitCode === undefined) return null;
  // Mirror guard: exit 0 is the success caveat; don't show it next to a red icon.
  if (isFailure && exitCode === 0) return null;
  if (!isFailure && exitCode === 0 && timeBefore === null)
    return EARLY_NOTICE_NOTIFIED_MESSAGE;
  if (COPY_BY_EXIT_CODE[exitCode]) return COPY_BY_EXIT_CODE[exitCode];
  // Mirror the server's unexpected-failure default so a non-zero exit code the
  // frontend doesn't recognize still gets a reason line instead of "---".
  return isFailure ? UNEXPECTED_FAILURE_COPY : null;
};

// Shared react-query retry: give up on 404, otherwise retry up to 3 times.
export const retryUnless404 = (
  failureCount: number,
  err: { status?: number } | undefined
): boolean => err?.status !== 404 && failureCount < 3;

// One source of truth for the "1 hour" / "5 minutes" mapping.
export const formatNotifyTimeLabel = (timeBefore?: number): string =>
  timeBefore === 300 ? "5 minutes" : "1 hour";

// Longer-form success caveat; intentionally different from COPY_BY_EXIT_CODE[0].
export const getAutomationNotifiedMessage = (
  timeBefore?: number | null
): string =>
  timeBefore === null
    ? EARLY_NOTICE_NOTIFIED_MESSAGE
    : `End user was notified. Patch will be forced in ${formatNotifyTimeLabel(
        timeBefore
      )}. If the host is offline when a patch should be forced, Fleet notifies the end user again when it comes back online and patches it after 1 hour.`;

export const SKIPPED_INSTALL_NOTIFY_EXPLANATION =
  "The app was open. The end user will be notified before the patch is forced.";

export const SKIPPED_INSTALL_DEADLINE_EXPLANATION =
  "The app was open. Fleet will notify the end user about the patch deadline.";

// Shared with the "End user experience" dropdown — keep in sync.
export const PATCHING_END_USER_EXPERIENCE_URL =
  "https://fleetdm.com/learn-more-about/patching-end-user-experience";

// Exit codes that append the "End user experience" learn-more link.
export const EXIT_CODES_NEEDING_EUE_LINK: ReadonlySet<number> = new Set([
  100,
  101,
]);

// Single-install-result path only (SoftwareInstallDetailsModal). That endpoint
// runs EnhanceOutputDetails before serializing, so pre_install_query_output
// carries the full "The app was open..." copy. Both deadline and notify
// variants include "Fleet notifies the end user"; the deadline marker is
// strictly more specific, so check it first.
//
// Activity-feed consumers must NOT use these — the automation activities
// endpoint returns raw pre_install_output (empty on skips). Use the dedicated
// `patch_deadline` and `notify_before_patching` booleans on IActivityDetails.
const NOTIFY_SKIP_MARKER = "Fleet notifies the end user";
const DEADLINE_SKIP_MARKER = "patch deadline";
export const isPatchDeadlineSkip = (
  preInstallOutput?: string | null
): boolean => !!preInstallOutput?.includes(DEADLINE_SKIP_MARKER);
export const isNotifyBeforePatchingSkip = (
  preInstallOutput?: string | null
): boolean =>
  !!preInstallOutput?.includes(NOTIFY_SKIP_MARKER) &&
  !isPatchDeadlineSkip(preInstallOutput);

// Legacy activity rows stored only software_titles (string[]); new rows add
// software with per-team display name overrides. Accept both so callers can
// pass `details.software ?? details.software_titles` without branching.
export type NotifyTitleInput = string | INotifySoftwareTitle;

export const toSoftwareTitle = (
  input: NotifyTitleInput
): INotifySoftwareTitle =>
  typeof input === "string" ? { title: input } : input;

// Bold titles, Oxford comma. Inline all when ≤ INLINE_APP_LIMIT; past that
// truncate to 3 + ", and N more apps". Returns null on empty input.
export const renderNotifyTitleList = (
  titles: NotifyTitleInput[]
): React.ReactNode => {
  if (titles.length === 0) return null;
  const items = titles.map(toSoftwareTitle);
  const bold = (item: INotifySoftwareTitle) => (
    <strong>{getDisplayedSoftwareName(item.title, item.display_name)}</strong>
  );
  if (items.length === 1) return bold(items[0]);
  if (items.length === 2) {
    return (
      <>
        {bold(items[0])} and {bold(items[1])}
      </>
    );
  }
  if (items.length <= INLINE_APP_LIMIT) {
    const head = items.slice(0, -1);
    const tail = items[items.length - 1];
    return (
      <>
        {head.map((item, i) => (
          <React.Fragment key={item.title_id ?? item.title}>
            {bold(item)}
            {i < head.length - 1 ? ", " : ", and "}
          </React.Fragment>
        ))}
        {bold(tail)}
      </>
    );
  }
  // When truncating past INLINE_APP_LIMIT, always name the first N inline;
  // overflow is always ≥ 2, so no pluralize needed.
  const shown = items.slice(0, TRUNCATED_INLINE_COUNT);
  const overflow = items.length - TRUNCATED_INLINE_COUNT;
  return (
    <>
      {bold(shown[0])}, {bold(shown[1])}, {bold(shown[2])}, and {overflow} more
      apps
    </>
  );
};
