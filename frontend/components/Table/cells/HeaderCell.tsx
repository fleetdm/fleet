// HeaderCell's internals are fine as-is; the migration moved the v7 column-state
// read (`column.isSortedDesc`) out to the call site. v9 pages pass:
//   header: ({ column }) => <HeaderCell value="Name" isSortedDesc={column.getIsSorted() === "desc"} />
// When TableContainer is deleted, the module file moves here; for now, re-export.
export { default } from "components/TableContainer/DataTable/HeaderCell/HeaderCell";
