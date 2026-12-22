import {
  PRE_INSTALL_QUERY_FAIL_OUTPUT,
  formatPreInstallQueryOutput,
  SKIPPED_INSTALL_DETAILS,
} from "components/ActivityDetails/InstallDetails/constants";
import {
  getAutomationNotifiedMessage,
  getCaveatMessage,
  SKIPPED_INSTALL_DEADLINE_EXPLANATION,
  SKIPPED_INSTALL_NOTIFY_EXPLANATION,
} from "components/ActivityDetails/NotifyBeforePatchingDetailsModal/helpers";
import { ActivityType } from "interfaces/activity";
import { IPolicyAutomationActivity } from "interfaces/policy";
import { getDisplayedSoftwareName } from "pages/SoftwarePage/helpers";
import { Colors } from "styles/var/colors";

const withName = (base: string, name?: string) =>
  name ? `${base} (${name})` : base;

// The automation activities endpoint returns raw pre_install_output (empty on
// skips, since EnhanceOutputDetails runs only on the single-install-result
// path), so the deadline/notify discriminator must come from the dedicated
// booleans on the activity details. Both are undefined on legacy skip rows.
export const isDeadlineSkip = (activity: IPolicyAutomationActivity): boolean =>
  activity.details?.patch_deadline === true;

export const isNotifySkip = (activity: IPolicyAutomationActivity): boolean =>
  activity.details?.notify_before_patching === true ||
  (activity.details?.notify_before_patching === undefined &&
    activity.details?.patch_when_closed === false &&
    !isDeadlineSkip(activity));

// One notify activity can cover several policies (bundled toast). The row is
// scoped to a single policy, so pick the title paired with currentPolicyId
// from the parallel software / software_titles / policy_ids arrays. Pairing
// is only safe when the array used and policy_ids have the same length (the
// BE skips policy_ids entries for deleted policies, which desyncs indexing).
// Prefer `software` so admin display-name overrides win; fall back to the
// legacy flat `software_titles` for pre-override activity rows.
const getNotifySoftwareName = (
  details: IPolicyAutomationActivity["details"] | undefined,
  currentPolicyId?: number
): string | undefined => {
  const software = details?.software;
  const titles = details?.software_titles;
  const policyIds = details?.policy_ids;
  const pickIndex = (len: number): number | undefined => {
    if (currentPolicyId === undefined || !policyIds) return undefined;
    if (policyIds.length !== len) return undefined;
    const i = policyIds.indexOf(currentPolicyId);
    return i === -1 ? undefined : i;
  };
  if (software && software.length > 0) {
    const i = pickIndex(software.length) ?? 0;
    return getDisplayedSoftwareName(
      software[i].title,
      software[i].display_name
    );
  }
  if (titles && titles.length > 0) {
    const i = pickIndex(titles.length);
    if (i !== undefined) return titles[i];
  }
  return details?.software_title || titles?.[0];
};

/** Label for the "Automation" column. `currentPolicyId` scopes multi-title
 *  notify activities to the title patched by that policy. */
export const getAutomationRunDisplayName = (
  activity: IPolicyAutomationActivity,
  currentPolicyId?: number
): string => {
  const { type, status, details } = activity;
  const failed = status === "error";

  switch (type) {
    case ActivityType.InstalledSoftware:
    case ActivityType.InstalledAppStoreApp: {
      const installedName = getDisplayedSoftwareName(
        details?.software_title,
        details?.software_display_name
      );
      // App-open skips are recorded as failed_install but aren't failures.
      if (details?.skipped_install) {
        return withName("Patch skipped", installedName);
      }
      return withName(
        failed ? "Software failed" : "Software installed",
        installedName
      );
    }
    case ActivityType.NotifiedEndUserBeforePatching:
      return withName(
        failed ? "Failed to notify" : "Notified end user",
        getNotifySoftwareName(details, currentPolicyId)
      );
    case ActivityType.RanScript:
      return withName(
        failed ? "Script failed" : "Script ran",
        details?.script_name
      );
    case ActivityType.RanAutomationCalendarEvent:
      return "Calendar event created";
    case ActivityType.FailedAutomationCalendarEvent:
      return "Calendar event failed";
    case ActivityType.RanAutomationConditionalAccess:
      return "Single sign-on blocked";
    case ActivityType.FailedAutomationConditionalAccess:
      return "Single sign-on failed";
    case ActivityType.RanAutomationWebhook:
      return "Webhook queued";
    case ActivityType.FailedAutomationWebhook:
      return "Webhook failed";
    case ActivityType.RanAutomationTicket:
      return "Ticket queued";
    case ActivityType.FailedAutomationTicket:
      return "Ticket failed";
    case ActivityType.ResentConfigurationProfile:
      // A resend is only recorded once the profile is queued for redelivery, so this row is
      // always a success; whether the profile then verifies shows on the host, not here.
      return withName("Configuration profile resent", details?.profile_name);
    default:
      return failed ? "Automation failed" : "Automation ran";
  }
};

/** Grey "!" for deliberate non-successes (app-open skips, notify success);
 *  red for failures, green for successes. */
export const getAutomationStatusIcon = (
  activity: IPolicyAutomationActivity
): { name: "error" | "success"; color?: Colors } => {
  if (activity.details?.skipped_install) {
    return { name: "error", color: "ui-fleet-black-50" };
  }
  if (
    activity.type === ActivityType.NotifiedEndUserBeforePatching &&
    activity.status === "success"
  ) {
    return { name: "error", color: "ui-fleet-black-50" };
  }
  return activity.status === "error" ? { name: "error" } : { name: "success" };
};

/**
 * Text shown in the "Details" column: the explanation for a deferred patch, the
 * remote error response for failures, or the script/install output for the task
 * activities. Empty when none apply.
 */
export const getDetailOutputText = (
  activity: IPolicyAutomationActivity
): string => {
  // Notify success/deferral: computed sentence keyed on time_before.
  if (
    activity.type === ActivityType.NotifiedEndUserBeforePatching &&
    activity.status === "success"
  ) {
    return getAutomationNotifiedMessage(activity.details?.time_before);
  }
  // Notify failure: reason keyed on the notification script's exit code (e.g.
  // screen locked → 41). Falls through to the generic output fallback below
  // when neither the exit code nor a deferred-notification signal is present.
  if (
    activity.type === ActivityType.NotifiedEndUserBeforePatching &&
    activity.status === "error"
  ) {
    const reason = getCaveatMessage(
      "failed",
      activity.details?.script_execution_id,
      activity.details?.exit_code
    );
    if (reason) return reason;
  }
  const preInstallOutput = formatPreInstallQueryOutput(
    activity.pre_install_output ?? ""
  );
  if (preInstallOutput !== (activity.pre_install_output ?? ""))
    return preInstallOutput;
  if (activity.details?.skipped_install) {
    if (isDeadlineSkip(activity)) return SKIPPED_INSTALL_DEADLINE_EXPLANATION;
    if (isNotifySkip(activity)) return SKIPPED_INSTALL_NOTIFY_EXPLANATION;
    return SKIPPED_INSTALL_DETAILS;
  }
  if (activity.status === "error" && activity.details?.error_response) {
    return activity.details.error_response;
  }
  // An empty (not null) pre-install output means the installer's own query ran and returned nothing.
  // Only a software install activity carries a pre-install query at all.
  if (
    activity.type === ActivityType.InstalledSoftware &&
    activity.status === "error" &&
    activity.pre_install_output === ""
  ) {
    return PRE_INSTALL_QUERY_FAIL_OUTPUT;
  }
  // Fall back through the install stages so the failing stage's output shows.
  return (
    activity.output || activity.post_install_output || preInstallOutput || ""
  );
};
