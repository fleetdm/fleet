import { AxiosError } from "axios";
import React, { useCallback, useEffect, useMemo, useState } from "react";
import { useQuery } from "react-query";
import { RouteComponentProps } from "react-router";
import { Tab, TabList, TabPanel, Tabs } from "react-tabs";

import BackButton from "components/BackButton";
import ActionButtons from "components/buttons/ActionButtons/ActionButtons";
import DataError from "components/DataError";
import EmptyState from "components/EmptyState";
import MainContent from "components/MainContent";
import PageLoadingSpinner from "components/PageLoadingSpinner";
import SectionHeader from "components/SectionHeader";
import TabNav from "components/TabNav";
import TabText from "components/TabText";
import { notify } from "components/ToastNotification";
import TooltipWrapper from "components/TooltipWrapper";
import ViewAllHostsLink from "components/ViewAllHostsLink";
import {
  isValidScriptBatchHostStatus,
  ScriptBatchHostStatus,
} from "interfaces/script";
import RunScriptDetailsModal from "pages/DashboardPage/cards/ActivityFeed/components/RunScriptDetailsModal";
import ScriptDetailsModal from "pages/hosts/components/ScriptDetailsModal";
import paths from "router/paths";
import scriptsAPI, {
  IScriptBatchSummaryQueryKey,
  IScriptBatchSummaryV2,
} from "services/entities/scripts";
import { DEFAULT_USE_QUERY_OPTIONS } from "utilities/constants";
import { buildQueryStringFromParams } from "utilities/url";

import CancelScriptBatchModal from "../components/CancelScriptBatchModal";
import { getWhen } from "../helpers";

import ScriptBatchHostsTable from "./components/ScriptBatchHostsTable";

const baseClass = "script-batch-details-page";

export const EMPTY_STATE_DETAILS: Record<ScriptBatchHostStatus, string> = {
  ran: "Hosts with successful script results appear here.",
  errored: "Hosts with error results appear here. ",
  pending: "Compatible hosts that haven't run the script appear here.",
  incompatible:
    "Targeted hosts with incompatible operating systems appear here.",
  canceled: "Hosts where this script run was cancelled appear here.",
};

const getEmptyState = (status: ScriptBatchHostStatus) => {
  return (
    <EmptyState
      variant="list"
      header="No hosts with this status"
      info={EMPTY_STATE_DETAILS[status]}
    />
  );
};

const HOSTS_STATUS_BY_INDEX: ScriptBatchHostStatus[] = [
  "ran",
  "errored",
  "pending",
  "incompatible",
  "canceled",
];

interface IScriptBatchDetailsRouteParams {
  batch_execution_id: string;
}

type IScriptBatchDetailsProps = RouteComponentProps<
  undefined,
  IScriptBatchDetailsRouteParams
>;

const ScriptBatchDetailsPage = ({
  router,
  routeParams,
  location,
}: IScriptBatchDetailsProps) => {
  const { batch_execution_id: batchExecutionId } = routeParams;

  const hostStatusParam = location.query.status;
  const pageParam = parseInt(location.query.page ?? "0", 10);
  const orderKeyParam = location.query.order_key ?? "display_name";
  const orderDirectionParam = location.query.order_direction ?? "asc";

  const selectedHostStatus = hostStatusParam as ScriptBatchHostStatus;

  const [showCancelModal, setShowCancelModal] = useState(false);
  const [showBatchScriptDetails, setShowBatchScriptDetails] = useState(false);
  const [
    hostScriptExecutionIdForModal,
    setHostScriptExecutionIdForModal,
  ] = useState<string | null>(null);
  const [isCanceling, setIsCanceling] = useState(false);
  const [actualRecordCount, setActualRecordCount] = useState<number | null>(
    null
  );

  const {
    data: batchDetails,
    isLoading,
    isError,
    refetch: refetchBatchDetails,
  } = useQuery<
    IScriptBatchSummaryV2,
    AxiosError,
    IScriptBatchSummaryV2,
    IScriptBatchSummaryQueryKey[]
  >(
    [{ scope: "script_batch_summary", batch_execution_id: batchExecutionId }],
    ({ queryKey }) => scriptsAPI.getRunScriptBatchSummaryV2(queryKey[0]),
    { ...DEFAULT_USE_QUERY_OPTIONS, enabled: !!batchExecutionId }
  );

  const pathToProgress = useMemo(() => {
    const params = buildQueryStringFromParams({
      status: batchDetails?.status,
      fleet_id: batchDetails?.fleet_id,
    });

    return paths.CONTROLS_SCRIPTS_BATCH_PROGRESS + (params ? `?${params}` : "");
  }, [batchDetails?.status, batchDetails?.fleet_id]);

  const onCancelBatch = useCallback(async () => {
    setIsCanceling(true);

    try {
      await scriptsAPI.cancelScriptBatch(batchExecutionId);
      notify.success("Successfully canceled script.");
      setShowCancelModal(false);
      router.push(pathToProgress);
    } catch (error) {
      notify.error("Could not cancel script. Please try again.", {
        response: error,
      });
    } finally {
      setIsCanceling(false);
    }
  }, [batchExecutionId, pathToProgress, router]);

  const buildTabPath = useCallback(
    (index: number) => {
      const newHostsStatus = HOSTS_STATUS_BY_INDEX[index];

      const newParams = new URLSearchParams(location?.search);
      newParams.set("status", newHostsStatus);
      newParams.set("page", "0");
      const newQuery = newParams.toString();

      return paths
        .CONTROLS_SCRIPTS_BATCH_DETAILS(batchExecutionId)
        .concat(newQuery ? `?${newQuery}` : "");
    },
    [batchExecutionId, location?.search]
  );

  const handleTabChange = useCallback(
    (index: number) => {
      router.push(buildTabPath(index));
      // update page's summary data (e.g. pct hosts responded) whenever changing tabs
      refetchBatchDetails();
    },
    [buildTabPath, refetchBatchDetails, router]
  );

  useEffect(() => {
    // replace (not push) — pushing re-fires this effect on browser Back
    if (!isValidScriptBatchHostStatus(selectedHostStatus)) {
      router.replace(buildTabPath(0));
    }
  }, [buildTabPath, router, selectedHostStatus]);

  const renderTabContent = ([hostStatus, hostStatusCount]: [
    ScriptBatchHostStatus,
    number
  ]) => {
    if (hostStatusCount === 0) {
      return getEmptyState(hostStatus);
    }

    const showTooltip =
      actualRecordCount !== null && actualRecordCount !== hostStatusCount;

    const hostCountText = (
      <b>
        {hostStatusCount} host{hostStatusCount > 1 && "s"}
      </b>
    );

    return (
      <div className={`${baseClass}__tab-content`}>
        <span className={`${baseClass}__tab-content__header`}>
          {showTooltip ? (
            <TooltipWrapper tipContent="Some hosts may have been removed.">
              {hostCountText}
            </TooltipWrapper>
          ) : (
            hostCountText
          )}
          <ViewAllHostsLink
            queryParams={{
              script_batch_execution_status: selectedHostStatus, // refers to script batch host status, may update pending conv w Rachael
              script_batch_execution_id: batchExecutionId,
              fleet_id: batchDetails?.fleet_id,
            }}
          />
        </span>
        <ScriptBatchHostsTable
          batchExecutionId={batchExecutionId}
          selectedHostStatus={hostStatus}
          page={pageParam}
          orderDirection={orderDirectionParam}
          orderKey={orderKeyParam}
          setHostScriptExecutionIdForModal={setHostScriptExecutionIdForModal}
          router={router}
          onDataLoaded={setActualRecordCount}
        />
      </div>
    );
  };

  const renderContent = () => {
    // Check the error first: a failed request (e.g. 404 for a batch that no
    // longer exists) leaves batchDetails undefined, which would otherwise keep
    // the spinner up forever.
    if (isError) {
      return <DataError description="Could not load script batch details." />;
    }
    if (isLoading || !batchDetails) {
      return <PageLoadingSpinner />;
    }
    const {
      script_name,
      status,

      targeted_host_count: targeted,
      ran_host_count: ran,
      errored_host_count: errored,
      pending_host_count: pending,
      incompatible_host_count: incompatible,
      canceled_host_count: canceled,
    } = batchDetails || {};

    const getHostStatusAndCountByIndex = (i: number) =>
      ([
        ["ran", ran],
        ["errored", errored],
        ["pending", pending],
        ["incompatible", incompatible],
        ["canceled", canceled],
      ] as [ScriptBatchHostStatus, number][])[i];

    const subTitle = (
      <>
        <span>
          <b>{targeted}</b> hosts targeted (
          {Math.ceil(100 * ((ran + errored) / targeted))}% responded)
        </span>
        <span className="when">{getWhen(batchDetails)}</span>
      </>
    );

    return (
      <>
        <div className={`${baseClass}__header-links`}>
          <BackButton text="Back to script activity" path={pathToProgress} />
        </div>
        <SectionHeader
          wrapperCustomClass={`${baseClass}__header`}
          title={script_name}
          subTitle={subTitle}
          details={
            <ActionButtons
              baseClass={baseClass}
              actions={[
                {
                  type: "secondary",
                  label: "Show script",
                  buttonVariant: "secondary",
                  iconName: "eye",
                  onClick: () => {
                    setShowBatchScriptDetails(true);
                  },
                },
                {
                  type: "secondary",
                  label: "Cancel",
                  onClick: () => {
                    setShowCancelModal(true);
                  },
                  hideAction: status === "finished",
                  buttonVariant: "alert",
                },
              ]}
            />
          }
          alignLeftHeaderVertically
          greySubtitle
        />
        <TabNav>
          <Tabs
            selectedIndex={HOSTS_STATUS_BY_INDEX.indexOf(selectedHostStatus)}
            onSelect={handleTabChange}
          >
            <TabList>
              <Tab>
                <TabText count={batchDetails.ran_host_count}>Ran</TabText>
              </Tab>
              <Tab>
                <TabText
                  count={batchDetails.errored_host_count}
                  countVariant={"alert"}
                >
                  Errored
                </TabText>
              </Tab>
              <Tab>
                <TabText
                  count={batchDetails.pending_host_count}
                  countVariant={"pending"}
                >
                  Pending
                </TabText>
              </Tab>
              <Tab>
                <TabText
                  count={batchDetails.incompatible_host_count}
                  countVariant={"pending"}
                >
                  Incompatible
                </TabText>
              </Tab>
              <Tab>
                <TabText
                  count={batchDetails.canceled_host_count}
                  countVariant={"pending"}
                >
                  Canceled
                </TabText>
              </Tab>
            </TabList>
            <TabPanel>
              {renderTabContent(getHostStatusAndCountByIndex(0))}
            </TabPanel>
            <TabPanel>
              {renderTabContent(getHostStatusAndCountByIndex(1))}
            </TabPanel>
            <TabPanel>
              {renderTabContent(getHostStatusAndCountByIndex(2))}
            </TabPanel>
            <TabPanel>
              {renderTabContent(getHostStatusAndCountByIndex(3))}
            </TabPanel>
            <TabPanel>
              {renderTabContent(getHostStatusAndCountByIndex(4))}
            </TabPanel>
          </Tabs>
        </TabNav>
      </>
    );
  };

  return (
    <>
      <MainContent className={baseClass}>{renderContent()}</MainContent>
      {showCancelModal && (
        <CancelScriptBatchModal
          onSubmit={onCancelBatch}
          onExit={() => {
            setShowCancelModal(false);
          }}
          scriptName={batchDetails?.script_name}
          isCanceling={isCanceling}
        />
      )}
      {showBatchScriptDetails && (
        <ScriptDetailsModal
          selectedScriptId={batchDetails?.script_id}
          onCancel={() => {
            setShowBatchScriptDetails(false);
          }}
          suppressSecondaryActions
        />
      )}
      {hostScriptExecutionIdForModal && (
        <RunScriptDetailsModal
          scriptExecutionId={hostScriptExecutionIdForModal}
          onCancel={() => setHostScriptExecutionIdForModal(null)}
        />
      )}
    </>
  );
};

export default ScriptBatchDetailsPage;
