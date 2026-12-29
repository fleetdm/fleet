import type { Row, RowData, SortFn, TableFeatures } from "@tanstack/table-core";

// Wraps any SortFn so tied values resolve deterministically by row id.
// Prevents row-order drift under descending sort when values are tied.
const withTieBreaker = <TFeatures extends TableFeatures, TData extends RowData>(
  primary: SortFn<TFeatures, TData>,
  getRowId: (row: Row<TFeatures, TData>) => string
): SortFn<TFeatures, TData> => {
  const wrapped = ((
    rowA: Row<TFeatures, TData>,
    rowB: Row<TFeatures, TData>,
    columnId: string
  ): number => {
    const result = primary(rowA, rowB, columnId);
    if (result !== 0) return result;
    const idA = getRowId(rowA);
    const idB = getRowId(rowB);
    if (idA < idB) return -1;
    if (idA > idB) return 1;
    return 0;
  }) as SortFn<TFeatures, TData>;
  return wrapped;
};

export default withTieBreaker;
