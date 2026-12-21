import { AxiosError } from "axios";
import classnames from "classnames";
import React, { useCallback, useContext, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { Row } from "react-table";

import Button from "components/buttons/Button";
import DataError from "components/DataError";
import EmptyState from "components/EmptyState";
import DropdownWrapper from "components/forms/fields/DropdownWrapper";
import { CustomOptionType } from "components/forms/fields/DropdownWrapper/DropdownWrapper";
import SearchField from "components/forms/fields/SearchField";
import TableContainer from "components/TableContainer";
import { ITableQueryData } from "components/TableContainer/TableContainer";
import { notify } from "components/ToastNotification";
import { AppContext } from "context/app";
import {
  IPolicy,
  IPolicyAutomationActivity,
  OtherAutomationType,
} from "interfaces/policy";
import { OrderDirection } from "services/entities/common";
import policiesAPI, {
  IGetPolicyAutomationActivitiesParams,
  IPolicyAutomationActivitiesResponse,
  PolicyAutomationActivitiesOrderKey,
} from "services/entities/policies";
import { DEFAULT_USE_QUERY_OPTIONS } from "utilities/constants";
import { pluralize } from "utilities/strings/stringUtils";

import PolicyAutomationActivityDetailsModal from "../PolicyAutomationActivityDetailsModal";
import PolicyResetModal from "../PolicyResetModal";

import generateColumnConfigs from "./PolicyAutomationsActivitiesTableConfig";

const baseClass = "policy-automations-activities-table";

const DEFAULT_PAGE_SIZE = 50;
const DEFAULT_SORT_HEADER: PolicyAutomationActivitiesOrderKey = "created_at";
const DEFAULT_SORT_DIRECTION: OrderDirection = "desc";

type StatusFilter = NonNullable<IGetPolicyAutomationActivitiesParams["status"]>;

const STATUS_FILTER_OPTIONS: CustomOptionType[] = [
  { label: "All", value: "" },
  { label: "Successful", value: "success" },
  { label: "Failed", value: "error" },
];

interface IPolicyAutomationsActivitiesTableProps {
  policy: IPolicy;
  otherAutomationType?: OtherAutomationType;
  canResetPolicy: boolean;
  /** Prefills the host search, e.g. when linked from a host's policy. */
  initialSearchQuery?: string;
  onSearchQueryChange?: (query: string) => void;
  /** Filters the runs to one host, e.g. when linked from a host's policy. */
  hostId?: number;
}

const PolicyAutomationsActivitiesTable = ({
  policy,
  otherAutomationType,
  canResetPolicy,
  initialSearchQuery = "",
  onSearchQueryChange,
  hostId,
}: IPolicyAutomationsActivitiesTableProps): JSX.Element => {
  const { id: policyId } = policy;
  const queryClient = useQueryClient();
  const { config } = useContext(AppContext);

  const {
    activity_expiry_enabled: activityExpiryEnabled,
    activity_expiry_window: activityExpiryWindow,
  } = config?.activity_expiry_settings ?? {};

  const [page, setPage] = useState(0);
  const [searchQuery, setSearchQuery] = useState(initialSearchQuery);
  const [statusFilter, setStatusFilter] = useState<StatusFilter>("");
  const [
    sortHeader,
    setSortHeader,
  ] = useState<PolicyAutomationActivitiesOrderKey>(DEFAULT_SORT_HEADER);
  const [sortDirection, setSortDirection] = useState<OrderDirection>(
    DEFAULT_SORT_DIRECTION
  );

  const [
    selectedActivity,
    setSelectedActivity,
  ] = useState<IPolicyAutomationActivity | null>(null);
  const [showResetModal, setShowResetModal] = useState(false);
  // Set when the reset is opened from a specific run, scoping it to that host.
  const [resetHost, setResetHost] = useState<
    { id: number; displayName: string } | undefined
  >(undefined);

  const { data, isFetching, isError } = useQuery<
    IPolicyAutomationActivitiesResponse,
    AxiosError
  >(
    [
      "policyAutomationActivities",
      policyId,
      page,
      DEFAULT_PAGE_SIZE,
      sortHeader,
      sortDirection,
      searchQuery,
      statusFilter,
      hostId,
    ],
    () =>
      policiesAPI.getAutomationActivities({
        policyId,
        page,
        perPage: DEFAULT_PAGE_SIZE,
        orderKey: sortHeader,
        orderDirection: sortDirection,
        // The search only labels the host here; its name may have changed since.
        query: hostId === undefined ? searchQuery : undefined,
        status: statusFilter,
        hostId,
      }),
    // A short staleTime lets paging back to a just-visited page reuse its rows
    // instead of refetching behind the loading spinner.
    { ...DEFAULT_USE_QUERY_OPTIONS, keepPreviousData: true, staleTime: 5000 }
  );

  const { mutateAsync: resetPolicy, isLoading: isResetting } = useMutation(
    () => policiesAPI.reset(policyId, resetHost?.id),
    {
      onSuccess: () => {
        notify.success("Policy reset successfully.");
        queryClient.invalidateQueries(["policyAutomationActivities", policyId]);
        queryClient.invalidateQueries(["policy", policyId]);
        setShowResetModal(false);
      },
      onError: (error) => {
        notify.error("Couldn't reset policy. Please try again.", {
          response: error,
        });
      },
    }
  );

  // Search lives in our own header (see below), so we only take sort/page from
  // the table here.
  const onQueryChange = useCallback((newTableQuery: ITableQueryData) => {
    const {
      pageIndex: newPage,
      sortHeader: newSortHeader,
      sortDirection: newSortDirection,
    } = newTableQuery;

    setSortHeader(newSortHeader as PolicyAutomationActivitiesOrderKey);
    setSortDirection(newSortDirection as OrderDirection);
    setPage(newPage);
  }, []);

  const onSearchChange = useCallback(
    (value: string) => {
      setSearchQuery(value);
      setPage(0);
      onSearchQueryChange?.(value);
    },
    [onSearchQueryChange]
  );

  const onStatusFilterChange = useCallback(
    (option: CustomOptionType | null) => {
      setStatusFilter((option?.value ?? "") as StatusFilter);
      setPage(0);
    },
    []
  );

  const onClickResetPolicy = useCallback(() => {
    setResetHost(undefined);
    setShowResetModal(true);
  }, []);

  const onResetFromActivity = useCallback(() => {
    setResetHost(
      selectedActivity
        ? {
            id: selectedActivity.host_id,
            displayName: selectedActivity.host_display_name,
          }
        : undefined
    );
    setSelectedActivity(null);
    setShowResetModal(true);
  }, [selectedActivity]);

  const isFiltered =
    searchQuery !== "" || statusFilter !== "" || hostId !== undefined;

  const renderEmptyState = useCallback(() => {
    if (isFiltered) {
      return (
        <EmptyState
          header="No automation runs match your filters"
          info="Try changing your search or status filter."
        />
      );
    }
    const info =
      activityExpiryEnabled && activityExpiryWindow
        ? `Automation history is retained for ${activityExpiryWindow} ${pluralize(
            activityExpiryWindow,
            "day"
          )}.`
        : "Automation history will appear here.";
    return <EmptyState header="No automation runs" info={info} />;
  }, [isFiltered, activityExpiryEnabled, activityExpiryWindow]);

  const columnConfigs = useMemo(
    () => generateColumnConfigs(baseClass, setSelectedActivity, policyId),
    [policyId]
  );

  const count = data?.count ?? 0;
  // Hide the count and filter/search controls in the unfiltered empty state, so
  // a policy that has never run an automation shows just the reset action.
  const showControls = count > 0 || isFiltered;

  if (isError) {
    return <DataError description="Could not load automation runs." />;
  }

  return (
    <div className={baseClass}>
      <div
        className={classnames(`${baseClass}__header`, {
          [`${baseClass}__header--inline`]: !showControls,
        })}
      >
        <h2 className={`${baseClass}__title`}>Automation runs</h2>
        <div className={`${baseClass}__controls-row`}>
          {showControls && (
            <span className={`${baseClass}__count`}>
              {count} {pluralize(count, "run")}
            </span>
          )}
          <div className={`${baseClass}__controls`}>
            {canResetPolicy && (
              <Button
                variant="subdued"
                onClick={onClickResetPolicy}
                icon="retry"
                iconPosition="right"
              >
                Reset policy
              </Button>
            )}
            {showControls && (
              <>
                <DropdownWrapper
                  ariaLabel="Filter by automation status"
                  name="automation-status-filter"
                  className={`${baseClass}__status-filter`}
                  options={STATUS_FILTER_OPTIONS}
                  value={statusFilter}
                  onChange={onStatusFilterChange}
                  variant="table-filter"
                  isSearchable={false}
                />
                <div className={`${baseClass}__search`}>
                  <SearchField
                    placeholder="Search hosts"
                    defaultValue={searchQuery}
                    onChange={onSearchChange}
                  />
                </div>
              </>
            )}
          </div>
        </div>
      </div>
      <TableContainer
        columnConfigs={columnConfigs}
        data={data?.activities ?? []}
        // Each row is one (activity, host) pair, so batch automations (e.g.
        // one webhook POST covering many hosts) return multiple rows sharing
        // the same activity id. The default row id (row.id) would collapse
        // them into a single rendered row.
        getRowId={(row: IPolicyAutomationActivity) =>
          `${row.id}-${row.host_id}`
        }
        isLoading={isFetching}
        manualSortBy
        pageIndex={page}
        pageSize={DEFAULT_PAGE_SIZE}
        disableNextPage={!data?.meta.has_next_results}
        defaultSortHeader={DEFAULT_SORT_HEADER}
        defaultSortDirection={DEFAULT_SORT_DIRECTION}
        disableTableHeader
        searchable={false}
        onQueryChange={onQueryChange}
        emptyComponent={renderEmptyState}
        showMarkAllPages={false}
        isAllPagesSelected={false}
        disableMultiRowSelect
        onClickRow={(row: Row<IPolicyAutomationActivity>) =>
          setSelectedActivity(row.original)
        }
      />
      {selectedActivity && (
        <PolicyAutomationActivityDetailsModal
          activity={selectedActivity}
          currentPolicyId={policyId}
          onCancel={() => setSelectedActivity(null)}
          onResetPolicy={canResetPolicy ? onResetFromActivity : undefined}
        />
      )}
      {showResetModal && (
        <PolicyResetModal
          policy={policy}
          host={resetHost}
          otherAutomationType={otherAutomationType}
          isResetting={isResetting}
          onSubmit={resetPolicy}
          onCancel={() => setShowResetModal(false)}
        />
      )}
    </div>
  );
};

export default PolicyAutomationsActivitiesTable;
