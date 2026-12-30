import { isEmpty } from "lodash";
import React, {
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useQuery } from "react-query";
import { InjectedRouter } from "react-router";

import {
  SoftwareInstallDetailsModal,
  IPackageInstallDetails,
} from "components/ActivityDetails/InstallDetails/SoftwareInstallDetailsModal/SoftwareInstallDetailsModal";
import SoftwareIpaInstallDetailsModal from "components/ActivityDetails/InstallDetails/SoftwareIpaInstallDetailsModal";
import SoftwareScriptDetailsModal from "components/ActivityDetails/InstallDetails/SoftwareScriptDetailsModal/SoftwareScriptDetailsModal";
import SoftwareUninstallDetailsModal, {
  ISWUninstallDetailsParentState,
} from "components/ActivityDetails/InstallDetails/SoftwareUninstallDetailsModal/SoftwareUninstallDetailsModal";
import VppInstallDetailsModal from "components/ActivityDetails/InstallDetails/VppInstallDetailsModal";
import NotifyBeforePatchingDetailsModal from "components/ActivityDetails/NotifyBeforePatchingDetailsModal";
import RotationFailedDetailsModal from "components/ActivityDetails/RotationFailedDetailsModal";
import { IShowActivityDetailsData } from "components/ActivityItem/ActivityItem";
import DataError from "components/DataError";
import EmptyState from "components/EmptyState";
import IconStatusMessage from "components/IconStatusMessage";
import EnrollmentAttemptDetailsModal, {
  IEnrollmentAttemptDetailsModalProps,
} from "components/modals/EnrollmentAttemptDetailsModal";
import FailedEnrollmentProfileModal, {
  IFailedEnrollmentProfileModalProps,
} from "components/modals/FailedEnrollmentProfileModal";
import ShowQueryModal from "components/modals/ShowQueryModal";
import Pagination from "components/Pagination";
import Spinner from "components/Spinner";
import {
  ActivityType,
  IActivityDetails,
  IActivityDetailsWithActor,
} from "interfaces/activity";
import { PerformanceImpactIndicator } from "interfaces/schedulable_query";
import {
  resolveUninstallStatus,
  SoftwareInstallUninstallStatus,
  SCRIPT_PACKAGE_SOURCES,
} from "interfaces/software";
import MdmCommandDetailsModal, {
  getIconName,
  getVerbForCommandStatus,
} from "pages/hosts/components/CommandDetailsModal";
import { getDisplayedSoftwareName } from "pages/SoftwarePage/helpers";
import paths from "router/paths";
import activitiesAPI, {
  IActivitiesResponse,
} from "services/entities/activities";
import {
  formatMdmCommandNameForActivityItem,
  getMdmCommandDisplayName,
} from "utilities/activityHelpers";
import { timeAgo } from "utilities/date_format";
import { getPerformanceImpactDescription } from "utilities/helpers";

import ActivityAutomationDetailsModal from "./components/ActivityAutomationDetailsModal";
import ActivityFeedFilters from "./components/ActivityFeedFilters";
import AppStoreDetailsModal from "./components/AppStoreDetailsModal/AppStoreDetailsModal";
import EntraConditionalAccessDetailsModal from "./components/EntraConditionalAccessDetailsModal";
import SoftwareDetailsModal from "./components/LibrarySoftwareDetailsModal";
import RunScriptDetailsModal from "./components/RunScriptDetailsModal/RunScriptDetailsModal";
import ServiceNowSyncFailedDetailsModal from "./components/ServiceNowSyncFailedDetailsModal";
import GlobalActivityItem from "./GlobalActivityItem";

const baseClass = "activity-feed";
interface IActvityCardProps {
  setShowActivityFeedTitle: (showActivityFeedTitle: boolean) => void;
  setRefetchActivities: (refetch: () => void) => void;
  isPremiumTier: boolean;
  router: InjectedRouter;
}

// A page shows this many activities, or fewer when they wouldn't all fit the
// card's fixed height (narrow windows, activities that wrap).
const MAX_PAGE_SIZE = 8;

const generateDateFilter = (dateFilter: string) => {
  const startDate = new Date();
  const endDate = new Date();

  switch (dateFilter) {
    case "all":
      return {
        startDate: "",
        endDate: "",
      };
    case "today":
      startDate.setHours(0, 0, 0, 0);
      endDate.setHours(23, 59, 59, 999);
      break;
    case "yesterday":
      startDate.setDate(startDate.getDate() - 1);
      startDate.setHours(0, 0, 0, 0);
      endDate.setDate(endDate.getDate() - 1);
      endDate.setHours(23, 59, 59, 999);
      break;
    case "7d":
      startDate.setDate(startDate.getDate() - 7);
      break;
    case "30d":
      startDate.setDate(startDate.getDate() - 30);
      break;
    case "3m":
      startDate.setMonth(startDate.getMonth() - 3);
      break;
    case "12m":
      startDate.setMonth(startDate.getMonth() - 12);
      break;
    default:
      break;
  }

  return {
    startDate: startDate.toISOString(),
    endDate: endDate.toISOString(),
  }; // We convert to seconds since epoch as that is what the backend expects
};

const ActivityFeed = ({
  setShowActivityFeedTitle,
  setRefetchActivities,
  isPremiumTier,
  router,
}: IActvityCardProps): JSX.Element => {
  // Pages are tracked by their first activity rather than a page number.
  // Each page loads a full page and shows as many as fit (pageSize), so Next
  // continues right after the last one shown, with no repeats or gaps.
  const [startIndex, setStartIndex] = useState(0);
  const [pageSize, setPageSize] = useState(MAX_PAGE_SIZE);
  const [itemsBox, setItemsBox] = useState("");
  const itemsRef = useRef<HTMLDivElement>(null);
  // Where earlier pages started, so Previous returns to exactly those pages.
  const previousStarts = useRef<number[]>([]);
  const goToStart = (start: number) => {
    setStartIndex(start);
    setPageSize(MAX_PAGE_SIZE);
  };
  const setPageIndex = (index: number) => {
    previousStarts.current = [];
    goToStart(index * pageSize);
  };
  const [showShowQueryModal, setShowShowQueryModal] = useState(false);
  const [showScriptDetailsModal, setShowScriptDetailsModal] = useState(false);
  const [
    packageInstallDetails,
    setPackageInstallDetails,
  ] = useState<IPackageInstallDetails | null>(null); // Also includes Android Play Store installs
  const [
    scriptPackageDetails,
    setScriptPackageDetails,
  ] = useState<IPackageInstallDetails | null>(null);
  const [
    ipaPackageInstallDetails,
    setIpaPackageInstallDetails,
  ] = useState<IActivityDetailsWithActor | null>(null);
  const [
    packageUninstallDetails,
    setPackageUninstallDetails,
  ] = useState<ISWUninstallDetailsParentState | null>(null);
  const [
    vppInstallDetails,
    setVppInstallDetails,
  ] = useState<IActivityDetailsWithActor | null>(null);
  const [
    activityAutomationDetails,
    setActivityAutomationDetails,
  ] = useState<IActivityDetails | null>(null);
  const [
    softwareDetails,
    setSoftwareDetails,
  ] = useState<IActivityDetails | null>(null);
  const [
    appStoreDetails,
    setAppStoreDetails,
  ] = useState<IActivityDetails | null>(null);
  const [
    enrollmentProfileFailedDetails,
    setEnrollmentProfileFailedDetails,
  ] = useState<Omit<IFailedEnrollmentProfileModalProps, "onDone"> | null>(null);
  const [
    enrollmentRejectedDetails,
    setEnrollmentRejectedDetails,
  ] = useState<Omit<IEnrollmentAttemptDetailsModalProps, "onDone"> | null>(
    null
  );
  const [mdmCommandActivityDetails, setMdmCommandActivityDetails] = useState<{
    host_uuid?: string;
    command_uuid: string;
    actor_full_name?: string;
    host_display_name?: string;
    request_type?: string;
  } | null>(null);
  const [
    notifyBeforePatchingDetails,
    setNotifyBeforePatchingDetails,
  ] = useState<IActivityDetails | null>(null);
  const [
    diskEncryptionKeyRotationFailedDetails,
    setDiskEncryptionKeyRotationFailedDetails,
  ] = useState<{
    detail: string;
    hostDisplayName: string;
    createdAt?: string;
  } | null>(null);
  const [
    serviceNowSyncFailedDetails,
    setServiceNowSyncFailedDetails,
  ] = useState<{ error: string; createdAt?: string } | null>(null);

  const [
    entraConditionalAccessDetails,
    setEntraConditionalAccessDetails,
  ] = useState<IActivityDetailsWithActor | null>(null);

  const [searchQuery, setSearchQuery] = useState("");
  const [createdAtDirection, setCreatedAtDirection] = useState("desc");
  const [dateFilter, setDateFilter] = useState("all");
  const [typeFilter, setTypeFilter] = useState<string[]>([""]);

  const queryShown = useRef("");
  const queryImpact = useRef<PerformanceImpactIndicator | undefined>(undefined);
  const scriptExecutionId = useRef("");

  const { startDate, endDate } = useMemo(() => generateDateFilter(dateFilter), [
    dateFilter,
  ]);

  const {
    data: activitiesData,
    error: errorActivities,
    isFetching: isFetchingActivities,
    refetch,
  } = useQuery<
    IActivitiesResponse,
    Error,
    IActivitiesResponse,
    Array<{
      scope: string;
      startIndex: number;
      perPage: number;
      query?: string;
      orderDirection?: string;
      startDate?: string;
      endDate?: string;
      typeFilter?: string[];
    }>
  >(
    [
      {
        scope: "activities",
        startIndex,
        perPage: MAX_PAGE_SIZE,
        query: searchQuery,
        orderDirection: createdAtDirection,
        startDate,
        endDate,
        typeFilter,
      },
    ],
    ({
      queryKey: [
        {
          startIndex: start,
          perPage,
          query,
          orderDirection,
          startDate: queryStartDate,
          endDate: queryEndDate,
          typeFilter: queryTypeFilter,
        },
      ],
    }) => {
      // The API pages in fixed blocks of perPage, so a page that starts
      // mid-block is stitched together from the two blocks around it.
      const block = Math.floor(start / perPage);
      const offset = start - block * perPage;
      const load = (page: number) =>
        activitiesAPI.loadNext(
          page,
          perPage,
          query,
          orderDirection,
          queryStartDate,
          queryEndDate,
          queryTypeFilter
        );
      if (offset === 0) return load(block);
      return Promise.all([load(block), load(block + 1)]).then(
        ([first, second]) => {
          const stitched = [
            ...(first.activities ?? []),
            ...(second.activities ?? []),
          ];
          return {
            ...first,
            activities: stitched.slice(offset, offset + perPage),
            meta: {
              has_previous_results: start > 0,
              has_next_results:
                stitched.length > offset + perPage ||
                second.meta.has_next_results,
            },
          };
        }
      );
    },
    {
      keepPreviousData: true,
      staleTime: 5000,
    }
  );

  useLayoutEffect(() => {
    if (activitiesData || errorActivities) {
      setShowActivityFeedTitle(true);
    }
  }, [activitiesData, errorActivities, setShowActivityFeedTitle]);

  setRefetchActivities(refetch);

  // When the page's activities overflow the card, page by however many fit,
  // keeping the first activity on screen.
  useLayoutEffect(() => {
    const el = itemsRef.current;
    if (!el || isFetchingActivities || el.scrollHeight <= el.clientHeight) {
      return;
    }
    const bottom = el.getBoundingClientRect().bottom;
    const fitting = Array.from(el.children).filter(
      (child) => child.getBoundingClientRect().bottom <= bottom + 0.5
    ).length;
    const newSize = Math.max(1, fitting);
    if (newSize >= pageSize) return;
    setPageSize(newSize);
  }, [activitiesData, isFetchingActivities, pageSize, itemsBox]);

  // Re-check whenever the list's box changes (filters wrapping, the card
  // settling to its final height while the page loads). If it got wider or
  // taller, more may fit, so try a full page again.
  const hasActivities = !!activitiesData?.activities?.length;
  useEffect(() => {
    const el = itemsRef.current;
    if (!el) return undefined;
    let width = el.clientWidth;
    let height = el.clientHeight;
    const observer = new ResizeObserver(() => {
      if (el.clientWidth === width && el.clientHeight === height) return;
      if (el.clientWidth !== width || el.clientHeight > height) {
        setPageSize(MAX_PAGE_SIZE);
      }
      // Earlier pages were sized for the old box; step back by what fits now.
      previousStarts.current = [];
      width = el.clientWidth;
      height = el.clientHeight;
      setItemsBox(`${width}x${height}`);
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, [hasActivities]);

  const onLoadPrevious = () => {
    goToStart(
      previousStarts.current.pop() ?? Math.max(0, startIndex - pageSize)
    );
  };

  const onLoadNext = () => {
    previousStarts.current.push(startIndex);
    goToStart(startIndex + pageSize);
  };

  const handleDetailsClick = ({
    type,
    details,
    created_at,
    actor_full_name,
    fleet_initiated,
  }: IShowActivityDetailsData) => {
    switch (type) {
      case ActivityType.LiveQuery:
        queryShown.current = details?.query ?? "";
        queryImpact.current = details?.stats
          ? getPerformanceImpactDescription(details.stats)
          : undefined;
        setShowShowQueryModal(true);
        break;
      case ActivityType.RanScript:
        scriptExecutionId.current = details?.script_execution_id ?? "";
        setShowScriptDetailsModal(true);
        break;
      case ActivityType.InstalledSoftware:
        if (SCRIPT_PACKAGE_SOURCES.includes(details?.source || "")) {
          setScriptPackageDetails({
            ...details,
            activity_created_at: created_at,
          });
        } else {
          details?.command_uuid
            ? setIpaPackageInstallDetails({
                ...details,
                actor_full_name,
                fleet_initiated,
                activity_created_at: created_at,
              })
            : setPackageInstallDetails({
                ...details,
                activity_created_at: created_at,
              });
        }
        break;
      // Microsoft Store uninstalls carry the same shape (script_execution_id
      // for the fleetd-run uninstall script) and open the same modal.
      case ActivityType.UninstalledSoftware:
      case ActivityType.UninstalledAppStoreApp:
        setPackageUninstallDetails({
          ...details,
          softwareName: getDisplayedSoftwareName(
            details?.software_title,
            details?.software_display_name
          ),
          uninstallStatus: resolveUninstallStatus(details?.status),
          scriptExecutionId: details?.script_execution_id || "",
          hostDisplayName: details?.host_display_name,
        });
        break;
      case ActivityType.InstalledAppStoreApp:
        // Microsoft Store rides the script-run path (install_uuid set,
        // command_uuid empty) and belongs in the standard install details
        // modal. Apple VPP + Android keep command_uuid and get the VPP modal.
        if (details?.install_uuid) {
          setPackageInstallDetails({
            ...details,
            activity_created_at: created_at,
          });
        } else {
          setVppInstallDetails({
            ...details,
            actor_full_name,
            fleet_initiated,
            activity_created_at: created_at,
          });
        }
        break;
      case ActivityType.EnabledActivityAutomations:
      case ActivityType.EditedActivityAutomations:
        setActivityAutomationDetails({ ...details });
        break;
      case ActivityType.AddedSoftware:
      case ActivityType.EditedSoftware:
      case ActivityType.DeletedSoftware:
        setSoftwareDetails({ ...details });
        break;
      case ActivityType.AddedAppStoreApp:
      case ActivityType.EditedAppStoreApp:
      case ActivityType.DeletedAppStoreApp:
        setAppStoreDetails({ ...details });
        break;
      case ActivityType.RanScriptBatch:
      case ActivityType.CanceledScriptBatch:
        router.push(
          paths.CONTROLS_SCRIPTS_BATCH_DETAILS(
            details?.batch_execution_id || ""
          )
        );
        break;
      case ActivityType.FailedEnrollmentProfileRenewal:
        setEnrollmentProfileFailedDetails({
          command: {
            command_uuid: details?.command_uuid || "",
          },
        });
        break;
      case ActivityType.NotifiedEndUserBeforePatching:
        setNotifyBeforePatchingDetails({ ...details });
        break;
      case ActivityType.FailedToRotateDiskEncryptionKey:
        setDiskEncryptionKeyRotationFailedDetails({
          detail: details?.detail || "",
          hostDisplayName: details?.host_display_name || "",
          createdAt: created_at,
        });
        break;
      case ActivityType.FailedServiceNowSync:
        setServiceNowSyncFailedDetails({
          error: details?.error || "",
          createdAt: created_at,
        });
        break;
      case ActivityType.EditedMSEntraConditionalAccess:
        setEntraConditionalAccessDetails({
          ...details,
          actor_full_name,
          fleet_initiated,
        });
        break;
      case ActivityType.HostEnrollmentRejected:
        setEnrollmentRejectedDetails({
          hostDisplayName: details?.host_display_name,
          hostSerial: details?.host_serial,
          reason: details?.reason,
          platform: details?.platform,
          createdAt: created_at,
        });
        break;
      case ActivityType.RanCustomMdmCommand: {
        if (!details?.command_uuid) {
          break;
        }
        setMdmCommandActivityDetails({
          command_uuid: details.command_uuid,
          host_uuid: details?.host_uuid,
          actor_full_name,
          host_display_name: details?.host_display_name,
          request_type: details?.request_type,
        });
        break;
      }
      default:
        break;
    }
  };

  const renderError = () => {
    return <DataError verticalPaddingSize="pad-large" />;
  };

  const renderNoActivities = () => {
    return (
      <EmptyState
        variant="list"
        header="No activities match the current criteria"
        info="Try editing a report, updating your policies, or running a live report."
      />
    );
  };

  // Renders opaque information as activity feed is loading
  const opacity = isFetchingActivities ? { opacity: 0.4 } : { opacity: 1 };

  const activities = activitiesData?.activities;
  const hasPrevious = !!activitiesData?.meta.has_previous_results;
  // Activities loaded but not shown (they didn't fit) are still to come.
  const hasNext =
    (activities?.length ?? 0) > pageSize ||
    !!activitiesData?.meta.has_next_results;

  return (
    <div className={baseClass}>
      <ActivityFeedFilters
        searchQuery={searchQuery}
        typeFilter={typeFilter}
        dateFilter={dateFilter}
        createdAtDirection={createdAtDirection}
        setSearchQuery={setSearchQuery}
        setTypeFilter={setTypeFilter}
        setDateFilter={setDateFilter}
        setCreatedAtDirection={setCreatedAtDirection}
        setPageIndex={setPageIndex}
      />
      {errorActivities && renderError()}
      {!errorActivities && !isFetchingActivities && isEmpty(activities) ? (
        renderNoActivities()
      ) : (
        <>
          {isFetchingActivities && (
            <div className="spinner">
              <Spinner />
            </div>
          )}
          <div className={`${baseClass}__items`} style={opacity} ref={itemsRef}>
            {activities?.slice(0, pageSize).map((activity) => (
              <GlobalActivityItem
                activity={activity}
                isPremiumTier={isPremiumTier}
                onDetailsClick={handleDetailsClick}
                key={activity.id}
              />
            ))}
          </div>
        </>
      )}
      {!errorActivities && (!isEmpty(activities) || startIndex > 0) && (
        <Pagination
          disablePrev={isFetchingActivities || !hasPrevious}
          disableNext={isFetchingActivities || !hasNext}
          hidePagination={!isFetchingActivities && !hasPrevious && !hasNext}
          onPrevPage={onLoadPrevious}
          onNextPage={onLoadNext}
        />
      )}
      {showShowQueryModal && (
        <ShowQueryModal
          query={queryShown.current}
          impact={queryImpact.current}
          onCancel={() => setShowShowQueryModal(false)}
        />
      )}
      {showScriptDetailsModal && (
        <RunScriptDetailsModal
          scriptExecutionId={scriptExecutionId.current}
          onCancel={() => setShowScriptDetailsModal(false)}
        />
      )}
      {packageInstallDetails && (
        <SoftwareInstallDetailsModal
          details={packageInstallDetails}
          onCancel={() => setPackageInstallDetails(null)}
        />
      )}
      {notifyBeforePatchingDetails && (
        <NotifyBeforePatchingDetailsModal
          details={notifyBeforePatchingDetails}
          onCancel={() => setNotifyBeforePatchingDetails(null)}
        />
      )}
      {scriptPackageDetails && (
        <SoftwareScriptDetailsModal
          details={scriptPackageDetails}
          onCancel={() => setScriptPackageDetails(null)}
        />
      )}
      {ipaPackageInstallDetails && (
        <SoftwareIpaInstallDetailsModal
          details={{
            appName: getDisplayedSoftwareName(
              ipaPackageInstallDetails.software_title,
              ipaPackageInstallDetails.software_display_name
            ),
            fleetInstallStatus: (ipaPackageInstallDetails.status ||
              "pending_install") as SoftwareInstallUninstallStatus,
            hostDisplayName: ipaPackageInstallDetails.host_display_name || "",
            commandUuid: ipaPackageInstallDetails.command_uuid || "",
            failureReason: ipaPackageInstallDetails.failure_reason,
            actorFullName: ipaPackageInstallDetails.actor_full_name,
            fleetInitiated: ipaPackageInstallDetails.fleet_initiated,
            selfService: ipaPackageInstallDetails.self_service,
            activityCreatedAt: ipaPackageInstallDetails.activity_created_at,
          }}
          onCancel={() => setIpaPackageInstallDetails(null)}
        />
      )}
      {packageUninstallDetails && (
        <SoftwareUninstallDetailsModal
          {...packageUninstallDetails}
          hostDisplayName={packageUninstallDetails.hostDisplayName || ""}
          onCancel={() => setPackageUninstallDetails(null)}
        />
      )}
      {vppInstallDetails && (
        <VppInstallDetailsModal
          details={{
            appName: getDisplayedSoftwareName(
              vppInstallDetails.software_title,
              vppInstallDetails.software_display_name
            ),
            fleetInstallStatus: (vppInstallDetails.status ||
              "pending_install") as SoftwareInstallUninstallStatus,
            hostDisplayName: vppInstallDetails.host_display_name || "",
            commandUuid: vppInstallDetails.command_uuid || "",
            platform: vppInstallDetails.host_platform,
            failureReason: vppInstallDetails.failure_reason,
            actorFullName: vppInstallDetails.actor_full_name,
            fleetInitiated: vppInstallDetails.fleet_initiated,
            selfService: vppInstallDetails.self_service,
            vppTokenLocation: vppInstallDetails.vpp_token?.location,
            activityCreatedAt: vppInstallDetails.activity_created_at,
          }}
          onCancel={() => setVppInstallDetails(null)}
        />
      )}
      {activityAutomationDetails && (
        <ActivityAutomationDetailsModal
          details={activityAutomationDetails}
          onCancel={() => setActivityAutomationDetails(null)}
        />
      )}
      {softwareDetails && (
        <SoftwareDetailsModal
          details={softwareDetails}
          onCancel={() => setSoftwareDetails(null)}
        />
      )}
      {appStoreDetails && (
        <AppStoreDetailsModal
          details={appStoreDetails}
          onCancel={() => setAppStoreDetails(null)}
        />
      )}
      {enrollmentProfileFailedDetails && (
        <FailedEnrollmentProfileModal
          command={enrollmentProfileFailedDetails.command}
          onDone={() => setEnrollmentProfileFailedDetails(null)}
        />
      )}
      {diskEncryptionKeyRotationFailedDetails && (
        <RotationFailedDetailsModal
          subject="disk encryption key"
          detail={diskEncryptionKeyRotationFailedDetails.detail}
          hostDisplayName={
            diskEncryptionKeyRotationFailedDetails.hostDisplayName
          }
          createdAt={diskEncryptionKeyRotationFailedDetails.createdAt}
          onCancel={() => setDiskEncryptionKeyRotationFailedDetails(null)}
        />
      )}
      {serviceNowSyncFailedDetails && (
        <ServiceNowSyncFailedDetailsModal
          error={serviceNowSyncFailedDetails.error}
          createdAt={serviceNowSyncFailedDetails.createdAt}
          onCancel={() => setServiceNowSyncFailedDetails(null)}
        />
      )}
      {entraConditionalAccessDetails && (
        <EntraConditionalAccessDetailsModal
          details={entraConditionalAccessDetails}
          onCancel={() => setEntraConditionalAccessDetails(null)}
        />
      )}
      {enrollmentRejectedDetails && (
        <EnrollmentAttemptDetailsModal
          hostDisplayName={enrollmentRejectedDetails.hostDisplayName}
          reason={enrollmentRejectedDetails.reason}
          platform={enrollmentRejectedDetails.platform}
          createdAt={enrollmentRejectedDetails.createdAt}
          onDone={() => setEnrollmentRejectedDetails(null)}
        />
      )}
      {!!mdmCommandActivityDetails && (
        <MdmCommandDetailsModal
          command={mdmCommandActivityDetails}
          contentBody={(cls, result) => {
            const isDeleted = result.status === "Deleted";
            const isPending = getIconName(result.status) === "pending";
            const cmdDisplayName = getMdmCommandDisplayName(
              isDeleted
                ? mdmCommandActivityDetails.request_type
                : result.request_type
            );
            const timeAgoText = result.updated_at
              ? ` (${timeAgo(new Date(result.updated_at), {
                  addSuffix: true,
                })})`
              : "";

            if (isDeleted) {
              // no result -- likely the host was wiped and re-enrolled since.
              // Use the activity's own details, captured at click-time,
              // instead of the (empty) fetched result. Both fields are
              // optional on that captured state, so guard against a leading
              // "ran ..." with no actor and a bare "on ." with no hostname.
              const {
                actor_full_name: actorText,
                host_display_name: hostText,
              } = mdmCommandActivityDetails;
              return (
                <>
                  <IconStatusMessage
                    className={`${cls}__status-message`}
                    iconName="info"
                    message={
                      <span>
                        {actorText && <b>{actorText}</b>}
                        {actorText ? " ran " : "Ran "}
                        {formatMdmCommandNameForActivityItem(
                          mdmCommandActivityDetails.request_type
                        )}
                        {" on "}
                        {hostText ? <b>{hostText}</b> : "this host"}
                        {"."}
                      </span>
                    }
                  />
                  <div>This command has been deleted.</div>
                </>
              );
            }

            return (
              <IconStatusMessage
                className={`${cls}__status-message`}
                iconName={getIconName(result.status)}
                message={
                  isPending ? (
                    <span>
                      {cmdDisplayName ? (
                        <>
                          {"The "}
                          <b>{cmdDisplayName}</b>
                          {" custom MDM command"}
                        </>
                      ) : (
                        "A custom MDM command"
                      )}
                      {" is pending on "}
                      <b>{result.hostname}</b>
                      {`${timeAgoText}.`}
                    </span>
                  ) : (
                    <span>
                      {mdmCommandActivityDetails.actor_full_name && (
                        <b>{mdmCommandActivityDetails.actor_full_name}</b>
                      )}
                      {` ${getVerbForCommandStatus(result.status)} `}
                      {formatMdmCommandNameForActivityItem(result.request_type)}
                      {" on "}
                      <b>{result.hostname}</b>
                      {"."}
                    </span>
                  )
                }
              />
            );
          }}
          onDone={() => setMdmCommandActivityDetails(null)}
        />
      )}
    </div>
  );
};

export default ActivityFeed;
