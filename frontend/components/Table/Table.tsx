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

import Button from "components/buttons/Button";
import Checkbox from "components/forms/fields/Checkbox";
import SearchField from "components/forms/fields/SearchField";
import Pagination from "components/Pagination";
import Spinner from "components/Spinner";
import TableLayoutContext from "components/TableContainer/TableLayoutContext";

import { fleetTableFeatures, FleetColumnDef, FleetRow } from "./features";
import type {
  BulkAction,
  PageState,
  RowSelectionState,
  SelectionProps,
  SortState,
  TableProps,
} from "./types";

// Exported so cell renderers, controls, and page-level consumers can build
// `${baseClass}__*` class names without hardcoding the string (prevents
// silent drift when the base changes).
export const baseClass = "fleet-table";
const DEFAULT_PAGE_SIZE = 20;

// Dev-mode runtime warnings; stripped in production.
const warnDev = (cond: boolean, msg: string): void => {
  if (!cond) return;
  if (process.env.NODE_ENV === "production") return;
  // eslint-disable-next-line no-console
  console.warn(`[Table] ${msg}`);
};

// In-row links, buttons, labels, inputs, [role="button"], and react-select
// controls (used by ActionsDropdown) win over row-wide navigation. Check
// Element, not HTMLElement: an SVG child of an icon button is an Element
// but not an HTMLElement. [role="link"] is excluded; the row itself has that
// role. Don't bail on the react-select menu portal itself: it's attached to
// document.body, so the row's click never reaches it.
const isInteractiveTarget = (target: EventTarget | null): boolean => {
  if (!(target instanceof Element)) return false;
  return !!target.closest(
    'a, button, input, label, textarea, select, [role="button"], [role="combobox"], [role="listbox"], .react-select__control'
  );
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
    actionButton,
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
  // Without a `pagination` prop the pager is hidden; the registered paginated
  // row model would still slice to pageSize 20 and silently drop rows past
  // the first page. A sentinel-large pageSize keeps all rows visible.
  const [internalPage, setInternalPage] = useState<PageState>(
    pagination?.defaultValue ?? {
      pageIndex: 0,
      pageSize: pagination ? DEFAULT_PAGE_SIZE : Number.MAX_SAFE_INTEGER,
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
  // Flipped true on local SearchField commits so the search effect can
  // distinguish them from external restoration (URL nav, etc.).
  const isLocalSearchCommitRef = useRef(false);
  const handleSearchChange = useCallback(
    (next: string) => {
      // Short-circuit no-op commits (debounce fires with unchanged value) so
      // the local-commit flag doesn't linger and misclassify the next external
      // restoration. Also assumes the parent echoes `next` verbatim; a
      // normalizing parent (trim, lowercase) would leave the flag mis-set. No
      // in-tree consumer transforms today.
      if (next === effectiveSearch) return;
      isLocalSearchCommitRef.current = true;
      if (search?.onChange) search.onChange(next);
      else setInternalSearch(next);
    },
    [search, effectiveSearch]
  );
  const handleSelectionChange = useCallback(
    (next: RowSelectionState) => {
      if (selection?.onChange) selection.onChange(next);
      else setInternalSelection(next);
    },
    [selection]
  );

  // Single source of truth for search changes:
  //   - local edit     → reset page to 0; clear bulk selection in manual mode
  //   - external edit  → bump `externalSearchBump` to remount SearchField
  //                      (cancel debounce, seed defaultValue); also clear bulk
  //                      selection in manual mode
  // NOT resetting page on external edits is deliberate: a URL arriving with
  // both a new search and a non-zero page is intentional state restoration.
  const [externalSearchBump, setExternalSearchBump] = useState(0);
  const prevSearchRef = useRef(effectiveSearch);
  const firstSearchEffectRef = useRef(true);
  useEffect(() => {
    if (firstSearchEffectRef.current) {
      firstSearchEffectRef.current = false;
      prevSearchRef.current = effectiveSearch;
      return;
    }
    if (prevSearchRef.current === effectiveSearch) return;
    prevSearchRef.current = effectiveSearch;
    const wasLocal = isLocalSearchCommitRef.current;
    isLocalSearchCommitRef.current = false;

    if (wasLocal) {
      if (effectivePage.pageIndex !== 0) {
        if (pagination?.onChange) {
          pagination.onChange({ ...effectivePage, pageIndex: 0 });
        } else {
          setInternalPage({ ...effectivePage, pageIndex: 0 });
        }
      }
    } else {
      setExternalSearchBump((b) => b + 1);
    }

    if (search?.manual) {
      if (selection?.allPages?.isSelected) {
        selection.allPages.onToggle(false);
      }
      if (Object.keys(effectiveSelection as Record<string, unknown>).length) {
        handleSelectionChange({});
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [effectiveSearch]);

  // Clear selection + all-pages flag when the effective manual page changes.
  // Watching effective page (not just onPaginationChange) catches v9-initiated,
  // consumer-controlled (URL navigation), and invalid-page recovery. v9's row
  // model only materializes current-page rows under manual mode.
  const prevManualPageIndexRef = useRef(effectivePage.pageIndex);
  const firstManualPageEffectRef = useRef(true);
  useEffect(() => {
    if (!pagination?.manual) return;
    if (firstManualPageEffectRef.current) {
      firstManualPageEffectRef.current = false;
      prevManualPageIndexRef.current = effectivePage.pageIndex;
      return;
    }
    if (prevManualPageIndexRef.current === effectivePage.pageIndex) return;
    prevManualPageIndexRef.current = effectivePage.pageIndex;
    if (selection?.allPages?.isSelected) {
      selection.allPages.onToggle(false);
    }
    if (Object.keys(effectiveSelection as Record<string, unknown>).length) {
      handleSelectionChange({});
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [effectivePage.pageIndex, pagination?.manual]);

  // Prune selected IDs that vanish on same-page refetch (polling, external
  // delete). Without this, bulk bar shows "N selected" while runBulkAction
  // gets fewer rows. Skips mount, loading, and the allPages flow (intentional).
  // Also skips when search or manual pageIndex changed this cycle: those
  // effects already clear selection and would be clobbered by pruning that
  // reads stale `effectiveSelection` from the same render.
  const firstReconcileEffectRef = useRef(true);
  const prevReconcileSearchRef = useRef(effectiveSearch);
  const prevReconcilePageIndexRef = useRef(effectivePage.pageIndex);
  useEffect(() => {
    if (firstReconcileEffectRef.current) {
      firstReconcileEffectRef.current = false;
      prevReconcileSearchRef.current = effectiveSearch;
      prevReconcilePageIndexRef.current = effectivePage.pageIndex;
      return;
    }
    const searchChanged = prevReconcileSearchRef.current !== effectiveSearch;
    const pageChanged =
      !!pagination?.manual &&
      prevReconcilePageIndexRef.current !== effectivePage.pageIndex;
    prevReconcileSearchRef.current = effectiveSearch;
    prevReconcilePageIndexRef.current = effectivePage.pageIndex;
    if (searchChanged || pageChanged) return;
    if (isLoading) return;
    if (selection?.allPages?.isSelected) return;
    const selectedKeys = Object.keys(
      effectiveSelection as Record<string, unknown>
    );
    if (selectedKeys.length === 0) return;
    const dataIds = new Set<string>();
    data.forEach((row, i) => dataIds.add(getRowId(row, i)));
    const pruned: RowSelectionState = {};
    let removed = false;
    selectedKeys.forEach((id) => {
      if (dataIds.has(id)) pruned[id] = true;
      else removed = true;
    });
    if (removed) handleSelectionChange(pruned);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [data, effectiveSearch, effectivePage.pageIndex]);

  // Clear selection when the consumer-supplied resetKey changes. Consumers
  // derive this from URL-synced filter state (e.g. `${platform}-${auto ?? ""}`)
  // so browser Back/Forward + any filter change that doesn't fire a handler
  // still drops stale checkboxes. Reconcile alone can't catch this: rows that
  // still match the new filter keep their IDs, so there's nothing to prune.
  // Prev-ref (not boolean) so React 18 StrictMode's setup-cleanup-setup
  // replay doesn't wipe a valid initial selection on mount.
  const prevResetKeyRef = useRef(selection?.resetKey);
  useEffect(() => {
    if (prevResetKeyRef.current === selection?.resetKey) return;
    prevResetKeyRef.current = selection?.resetKey;
    if (selection?.allPages?.isSelected) {
      selection.allPages.onToggle(false);
    }
    if (Object.keys(effectiveSelection as Record<string, unknown>).length) {
      handleSelectionChange({});
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selection?.resetKey]);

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

  // Stable fn routed through selectionRef so v9's row-selection feature can
  // memoize internally even when the consumer inlines `canSelectRow` per
  // render. Always function-form (not boolean) so v9 doesn't see a shape
  // change across renders when `canSelectRow` presence toggles.
  const enableRowSelectionFn = useCallback((row: FleetRow<TData>): boolean => {
    const sel = selectionRef.current;
    if (!sel) return false;
    if (!sel.canSelectRow) return true;
    return sel.canSelectRow(row.original);
  }, []);

  const columns = useMemo<FleetColumnDef<TData>[]>(() => {
    if (!selection) return pageColumns;
    return [
      buildCheckboxColumn<TData>(() => selectionRef.current!),
      ...pageColumns,
    ];
    // Only structural selection changes invalidate columns; value/onChange and
    // canSelectRow identity churn is absorbed by the ref thunk in
    // buildCheckboxColumn + enableRowSelectionFn.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pageColumns, !!selection, selection?.mode]);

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

  // Hoisted above useTable so the onPaginationChange / onRowSelectionChange
  // handlers inside can close over them without tripping use-before-define.
  const selectedCount = Object.keys(v9RowSelection).length;
  const hasSelection = selectedCount > 0;
  const allPagesSelected = !!selection?.allPages?.isSelected;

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
      // An explicit row toggle drops the all-pages flag so a destructive bulk
      // action can't still treat the selection as "all N results" after the
      // user has deselected individual rows.
      if (allPagesSelected) selection?.allPages?.onToggle(false);
      handleSelectionChange(filtered);
    },
    onGlobalFilterChange: (next: unknown) => {
      handleSearchChange(typeof next === "string" ? next : "");
    },
    enableRowSelection: enableRowSelectionFn,
    enableMultiRowSelection: selection?.mode !== "single",
    // Case-insensitive substring match. v9 doesn't ship a default global
    // filter fn, and string keys require registering in features.filterFns;
    // an inline fn keeps the filter local to Table.
    globalFilterFn: (row, columnId, filterValue: unknown) => {
      if (typeof filterValue !== "string" || !filterValue) return true;
      const cell = row.getValue(columnId);
      return String(cell ?? "")
        .toLowerCase()
        .includes(filterValue.toLowerCase());
    },
    // Allowlist search to specific columns when searchableColumnIds is set.
    // v9 calls this per column; returning true keeps the column eligible.
    getColumnCanGlobalFilter: search?.searchableColumnIds
      ? (column) => search.searchableColumnIds!.includes(column.id)
      : undefined,
    defaultColumn: {
      sortFn: "textCaseSensitive" as const,
      // `-1` honors the direction flip (undefined before defined under ASC,
      // after under DESC). The string `"first"` short-circuits v9's sort model
      // and would keep undefined on top even under DESC.
      sortUndefined: -1,
    },
  });

  const isSearching = (effectiveSearch ?? "").length > 0;

  // Snap back to the last valid page when pageIndex goes out of range
  // (deleted last row, stale ?page=99, client filter shrank the set). Doesn't
  // contradict autoResetPageIndex=false: same-range refetches stay on page N.
  // Manual uses consumer's totalCount; client uses table.getPageCount().
  // Skip when manual search changed this cycle: totalCount reflects the old
  // search and would clamp the restored page against a stale count. The
  // consumer's refetch will update totalCount, and recovery runs then.
  const prevRecoverySearchRef = useRef(effectiveSearch);
  useEffect(() => {
    if (!pagination) return;
    if (isLoading) return;
    const searchChanged =
      !!pagination.manual && prevRecoverySearchRef.current !== effectiveSearch;
    prevRecoverySearchRef.current = effectiveSearch;
    if (searchChanged) return;
    // Skip when the consumer controls pagination.value: they coordinate page
    // vs. data themselves (e.g., useUrlSyncedTableState) and an eager snap
    // would clobber intentional state restoration.
    const consumerControlsPage = pagination.value !== undefined;
    if (consumerControlsPage && !pagination.manual) return;
    const { pageSize, pageIndex } = v9Pagination;
    if (pageSize <= 0) return;
    const getMaxPageIndex = (): number => {
      if (!pagination.manual) return Math.max(0, table.getPageCount() - 1);
      if (pagination.totalCount === undefined) return -1;
      return Math.max(0, Math.ceil(pagination.totalCount / pageSize) - 1);
    };
    const maxPageIndex = getMaxPageIndex();
    if (maxPageIndex >= 0 && pageIndex > maxPageIndex) {
      handlePageChange({ pageIndex: maxPageIndex, pageSize });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    pagination?.totalCount,
    v9Pagination.pageSize,
    v9Pagination.pageIndex,
    isLoading,
    pagination?.manual ? null : data.length,
    effectiveSearch,
  ]);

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

  // Legacy DataTable emits `<colId>__cell` and `<colId>__header`. The
  // auto-prepended checkbox column has id `__selection`; strip the double
  // underscore so the legacy `.selection__cell` / `.selection__header` rules
  // (width: 0, 16px) apply for free.
  const legacyColumnKey = (columnId: string): string =>
    columnId.replace(/^__/, "");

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
        className={classnames({
          [`${baseClass}__row--link`]: isLinkRow,
          "clickable-row": interactive,
        })}
      >
        {row.getAllCells().map((cell) => {
          const key = legacyColumnKey(cell.column.id);
          return (
            <td
              key={cell.id}
              className={`${baseClass}__cell ${baseClass}__cell--${cell.column.id} ${key}__cell`}
            >
              {flexRender(cell.column.columnDef.cell, cell.getContext())}
            </td>
          );
        })}
      </tr>
    );
  };

  const renderTable = (): JSX.Element => (
    // data-table-block wraps the card so the legacy nested rules
    // (`.data-table-block .data-table__table thead { ... }` etc.) apply.
    // Can't live on the outer .fleet-table because its display: inline-block
    // would kill the flex-column gap between header row, table, and footer.
    <div className="data-table-block">
      {/* eslint-disable-next-line @typescript-eslint/no-use-before-define */}
      {showBulkOverlay && renderBulkActionBar()}
      <div
        className={`${baseClass}__table-wrapper data-table data-table__wrapper`}
      >
        <table
          className={`${baseClass}__table data-table__table`}
          aria-label={ariaLabel}
          aria-busy={isLoading}
        >
          <thead>
            {table.getHeaderGroups().map((headerGroup) => (
              <tr key={headerGroup.id}>
                {headerGroup.headers.map((header) => {
                  const canSort = header.column.getCanSort();
                  const sortDir = header.column.getIsSorted();
                  const getAriaSort = ():
                    | "ascending"
                    | "descending"
                    | "none"
                    | undefined => {
                    if (sortDir === "desc") return "descending";
                    if (sortDir === "asc") return "ascending";
                    if (canSort) return "none";
                    return undefined;
                  };
                  const content = header.isPlaceholder
                    ? null
                    : flexRender(
                        header.column.columnDef.header,
                        header.getContext()
                      );
                  const key = legacyColumnKey(header.column.id);
                  return (
                    <th
                      key={header.id}
                      aria-sort={getAriaSort()}
                      className={classnames(`${key}__header`, {
                        [`${baseClass}__th--sortable`]: canSort,
                      })}
                    >
                      {canSort ? (
                        <button
                          type="button"
                          className={`${baseClass}__sort-button sortable-header`}
                          onClick={header.column.getToggleSortingHandler()}
                        >
                          {content}
                        </button>
                      ) : (
                        content
                      )}
                    </th>
                  );
                })}
              </tr>
            ))}
          </thead>
          <tbody>
            {table
              .getRowModel()
              .rows.map((row) => renderRow(row as FleetRow<TData>))}
          </tbody>
        </table>
      </div>
    </div>
  );

  const renderContent = (): JSX.Element => {
    if (isLoading && data.length === 0) {
      return (
        <div className={`${baseClass}__loading`}>
          <Spinner />
        </div>
      );
    }
    // Client-side filtering drops rows in the model, not from `data`; check the
    // post-filter row count so a search that matches nothing shows the search
    // empty state in client mode as well as manual mode.
    const visibleRowCount = search?.manual
      ? data.length
      : table.getRowModel().rows.length;
    if (visibleRowCount === 0) {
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
      <Pagination
        disablePrev={!canPrev}
        disableNext={!canNext}
        onPrevPage={() => table.previousPage()}
        onNextPage={() => table.nextPage()}
        hidePagination={!canPrev && !canNext}
      />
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

    const clearSelection = (): void => {
      if (allPagesSelected) {
        selection.allPages?.onToggle(false);
      }
      handleSelectionChange({});
    };

    // Legacy host-table bulk-bar markup (.active-selection__inner / __inner-left
    // / __inner-right) so inherited DataTable SCSS overlays this on the thead
    // and the <span>-inside-<p> renders bold while "selected" stays regular.
    return (
      <div className="active-selection active-selection__container">
        <div className="active-selection__inner">
          <p>
            <span>
              {allPagesSelected ? totalCount ?? selectedCount : selectedCount}
            </span>{" "}
            selected
          </p>
          {!!selection.secondaryActions?.length && (
            <div className="active-selection__inner-left">
              {selection.secondaryActions.map((action) => (
                <Button
                  key={action.label}
                  variant="secondary"
                  icon={action.icon}
                  iconPosition="right"
                  size="small"
                  onClick={() => runBulkAction(action)}
                >
                  {action.label}
                </Button>
              ))}
            </div>
          )}
          <div className="active-selection__inner-right">
            {selection.primaryAction && (
              <Button
                variant="secondary"
                icon={selection.primaryAction.icon}
                iconPosition="right"
                size="small"
                onClick={() => runBulkAction(selection.primaryAction!)}
              >
                {selection.primaryAction.label}
              </Button>
            )}
            {showMarkAllLink && (
              <Button
                variant="link"
                onClick={() => selection.allPages!.onToggle(true)}
              >
                {`Select all ${totalCount} results`}
              </Button>
            )}
            <Button variant="link" onClick={clearSelection}>
              Clear selection
            </Button>
          </div>
        </div>
      </div>
    );
  };

  // The bulk bar is rendered separately as an overlay inside the card; see
  // the __bulk-actions--overlay sibling below. The top header row keeps search
  // and filter controls visible even while rows are selected.
  const renderHeaderRow = (): JSX.Element => (
    <div
      className={classnames(`${baseClass}__header-row`, {
        [`${baseClass}__header-row--stacked`]: stackHeaderControls,
      })}
    >
      {countContent && (
        <div className={`${baseClass}__count`}>{countContent}</div>
      )}
      <div className={`${baseClass}__header-right`}>
        {actionButton && (
          <div className={`${baseClass}__action-button`}>{actionButton}</div>
        )}
        {headerControls && (
          <div className={`${baseClass}__header-controls`}>
            {headerControls}
          </div>
        )}
        {search && (
          <div className={`${baseClass}__search`}>
            {/* SearchField reads `defaultValue` only on mount and holds its
                own debounce internally. Keying on `externalSearchBump` (bumped
                only when `search.value` changes from a source OTHER than our
                own handleSearchChange) remounts SearchField on external URL
                navigation: fresh defaultValue is seeded, in-flight debounce
                is cancelled via React's unmount cleanup. The user's own
                typing (which also updates `search.value` via the debounced
                handleSearchChange) does NOT bump the counter, so the input
                stays mounted and focus is preserved mid-session. */}
            <SearchField
              key={externalSearchBump}
              placeholder={search.placeholder ?? "Search"}
              defaultValue={effectiveSearch}
              onChange={handleSearchChange}
            />
          </div>
        )}
      </div>
    </div>
  );

  // Bulk bar lives inside the card's data-table-block so it can absolutely
  // position over the thead row, mirroring legacy DataTable behavior. Only
  // rendered when selection has actionable rows.
  const hasBulkBar =
    !!selection?.primaryAction || !!selection?.secondaryActions?.length;
  const showBulkOverlay = (hasSelection || allPagesSelected) && hasBulkBar;

  // Spinner path handles empty+loading (first load); this is the mid-refetch
  // affordance when data is already on screen.
  const showFetchingIndicator = !!isLoading && data.length > 0;

  return (
    // Tells ActionsDropdown (and anything else that reads the context) to
    // portal its menu to document.body so it isn't clipped by the card's
    // overflow-x: auto.
    <TableLayoutContext.Provider value={{ insideTable: true }}>
      <div
        className={classnames(baseClass, {
          [`${baseClass}--fetching`]: showFetchingIndicator,
        })}
      >
        {renderHeaderRow()}
        {renderContent()}
        {helpContent && (
          <div className={`${baseClass}__help`}>{helpContent}</div>
        )}
        {pagination && (
          <div className={`${baseClass}__footer`}>{renderPager()}</div>
        )}
      </div>
    </TableLayoutContext.Provider>
  );
};

export default Table;
