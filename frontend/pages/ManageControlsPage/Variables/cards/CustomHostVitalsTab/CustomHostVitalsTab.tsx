import React, { useContext, useMemo, useState } from "react";
import { useQuery } from "react-query";

import Button from "components/buttons/Button";
import EmptyState from "components/EmptyState";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import PageDescription from "components/PageDescription";
import SectionHeader from "components/SectionHeader";
import Spinner from "components/Spinner";
import { Table } from "components/Table";
import TableCount from "components/TableContainer/TableCount";
import { AppContext } from "context/app";
import useUrlSyncedTableState from "hooks/useUrlSyncedTableState";
import { ICustomHostVital } from "interfaces/custom_host_vitals";
import PATHS from "router/paths";
import customHostVitalsAPI, {
  IListCustomHostVitalsResponse,
} from "services/entities/custom_host_vitals";
import { DEFAULT_USE_QUERY_OPTIONS } from "utilities/constants";

import AddCustomHostVitalModal from "../../components/AddCustomHostVitalModal";
import DeleteCustomHostVitalModal from "../../components/DeleteCustomHostVitalModal";
import EditCustomHostVitalModal from "../../components/EditCustomHostVitalModal";
import { IVariablesCardProps } from "../../VariablesNavItems";

import { generateCustomHostVitalsColumns } from "./CustomHostVitalsTableConfig";

const baseClass = "custom-host-vitals-tab";

export const CUSTOM_HOST_VITALS_PAGE_SIZE = 20;

const CustomHostVitalsTab: React.FC<IVariablesCardProps> = ({
  router,
  location,
}) => {
  const { isGlobalAdmin, isGlobalMaintainer } = useContext(AppContext);

  const canEdit = isGlobalAdmin || isGlobalMaintainer;

  // Single hook replaces the former hand-rolled URL parsing + onQueryChange.
  // Defaults mirror the old behavior: sort by name asc on first load.
  const [tableState, updateTableState] = useUrlSyncedTableState({
    router,
    location,
    pathPrefix: PATHS.CONTROLS_VARIABLES_CUSTOM_HOST_VITALS,
    defaults: { sort: { id: "name", desc: false } },
  });

  const [showAddModal, setShowAddModal] = useState(false);
  const [vitalToEdit, setVitalToEdit] = useState<
    ICustomHostVital | undefined
  >();
  const [vitalToDelete, setVitalToDelete] = useState<
    ICustomHostVital | undefined
  >();

  const apiParams = {
    query: tableState.search,
    page: tableState.page,
    per_page: CUSTOM_HOST_VITALS_PAGE_SIZE,
    order_key: tableState.sort?.id ?? "name",
    order_direction: tableState.sort?.desc ? "desc" : "asc",
  } as const;

  const { data, isLoading, isFetching, refetch } = useQuery<
    IListCustomHostVitalsResponse,
    Error,
    IListCustomHostVitalsResponse
  >(
    ["customHostVitals", apiParams],
    () => customHostVitalsAPI.getCustomHostVitals(apiParams),
    { ...DEFAULT_USE_QUERY_OPTIONS, keepPreviousData: true }
  );

  const vitals = useMemo(() => data?.custom_host_vitals ?? [], [data]);
  const count = data?.count ?? 0;

  const onClickAdd = () => setShowAddModal(true);

  const onSaveAdd = () => {
    setShowAddModal(false);
    refetch();
  };

  const onSaveEdit = () => {
    setVitalToEdit(undefined);
    refetch();
  };

  const onDeleted = () => {
    setVitalToDelete(undefined);
    refetch();
  };

  const columns = useMemo(
    () =>
      generateCustomHostVitalsColumns({
        canEdit: !!canEdit,
        onEdit: setVitalToEdit,
        onDelete: setVitalToDelete,
      }),
    [canEdit]
  );

  const isSearching = tableState.search !== "";
  // "No vitals at all" is distinct from "no vitals match the search". The
  // former is only known when the unfiltered list is empty, so treat any active
  // search as the search-empty case.
  const isEmpty = !isLoading && count === 0 && !isSearching;

  const renderAddButton = (variant: "secondary" | "default") =>
    canEdit ? (
      <GitOpsModeTooltipWrapper
        position={variant === "secondary" ? "left" : undefined}
        renderChildren={(disableChildren) => (
          <Button
            variant={variant === "secondary" ? "secondary" : undefined}
            onClick={onClickAdd}
            disabled={disableChildren}
            icon={variant === "secondary" ? "plus" : undefined}
          >
            Add vital
          </Button>
        )}
      />
    ) : undefined;

  const renderContent = () => {
    if (isLoading) {
      return (
        <div className={`${baseClass}__loading`}>
          <Spinner />
        </div>
      );
    }

    if (isEmpty) {
      return (
        <EmptyState
          header="No custom host vitals"
          info={
            canEdit
              ? "Add new vitals to display custom values and access them as variables."
              : "No custom host vitals have been added."
          }
          primaryButton={renderAddButton("default")}
        />
      );
    }

    return (
      <Table<ICustomHostVital>
        ariaLabel="Vitals"
        countContent={<TableCount name="vitals" count={count} />}
        emptyContent={<EmptyState header="No vitals" />}
        columns={columns}
        data={vitals}
        getRowId={(v) => String(v.id)}
        isLoading={isFetching}
        sort={{
          value: tableState.sort,
          onChange: (next) => updateTableState({ sort: next }),
          manual: true,
        }}
        pagination={{
          value: {
            pageIndex: tableState.page,
            pageSize: CUSTOM_HOST_VITALS_PAGE_SIZE,
          },
          onChange: ({ pageIndex }) => updateTableState({ page: pageIndex }),
          manual: true,
          totalCount: count,
        }}
        search={{
          value: tableState.search,
          onChange: (next) => updateTableState({ search: next }),
          manual: true,
          placeholder: "Search by name",
        }}
        emptyOnSearchContent={
          <EmptyState
            header="No matching custom host vitals"
            info="No custom host vitals match those filters."
          />
        }
      />
    );
  };

  return (
    <div className={baseClass}>
      <SectionHeader title="Custom host vitals" alignLeftHeaderVertically />
      <div className={`${baseClass}__tab-header`}>
        <PageDescription
          variant="tab-panel"
          content="Manage custom fields on hosts. Their values can be set manually on each host's details page, or via API integration."
        />
        {renderAddButton("secondary")}
      </div>
      {renderContent()}
      {showAddModal && (
        <AddCustomHostVitalModal
          onCancel={() => setShowAddModal(false)}
          onSave={onSaveAdd}
        />
      )}
      {vitalToEdit && (
        <EditCustomHostVitalModal
          vital={vitalToEdit}
          onCancel={() => setVitalToEdit(undefined)}
          onSave={onSaveEdit}
        />
      )}
      {vitalToDelete && (
        <DeleteCustomHostVitalModal
          vital={vitalToDelete}
          onExit={() => setVitalToDelete(undefined)}
          onDelete={onDeleted}
        />
      )}
    </div>
  );
};

export default CustomHostVitalsTab;
