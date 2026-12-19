/** software/versions/:id */

import { AxiosError } from "axios";
import React, { useCallback, useContext } from "react";
import { useErrorHandler } from "react-error-boundary";
import { useQuery } from "react-query";
import { RouteComponentProps } from "react-router";

import Card from "components/Card";
import MainContent from "components/MainContent";
import PageLoadingSpinner from "components/PageLoadingSpinner";
import TeamsHeader from "components/TeamsHeader";
import { AppContext } from "context/app";
import useTeamIdParam from "hooks/useTeamIdParam";
import { ignoreAxiosError } from "interfaces/errors";
import { DisplayPlatform } from "interfaces/platform";
import {
  ISoftwareVersion,
  formatSoftwareType,
  formatSoftwareVersion,
  isAndroidSoftwareSource,
} from "interfaces/software";
import PATHS from "router/paths";
import hostsCountAPI, {
  IHostsCountQueryKey,
  IHostsCountResponse,
} from "services/entities/host_count";
import softwareAPI, {
  ISoftwareVersionResponse,
  IGetSoftwareVersionQueryKey,
} from "services/entities/software";
import { DEFAULT_USE_QUERY_OPTIONS } from "utilities/constants";
import { getPathWithQueryParams } from "utilities/url";

import DetailsNoHosts from "../components/cards/DetailsNoHosts";
import SoftwareDetailsSummary from "../components/cards/SoftwareDetailsSummary";
import SoftwareVulnerabilitiesTable from "../components/tables/SoftwareVulnerabilitiesTable";
import { VulnsNotSupported } from "../components/tables/SoftwareVulnerabilitiesTable/SoftwareVulnerabilitiesTable";
import { getDisplayedSoftwareName } from "../helpers";

const baseClass = "software-version-details-page";

interface ISoftwareVersionDetailsRouteParams {
  id: string;
  fleet_id?: string;
}

type ISoftwareTitleDetailsPageProps = RouteComponentProps<
  undefined,
  ISoftwareVersionDetailsRouteParams
>;

const getVulnUnsupportedSourceText = (
  source: string
): DisplayPlatform | undefined => {
  if (isAndroidSoftwareSource(source)) return "Android";
  switch (source) {
    case "ios_apps":
      return "iOS";
    case "ipados_apps":
      return "iPadOS";
    case "tvos_apps":
      return "tvOS";
    default:
      return undefined;
  }
};

const SoftwareVersionDetailsPage = ({
  routeParams,
  router,
  location,
}: ISoftwareTitleDetailsPageProps) => {
  const { isPremiumTier, isOnGlobalTeam, config } = useContext(AppContext);
  const handlePageError = useErrorHandler();

  const versionId = parseInt(routeParams.id, 10);

  const {
    currentTeamId,
    teamIdForApi,
    userTeams,
    handleTeamChange,
  } = useTeamIdParam({
    location,
    router,
    includeAllTeams: true,
    includeNoTeam: true,
  });

  const {
    data: softwareVersion,
    isLoading: isSoftwareVersionLoading,
    isError: isSoftwareVersionError,
  } = useQuery<
    ISoftwareVersionResponse,
    AxiosError,
    ISoftwareVersion,
    IGetSoftwareVersionQueryKey[]
  >(
    [{ scope: "softwareVersion", versionId, teamId: teamIdForApi }],
    ({ queryKey }) => softwareAPI.getSoftwareVersion(queryKey[0]),
    {
      ...DEFAULT_USE_QUERY_OPTIONS,
      retry: false,
      select: (data) => data.software,
      onError: (error) => {
        if (!ignoreAxiosError(error, [403, 404])) {
          handlePageError(error);
        }
      },
    }
  );

  const { data: hostsCount } = useQuery<
    IHostsCountResponse,
    Error,
    number,
    IHostsCountQueryKey[]
  >(
    [{ scope: "hosts_count", softwareVersionId: versionId }],
    ({ queryKey }) => hostsCountAPI.load(queryKey[0]),
    {
      keepPreviousData: true,
      staleTime: 10000, // stale time can be adjusted if fresher data is desired
      select: (data) => data.count,
    }
  );

  const onTeamChange = useCallback(
    (teamId: number) => {
      handleTeamChange(teamId);
    },
    [handleTeamChange]
  );

  const renderVulnTable = (swVersion: ISoftwareVersion) => {
    const vulnUnsupportedSource = getVulnUnsupportedSourceText(
      swVersion.source
    );

    if (vulnUnsupportedSource) {
      return <VulnsNotSupported platformText={vulnUnsupportedSource} />;
    }

    return (
      <SoftwareVulnerabilitiesTable
        data={swVersion.vulnerabilities ?? []}
        itemName="software item"
        isLoading={isSoftwareVersionLoading}
        router={router}
        teamIdForApi={teamIdForApi}
      />
    );
  };

  const renderContent = () => {
    if (isSoftwareVersionLoading) {
      return <PageLoadingSpinner />;
    }

    if (!softwareVersion && !isSoftwareVersionError) {
      return null;
    }

    return (
      <>
        {isPremiumTier && !config?.partnerships?.enable_primo && (
          <TeamsHeader
            isOnGlobalTeam={isOnGlobalTeam}
            currentTeamId={currentTeamId}
            userTeams={userTeams}
            onTeamChange={onTeamChange}
          />
        )}
        {isSoftwareVersionError ? (
          <DetailsNoHosts
            header="Software not detected"
            details="No hosts have this software installed."
          />
        ) : (
          <>
            <Card className={`${baseClass}__summary-section`}>
              <SoftwareDetailsSummary
                displayName={`${getDisplayedSoftwareName(
                  softwareVersion.name,
                  softwareVersion.display_name,
                  softwareVersion.bundle_identifier
                )}, ${formatSoftwareVersion(softwareVersion)}`}
                onClickViewSoftware={
                  softwareVersion.software_title_id
                    ? () => {
                        const titleId = softwareVersion.software_title_id;
                        if (titleId) {
                          router.push(
                            getPathWithQueryParams(
                              PATHS.SOFTWARE_TITLE_DETAILS(titleId.toString()),
                              { fleet_id: teamIdForApi }
                            )
                          );
                        }
                      }
                    : undefined
                }
                type={formatSoftwareType(softwareVersion)}
                hostCount={hostsCount}
                queryParams={{
                  software_version_id: softwareVersion.id,
                  fleet_id: teamIdForApi,
                }}
                name={softwareVersion.name}
                source={softwareVersion.source}
              />
            </Card>
            <Card className={`${baseClass}__vulnerabilities-section`}>
              <h2 className="section__header">Vulnerabilities</h2>
              {renderVulnTable(softwareVersion)}
            </Card>
          </>
        )}
      </>
    );
  };

  return (
    <MainContent className={baseClass}>
      <>{renderContent()}</>
    </MainContent>
  );
};
export default SoftwareVersionDetailsPage;
