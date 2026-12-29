import { useCallback, useMemo, useRef } from "react";
import { InjectedRouter } from "react-router";

import type { PageState, SortState } from "components/Table/types";
import { getNextLocationPath } from "utilities/helpers";

interface TableUrlState<TExtras extends Record<string, string | undefined>> {
  search: string;
  sort: SortState | null;
  page: number;
  extras: TExtras;
}

// Minimal structural location type — only what the hook reads. Lets callers
// pass the narrower location shapes used in page-prop interfaces across Fleet.
interface LocationLike {
  query: Record<string, string | string[] | undefined>;
}

interface Options<TExtras extends Record<string, string | undefined>> {
  router: InjectedRouter;
  location: LocationLike;
  pathPrefix: string;
  defaults: { sort?: SortState | null };
  extraKeys?: readonly (keyof TExtras & string)[];
  historyMode?: "replace" | "push";
}

const parsePage = (raw: unknown): number => {
  const n = parseInt(typeof raw === "string" ? raw : "", 10);
  return Number.isNaN(n) || n < 0 ? 0 : n;
};

// Resolve key and direction independently so a URL with only one of them still
// round-trips. The write side omits either value when it matches the default,
// so selecting the default key in the non-default direction (or vice versa)
// leaves the other half unset and must inherit from the default.
const parseSort = (
  key: unknown,
  dir: unknown,
  fallback: SortState | null
): SortState | null => {
  const hasKey = typeof key === "string" && !!key;
  const hasDir = dir === "asc" || dir === "desc";
  if (!hasKey && !hasDir) return fallback;
  const id = hasKey ? (key as string) : fallback?.id;
  if (!id) return fallback;
  const desc = hasDir ? dir === "desc" : fallback?.desc ?? false;
  return { id, desc };
};

const EMPTY_EXTRA_KEYS: readonly string[] = [];

export const useUrlSyncedTableState = <
  TExtras extends Record<string, string | undefined> = Record<string, never>
>({
  router,
  location,
  pathPrefix,
  defaults,
  extraKeys = EMPTY_EXTRA_KEYS as readonly (keyof TExtras & string)[],
  historyMode = "replace",
}: Options<TExtras>): readonly [
  TableUrlState<TExtras>,
  (patch: Partial<TableUrlState<TExtras>>) => void
] => {
  const query = location.query;

  const state = useMemo<TableUrlState<TExtras>>(() => {
    const extras = {} as TExtras;
    extraKeys.forEach((k) => {
      const v = query[k];
      if (typeof v === "string" && v) extras[k] = v as TExtras[typeof k];
    });
    return {
      search: typeof query.query === "string" ? query.query : "",
      sort: parseSort(
        query.order_key,
        query.order_direction,
        defaults.sort ?? null
      ),
      page: parsePage(query.page),
      extras,
    };
    // defaults.sort decomposed to primitives so a consumer that inlines
    // `{ sort: { id: "name", desc: false } }` per render doesn't churn.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [query, defaults.sort?.id, defaults.sort?.desc, extraKeys]);

  // Refs let `update` stay stable across query/state changes so consumers can
  // drop it into effect deps or pass as a callback without identity churn.
  const stateRef = useRef(state);
  stateRef.current = state;
  const queryRef = useRef(query);
  queryRef.current = query;
  const defaultSortIdRef = useRef(defaults.sort?.id);
  defaultSortIdRef.current = defaults.sort?.id;
  const defaultSortDescRef = useRef(defaults.sort?.desc);
  defaultSortDescRef.current = defaults.sort?.desc;

  const update = useCallback(
    (patch: Partial<TableUrlState<TExtras>>) => {
      const curState = stateRef.current;
      // Merge `patch.extras` into `curState.extras` so a partial update
      // (e.g. only `platform`) doesn't drop the user's other extras from
      // the URL. Also makes the extrasChanged diff compare final vs prior
      // state rather than partial-vs-full, avoiding spurious page resets.
      const nextExtras = ("extras" in patch
        ? { ...curState.extras, ...patch.extras }
        : curState.extras) as TExtras;
      const next = { ...curState, ...patch, extras: nextExtras };
      const searchChanged =
        "search" in patch && patch.search !== curState.search;
      const extrasChanged =
        "extras" in patch &&
        extraKeys.some((k) => nextExtras[k] !== curState.extras[k]);
      const sortChanged =
        "sort" in patch &&
        (patch.sort?.id !== curState.sort?.id ||
          patch.sort?.desc !== curState.sort?.desc);
      // Reset to page 0 whenever the visible set changes under the user.
      if (searchChanged || extrasChanged || sortChanged) next.page = 0;

      // `location.query` values can be arrays; we only write string|undefined
      // below, so narrow at the spread.
      const nextQuery: Record<string, string | undefined> = {
        ...(queryRef.current as Record<string, string | undefined>),
      };
      nextQuery.query = next.search || undefined;
      nextQuery.page = next.page ? String(next.page) : undefined;
      nextQuery.order_key =
        next.sort && next.sort.id !== defaultSortIdRef.current
          ? next.sort.id
          : undefined;
      const getOrderDirection = (): string | undefined => {
        if (!next.sort) return undefined;
        if (next.sort.desc === (defaultSortDescRef.current ?? false)) {
          return undefined;
        }
        return next.sort.desc ? "desc" : "asc";
      };
      nextQuery.order_direction = getOrderDirection();
      extraKeys.forEach((k) => {
        nextQuery[k] = next.extras[k] || undefined;
      });

      router[historyMode](
        getNextLocationPath({ pathPrefix, queryParams: nextQuery })
      );
    },
    [extraKeys, pathPrefix, router, historyMode]
  );

  return [state, update] as const;
};

export default useUrlSyncedTableState;
