import React, { useContext, useMemo } from "react";
import { InjectedRouter } from "react-router";

import Button from "components/buttons/Button";
import EmptyState from "components/EmptyState";
import {
  entityChrome,
  RowSelectionState,
  SortState,
  Table,
} from "components/Table";
import TableFilterDropdown from "components/Table/controls/TableFilterDropdown";
import TableCount from "components/TableContainer/TableCount";
import { AppContext } from "context/app";
import { IEmptyStateProps } from "interfaces/empty_state";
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
  count: number;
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
}: IPoliciesTableProps): JSX.Element => {
  const { config } = useContext(AppContext);

  const isPrimoMode = config?.partnerships?.enable_primo || false;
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
  const isAllFleets =
    isPremiumTier &&
    (currentTeam?.id === null || currentTeam?.id === APP_CONTEXT_ALL_TEAMS_ID);

  const getEmptyHeader = (): string => {
    if (isPremiumTier && !isPrimoMode) {
      return isAllFleets
        ? "No policies apply to all fleets"
        : "No policies for this fleet";
    }
    return "No policies yet";
  };

  const emptyState: IEmptyStateProps = {
    header: getEmptyHeader(),
    info:
      "Policies are queries that return a pass or fail result. Failures trigger fixes or prompt end users to solve them on their own.",
    primaryButton: canAddOrDeletePolicies ? (
      <Button onClick={onAddPolicyClick} type="button">
        Add policy
      </Button>
    ) : undefined,
  };

  const isSearchingOrFiltered = !!searchQuery || !!isFiltered;

  const emptyContent = (
    <EmptyState
      header={emptyState.header}
      info={emptyState.info}
      primaryButton={emptyState.primaryButton}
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
    canAddOrDeletePolicies && hasPoliciesToDelete && pageHasSelectableRows;

  // Delete handler reads selection to produce row IDs.
  // Note: this prototype does NOT wire the Hosts-style allPages branch because
  // Policies' delete endpoint doesn't accept filter-based delete today.
  const handleDeleteClick = (rows: IPolicyStats[]) => {
    onDeletePoliciesClick(rows.map((r) => r.id));
  };

  const headerControls = (
    <>
      {additionalHeaderControls}
      <TableFilterDropdown
        value={platform}
        options={PLATFORM_OPTIONS}
        onChange={onPlatformChange}
      />
    </>
  );

  return (
    <div className={baseClass}>
      <Table<IPolicyStats>
        {...entityChrome({ singular: "policy", plural: "policies", count })}
        columns={columns}
        data={data}
        getRowId={(row) => String(row.id)}
        // Name cell carries its own <Link>; no row-wide nav.
        isLoading={isLoading}
        sort={{
          value: sortHeader
            ? { id: sortHeader, desc: sortDirection === "desc" }
            : null,
          onChange: onSortChange,
          manual: true,
        }}
        pagination={{
          value: { pageIndex: page, pageSize: DEFAULT_PAGE_SIZE },
          onChange: ({ pageIndex }) => onPageChange(pageIndex),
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
                primaryAction: {
                  label: "Delete",
                  icon: "trash",
                  variant: "destructive",
                  onClick: (rows) => handleDeleteClick(rows),
                },
              }
            : undefined
        }
        headerControls={headerControls}
        emptyContent={
          isSearchingOrFiltered ? emptyOnSearchContent : emptyContent
        }
        emptyOnSearchContent={emptyOnSearchContent}
        countContent={<TableCount name="policies" count={count} />}
      />
    </div>
  );
};

export default PoliciesTable;
