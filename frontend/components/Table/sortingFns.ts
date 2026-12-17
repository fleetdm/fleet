import type { Row, RowData, SortFn, TableFeatures } from "@tanstack/table-core";

// Wraps any SortFn so tied values resolve deterministically by row id. Used in
// features.ts to wrap Fleet's default sort fn; prevents v7-vs-v9 row-order
// drift under descending sort on tables with tied values. Design doc §8.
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
