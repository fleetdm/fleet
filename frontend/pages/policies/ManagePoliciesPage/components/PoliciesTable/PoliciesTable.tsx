import React, { useCallback, useContext, useMemo } from "react";
import { InjectedRouter } from "react-router";

import Button from "components/buttons/Button";
import EmptyState from "components/EmptyState";
import LastUpdatedText from "components/LastUpdatedText";
import {
  RowSelectionState,
  SortState,
  Table,
  TableFilterDropdown,
} from "components/Table";
import TableCount from "components/TableContainer/TableCount";
import { AppContext } from "context/app";
import { SelectedPlatform } from "interfaces/platform";
import { IPolicyStats, OtherAutomationType } from "interfaces/policy";
import { ITeamSummary, APP_CONTEXT_ALL_TEAMS_ID } from "interfaces/team";
import PATHS from "router/paths";
import { getPathWithQueryParams } from "utilities/url";

import { DEFAULT_PAGE_SIZE } from "../../ManagePoliciesPage";

import {
  generateDataSet,
  generatePoliciesColumns,
} from "./PoliciesTableConfig";

const baseClass = "policies-table";

const PLATFORM_OPTIONS = [
  { label: "All platforms", value: "all" },
  { label: "macOS", value: "darwin" },
  { label: "Windows", value: "windows" },
  { label: "Linux", value: "linux" },
  { label: "ChromeOS", value: "chrome" },
];

interface IPoliciesTableProps {
  policiesList: IPolicyStats[];
  isLoading: boolean;
  onDeletePoliciesClick: (selectedTableIds: number[]) => void;
  onAddPolicyClick: () => void;
  canAddOrDeletePolicies?: boolean;
  hasPoliciesToDelete?: boolean;
  currentTeam: ITeamSummary | undefined;
  isPremiumTier?: boolean;
  searchQuery: string;
  sortHeader?: "name" | "failing_host_count" | "passing_host_count";
  sortDirection?: "asc" | "desc";
  page: number;
  /** Undefined when the count is loading or the request failed. Table's
   *  invalid-page recovery skips when `totalCount === undefined`, so an
   *  unknown count can't clamp a valid populated page. */
  count?: number;
  isFiltered?: boolean;
  router: InjectedRouter;
  platform?: SelectedPlatform;
  otherAutomationType?: OtherAutomationType;
  inheritedOtherAutomationType?: OtherAutomationType;
  onOpenManageAutomationsModal?: (policy: IPolicyStats) => void;
  // Page-owned URL-synced state handlers:
  onSortChange: (next: SortState | null) => void;
  onPageChange: (nextPageIndex: number) => void;
  onSearchChange: (next: string) => void;
  onPlatformChange: (next: string) => void;
  // Additional filter the page owns (automation dropdown):
  additionalHeaderControls?: React.ReactNode;
  // Selection state (owned by the page so delete handler can read it):
  selection: RowSelectionState;
  onSelectionChange: (next: RowSelectionState) => void;
  /** Forwarded to Table's `selection.resetKey`. Derive from the page's
   *  URL-synced filter state so browser Back/Forward on a filter change
   *  drops stale checkboxes. */
  selectionResetKey?: string;
}

const PoliciesTable = ({
  policiesList,
  isLoading,
  onDeletePoliciesClick,
  onAddPolicyClick,
  canAddOrDeletePolicies,
  hasPoliciesToDelete,
  currentTeam,
  isPremiumTier,
  searchQuery,
  sortHeader,
  sortDirection,
  page,
  count,
  isFiltered,
  router,
  platform = "all",
  otherAutomationType,
  inheritedOtherAutomationType,
  onOpenManageAutomationsModal,
  onSortChange,
  onPageChange,
  onSearchChange,
  onPlatformChange,
  additionalHeaderControls,
  selection,
  onSelectionChange,
  selectionResetKey,
}: IPoliciesTableProps): JSX.Element => {
  const { config } = useContext(AppContext);

  const isPrimoMode = !!config?.partnerships?.enable_primo;
  // GitOps mode makes the fleet declarative; the legacy UI wrapped Delete in
  // `GitOpsModeTooltipWrapper` to disable interaction. The new Table's auto-
  // generated checkboxes have no such gate, so disable selection outright
  // when GitOps mode is active to preserve read-only behavior.
  const isGitOpsModeEnabled = !!(
    config?.gitops?.gitops_mode_enabled && config?.gitops?.repository_url
  );
  const selectedTeamId = currentTeam?.id;
  const viewingTeamPolicies =
    selectedTeamId !== undefined &&
    selectedTeamId !== null &&
    selectedTeamId !== APP_CONTEXT_ALL_TEAMS_ID;

  const columns = useMemo(
    () =>
      generatePoliciesColumns({
        selectedTeamId,
        otherAutomationType,
        inheritedOtherAutomationType,
        onOpenManageAutomationsModal,
        isPremiumTier,
        isPrimoMode,
      }),
    [
      selectedTeamId,
      otherAutomationType,
      inheritedOtherAutomationType,
      onOpenManageAutomationsModal,
      isPremiumTier,
      isPrimoMode,
    ]
  );

  const data = useMemo(
    () =>
      generateDataSet(policiesList, config?.update_interval?.osquery_policy),
    [policiesList, config?.update_interval?.osquery_policy]
  );

  // Empty-state copy varies by tier + fleet selection + whether filters are active.
  const getEmptyHeader = (): string => {
    if (isPremiumTier && !isPrimoMode) {
      const isAllFleets =
        currentTeam?.id === null ||
        currentTeam?.id === APP_CONTEXT_ALL_TEAMS_ID;
      return isAllFleets
        ? "No policies apply to all fleets"
        : "No policies for this fleet";
    }
    return "No policies yet";
  };

  const isSearchingOrFiltered = !!searchQuery || !!isFiltered;

  const emptyContent = (
    <EmptyState
      header={getEmptyHeader()}
      info="Policies are queries that return a pass or fail result. Failures trigger fixes or prompt end users to solve them on their own."
      primaryButton={
        canAddOrDeletePolicies ? (
          <Button onClick={onAddPolicyClick} type="button">
            Add policy
          </Button>
        ) : undefined
      }
    />
  );
  const emptyOnSearchContent = (
    <EmptyState
      header="No matching policies"
      info="No policies match the current filters."
    />
  );

  // Selection is only enabled if user has permission AND there are selectable
  // rows on this page (inherited-only pages in non-Primo team view have none).
  const pageHasSelectableRows =
    !viewingTeamPolicies ||
    isPrimoMode ||
    policiesList.some((p) => p.fleet_id !== null);
  const selectionEnabled =
    canAddOrDeletePolicies &&
    hasPoliciesToDelete &&
    pageHasSelectableRows &&
    !isGitOpsModeEnabled;

  // Host counts (used by the Pass/Fail columns) refresh hourly server-side;
  // surface that via LastUpdatedText so users can distinguish stale totals
  // from current results. Picks the first row's timestamp since Fleet writes
  // the same value to every policy in a batch.
  const hostCountsUpdatedAt =
    policiesList.find((p) => !!p.host_count_updated_at)
      ?.host_count_updated_at || "";

  // Memoized so v9's state memos don't invalidate per render of the parent.
  const sortValue = useMemo(
    () =>
      sortHeader ? { id: sortHeader, desc: sortDirection === "desc" } : null,
    [sortHeader, sortDirection]
  );
  const paginationValue = useMemo(
    () => ({ pageIndex: page, pageSize: DEFAULT_PAGE_SIZE }),
    [page]
  );
  const handlePaginationChange = useCallback(
    ({ pageIndex }: { pageIndex: number }) => onPageChange(pageIndex),
    [onPageChange]
  );

  const headerControls = (
    <>
      {additionalHeaderControls}
      <TableFilterDropdown
        ariaLabel="Filter by platform"
        value={platform}
        options={PLATFORM_OPTIONS}
        onChange={onPlatformChange}
      />
    </>
  );

  return (
    <div className={baseClass}>
      <Table<IPolicyStats>
        ariaLabel="Policies"
        countContent={
          <>
            <TableCount name="policies" count={count} />
            <LastUpdatedText
              lastUpdatedAt={hostCountsUpdatedAt}
              customTooltipText={
                <>
                  Counts are updated hourly. Click host counts for the most
                  up-to-date count.
                </>
              }
            />
          </>
        }
        columns={columns}
        data={data}
        getRowId={(row) => String(row.id)}
        // Name cell carries its own <Link>; no row-wide nav.
        isLoading={isLoading}
        sort={{
          value: sortValue,
          onChange: onSortChange,
          manual: true,
        }}
        pagination={{
          value: paginationValue,
          onChange: handlePaginationChange,
          manual: true,
          totalCount: count,
        }}
        search={{
          value: searchQuery,
          onChange: onSearchChange,
          manual: true,
          placeholder: "Search by name",
        }}
        selection={
          selectionEnabled
            ? {
                mode: "multi",
                value: selection,
                onChange: onSelectionChange,
                // Only inherited-into-a-team rows should lose their checkbox.
                // On All fleets view inheritance doesn't apply, so shared
                // policies (fleet_id === null) are still selectable.
                canSelectRow: (p) =>
                  isPrimoMode || !viewingTeamPolicies || p.fleet_id !== null,
                // Pilot does NOT wire the Hosts-style allPages branch because
                // Policies' delete endpoint doesn't accept filter-based delete
                // today.
                primaryAction: {
                  label: "Delete",
                  icon: "trash",
                  variant: "destructive",
                  onClick: (rows) =>
                    onDeletePoliciesClick(rows.map((r) => r.id)),
                },
                resetKey: selectionResetKey,
              }
            : undefined
        }
        headerControls={headerControls}
        // Pass filter-aware "no results" as emptyContent (Table's own
        // isSearching logic only tracks search, not filter dropdowns);
        // emptyOnSearchContent is the fallback for search-driven empties.
        emptyContent={
          isSearchingOrFiltered ? emptyOnSearchContent : emptyContent
        }
        emptyOnSearchContent={emptyOnSearchContent}
      />
    </div>
  );
};

export default PoliciesTable;
