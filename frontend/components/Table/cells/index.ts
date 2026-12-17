export { default as HeaderCell } from "./HeaderCell";
export { default as LinkCell } from "./LinkCell";
// Re-export presentational cells that STAY per the cell audit. When
// TableContainer/DataTable is deleted, these files move here.
export { default as TextCell } from "components/TableContainer/DataTable/TextCell/TextCell";
export { default as TooltipTruncatedTextCell } from "components/TableContainer/DataTable/TooltipTruncatedTextCell";
