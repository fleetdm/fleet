import type { RowData } from "@tanstack/table-core";
import type { ReactNode } from "react";
import type { InjectedRouter } from "react-router";

import type { IconNames } from "components/icons";

import type { FleetColumnDef } from "./features";

// Single-sort shape; Fleet has enableMultiSort=false.
export type SortState = { id: string; desc: boolean };
export type PageState = { pageIndex: number; pageSize: number };
export type RowSelectionState = Record<string, true>;

// Each capability bundle below is controlled (`value` + `onChange`) or
// uncontrolled (`defaultValue` only), never both. Runtime warns in dev.

export interface SortProps {
  defaultValue?: SortState | null;
  value?: SortState | null;
  onChange?: (next: SortState | null) => void;
  manual?: boolean;
}

export interface PaginationProps {
  defaultValue?: PageState;
  value?: PageState;
  onChange?: (next: PageState) => void;
  manual?: boolean;
  totalCount?: number; // required when manual=true (server mode needs onChange)
}

export interface SearchProps {
  defaultValue?: string;
  value?: string;
  onChange?: (next: string) => void;
  manual?: boolean;
  placeholder?: string;
  searchableColumnIds?: string[];
}

export interface BulkAction<TData> {
  label: string;
  icon?: IconNames;
  variant?: "primary" | "destructive";
  onClick: (selectedRows: TData[], allPagesSelected: boolean) => void;
}

export interface SelectionProps<TData> {
  mode: "single" | "multi";
  value?: RowSelectionState;
  onChange?: (next: RowSelectionState) => void;
  canSelectRow?: (row: TData) => boolean;
  allPages?: {
    isSelected: boolean;
    onToggle: (next: boolean) => void;
    showToggle?: boolean;
  };
  primaryAction?: BulkAction<TData>;
  secondaryActions?: BulkAction<TData>[];
  /** String key derived from the consumer's filter state (e.g.
   *  `` `${platform}-${automationFilter ?? ""}` ``). When the key changes,
   *  Table clears selection. Catches URL-driven filter changes (browser
   *  Back/Forward) that don't fire the consumer's filter handlers. Omit
   *  when the table has no URL-synced filters. */
  resetKey?: string;
}

export interface TableProps<TData extends RowData> {
  columns: FleetColumnDef<TData>[];
  data: TData[];
  getRowId: (row: TData, index: number) => string;

  sort?: SortProps;
  pagination?: PaginationProps;
  search?: SearchProps;
  selection?: SelectionProps<TData>;
  rowLinkTo?: (row: TData) => string;
  onRowClick?: (row: TData) => void;
  router?: InjectedRouter;

  headerControls?: ReactNode;
  stackHeaderControls?: boolean;
  /** Primary page CTA (e.g. "Add fleet"). Renders in the header row to the
   *  left of search, matching the legacy TableContainer `actionButton` slot. */
  actionButton?: ReactNode;
  emptyContent: ReactNode;
  emptyOnSearchContent?: ReactNode;
  countContent?: ReactNode;
  helpContent?: ReactNode;

  // Loading with data → subtle refetch indicator; loading with no data → spinner.
  isLoading?: boolean;

  ariaLabel: string;
}
