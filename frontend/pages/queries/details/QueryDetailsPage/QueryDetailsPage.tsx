import React, {
  useContext,
  useState,
  useEffect,
  useRef,
  useCallback,
} from "react";
import { useErrorHandler } from "react-error-boundary";
import { useQuery } from "react-query";
import { InjectedRouter, Params } from "react-router/lib/Router";

import BackButton from "components/BackButton";
import Button from "components/buttons/Button";
import CustomLink from "components/CustomLink";
import DataError from "components/DataError/DataError";
import InfoBanner from "components/InfoBanner";
import LogDestinationIndicator from "components/LogDestinationIndicator/LogDestinationIndicator";
import MainContent from "components/MainContent";
import ShowQueryModal from "components/modals/ShowQueryModal";
import PageDescription from "components/PageDescription";
import PageLoadingSpinner from "components/PageLoadingSpinner";
import { ITableQueryData } from "components/TableContainer/TableContainer";
import TooltipTruncatedText from "components/TooltipTruncatedText";
import TooltipWrapper from "components/TooltipWrapper/TooltipWrapper";
import { AppContext } from "context/app";
import useTeamIdParam from "hooks/useTeamIdParam";
import { IQueryReport } from "interfaces/query_report";
import {
  IGetQueryResponse,
  ISchedulableQuery,
} from "interfaces/schedulable_query";
import QueryAutomationsStatusIndicator from "pages/queries/ManageQueriesPage/components/QueryAutomationsStatusIndicator/QueryAutomationsStatusIndicator";
import PATHS from "router/paths";
import queryAPI from "services/entities/queries";
import queryReportAPI, { ISortOption } from "services/entities/query_report";
import {
  DEFAULT_USE_QUERY_OPTIONS,
  DOCUMENT_TITLE_SUFFIX,
  FREQUENCY_DROPDOWN_OPTIONS,
  SUPPORT_LINK,
} from "utilities/constants";
import { getNextLocationPath } from "utilities/helpers";
import {
  isGlobalObserver,
  isTeamObserver,
} from "utilities/permissions/permissions";
import { getPathWithQueryParams } from "utilities/url";

import NoResults from "../components/NoResults/NoResults";
import QueryReport from "../components/QueryReport/QueryReport";

import {
  DEFAULT_SORT_HEADER,
  DEFAULT_SORT_DIRECTION,
  DEFAULT_PAGE_SIZE,
} from "./QueryDetailsPageConfig";

interface IQueryDetailsPageProps {
  router: InjectedRouter; // v3
  params: Params;
  location: {
    pathname: string;
    query: {
      fleet_id?: string;
      order_key?: string;
      order_direction?: string;
      host_id?: string;
      page?: string;
      query?: string;
    };
    search: string;
  };
}

const baseClass = "query-details-page";

const QueryDetailsPage = ({
  router,
  params: { id: paramsQueryId },
  location,
}: IQueryDetailsPageProps): JSX.Element => {
  const queryId = parseInt(paramsQueryId, 10);
  if (isNaN(queryId)) {
    router.push(PATHS.MANAGE_REPORTS);
  }
  const queryParams = location.query;

  // Present when observer is redirected from host details > query
  // since observer does not have access to edit page
  const hostId = queryParams?.host_id
    ? parseInt(queryParams.host_id, 10)
    : undefined;

  const { currentTeamId } = useTeamIdParam({
    location,
    router,
    includeAllTeams: true,
    includeNoTeam: false,
  });

  // Functions to avoid race conditions
  const serverSortBy: ISortOption[] = (() => {
    return [
      {
        key: queryParams?.order_key ?? DEFAULT_SORT_HEADER,
        direction: queryParams?.order_direction ?? DEFAULT_SORT_DIRECTION,
      },
    ];
  })();
  const parsedPage = parseInt(queryParams?.page ?? "0", 10);
  const page = isNaN(parsedPage) || parsedPage < 0 ? 0 : parsedPage;
  const searchQuery: string = queryParams?.query ?? "";
  const isFirstNavigation = useRef(true);

  const handlePageError = useErrorHandler();
  const {
    currentUser,
    isGlobalAdmin,
    isGlobalMaintainer,
    isTeamMaintainerOrTeamAdmin,
    isObserverPlus,
    config,
    filteredQueriesPath,
    availableTeams,
    setCurrentTeam,
    isOnGlobalTeam,
    isGlobalTechnician,
    isTeamTechnician,
  } = useContext(AppContext);
  const [showQueryModal, setShowQueryModal] = useState(false);
  const [disabledCachingGlobally, setDisabledCachingGlobally] = useState(true);

  useEffect(() => {
    if (config) {
      setDisabledCachingGlobally(config.server_settings.discard_reports_data);
    }
  }, [config]);

  const {
    isLoading: isStoredQueryLoading,
    data: storedQuery,
    error: storedQueryError,
  } = useQuery<IGetQueryResponse, Error, ISchedulableQuery>(
    ["query", queryId],
    () => queryAPI.load(queryId),
    {
      enabled: !!queryId,
      select: (data) => data.report,
      // No retries on 4xx, so a missing report shows the 404 page right away.
      retry: DEFAULT_USE_QUERY_OPTIONS.retry,
      onError: (error) => handlePageError(error),
    }
  );

  /** Pesky bug affecting team level users:
   - Navigating to queries/:id immediately defaults the user to the first team they're on
  with the most permissions, in the URL bar because of useTeamIdParam
  even if the queries/:id entity has a team attached to it
  Hacky fix:
   - Push entity's team id to url for team level users
  */
  if (
    !isOnGlobalTeam &&
    !isStoredQueryLoading &&
    storedQuery?.fleet_id &&
    !(storedQuery?.fleet_id?.toString() === location.query.fleet_id)
  ) {
    router.push(
      getPathWithQueryParams(location.pathname, {
        fleet_id: storedQuery?.fleet_id?.toString(),
      })
    );
  }

  const discardData = !!storedQuery?.discard_data;
  const loggingSnapshot = storedQuery?.logging === "snapshot";
  const reportCachingDisabled =
    disabledCachingGlobally || discardData || !loggingSnapshot;

  const {
    isLoading: isQueryReportLoading,
    isFetching: isQueryReportFetching,
    data: queryReport,
    error: queryReportError,
  } = useQuery<IQueryReport, Error, IQueryReport>(
    // Key must include every queryFn parameter; an empty key bled one report's
    // cached rows into another on revisit (and suppressed refetch on sort).
    ["queryReport", queryId, currentTeamId, serverSortBy, page, searchQuery],
    () =>
      queryReportAPI.load({
        teamId: currentTeamId,
        sortBy: serverSortBy,
        id: queryId,
        page,
        perPage: DEFAULT_PAGE_SIZE,
        query: searchQuery,
      }),
    {
      enabled: !!queryId,
      keepPreviousData: true,
      refetchOnWindowFocus: !reportCachingDisabled,
      // Poll only while the report has no results at all, not when a search
      // happens to match nothing.
      refetchInterval: (data) =>
        !reportCachingDisabled && !searchQuery && (data?.count ?? 0) === 0
          ? 5000
          : false,
      onError: (error) => handlePageError(error),
    }
  );

  // Pagination, sorting and search live in the URL so the report endpoint
  // does the work server-side and the state survives reloads.
  const onReportQueryChange = useCallback(
    (newTableQuery: ITableQueryData) => {
      const {
        pageIndex: newPageIndex,
        searchQuery: newSearchQuery,
        sortDirection: newSortDirection,
        sortHeader: newSortHeader,
      } = newTableQuery;

      const newQueryParams: Record<string, string | number | undefined> = {
        ...queryParams,
        order_key: newSortHeader,
        order_direction: newSortDirection,
        query: newSearchQuery || undefined,
        page: newPageIndex,
      };
      // Reset to the first page when the sort or search changes.
      if (
        newSortHeader !== serverSortBy[0].key ||
        newSortDirection !== serverSortBy[0].direction ||
        (newSearchQuery ?? "") !== searchQuery
      ) {
        newQueryParams.page = 0;
      }

      const locationPath = getNextLocationPath({
        pathPrefix: PATHS.REPORT_DETAILS(queryId),
        queryParams: newQueryParams,
      });
      if (isFirstNavigation.current) {
        isFirstNavigation.current = false;
        router.replace(locationPath);
      } else {
        router.push(locationPath);
      }
    },
    [queryParams, serverSortBy, searchQuery, queryId, router]
  );

  const loadAllReportResults = useCallback(
    () =>
      queryReportAPI.loadAll({
        teamId: currentTeamId,
        sortBy: serverSortBy,
        id: queryId,
        query: searchQuery,
      }),
    [currentTeamId, serverSortBy, queryId, searchQuery]
  );

  // Used to set host's team in AppContext for RBAC action buttons
  useEffect(() => {
    if (storedQuery?.fleet_id) {
      const querysTeam = availableTeams?.find(
        (team) => team.id === storedQuery.fleet_id
      );
      setCurrentTeam(querysTeam);
    }
  }, [storedQuery, availableTeams, setCurrentTeam]);

  // Updates title that shows up on browser tabs
  useEffect(() => {
    // e.g., Discover TLS certificates | Queries | Fleet
    if (storedQuery?.name) {
      document.title = `${storedQuery.name} | Reports | ${DOCUMENT_TITLE_SUFFIX}`;
    } else {
      document.title = `Reports | ${DOCUMENT_TITLE_SUFFIX}`;
    }
  }, [location.pathname, storedQuery?.name]);

  const onShowQueryModal = () => {
    setShowQueryModal(!showQueryModal);
  };

  const isLoading = isStoredQueryLoading || isQueryReportLoading;
  const isApiError = storedQueryError || queryReportError;
  const isClipped = queryReport?.report_clipped;
  const isLiveQueryDisabled = config?.server_settings.live_reporting_disabled;

  const canLiveQuery =
    storedQuery?.observer_can_run ||
    isObserverPlus ||
    isGlobalAdmin ||
    isGlobalMaintainer ||
    isTeamMaintainerOrTeamAdmin ||
    isGlobalTechnician ||
    isTeamTechnician;

  const canRunLiveReport = canLiveQuery && !isLiveQueryDisabled;

  // Team admins/maintainers can only edit queries assigned to a team
  const canEditQuery =
    isGlobalAdmin ||
    isGlobalMaintainer ||
    (isTeamMaintainerOrTeamAdmin && storedQuery?.fleet_id);

  const renderHeader = () => {
    const intervalLabel = FREQUENCY_DROPDOWN_OPTIONS.find(
      (option) => option.value && option.value === storedQuery?.interval
    )?.label;
    // Function instead of constant eliminates race condition with filteredQueriesPath
    const backPath = () => {
      if (hostId)
        return getPathWithQueryParams(
          PATHS.HOST_DETAILS(hostId, currentTeamId)
        );

      if (filteredQueriesPath) return filteredQueriesPath;

      return getPathWithQueryParams(PATHS.MANAGE_REPORTS, {
        fleet_id: currentTeamId,
      });
    };

    return (
      <>
        <div className={`${baseClass}__header-links`}>
          <BackButton
            text={hostId ? "Back to host details" : "Back to reports"}
            path={backPath()}
          />
        </div>
        {!isLoading && !isApiError && (
          <>
            <div className={`${baseClass}__title-bar`}>
              <div className={`${baseClass}__name-description`}>
                <h1 className={`${baseClass}__query-name`}>
                  <TooltipTruncatedText
                    value={storedQuery?.name}
                    fixedPositionStrategy
                  />
                </h1>
              </div>
              <div className={`${baseClass}__action-button-container`}>
                <Button
                  className={`${baseClass}__show-query-btn`}
                  onClick={onShowQueryModal}
                  variant="secondary"
                >
                  Show query
                </Button>
                {canLiveQuery && (
                  <div
                    className={`button-wrap ${baseClass}__button-wrap--new-query`}
                  >
                    <TooltipWrapper
                      tipContent="Live reports are disabled in organization settings."
                      position="top"
                      disableTooltip={!isLiveQueryDisabled}
                      underline={false}
                      showArrow
                    >
                      <div>
                        <Button
                          className={`${baseClass}__run`}
                          variant="secondary"
                          onClick={() => {
                            queryId &&
                              router.push(
                                getPathWithQueryParams(
                                  PATHS.LIVE_REPORT(queryId),
                                  {
                                    host_id: hostId,
                                    fleet_id: currentTeamId,
                                  }
                                )
                              );
                          }}
                          disabled={isLiveQueryDisabled}
                          icon="run"
                          iconPosition="right"
                        >
                          Live report
                        </Button>
                      </div>
                    </TooltipWrapper>
                  </div>
                )}
                {canEditQuery && (
                  <Button
                    onClick={() => {
                      queryId &&
                        router.push(
                          getPathWithQueryParams(PATHS.EDIT_REPORT(queryId), {
                            fleet_id: currentTeamId,
                            host_id: hostId,
                          })
                        );
                    }}
                    className={`${baseClass}__manage-automations button`}
                  >
                    Edit report
                  </Button>
                )}
              </div>
            </div>
            <PageDescription
              className={`${baseClass}__query-description`}
              content={storedQuery?.description}
            />
            <div className={`${baseClass}__settings`}>
              <div className={`${baseClass}__automations`}>
                <TooltipWrapper
                  tipContent={
                    <>
                      Automations let you send data to your log destination (
                      <LogDestinationIndicator
                        logDestination={config?.logging.result.plugin || ""}
                        excludeTooltip
                      />
                      ) on a schedule
                      {intervalLabel &&
                        ` (${String(intervalLabel).toLowerCase()})`}
                      .
                    </>
                  }
                >
                  Automations:
                </TooltipWrapper>
                <QueryAutomationsStatusIndicator
                  automationsEnabled={storedQuery?.automations_enabled || false}
                  interval={storedQuery?.interval || 0}
                />
              </div>
              {storedQuery?.automations_enabled && (
                <div className={`${baseClass}__log-destination`}>
                  <strong>Log destination:</strong>{" "}
                  <LogDestinationIndicator
                    logDestination={config?.logging.result.plugin || ""}
                    filesystemDestination={
                      config?.logging.result.config?.result_log_file
                    }
                    webhookDestination={
                      config?.logging.result.config?.result_url
                    }
                  />
                </div>
              )}
            </div>
          </>
        )}
      </>
    );
  };

  const renderClippedBanner = () => (
    <InfoBanner
      color="yellow"
      cta={<CustomLink url={SUPPORT_LINK} text="Get help" newTab />}
    >
      <div>
        <b>Report clipped.</b> This report is full. Hosts already in the report
        keep updating, but results from other hosts aren&apos;t saved. Once
        there&apos;s room, this clears after the report&apos;s next run.
        {
          // Exclude below message for global and team observers/observer+s
          !(
            (currentUser && isGlobalObserver(currentUser)) ||
            isTeamObserver(currentUser, currentTeamId ?? null)
          ) &&
            " You can still use automations to complete this report in your log destination."
        }
      </div>
    </InfoBanner>
  );

  const renderReport = () => {
    // A search that matches nothing is not an empty report; the table shows
    // its own empty state for that.
    const emptyCache = (queryReport?.count ?? 0) === 0 && !searchQuery;

    if (isLoading) {
      return <PageLoadingSpinner />;
    }

    if (isApiError) {
      return <DataError />;
    }

    // Empty state with varying messages explaining why there's no results
    if (emptyCache || discardData) {
      return (
        <NoResults
          queryId={queryId}
          queryInterval={storedQuery?.interval}
          queryUpdatedAt={storedQuery?.updated_at}
          disabledCaching={reportCachingDisabled}
          disabledCachingGlobally={disabledCachingGlobally}
          discardDataEnabled={discardData}
          loggingSnapshot={loggingSnapshot}
          canLiveQuery={canRunLiveReport}
          canEditQuery={!!canEditQuery}
        />
      );
    }
    return (
      <QueryReport
        queryReport={queryReport}
        queryId={queryId}
        queryName={storedQuery?.name}
        isClipped={isClipped}
        canLiveQuery={canRunLiveReport}
        isFetching={isQueryReportFetching}
        pageIndex={page}
        pageSize={DEFAULT_PAGE_SIZE}
        searchQuery={searchQuery}
        sortHeader={serverSortBy[0].key}
        sortDirection={serverSortBy[0].direction}
        onQueryChange={onReportQueryChange}
        loadAllResults={loadAllReportResults}
      />
    );
  };

  return (
    <MainContent className={baseClass}>
      <>
        {renderHeader()}
        {isClipped && renderClippedBanner()}
        {renderReport()}
        {showQueryModal && (
          <ShowQueryModal
            query={storedQuery?.query}
            onCancel={onShowQueryModal}
          />
        )}
      </>
    </MainContent>
  );
};

export default QueryDetailsPage;
