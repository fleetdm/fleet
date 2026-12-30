import { createColumnHelper } from "@tanstack/react-table";
import type { RowData } from "@tanstack/table-core";

import type { FleetTableFeatures } from "./features";

export { default, Table, baseClass } from "./Table";
export {
  HeaderCell,
  LinkCell,
  TextCell,
  TooltipTruncatedTextCell,
} from "./cells";
export { default as TableFilterDropdown } from "./controls/TableFilterDropdown";
export { default as withTieBreaker } from "./sortingFns";
export { fleetTableFeatures } from "./features";
export type { FleetColumnDef, FleetRow, FleetTableFeatures } from "./features";

// Features-aware column helper so page code doesn't carry `typeof fleetTableFeatures`
// in every column-config file. Pages do:
//   const helper = createFleetColumnHelper<IPolicy>();
//   const columns = helper.columns([helper.accessor("name", { header: "Name" })]);
export const createFleetColumnHelper = <TData extends RowData>() =>
  createColumnHelper<FleetTableFeatures, TData>();

// Re-export v9 bits pages may need for authoring columns.
export { createColumnHelper } from "@tanstack/react-table";
export type { ColumnDef, Row } from "@tanstack/table-core";

// Capability types for pages to type their state.
export type {
  BulkAction,
  PageState,
  RowSelectionState,
  SelectionProps,
  SearchProps,
  SortProps,
  SortState,
  PaginationProps,
  TableProps,
} from "./types";
