import classnames from "classnames";
import { formatInTimeZone } from "date-fns-tz";
import React, { useContext } from "react";
import { browserHistory } from "react-router";

import Button from "components/buttons/Button";
import Card from "components/Card";
import DataSet from "components/DataSet";
import StatusIndicator from "components/StatusIndicator";
import TooltipWrapper from "components/TooltipWrapper";
import { AppContext } from "context/app";
import { IHostMaintenanceWindow } from "interfaces/host";
import { BootstrapPackageStatus } from "interfaces/mdm";
import {
  isAndroid,
  isAppleMdmOnlyPlatform,
  isMacOS,
} from "interfaces/platform";
import IssuesIndicator from "pages/hosts/components/IssuesIndicator";
import { getHostStatus, getHostStatusTooltipText } from "pages/hosts/helpers";
import PATHS from "router/paths";
import {
  DATE_FNS_FORMAT_STRINGS,
  DEFAULT_EMPTY_CELL_VALUE,
} from "utilities/constants";
import { formatHostLocalDeadline } from "utilities/helpers";
import { canWriteSoftware } from "utilities/permissions/permissions";
import { getPathWithQueryParams } from "utilities/url";

import BootstrapPackageIndicator from "./BootstrapPackageIndicator/BootstrapPackageIndicator";

const baseClass = "host-summary-card";

interface IBootstrapPackageData {
  status?: BootstrapPackageStatus | "";
  details?: string;
}

interface IHostSummaryProps {
  summaryData: any; // TODO: create interfaces for this and use consistently across host pages and related helpers
  bootstrapPackageData?: IBootstrapPackageData;
  isPremiumTier?: boolean;
  /** Admin-only (not My device). Patch deadline flows through to both
   * endpoints, so the admin pages must opt in explicitly. */
  showPatchDeadline?: boolean;
  toggleBootstrapPackageModal?: () => void;
  toggleOnlineHistoryModal?: () => void;
  className?: string;
}

const HostSummary = ({
  summaryData,
  bootstrapPackageData,
  isPremiumTier,
  showPatchDeadline,
  toggleBootstrapPackageModal,
  toggleOnlineHistoryModal,
  className,
}: IHostSummaryProps): JSX.Element => {
  const { currentUser } = useContext(AppContext);
  const classNames = classnames(baseClass, className);

  const { status, platform, mdm } = summaryData;

  const isAndroidHost = isAndroid(platform);
  const isMdmOnlyAppleHost = isAppleMdmOnlyPlatform(platform);
  const isMacHost = isMacOS(platform);

  const renderIssues = () => (
    <DataSet
      title="Issues"
      value={
        <IssuesIndicator
          totalIssuesCount={summaryData.issues.total_issues_count}
          criticalVulnerabilitiesCount={
            summaryData.issues.critical_vulnerabilities_count
          }
          failingPoliciesCount={summaryData.issues.failing_policies_count}
          tooltipPosition="bottom"
        />
      }
    />
  );

  const renderHostTeam = () => (
    <DataSet
      title="Fleet"
      value={
        summaryData.fleet_name !== DEFAULT_EMPTY_CELL_VALUE ? (
          `${summaryData.fleet_name}`
        ) : (
          <span className="no-team">Unassigned</span>
        )
      }
    />
  );

  const renderStatus = () => {
    const displayedStatus = getHostStatus(status, mdm?.enrollment_status);
    const tooltipText = getHostStatusTooltipText(displayedStatus, platform);
    const indicator = (
      <StatusIndicator
        value={displayedStatus}
        tooltip={tooltipText ? { tooltipText, position: "bottom" } : undefined}
      />
    );
    return (
      <DataSet
        title="Status"
        value={
          toggleOnlineHistoryModal ? (
            <Button variant="link" onClick={toggleOnlineHistoryModal}>
              {indicator}
            </Button>
          ) : (
            indicator
          )
        }
      />
    );
  };

  const renderPatchDeadline = () => {
    const { patch_deadline_at, timezone } = summaryData;
    const fleetId =
      typeof summaryData.fleet_id === "number" ? summaryData.fleet_id : null;
    const hasDeadline =
      !!patch_deadline_at && patch_deadline_at !== DEFAULT_EMPTY_CELL_VALUE;
    const hasHostTimezone = !!timezone && timezone !== DEFAULT_EMPTY_CELL_VALUE;
    // Deadline loading is independent of timezone collection, so hold the row
    // at "---" until both land. Otherwise the tooltip ("host's local time")
    // would be lying while the formatter silently falls back to UTC.
    const deadline =
      hasDeadline && hasHostTimezone
        ? formatHostLocalDeadline(patch_deadline_at, timezone)
        : null;

    const value = deadline ? (
      <TooltipWrapper tipContent="The deadline is in the host's local time.">
        {deadline}
      </TooltipWrapper>
    ) : (
      DEFAULT_EMPTY_CELL_VALUE
    );

    return (
      <DataSet
        title={
          <>
            Patch deadline
            {canWriteSoftware(currentUser, fleetId) && (
              <Button
                variant="subdued"
                icon="pencil"
                ariaLabel="Edit patch deadline"
                onClick={() =>
                  browserHistory.push(
                    getPathWithQueryParams(
                      PATHS.SOFTWARE_LIBRARY_SETTINGS_PATCH_DEADLINE,
                      { fleet_id: fleetId ?? 0 }
                    )
                  )
                }
              />
            )}
          </>
        }
        value={value}
      />
    );
  };

  const renderMaintenanceWindow = ({
    starts_at,
    timezone,
  }: IHostMaintenanceWindow) => {
    const formattedStartsAt = formatInTimeZone(
      starts_at,
      // since startsAt is already localized and contains offset information, this 2nd parameter is
      // logically redundant. It's included here to allow use of date-fns-tz.formatInTimeZone instead of date-fns.format, which
      // allows us to format a UTC datetime without converting to the user-agent local time.
      timezone || "UTC",
      DATE_FNS_FORMAT_STRINGS.dateAtTime
    );

    const tip =
      timezone && timezone !== "UTC" ? (
        <>
          End user&apos;s time zone:
          <br />
          (GMT{starts_at.slice(-6)}) {timezone.replace("_", " ")}
        </>
      ) : (
        <>
          End user&apos;s timezone unavailable.
          <br />
          Displaying in UTC.
        </>
      );

    return (
      <DataSet
        title="Scheduled maintenance"
        value={
          <TooltipWrapper tipContent={tip}>{formattedStartsAt}</TooltipWrapper>
        }
      />
    );
  };

  // Status renders for all platforms now that mobile hosts return real online/offline.
  const showTeam = !!isPremiumTier;
  const showIssues =
    summaryData.issues?.total_issues_count > 0 &&
    !isMdmOnlyAppleHost &&
    !isAndroidHost;
  const showBootstrapPackage =
    !!bootstrapPackageData?.status && !isMdmOnlyAppleHost && !isAndroidHost;
  const showPatchDeadlineTile =
    !!showPatchDeadline && !!isPremiumTier && isMacHost;
  const showMaintenanceWindow =
    !!isPremiumTier &&
    // TODO - refactor normalizeEmptyValues pattern
    !!summaryData.maintenance_window &&
    summaryData.maintenance_window !== DEFAULT_EMPTY_CELL_VALUE;

  return (
    <Card paddingSize="xlarge" className={classNames}>
      {renderStatus()}
      {showTeam && renderHostTeam()}
      {showIssues && renderIssues()}
      {showPatchDeadlineTile && renderPatchDeadline()}
      {showBootstrapPackage && bootstrapPackageData?.status && (
        <DataSet
          title="Bootstrap package"
          value={
            <BootstrapPackageIndicator
              status={bootstrapPackageData.status}
              onClick={toggleBootstrapPackageModal}
            />
          }
        />
      )}
      {showMaintenanceWindow &&
        renderMaintenanceWindow(summaryData.maintenance_window)}
    </Card>
  );
};

export default HostSummary;
