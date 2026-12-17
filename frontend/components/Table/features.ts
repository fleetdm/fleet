// Module-scoped features so the registry object stays stable across renders
// (v9 requires stable `features` or row-model work is redone every render).
// Pages get a features-aware ColumnDef and column helper from this module.
import {
  columnFilteringFeature,
  createFilteredRowModel,
  createPaginatedRowModel,
  createSortedRowModel,
  globalFilteringFeature,
  rowPaginationFeature,
  rowSelectionFeature,
  rowSortingFeature,
  sortFn_alphanumeric,
  sortFn_basic,
  sortFn_datetime,
  sortFn_text,
  sortFn_textCaseSensitive,
  tableFeatures,
} from "@tanstack/table-core";
import type { ColumnDef, Row, RowData } from "@tanstack/table-core";

import { withTieBreaker } from "./sortingFns";

// NOTE: feature order matters — row-model slots come AFTER their prereq features
// (rowSortingFeature before sortedRowModel, etc.). Global filtering requires
// columnFiltering, so columnFilteringFeature stays in the registry even though
// Fleet doesn't use per-column filters today.
export const fleetTableFeatures = tableFeatures({
  rowSortingFeature,
  sortedRowModel: createSortedRowModel(),
  sortFns: {
    // Fleet's historical behavior: case-sensitive text sort (uppercase first).
    // Wrapped with tie-breaker so tied values resolve deterministically.
    textCaseSensitive: withTieBreaker(
      sortFn_textCaseSensitive,
      (row) => row.id
    ),
    // Built-ins pages can opt into by name on a column's `sortFn`. All wrapped
    // for deterministic tie-breaking so row order is reproducible under ties.
    basic: withTieBreaker(sortFn_basic, (row) => row.id),
    alphanumeric: withTieBreaker(sortFn_alphanumeric, (row) => row.id),
    text: withTieBreaker(sortFn_text, (row) => row.id),
    datetime: withTieBreaker(sortFn_datetime, (row) => row.id),
  },
  rowPaginationFeature,
  paginatedRowModel: createPaginatedRowModel(),
  rowSelectionFeature,
  columnFilteringFeature,
  globalFilteringFeature,
  filteredRowModel: createFilteredRowModel(),
});

export type FleetTableFeatures = typeof fleetTableFeatures;

// Features-aware aliases so page code doesn't carry `typeof fleetTableFeatures`
// in every ColumnDef annotation.
export type FleetColumnDef<
  TData extends RowData,
  TValue = unknown
> = ColumnDef<FleetTableFeatures, TData, TValue>;

export type FleetRow<TData extends RowData> = Row<FleetTableFeatures, TData>;
