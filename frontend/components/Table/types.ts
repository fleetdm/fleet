import type { RowData } from "@tanstack/table-core";
import type { ReactNode } from "react";
import type { InjectedRouter } from "react-router";

import type { IconNames } from "components/icons";

import type { FleetColumnDef } from "./features";

// ─── Capability-bundle state shapes ────────────────────────────────────────
// Single-sort shape (Fleet is enableMultiSort=false).
export type SortState = { id: string; desc: boolean };
export type PageState = { pageIndex: number; pageSize: number };
export type RowSelectionState = Record<string, true>;

// Capability bundles follow React's controlled/uncontrolled idiom:
// - Controlled:    pass `value` + `onChange` (Table has no internal state for this capability)
// - Uncontrolled:  pass `defaultValue` only (Table holds internal state, reads default once on mount)
// Never both, never neither. Runtime warns in dev if both are set.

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
}

export interface TableProps<TData extends RowData> {
  // Data
  columns: FleetColumnDef<TData>[]; // checkbox column auto-prepended when selection is set
  data: TData[];
  getRowId: (row: TData, index: number) => string;

  // Capabilities (all optional; presence = enabled)
  sort?: SortProps;
  pagination?: PaginationProps;
  search?: SearchProps;
  selection?: SelectionProps<TData>;
  rowLinkTo?: (row: TData) => string; // primary Fleet pattern
  onRowClick?: (row: TData) => void; // escape hatch for non-nav row clicks
  router?: InjectedRouter; // required when rowLinkTo is set; Table calls router.push

  // Chrome (ReactNode slots, not render functions)
  headerControls?: ReactNode;
  stackHeaderControls?: boolean;
  emptyContent: ReactNode; // required; forces intentional per-page copy
  emptyOnSearchContent?: ReactNode;
  countContent?: ReactNode;
  helpContent?: ReactNode;

  // State
  isLoading?: boolean; // Table derives spinner-vs-subtle-indicator from this + data.length

  // A11y
  ariaLabel: string;
}
