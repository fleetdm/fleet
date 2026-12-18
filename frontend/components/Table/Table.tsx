import { useTable, flexRender } from "@tanstack/react-table";
import type {
  PaginationState as V9PaginationState,
  RowData,
  RowSelectionState as V9RowSelectionState,
  SortingState,
} from "@tanstack/table-core";
import classnames from "classnames";
import React, {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useDebouncedCallback } from "use-debounce";

import Button from "components/buttons/Button";
import Checkbox from "components/forms/fields/Checkbox";
import Icon from "components/Icon";
import Spinner from "components/Spinner";

import { fleetTableFeatures, FleetColumnDef, FleetRow } from "./features";
import type {
  BulkAction,
  PageState,
  RowSelectionState,
  SelectionProps,
  SortState,
  TableProps,
} from "./types";

const baseClass = "fleet-table";
const DEFAULT_PAGE_SIZE = 20;
const SEARCH_DEBOUNCE_MS = 200;

// Dev-mode runtime warnings; stripped in production.
const warnDev = (cond: boolean, msg: string): void => {
  if (!cond) return;
  if (process.env.NODE_ENV === "production") return;
  // eslint-disable-next-line no-console
  console.warn(`[Table] ${msg}`);
};

// In-row links, buttons, labels, inputs, and [role="button"] win over row-wide
// navigation. [role="link"] is deliberately excluded — the row itself has that
// role, so closest() would match the <tr> for every click.
const isInteractiveTarget = (target: EventTarget | null): boolean => {
  if (!(target instanceof HTMLElement)) return false;
  return !!target.closest('a, button, input, label, [role="button"]');
};

// Reads selection via a thunk so the column def stays stable across renders.
// Without the thunk, pages that create a fresh `selection` object each render
// would invalidate the column memo and force v9 to redo row-model work.
const buildCheckboxColumn = <TData extends RowData>(
  getSelection: () => SelectionProps<TData>
): FleetColumnDef<TData> => ({
  id: "__selection",
  enableSorting: false,
  header: ({ table }) => {
    const selection = getSelection();
    if (selection.mode !== "multi") return null;
    const rows = table.getRowModel().rows;
    const selectableRows = selection.canSelectRow
      ? rows.filter((r) => selection.canSelectRow!(r.original))
      : rows;
    const allSelectable =
      selectableRows.length > 0 &&
      selectableRows.every((r) => r.getIsSelected());
    const someSelected = selectableRows.some((r) => r.getIsSelected());
    return (
      <Checkbox
        name="select-all"
        value={allSelectable}
        indeterminate={!allSelectable && someSelected}
        onChange={(checked: boolean) => {
          // Batch into one state update so onChange fires once, not per row.
          const next: Record<string, true> = {};
          if (checked) {
            selectableRows.forEach((r) => {
              next[r.id] = true;
            });
          }
          table.setRowSelection(next as V9RowSelectionState);
        }}
      />
    );
  },
  cell: ({ row }) => {
    const selection = getSelection();
    if (selection.canSelectRow && !selection.canSelectRow(row.original)) {
      return null;
    }
    return (
      <Checkbox
        name={`select-${row.id}`}
        value={row.getIsSelected()}
        onChange={(checked: boolean) => row.toggleSelected(checked)}
      />
    );
  },
});

export const Table = <TData extends RowData>(
  props: TableProps<TData>
): JSX.Element => {
  const {
    columns: pageColumns,
    data,
    getRowId,
    sort,
    pagination,
    search,
    selection,
    rowLinkTo,
    onRowClick,
    router,
    headerControls,
    stackHeaderControls,
    emptyContent,
    emptyOnSearchContent,
    countContent,
    helpContent,
    isLoading,
    ariaLabel,
  } = props;

  const [internalSort, setInternalSort] = useState<SortState | null>(
    sort?.defaultValue ?? null
  );
  const [internalPage, setInternalPage] = useState<PageState>(
    pagination?.defaultValue ?? {
      pageIndex: 0,
      pageSize: DEFAULT_PAGE_SIZE,
    }
  );
  const [internalSearch, setInternalSearch] = useState<string>(
    search?.defaultValue ?? ""
  );
  const [internalSelection, setInternalSelection] = useState<RowSelectionState>(
    {}
  );

  const effectiveSort = sort?.value !== undefined ? sort.value : internalSort;
  const effectivePage = pagination?.value ?? internalPage;
  const effectiveSearch = search?.value ?? internalSearch;
  const effectiveSelection = selection?.value ?? internalSelection;

  const handleSortChange = useCallback(
    (next: SortState | null) => {
      if (sort?.onChange) sort.onChange(next);
      else setInternalSort(next);
    },
    [sort]
  );
  const handlePageChange = useCallback(
    (next: PageState) => {
      if (pagination?.onChange) pagination.onChange(next);
      else setInternalPage(next);
    },
    [pagination]
  );
  const handleSearchChange = useCallback(
    (next: string) => {
      if (search?.onChange) search.onChange(next);
      else setInternalSearch(next);
    },
    [search]
  );
  const handleSelectionChange = useCallback(
    (next: RowSelectionState) => {
      if (selection?.onChange) selection.onChange(next);
      else setInternalSelection(next);
    },
    [selection]
  );

  const [searchInput, setSearchInput] = useState(effectiveSearch);
  const debouncedUpstream = useDebouncedCallback(
    handleSearchChange,
    SEARCH_DEBOUNCE_MS
  );
  useEffect(() => {
    if (effectiveSearch !== searchInput) {
      setSearchInput(effectiveSearch);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [effectiveSearch]);

  useEffect(() => {
    warnDev(
      sort?.value !== undefined && sort?.defaultValue !== undefined,
      "sort: both `value` and `defaultValue` are set. Pick one."
    );
    warnDev(
      pagination?.value !== undefined && pagination?.defaultValue !== undefined,
      "pagination: both `value` and `defaultValue` are set. Pick one."
    );
    warnDev(
      search?.value !== undefined && search?.defaultValue !== undefined,
      "search: both `value` and `defaultValue` are set. Pick one."
    );
    warnDev(
      !!rowLinkTo && !router,
      "rowLinkTo is set but no `router` prop was passed. Row navigation will no-op."
    );
    warnDev(
      !!rowLinkTo && !!onRowClick,
      "rowLinkTo and onRowClick are both set. rowLinkTo wins; onRowClick is ignored."
    );
    warnDev(
      !!pagination?.manual && !pagination?.onChange,
      "pagination.manual=true requires onChange (so refetches can fire)."
    );
    warnDev(
      !!pagination?.manual && pagination?.totalCount === undefined,
      "pagination.manual=true requires totalCount (so the pager can disable Next correctly)."
    );
    warnDev(
      !!selection?.allPages && selection.mode !== "multi",
      "selection.allPages is set but mode is not 'multi'. allPages is ignored."
    );
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const selectionRef = useRef<SelectionProps<TData> | undefined>(selection);
  selectionRef.current = selection;

  const columns = useMemo<FleetColumnDef<TData>[]>(() => {
    if (!selection) return pageColumns;
    return [
      buildCheckboxColumn<TData>(() => selectionRef.current!),
      ...pageColumns,
    ];
    // Only structural selection changes invalidate columns; value/onChange churn
    // is absorbed by the ref thunk in buildCheckboxColumn.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pageColumns, !!selection, selection?.mode, selection?.canSelectRow]);

  const v9Sorting = useMemo<SortingState>(
    () => (effectiveSort ? [effectiveSort] : []),
    [effectiveSort]
  );
  const v9Pagination = useMemo<V9PaginationState>(() => effectivePage, [
    effectivePage,
  ]);
  const v9RowSelection = useMemo<V9RowSelectionState>(
    () => effectiveSelection as V9RowSelectionState,
    [effectiveSelection]
  );

  const table = useTable({
    features: fleetTableFeatures,
    data,
    columns,
    state: {
      sorting: v9Sorting,
      pagination: v9Pagination,
      rowSelection: v9RowSelection,
      globalFilter: effectiveSearch,
    },
    getRowId,
    enableMultiSort: false,
    // Third click cycles back to ascending instead of clearing the sort.
    enableSortingRemoval: false,
    sortDescFirst: false,
    // A refetch on page N stays on page N (don't snap back to page 0).
    autoResetPageIndex: false,
    manualSorting: !!sort?.manual,
    manualPagination: !!pagination?.manual,
    manualFiltering: !!search?.manual,
    rowCount:
      pagination?.manual && pagination.totalCount !== undefined
        ? pagination.totalCount
        : undefined,
    onSortingChange: (updater) => {
      const next = typeof updater === "function" ? updater(v9Sorting) : updater;
      const first = next[0] ?? null;
      handleSortChange(first as SortState | null);
    },
    onPaginationChange: (updater) => {
      const next =
        typeof updater === "function" ? updater(v9Pagination) : updater;
      handlePageChange(next as PageState);
    },
    onRowSelectionChange: (updater) => {
      const next =
        typeof updater === "function" ? updater(v9RowSelection) : updater;
      const filtered: RowSelectionState = {};
      Object.entries(next).forEach(([k, v]) => {
        if (v) filtered[k] = true;
      });
      handleSelectionChange(filtered);
    },
    onGlobalFilterChange: (next: unknown) => {
      handleSearchChange(typeof next === "string" ? next : "");
    },
    enableRowSelection: selection?.canSelectRow
      ? (row) => selection.canSelectRow!(row.original)
      : !!selection,
    defaultColumn: {
      sortFn: "textCaseSensitive" as const,
      // Match v7 behavior: undefined/empty sorts first under ascending.
      sortUndefined: "first",
    },
  });

  const selectedCount = Object.keys(v9RowSelection).length;
  const hasSelection = selectedCount > 0;
  const allPagesSelected = !!selection?.allPages?.isSelected;
  const isSearching = (effectiveSearch ?? "").length > 0;

  const navigateRow = useCallback(
    (row: TData): void => {
      if (rowLinkTo && router) {
        router.push(rowLinkTo(row));
        return;
      }
      if (onRowClick) {
        onRowClick(row);
      }
    },
    [rowLinkTo, router, onRowClick]
  );

  const renderRow = (row: FleetRow<TData>): JSX.Element => {
    const isLinkRow = !!rowLinkTo && !!router;
    const interactive = isLinkRow || !!onRowClick;

    const handleClick = (e: React.MouseEvent) => {
      if (isInteractiveTarget(e.target)) return;
      navigateRow(row.original);
    };
    const handleKeyDown = (e: React.KeyboardEvent) => {
      if (e.key !== "Enter" && e.key !== " ") return;
      if (isInteractiveTarget(e.target)) return;
      e.preventDefault();
      navigateRow(row.original);
    };

    return (
      <tr
        key={row.id}
        role={isLinkRow ? "link" : undefined}
        tabIndex={interactive ? 0 : undefined}
        onClick={interactive ? handleClick : undefined}
        onKeyDown={interactive ? handleKeyDown : undefined}
        className={classnames({ [`${baseClass}__row--link`]: isLinkRow })}
      >
        {row.getAllCells().map((cell) => (
          <td key={cell.id}>
            {flexRender(cell.column.columnDef.cell, cell.getContext())}
          </td>
        ))}
      </tr>
    );
  };

  const renderTable = (): JSX.Element => (
    <table
      className={`${baseClass}__table`}
      aria-label={ariaLabel}
      aria-busy={isLoading}
    >
      <thead>
        {table.getHeaderGroups().map((headerGroup) => (
          <tr key={headerGroup.id}>
            {headerGroup.headers.map((header) => (
              <th
                key={header.id}
                onClick={
                  header.column.getCanSort()
                    ? header.column.getToggleSortingHandler()
                    : undefined
                }
                className={classnames({
                  [`${baseClass}__th--sortable`]: header.column.getCanSort(),
                })}
              >
                {header.isPlaceholder
                  ? null
                  : flexRender(
                      header.column.columnDef.header,
                      header.getContext()
                    )}
              </th>
            ))}
          </tr>
        ))}
      </thead>
      <tbody>
        {table
          .getRowModel()
          .rows.map((row) => renderRow(row as FleetRow<TData>))}
      </tbody>
    </table>
  );

  const renderContent = (): JSX.Element => {
    if (isLoading && data.length === 0) {
      return (
        <div className={`${baseClass}__loading`}>
          <Spinner />
        </div>
      );
    }
    if (data.length === 0) {
      return (
        <div className={`${baseClass}__empty`}>
          {isSearching && emptyOnSearchContent
            ? emptyOnSearchContent
            : emptyContent}
        </div>
      );
    }
    return renderTable();
  };

  const renderPager = (): JSX.Element | null => {
    if (!pagination) return null;
    const { pageIndex, pageSize } = v9Pagination;
    const canPrev = pageIndex > 0;
    const totalCount = pagination.totalCount;
    const getCanNext = (): boolean => {
      if (!pagination.manual) return pageIndex + 1 < table.getPageCount();
      if (totalCount === undefined) return data.length === pageSize;
      return (pageIndex + 1) * pageSize < totalCount;
    };
    const canNext = getCanNext();

    return (
      <div className={`${baseClass}__pager`}>
        <Button
          variant="unstyled"
          disabled={!canPrev}
          onClick={() => table.previousPage()}
          ariaLabel="Previous page"
        >
          <Icon name="chevron-left" />
        </Button>
        <Button
          variant="unstyled"
          disabled={!canNext}
          onClick={() => table.nextPage()}
          ariaLabel="Next page"
        >
          <Icon name="chevron-right" />
        </Button>
      </div>
    );
  };

  const runBulkAction = (action: BulkAction<TData>): void => {
    const selectedRows = table
      .getSelectedRowModel()
      .rows.map((r) => r.original);
    action.onClick(selectedRows, allPagesSelected);
  };

  const renderBulkActionBar = (): JSX.Element | null => {
    if (!selection) return null;
    if (!hasSelection && !allPagesSelected) return null;
    if (!selection.primaryAction && !selection.secondaryActions?.length) {
      return null;
    }
    const totalCount = pagination?.totalCount;
    const showMarkAllLink =
      hasSelection &&
      !allPagesSelected &&
      !!selection.allPages?.showToggle &&
      totalCount !== undefined &&
      selectedCount < totalCount;

    return (
      <div className={`${baseClass}__bulk-actions`}>
        <span className={`${baseClass}__selected-count`}>
          {allPagesSelected
            ? `All ${totalCount ?? ""} results selected.`
            : `${selectedCount} selected.`}
        </span>
        {showMarkAllLink && (
          <Button
            variant="link"
            onClick={() => selection.allPages!.onToggle(true)}
          >
            {`Select all ${totalCount} results`}
          </Button>
        )}
        {allPagesSelected && (
          <Button
            variant="link"
            onClick={() => selection.allPages!.onToggle(false)}
          >
            Clear selection
          </Button>
        )}
        {selection.primaryAction && (
          <Button
            variant={
              selection.primaryAction.variant === "destructive"
                ? "alert"
                : "default"
            }
            icon={selection.primaryAction.icon}
            onClick={() => runBulkAction(selection.primaryAction!)}
          >
            {selection.primaryAction.label}
          </Button>
        )}
        {selection.secondaryActions?.map((action) => (
          <Button
            key={action.label}
            variant="subdued"
            icon={action.icon}
            onClick={() => runBulkAction(action)}
          >
            {action.label}
          </Button>
        ))}
      </div>
    );
  };

  const renderHeaderRow = (): JSX.Element => {
    const showBulk = hasSelection || allPagesSelected;
    return (
      <div
        className={classnames(`${baseClass}__header-row`, {
          [`${baseClass}__header-row--stacked`]: stackHeaderControls,
        })}
      >
        {showBulk ? (
          renderBulkActionBar()
        ) : (
          <>
            {headerControls && (
              <div className={`${baseClass}__header-controls`}>
                {headerControls}
              </div>
            )}
            {search && (
              <div className={`${baseClass}__search`}>
                <input
                  type="search"
                  placeholder={search.placeholder}
                  value={searchInput}
                  onChange={(e) => {
                    setSearchInput(e.target.value);
                    debouncedUpstream(e.target.value);
                  }}
                  aria-label="Search"
                />
              </div>
            )}
          </>
        )}
      </div>
    );
  };

  // Spinner path handles empty+loading (first load); this is the mid-refetch
  // affordance when data is already on screen.
  const showFetchingIndicator = !!isLoading && data.length > 0;

  return (
    <div
      className={classnames(baseClass, {
        [`${baseClass}--fetching`]: showFetchingIndicator,
      })}
    >
      {renderHeaderRow()}
      {renderContent()}
      {helpContent && <div className={`${baseClass}__help`}>{helpContent}</div>}
      <div className={`${baseClass}__footer`}>
        {countContent && (
          <div className={`${baseClass}__count`}>{countContent}</div>
        )}
        {renderPager()}
      </div>
    </div>
  );
};

export default Table;
