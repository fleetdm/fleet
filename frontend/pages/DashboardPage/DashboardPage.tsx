import classnames from "classnames";
import { omit } from "lodash";
import React, {
  useContext,
  useState,
  useEffect,
  useRef,
  useCallback,
  useMemo,
} from "react";
import { useQuery } from "react-query";
import { InjectedRouter } from "react-router";

import Card from "components/Card";
import DataError from "components/DataError";
import FleetsDropdown from "components/FleetsDropdown";
import LastUpdatedText from "components/LastUpdatedText";
import MainContent from "components/MainContent";
import PageLoadingSpinner from "components/PageLoadingSpinner";
import Spinner from "components/Spinner";
import { ITableQueryData } from "components/TableContainer/TableContainer";
import { notify } from "components/ToastNotification";
import { AppContext } from "context/app";
import { useTeamIdParam } from "hooks/useTeamIdParam";
import { isHistoricalDataEnabled } from "interfaces/charts";
import { IConfig } from "interfaces/config";
import {
  IEnrollSecret,
  IEnrollSecretsResponse,
} from "interfaces/enroll_secret";
import { IHostSummary } from "interfaces/host_summary";
import { ILabelSummary } from "interfaces/label";
import {
  IMdmStatusCardData,
  IMdmSummaryResponse,
  IMdmSummaryMdmSolution,
} from "interfaces/mdm";
import { API_ALL_TEAMS_ID, ITeam } from "interfaces/team";
import paths from "router/paths";
import configAPI from "services/entities/config";
import enrollSecretsAPI from "services/entities/enroll_secret";
import hostSummaryAPI from "services/entities/host_summary";
import hosts from "services/entities/hosts";
import softwareAPI, {
  ISoftwareVersionsQueryKey,
  ISoftwareVersionsResponse,
} from "services/entities/software";
import teamsAPI, { ILoadTeamsResponse } from "services/entities/teams";
import { DEFAULT_USE_QUERY_OPTIONS } from "utilities/constants";
import sortUtils from "utilities/sort";
import { getPathWithQueryParams } from "utilities/url";

import AddHostsModal from "../../components/AddHostsModal";

import ActivityFeed from "./cards/ActivityFeed";
import ChartCard from "./cards/ChartCard";
import {
  HostsEnrolledCard,
  IHostPlatformCounts,
} from "./cards/HostsEnrolledCard";
import LearnFleet from "./cards/LearnFleet";
import Mdm from "./cards/MDM";
import Software from "./cards/Software";
import WelcomeHost from "./cards/WelcomeHost";
import ActivityFeedAutomationsModal from "./components/ActivityFeedAutomationsModal";
import { IAFAMFormData } from "./components/ActivityFeedAutomationsModal/ActivityFeedAutomationsModal";
import useInfoCard from "./components/InfoCard";
import MdmSolutionModal from "./components/MdmSolutionModal";
import getPlatformHostCounts, {
  DashboardGridCard,
  getDashboardGridLayout,
  getExposureChartState,
  snapToGridRows,
} from "./helpers";

const baseClass = "dashboard-page";

interface IDashboardProps {
  router: InjectedRouter; // v3
  location: {
    pathname: string;
    search: string;
    hash?: string;
    query: {
      fleet_id?: string;
      manage_automations?: string;
    };
  };
}

const DashboardPage = ({ router, location }: IDashboardProps): JSX.Element => {
  const { pathname } = location;
  const {
    isGlobalAdmin,
    isGlobalMaintainer,
    isPremiumTier,
    isOnGlobalTeam,
  } = useContext(AppContext);

  const {
    currentTeamId,
    currentTeamName,
    isAnyTeamSelected,
    isRouteOk,
    isTeamAdmin,
    isTeamMaintainer,
    teamIdForApi,
    userTeams,
    handleTeamChange,
  } = useTeamIdParam({
    location,
    router,
    includeAllTeams: true,
    includeNoTeam: false,
  });

  const [labels, setLabels] = useState<ILabelSummary[]>();
  const [showActivityFeedTitle, setShowActivityFeedTitle] = useState(false);
  const [softwareTitleDetail, setSoftwareTitleDetail] = useState<
    JSX.Element | string | null
  >("");
  const [softwareNavTabIndex, setSoftwareNavTabIndex] = useState(1);
  const [softwarePageIndex, setSoftwarePageIndex] = useState(0);
  const [showMdmCard, setShowMdmCard] = useState(true);
  const [showSoftwareCard, setShowSoftwareCard] = useState(false);
  const [showAddHostsModal, setShowAddHostsModal] = useState(false);
  const [showMdmSolutionModal, setShowMdmSolutionModal] = useState(false);
  const [mdmHeight, setMdmHeight] = useState<number>();
  const mdmRef = useRef<HTMLDivElement>(null);
  const [
    showActivityFeedAutomationsModal,
    setShowActivityFeedAutomationsModal,
  ] = useState(false);
  const [
    updatingActivityFeedAutomations,
    setUpdatingActivityFeedAutomations,
  ] = useState(false);
  const [mdmStatusData, setMdmStatusData] = useState<IMdmStatusCardData[]>([]);
  const [mdmSolutions, setMdmSolutions] = useState<
    IMdmSummaryMdmSolution[] | null
  >([]);

  const selectedMdmSolutionName = useRef<string>("");

  const [mdmTitleDetail, setMdmTitleDetail] = useState<
    JSX.Element | string | null
  >();

  const canEnrollHosts =
    isGlobalAdmin || isGlobalMaintainer || isTeamAdmin || isTeamMaintainer;
  const canEnrollGlobalHosts = isGlobalAdmin || isGlobalMaintainer;
  const canEditActivityFeedAutomations =
    isGlobalAdmin && teamIdForApi === API_ALL_TEAMS_ID;

  // Open activity feed automations modal via deep-link (e.g. from the
  // command palette). Gate on the same predicate as the in-page action —
  // the param must not bypass role/team checks. Wait for the user's role
  // flags and the team route to resolve before evaluating, so an
  // authorized global admin isn't denied the modal on direct page load
  // while AppContext is still hydrating.
  useEffect(() => {
    if (location.query.manage_automations !== "1") return;
    if (isGlobalAdmin === undefined || !isRouteOk) return;
    if (canEditActivityFeedAutomations) {
      setShowActivityFeedAutomationsModal(true);
    }
    const rest = { ...location.query };
    delete rest.manage_automations;
    router.replace({ pathname, query: rest });
  }, [
    location.query,
    pathname,
    router,
    canEditActivityFeedAutomations,
    setShowActivityFeedAutomationsModal,
    isGlobalAdmin,
    isRouteOk,
  ]);

  const { data: config, refetch: refetchConfig } = useQuery<
    IConfig,
    Error,
    IConfig
  >(["config"], () => configAPI.loadAll(), { ...DEFAULT_USE_QUERY_OPTIONS });

  const { data: teams, isLoading: isLoadingTeams } = useQuery<
    ILoadTeamsResponse,
    Error,
    ITeam[]
  >(["teams"], () => teamsAPI.loadAll(), {
    enabled: !!isPremiumTier,
    select: (data: ILoadTeamsResponse) =>
      data.fleets.sort((a, b) => sortUtils.caseInsensitiveAsc(a.name, b.name)),
  });

  const { data: hostSummaryData, error: errorHosts } = useQuery<
    IHostSummary,
    Error,
    IHostSummary
  >(
    ["host summary", teamIdForApi],
    () => hostSummaryAPI.getSummary({ teamId: teamIdForApi }),
    {
      enabled: isRouteOk,
      onSuccess: (data: IHostSummary) => setLabels(data.builtin_labels),
    }
  );

  const totalCounts = useMemo<IHostPlatformCounts>(
    () => getPlatformHostCounts(hostSummaryData?.platforms),
    [hostSummaryData]
  );

  // The exposure chart reads the same history whichever fleet is selected, so
  // it is gated on the whole instance's host count, which a fleet view has to
  // fetch separately.
  const { data: allFleetsHostSummary, error: errorAllFleetsHosts } = useQuery<
    IHostSummary,
    Error
  >(
    ["host summary", "all fleets"],
    () => hostSummaryAPI.getSummary({ teamId: API_ALL_TEAMS_ID }),
    {
      ...DEFAULT_USE_QUERY_OPTIONS,
      enabled: isRouteOk && !!isPremiumTier && isAnyTeamSelected,
    }
  );
  const exposureChartState = getExposureChartState({
    isPremiumTier: !!isPremiumTier,
    instanceHostCount: (isAnyTeamSelected
      ? allFleetsHostSummary
      : hostSummaryData
    )?.totals_hosts_count,
    hostCountError: !!(isAnyTeamSelected ? errorAllFleetsHosts : errorHosts),
  });

  const { isLoading: isGlobalSecretsLoading, data: globalSecrets } = useQuery<
    IEnrollSecretsResponse,
    Error,
    IEnrollSecret[]
  >(["global secrets"], () => enrollSecretsAPI.getGlobalEnrollSecrets(), {
    enabled: isRouteOk && canEnrollGlobalHosts,
    select: (data: IEnrollSecretsResponse) => data.secrets,
  });

  const { data: teamSecrets } = useQuery<
    IEnrollSecretsResponse,
    Error,
    IEnrollSecret[]
  >(
    ["team secrets", teamIdForApi],
    () => {
      if (isAnyTeamSelected) {
        return enrollSecretsAPI.getTeamEnrollSecrets(teamIdForApi);
      }
      return { secrets: [] };
    },
    {
      enabled: isRouteOk && isAnyTeamSelected && canEnrollHosts,
      select: (data: IEnrollSecretsResponse) => data.secrets,
    }
  );

  const featuresConfig = isAnyTeamSelected
    ? teams?.find((t) => t.id === currentTeamId)?.features
    : config?.features;
  const isSoftwareEnabled = !!featuresConfig?.enable_software_inventory;

  const teamHistoricalData = useMemo(
    () =>
      isAnyTeamSelected
        ? teams?.find((t) => t.id === currentTeamId)?.features?.historical_data
        : undefined,
    [isAnyTeamSelected, teams, currentTeamId]
  );
  const historicalDataEnabled = useMemo(
    () => ({
      uptime: isHistoricalDataEnabled(
        config?.features?.historical_data,
        teamHistoricalData,
        "uptime"
      ),
      vulnerabilities: isHistoricalDataEnabled(
        config?.features?.historical_data,
        teamHistoricalData,
        "vulnerabilities"
      ),
    }),
    [config?.features?.historical_data, teamHistoricalData]
  );
  const historicalDataGloballyEnabled = useMemo(
    () => ({
      uptime: config?.features?.historical_data?.uptime ?? true,
      vulnerabilities:
        config?.features?.historical_data?.vulnerabilities ?? true,
    }),
    [config?.features?.historical_data]
  );
  const isViewingVulnerableSoftware = !!softwareNavTabIndex; // we can take the tab index as a boolean to represent the vulnerable flag

  const SOFTWARE_DEFAULT_SORT_DIRECTION = "desc";
  const SOFTWARE_DEFAULT_SORT_HEADER = "hosts_count";
  const SOFTWARE_DEFAULT_PAGE_SIZE = 4;

  const {
    data: software,
    isFetching: isSoftwareFetching,
    error: errorSoftware,
  } = useQuery<
    ISoftwareVersionsResponse,
    Error,
    ISoftwareVersionsResponse,
    ISoftwareVersionsQueryKey[]
  >(
    [
      {
        scope: "software-versions",
        page: softwarePageIndex,
        perPage: SOFTWARE_DEFAULT_PAGE_SIZE,
        orderDirection: SOFTWARE_DEFAULT_SORT_DIRECTION,
        orderKey: SOFTWARE_DEFAULT_SORT_HEADER,
        teamId: teamIdForApi,
        vulnerable: isViewingVulnerableSoftware,
      },
    ],
    ({ queryKey }) =>
      softwareAPI.getSoftwareVersions(omit(queryKey[0], "scope")),
    {
      enabled: isRouteOk && isSoftwareEnabled,
      keepPreviousData: true,
      staleTime: 30000, // stale time can be adjusted if fresher data is desired based on software inventory interval
      // Don't use onSuccess for UI state: it won't run for cached data, only after a new fetch
    }
  );

  // Keeps UI state in sync with both cached and freshly fetched query results
  useEffect(() => {
    const hasSoftwareResults =
      !!software?.software && software.software.length > 0;

    if (hasSoftwareResults) {
      setShowSoftwareCard(true);
      setSoftwareTitleDetail(
        <LastUpdatedText
          lastUpdatedAt={software.counts_updated_at}
          customTooltipText="Fleet periodically queries all hosts to retrieve software. Click to view hosts for the most up-to-date lists."
        />
      );
    } else if (!isViewingVulnerableSoftware) {
      setShowSoftwareCard(false);
      setSoftwareTitleDetail(null);
    }
    // For vulnerable software with no results, the count query handles card visibility.
  }, [software, isViewingVulnerableSoftware]);

  // If viewing vulnerable software and no results are returned,
  // check total software count via a 1-row versions request to decide if the card should be shown.
  const shouldFetchSoftwareCount =
    isSoftwareEnabled && // Needed to prevent race condition with isSoftwareFetching
    !isSoftwareFetching &&
    isViewingVulnerableSoftware &&
    (!software?.software || software?.software.length === 0);

  useQuery<
    ISoftwareVersionsResponse,
    Error,
    number,
    ISoftwareVersionsQueryKey[]
  >(
    [
      {
        scope: "software-versions",
        page: 0,
        perPage: 1,
        teamId: teamIdForApi,
      },
    ],
    ({ queryKey }) =>
      softwareAPI.getSoftwareVersions(omit(queryKey[0], "scope")),
    {
      enabled: isRouteOk && shouldFetchSoftwareCount,
      keepPreviousData: true,
      refetchOnWindowFocus: false,
      retry: 1,
      select: (data) => data.count,
      onSuccess: (count) => {
        setShowSoftwareCard(!!count && count > 0);
      },
    }
  );

  const { isFetching: isMdmFetching, error: errorMdm } = useQuery<
    IMdmSummaryResponse,
    Error
  >(["mdm-all", teamIdForApi], () => hosts.getMdmSummary("all", teamIdForApi), {
    enabled: isRouteOk,
    onSuccess: ({
      counts_updated_at,
      mobile_device_management_solution,
      mobile_device_management_enrollment_status: {
        enrolled_automated_hosts_count,
        enrolled_manual_hosts_count,
        enrolled_personal_hosts_count,
        enrolled_manual_personal_hosts_count,
        unenrolled_hosts_count,
        pending_hosts_count,
        hosts_count,
      },
    }) => {
      if (hosts_count === 0 && mobile_device_management_solution === null) {
        setShowMdmCard(false);
        return;
      }

      setMdmTitleDetail(
        <LastUpdatedText
          lastUpdatedAt={counts_updated_at}
          whatToRetrieve="MDM information"
        />
      );
      const statusData: IMdmStatusCardData[] = [
        {
          status: "On (manual)",
          hosts: enrolled_manual_hosts_count,
        },
        {
          status: "On (personal)",
          hosts: enrolled_personal_hosts_count,
        },
        {
          status: "On (automatic)",
          hosts: enrolled_automated_hosts_count,
        },
        {
          status: "On (manual - personal)",
          hosts: enrolled_manual_personal_hosts_count,
        },
        { status: "Off", hosts: unenrolled_hosts_count },
      ];
      isPremiumTier &&
        statusData.push({
          status: "Pending",
          hosts: pending_hosts_count || 0,
        });
      setMdmStatusData(statusData);
      setMdmSolutions(mobile_device_management_solution);
      setShowMdmCard(true);
    },
  });

  const toggleAddHostsModal = () => {
    setShowAddHostsModal(!showAddHostsModal);
  };

  // This is called once on the initial rendering. The initial render of
  // the TableContainer child component will call this handler.
  const onSoftwareQueryChange = async ({
    pageIndex: newPageIndex,
  }: ITableQueryData) => {
    if (softwarePageIndex !== newPageIndex) {
      setSoftwarePageIndex(newPageIndex);
    }
  };

  const onSoftwareTabChange = (index: number) => {
    setSoftwareNavTabIndex(index);
    setSoftwarePageIndex(0);
  };

  let refetchActivities = () => {
    /* noop */
  };
  const setRefetchActivities = (refetch: () => void) => {
    refetchActivities = refetch;
  };

  const onSubmitActivityFeedAutomationsModal = useCallback(
    async (formData: IAFAMFormData) => {
      setUpdatingActivityFeedAutomations(true);
      try {
        if (
          formData.enabled !==
            config?.webhook_settings.activities_webhook
              .enable_activities_webhook ||
          formData.url !==
            config?.webhook_settings.activities_webhook.destination_url
        ) {
          await configAPI.update({
            webhook_settings: {
              activities_webhook: {
                enable_activities_webhook: formData.enabled,
                destination_url: formData.url,
              },
            },
          });
        }
        notify.success("Successfully updated activity feed automations.");
        setShowActivityFeedAutomationsModal(false);
      } catch (e) {
        notify.error(
          "Couldn't update activity feed automations. Please try again.",
          { response: e }
        );
      } finally {
        setUpdatingActivityFeedAutomations(false);
        refetchConfig();
        refetchActivities();
      }
    },
    [
      config?.webhook_settings.activities_webhook.destination_url,
      config?.webhook_settings.activities_webhook.enable_activities_webhook,
      refetchConfig,
    ]
  );

  const WelcomeHostCard = useInfoCard({
    title: "Welcome to Fleet",
    showTitle: true,
    children: (
      <WelcomeHost
        totalsHostsCount={
          (hostSummaryData && hostSummaryData.totals_hosts_count) || 0
        }
        toggleAddHostsModal={toggleAddHostsModal}
      />
    ),
  });

  const LearnFleetCard = useInfoCard({
    title: "Learn how to use Fleet",
    showTitle: true,
    children: <LearnFleet />,
  });

  const ActivityFeedCard = useInfoCard({
    title: "Activity",
    showTitle: showActivityFeedTitle,
    action: canEditActivityFeedAutomations
      ? {
          type: "automations",
          onClick: () => setShowActivityFeedAutomationsModal(true),
        }
      : undefined,
    children: (
      <ActivityFeed
        setShowActivityFeedTitle={setShowActivityFeedTitle}
        isPremiumTier={isPremiumTier || false}
        setRefetchActivities={setRefetchActivities}
        router={router}
      />
    ),
    className: `activity-feed-card ${baseClass}__grid-card`,
  });

  const SoftwareCard = useInfoCard({
    title: "Vulnerable software",
    action: {
      type: "link",
      text: "View all software",
      to: getPathWithQueryParams(paths.SOFTWARE_INVENTORY, {
        fleet_id: teamIdForApi,
        vulnerable: isViewingVulnerableSoftware || undefined,
      }),
    },
    titleDetail: softwareTitleDetail,
    children: (
      <Software
        errorSoftware={errorSoftware}
        isSoftwareFetching={isSoftwareFetching}
        isSoftwareEnabled={isSoftwareEnabled}
        software={software}
        teamId={currentTeamId}
        navTabIndex={softwareNavTabIndex}
        onTabChange={onSoftwareTabChange}
        onQueryChange={onSoftwareQueryChange}
        router={router}
        softwarePageIndex={softwarePageIndex}
      />
    ),
    className: `${baseClass}__grid-card`,
  });

  const MDMCard = useInfoCard({
    title: "Mobile device management (MDM)",
    titleDetail: mdmTitleDetail,
    showTitle: !isMdmFetching,
    description: (
      <p>MDM is used to change settings and install software on your hosts.</p>
    ),
    children: (
      <Mdm
        isFetching={isMdmFetching}
        error={errorMdm}
        mdmStatusData={mdmStatusData}
        mdmSolutions={mdmSolutions}
        selectedTeamId={currentTeamId}
        onClickMdmSolution={(mdmSolution) => {
          selectedMdmSolutionName.current = mdmSolution.name;
          setShowMdmSolutionModal(true);
        }}
      />
    ),
  });

  const renderAddHostsModal = () => {
    const enrollSecret = isAnyTeamSelected
      ? teamSecrets?.[0]?.secret
      : globalSecrets?.[0]?.secret;

    return (
      <AddHostsModal
        currentTeamName={currentTeamName}
        enrollSecret={enrollSecret}
        isAnyTeamSelected={isAnyTeamSelected}
        isLoading={isLoadingTeams || isGlobalSecretsLoading}
        onCancel={toggleAddHostsModal}
      />
    );
  };

  const renderMdmSolutionModal = () => {
    if (!mdmSolutions) {
      return null;
    }

    const selectedMdmSolutions = mdmSolutions?.filter(
      (solution) => solution.name === selectedMdmSolutionName.current
    );

    return (
      <MdmSolutionModal
        mdmSolutions={selectedMdmSolutions}
        selectedTeamId={currentTeamId}
        onCancel={() => {
          setShowMdmSolutionModal(false);
          selectedMdmSolutionName.current = "";
        }}
      />
    );
  };

  const renderDashboardHeader = () => {
    if (isPremiumTier && !config?.partnerships?.enable_primo) {
      if (userTeams) {
        if (userTeams.length > 1 || isOnGlobalTeam) {
          return (
            <FleetsDropdown
              selectedFleetId={currentTeamId}
              currentUserFleets={userTeams}
              onChange={handleTeamChange}
            />
          );
        }
        if (userTeams.length === 1) {
          return <h1>{userTeams[0].name}</h1>;
        }
      }
      // userTeams.length should have at least 1 element
      return null;
    }
    return <h1>{config?.org_info.org_name}</h1>;
  };

  const renderWelcomeCards = () =>
    !isAnyTeamSelected &&
    canEnrollGlobalHosts &&
    hostSummaryData &&
    hostSummaryData.totals_hosts_count < 2 ? (
      <div className={`${baseClass}__section`}>
        {WelcomeHostCard}
        {LearnFleetCard}
      </div>
    ) : null;

  // MDM's height follows its content (2-3 solutions is typical, Status has
  // up to 6 rows), snapped up to whole grid rows. Its tab content can't simply
  // be measured from the card, which stretches to the snapped height.
  useEffect(() => {
    const card = mdmRef.current?.firstElementChild as HTMLElement | null;
    if (!card) return undefined;
    const parts = () =>
      card.querySelectorAll<HTMLElement>(
        ":scope > div:first-child, .home-mdm > :not(.spinner)"
      );
    const measure = () => {
      const { top } = card.getBoundingClientRect();
      let contentBottom = 0;
      parts().forEach((el) => {
        contentBottom = Math.max(
          contentBottom,
          el.getBoundingClientRect().bottom - top
        );
      });
      const paddingBottom = parseFloat(getComputedStyle(card).paddingBottom);
      setMdmHeight(snapToGridRows(contentBottom + paddingBottom));
    };
    const observer = new ResizeObserver(measure);
    observer.observe(card);
    parts().forEach((el) => observer.observe(el));
    measure();
    return () => observer.disconnect();
  }, [showMdmCard, isMdmFetching]);

  const showSoftware = isSoftwareFetching || showSoftwareCard;
  const showActivity = !isAnyTeamSelected && !!isOnGlobalTeam;

  const gridLayout = getDashboardGridLayout({
    showExposure: exposureChartState !== "hidden",
    showSoftware,
    showActivity,
  });
  const lastGridBand = Math.max(0, ...gridLayout.map((p) => p.band));

  const gridCards: Record<DashboardGridCard, JSX.Element> = {
    exposure: (
      <Card paddingSize="xlarge" className={`${baseClass}__grid-card`}>
        {exposureChartState === "shown" ? (
          <ChartCard
            metric="cve"
            currentTeamId={teamIdForApi}
            historicalDataEnabled={historicalDataEnabled}
            historicalDataGloballyEnabled={historicalDataGloballyEnabled}
            filterDefaults={
              featuresConfig?.vulnerability_exposure_historical_reporting
            }
          />
        ) : (
          <Spinner verticalPadding="small" />
        )}
      </Card>
    ),
    software: SoftwareCard,
    activity: ActivityFeedCard,
    hostsEnrolled: (
      <Card paddingSize="xlarge" className={`${baseClass}__grid-card`}>
        {errorHosts ? (
          <DataError verticalPaddingSize="pad-large" />
        ) : (
          <HostsEnrolledCard
            counts={totalCounts}
            totalHostCount={hostSummaryData?.totals_hosts_count || 0}
            builtInLabels={labels}
            currentTeamId={teamIdForApi}
            router={router}
          />
        )}
      </Card>
    ),
    hostsOnline: (
      <Card paddingSize="xlarge" className={`${baseClass}__grid-card`}>
        <ChartCard
          metric="uptime"
          currentTeamId={teamIdForApi}
          historicalDataEnabled={historicalDataEnabled}
          historicalDataGloballyEnabled={historicalDataGloballyEnabled}
        />
      </Card>
    ),
  };

  return !isRouteOk ? (
    <PageLoadingSpinner />
  ) : (
    <MainContent className={baseClass} staggeredEntrance>
      <>
        <div className={`${baseClass}__header`}>
          <div className={`${baseClass}__text`}>
            <div className={`${baseClass}__title`}>
              {renderDashboardHeader()}
            </div>
          </div>
        </div>
        {renderWelcomeCards()}
        <div className={`${baseClass}__grid`}>
          {gridLayout.map(({ card, column, row, rowSpan, band }) => (
            <div
              key={card}
              className={classnames(
                `${baseClass}__grid-item`,
                `${baseClass}__grid-item--enter-${band}-${
                  column === "right" ? 1 : 0
                }`
              )}
              style={
                {
                  "--grid-column": { full: "1 / -1", left: "1", right: "2" }[
                    column
                  ],
                  "--grid-row": `${row} / span ${rowSpan}`,
                } as React.CSSProperties
              }
            >
              {gridCards[card]}
            </div>
          ))}
        </div>
        {showMdmCard && (
          <div
            ref={mdmRef}
            className={classnames(
              `${baseClass}__mdm`,
              `${baseClass}__grid-item--enter-${lastGridBand + 1}-0`
            )}
            style={
              mdmHeight
                ? ({ "--mdm-height": `${mdmHeight}px` } as React.CSSProperties)
                : undefined
            }
          >
            {MDMCard}
          </div>
        )}
        {showAddHostsModal && renderAddHostsModal()}
        {showMdmSolutionModal && renderMdmSolutionModal()}
        {showActivityFeedAutomationsModal && config && (
          <ActivityFeedAutomationsModal
            automationSettings={config.webhook_settings.activities_webhook}
            onSubmit={onSubmitActivityFeedAutomationsModal}
            onExit={() => setShowActivityFeedAutomationsModal(false)}
            isUpdating={updatingActivityFeedAutomations}
          />
        )}
      </>
    </MainContent>
  );
};

export default DashboardPage;
