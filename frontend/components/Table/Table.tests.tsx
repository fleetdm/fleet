import { act, fireEvent, screen } from "@testing-library/react";
import React from "react";

import { createFleetColumnHelper, Table } from "components/Table";
import { createMockRouter, renderWithSetup } from "test/test-utils";

interface IRow {
  id: number;
  name: string;
  count: number;
}

const ROWS: IRow[] = [
  { id: 1, name: "Beta", count: 5 },
  { id: 2, name: "Alpha", count: 5 },
  { id: 3, name: "Gamma", count: 10 },
];

const columnHelper = createFleetColumnHelper<IRow>();
const BASIC_COLUMNS = columnHelper.columns([
  columnHelper.accessor("name", {
    header: "Name",
    cell: ({ getValue }) => <span>{getValue()}</span>,
  }),
  columnHelper.accessor("count", {
    header: "Count",
    cell: ({ getValue }) => <span>{getValue()}</span>,
    sortFn: "basic",
    enableSorting: true,
  }),
]);

describe("Table", () => {
  it("renders columns and data", () => {
    renderWithSetup(
      <Table<IRow>
        columns={BASIC_COLUMNS}
        data={ROWS}
        getRowId={(r) => String(r.id)}
        ariaLabel="Test"
        emptyContent={<div>empty</div>}
      />
    );
    expect(screen.getByRole("table", { name: "Test" })).toBeInTheDocument();
    expect(screen.getByText("Alpha")).toBeInTheDocument();
    expect(screen.getByText("Beta")).toBeInTheDocument();
    expect(screen.getByText("Gamma")).toBeInTheDocument();
  });

  it("renders emptyContent when data is empty and not searching", () => {
    renderWithSetup(
      <Table<IRow>
        columns={BASIC_COLUMNS}
        data={[]}
        getRowId={(r) => String(r.id)}
        ariaLabel="Test"
        emptyContent={<div>No results exist.</div>}
      />
    );
    expect(screen.getByText("No results exist.")).toBeInTheDocument();
  });

  it("renders emptyOnSearchContent when data is empty and searching", () => {
    renderWithSetup(
      <Table<IRow>
        columns={BASIC_COLUMNS}
        data={[]}
        getRowId={(r) => String(r.id)}
        ariaLabel="Test"
        emptyContent={<div>No results exist.</div>}
        emptyOnSearchContent={<div>No matches.</div>}
        search={{ value: "xyz", onChange: jest.fn(), manual: true }}
      />
    );
    expect(screen.getByText("No matches.")).toBeInTheDocument();
    expect(screen.queryByText("No results exist.")).not.toBeInTheDocument();
  });

  describe("sort behavior (restores 6 v7 defaults)", () => {
    it("ascending-first on first click (sortDescFirst: false)", async () => {
      const onChange = jest.fn();
      const { user } = renderWithSetup(
        <Table<IRow>
          columns={BASIC_COLUMNS}
          data={ROWS}
          getRowId={(r) => String(r.id)}
          ariaLabel="Test"
          emptyContent={<div>empty</div>}
          sort={{ value: null, onChange, manual: true }}
        />
      );
      await user.click(screen.getByText("Count"));
      expect(onChange).toHaveBeenCalledWith({ id: "count", desc: false });
    });

    it("third click does NOT clear the sort (enableSortingRemoval: false)", async () => {
      let currentSort: { id: string; desc: boolean } | null = null;
      const onChange = jest.fn((next) => {
        currentSort = next;
      });
      const { user, rerender } = renderWithSetup(
        <Table<IRow>
          columns={BASIC_COLUMNS}
          data={ROWS}
          getRowId={(r) => String(r.id)}
          ariaLabel="Test"
          emptyContent={<div>empty</div>}
          sort={{ value: currentSort, onChange, manual: true }}
        />
      );
      // Click 1: asc
      await user.click(screen.getByText("Count"));
      rerender(
        <Table<IRow>
          columns={BASIC_COLUMNS}
          data={ROWS}
          getRowId={(r) => String(r.id)}
          ariaLabel="Test"
          emptyContent={<div>empty</div>}
          sort={{ value: currentSort, onChange, manual: true }}
        />
      );
      // Click 2: desc
      await user.click(screen.getByText("Count"));
      rerender(
        <Table<IRow>
          columns={BASIC_COLUMNS}
          data={ROWS}
          getRowId={(r) => String(r.id)}
          ariaLabel="Test"
          emptyContent={<div>empty</div>}
          sort={{ value: currentSort, onChange, manual: true }}
        />
      );
      // Click 3: should go BACK to asc, not null
      await user.click(screen.getByText("Count"));
      const last = onChange.mock.calls[onChange.mock.calls.length - 1][0];
      expect(last).not.toBeNull();
      expect(last.desc).toBe(false);
    });

    it("tied rows under descending sort resolve deterministically", () => {
      // Beta (id=1) and Alpha (id=2) both have count=5. Sort by count desc.
      // Our tie-breaker orders by row id ascending; v9 flips sortFn results
      // under descending, so the tied pair appears reversed from asc — but
      // the order is REPRODUCIBLE across renders, which is what fixes the
      // 21-table v7/v9 drift. Asserting the exact order to catch regressions.
      renderWithSetup(
        <Table<IRow>
          columns={BASIC_COLUMNS}
          data={ROWS}
          getRowId={(r) => String(r.id)}
          ariaLabel="Test"
          emptyContent={<div>empty</div>}
          sort={{ defaultValue: { id: "count", desc: true } }}
        />
      );
      const nameCells = screen.getAllByRole("cell").filter((c) => {
        const text = c.textContent ?? "";
        return text === "Alpha" || text === "Beta" || text === "Gamma";
      });
      // Gamma (count 10) first. Then Alpha (id=2) before Beta (id=1) because
      // under DESC v9 flips the tie-breaker's ascending-id ordering.
      expect(nameCells.map((c) => c.textContent)).toEqual([
        "Gamma",
        "Alpha",
        "Beta",
      ]);
    });
  });

  describe("row click (rowLinkTo)", () => {
    it("router.push fires when a row is clicked", async () => {
      const router = createMockRouter();
      const { user } = renderWithSetup(
        <Table<IRow>
          columns={BASIC_COLUMNS}
          data={ROWS}
          getRowId={(r) => String(r.id)}
          ariaLabel="Test"
          emptyContent={<div>empty</div>}
          rowLinkTo={(r) => `/items/${r.id}`}
          router={router}
        />
      );
      await user.click(screen.getByText("Alpha"));
      expect(router.push).toHaveBeenCalledWith("/items/2");
    });

    it("clicks on in-row <button> do NOT navigate", async () => {
      const router = createMockRouter();
      const onButton = jest.fn();
      const columns = columnHelper.columns([
        columnHelper.accessor("name", {
          header: "Name",
          cell: ({ getValue, row }) => (
            <div>
              <span>{getValue()}</span>
              <button type="button" onClick={onButton}>
                row-{row.original.id}
              </button>
            </div>
          ),
        }),
      ]);
      const { user } = renderWithSetup(
        <Table<IRow>
          columns={columns}
          data={ROWS}
          getRowId={(r) => String(r.id)}
          ariaLabel="Test"
          emptyContent={<div>empty</div>}
          rowLinkTo={(r) => `/items/${r.id}`}
          router={router}
        />
      );
      await user.click(screen.getByText("row-1"));
      expect(onButton).toHaveBeenCalled();
      expect(router.push).not.toHaveBeenCalled();
    });

    it("clicks on an SVG child of an in-row <button> do NOT navigate", async () => {
      // SVG elements are Element but not HTMLElement; the interactive-target
      // check must walk up to the parent <button> regardless.
      const router = createMockRouter();
      const onButton = jest.fn();
      const columns = columnHelper.columns([
        columnHelper.accessor("name", {
          header: "Name",
          cell: ({ getValue, row }) => (
            <div>
              <span>{getValue()}</span>
              <button
                type="button"
                aria-label={`act-${row.original.id}`}
                onClick={onButton}
              >
                <svg
                  data-testid={`svg-${row.original.id}`}
                  width="10"
                  height="10"
                >
                  <circle cx="5" cy="5" r="4" />
                </svg>
              </button>
            </div>
          ),
        }),
      ]);
      const { user } = renderWithSetup(
        <Table<IRow>
          columns={columns}
          data={ROWS}
          getRowId={(r) => String(r.id)}
          ariaLabel="Test"
          emptyContent={<div>empty</div>}
          rowLinkTo={(r) => `/items/${r.id}`}
          router={router}
        />
      );
      await user.click(screen.getByTestId("svg-1"));
      expect(onButton).toHaveBeenCalled();
      expect(router.push).not.toHaveBeenCalled();
    });

    it("clicks on in-row <textarea> and <select> do NOT navigate", async () => {
      const router = createMockRouter();
      const columns = columnHelper.columns([
        columnHelper.accessor("name", {
          header: "Name",
          cell: ({ getValue, row }) => (
            <div>
              <span>{getValue()}</span>
              <textarea
                data-testid={`ta-${row.original.id}`}
                defaultValue="x"
              />
              <select data-testid={`sel-${row.original.id}`} defaultValue="a">
                <option value="a">A</option>
              </select>
            </div>
          ),
        }),
      ]);
      const { user } = renderWithSetup(
        <Table<IRow>
          columns={columns}
          data={ROWS}
          getRowId={(r) => String(r.id)}
          ariaLabel="Test"
          emptyContent={<div>empty</div>}
          rowLinkTo={(r) => `/items/${r.id}`}
          router={router}
        />
      );
      await user.click(screen.getByTestId("ta-1"));
      expect(router.push).not.toHaveBeenCalled();
      await user.click(screen.getByTestId("sel-1"));
      expect(router.push).not.toHaveBeenCalled();
    });
  });

  describe("selection", () => {
    it("header checkbox selects all selectable rows respecting canSelectRow", async () => {
      const onChange = jest.fn();
      const { user } = renderWithSetup(
        <Table<IRow>
          columns={BASIC_COLUMNS}
          data={ROWS}
          getRowId={(r) => String(r.id)}
          ariaLabel="Test"
          emptyContent={<div>empty</div>}
          selection={{
            mode: "multi",
            value: {},
            onChange,
            canSelectRow: (r) => r.id !== 3, // Gamma excluded
          }}
        />
      );
      const selectAll = screen.getByRole("checkbox", { name: /select-all/i });
      await user.click(selectAll);
      // Should have selected id 1 and 2, NOT 3
      expect(onChange).toHaveBeenCalledWith({ "1": true, "2": true });
    });

    it("primary bulk action receives (rows, allPagesSelected=false) on default selection", async () => {
      const onClick = jest.fn();
      const { user } = renderWithSetup(
        <Table<IRow>
          columns={BASIC_COLUMNS}
          data={ROWS}
          getRowId={(r) => String(r.id)}
          ariaLabel="Test"
          emptyContent={<div>empty</div>}
          selection={{
            mode: "multi",
            value: { "1": true },
            onChange: jest.fn(),
            primaryAction: {
              label: "Delete",
              variant: "destructive",
              onClick,
            },
          }}
        />
      );
      await user.click(screen.getByRole("button", { name: "Delete" }));
      expect(onClick).toHaveBeenCalledTimes(1);
      const [rows, allPages] = onClick.mock.calls[0];
      expect(rows).toHaveLength(1);
      expect(rows[0]).toEqual({ id: 1, name: "Beta", count: 5 });
      expect(allPages).toBe(false);
    });

    it("selection WITHOUT bulk actions leaves search + header controls in place", () => {
      // Selection is valid on its own (e.g. parent uses rows for a side panel);
      // the bulk bar should not replace controls when no action can be shown.
      renderWithSetup(
        <Table<IRow>
          columns={BASIC_COLUMNS}
          data={ROWS}
          getRowId={(r) => String(r.id)}
          ariaLabel="Test"
          emptyContent={<div>empty</div>}
          search={{ value: "", onChange: jest.fn(), placeholder: "Search" }}
          headerControls={<div data-testid="hdr">Filter</div>}
          selection={{
            mode: "multi",
            value: { "1": true },
            onChange: jest.fn(),
          }}
        />
      );
      expect(screen.getByPlaceholderText("Search")).toBeInTheDocument();
      expect(screen.getByTestId("hdr")).toBeInTheDocument();
    });

    it("prunes selected IDs that disappear from data on refetch", async () => {
      // Regression: a same-page refetch that drops a selected row (polling,
      // external deletion, cache invalidation) used to leave `rowSelection`
      // out of sync with `getSelectedRowModel()`. The bulk bar showed the
      // old count, the action fired with fewer (or zero) rows.
      const onSelectionChange = jest.fn();
      const Wrapper = () => {
        const [data, setData] = React.useState<IRow[]>([
          { id: 1, name: "Beta", count: 5 },
          { id: 2, name: "Alpha", count: 5 },
        ]);
        const [sel, setSel] = React.useState<Record<string, true>>({
          "1": true,
          "2": true,
        });
        return (
          <>
            <button
              type="button"
              onClick={() => setData([{ id: 2, name: "Alpha", count: 5 }])}
            >
              drop-row-1
            </button>
            <Table<IRow>
              columns={BASIC_COLUMNS}
              data={data}
              getRowId={(r) => String(r.id)}
              ariaLabel="Test"
              emptyContent={<div>empty</div>}
              selection={{
                mode: "multi",
                value: sel,
                onChange: (next) => {
                  setSel(next);
                  onSelectionChange(next);
                },
              }}
            />
          </>
        );
      };
      const { user } = renderWithSetup(<Wrapper />);
      await user.click(screen.getByText("drop-row-1"));
      expect(onSelectionChange).toHaveBeenLastCalledWith({ "2": true });
    });

    it("search change wins over pruning when search and data update together", async () => {
      // Regression: an external manual-search restoration that arrives with
      // a new result set would see both effects fire in the same render.
      // The search effect clears selection ({}), but the old reconcile
      // effect read stale `effectiveSelection` and called back with the
      // pruned map, restoring rows the search had just dropped. The
      // reconcile must defer to search/page resets.
      const onSelectionChange = jest.fn();
      const Wrapper = () => {
        const [data, setData] = React.useState<IRow[]>([
          { id: 1, name: "Beta", count: 5 },
          { id: 2, name: "Alpha", count: 5 },
        ]);
        const [search, setSearch] = React.useState("");
        const [sel, setSel] = React.useState<Record<string, true>>({
          "1": true,
          "2": true,
        });
        return (
          <>
            <button
              type="button"
              onClick={() => {
                setSearch("alpha");
                setData([{ id: 2, name: "Alpha", count: 5 }]);
              }}
            >
              new-search
            </button>
            <Table<IRow>
              columns={BASIC_COLUMNS}
              data={data}
              getRowId={(r) => String(r.id)}
              ariaLabel="Test"
              emptyContent={<div>empty</div>}
              search={{ value: search, onChange: setSearch, manual: true }}
              selection={{
                mode: "multi",
                value: sel,
                onChange: (next) => {
                  setSel(next);
                  onSelectionChange(next);
                },
              }}
            />
          </>
        );
      };
      const { user } = renderWithSetup(<Wrapper />);
      await user.click(screen.getByText("new-search"));
      expect(onSelectionChange).toHaveBeenLastCalledWith({});
    });

    it("clears selection when selection.resetKey changes (e.g. URL-driven filter change)", async () => {
      // Regression: filter changes via browser Back/Forward don't fire the
      // consumer's handler. Reconcile only prunes vanished IDs, so rows that
      // still match the new filter keep their stale checkboxes. The resetKey
      // prop lets the consumer signal "treat the selection as invalidated"
      // on URL-driven changes.
      const onSelectionChange = jest.fn();
      const Wrapper = () => {
        const [key, setKey] = React.useState("darwin-");
        const [sel, setSel] = React.useState<Record<string, true>>({
          "1": true,
          "2": true,
        });
        return (
          <>
            <button type="button" onClick={() => setKey("windows-")}>
              change-key
            </button>
            <Table<IRow>
              columns={BASIC_COLUMNS}
              data={ROWS}
              getRowId={(r) => String(r.id)}
              ariaLabel="Test"
              emptyContent={<div>empty</div>}
              selection={{
                mode: "multi",
                value: sel,
                onChange: (next) => {
                  setSel(next);
                  onSelectionChange(next);
                },
                resetKey: key,
              }}
            />
          </>
        );
      };
      const { user } = renderWithSetup(<Wrapper />);
      await user.click(screen.getByText("change-key"));
      expect(onSelectionChange).toHaveBeenLastCalledWith({});
    });

    it("does NOT clear selection on mount or stable-key re-render (StrictMode safe)", async () => {
      // Regression: a boolean first-mount ref gets flipped to false after the
      // first effect run; React 18 StrictMode's setup-cleanup-setup replay
      // then sees the flag as false and proceeds to clear a valid initial
      // selection. Prev-key ref pattern survives replay (prev === current on
      // replay, early return). Wrapping in StrictMode here is load-bearing:
      // without it the test passes even with the original buggy flag because
      // the effect's deps never change on re-renders.
      const onSelectionChange = jest.fn();
      const Inner = () => {
        const [, forceRender] = React.useState(0);
        return (
          <>
            <button type="button" onClick={() => forceRender((n) => n + 1)}>
              re-render
            </button>
            <Table<IRow>
              columns={BASIC_COLUMNS}
              data={ROWS}
              getRowId={(r) => String(r.id)}
              ariaLabel="Test"
              emptyContent={<div>empty</div>}
              selection={{
                mode: "multi",
                value: { "1": true },
                onChange: onSelectionChange,
                resetKey: "stable-key",
              }}
            />
          </>
        );
      };
      const { user } = renderWithSetup(
        <React.StrictMode>
          <Inner />
        </React.StrictMode>
      );
      await user.click(screen.getByText("re-render"));
      await user.click(screen.getByText("re-render"));
      expect(onSelectionChange).not.toHaveBeenCalled();
    });
  });

  describe("search", () => {
    it("search change does NOT reset page when either bundle is controlled (consumer owns the coordination, e.g. useUrlSyncedTableState)", () => {
      // Guards against Table resetting page when a URL that arrives
      // carrying BOTH a new search and a non-zero page would otherwise be
      // clobbered by an eager internal reset. pageSize=1 so pageIndex=2 is a
      // legitimately valid page of the 3-row set (invalid-page recovery
      // wouldn't snap it to 0 on its own).
      const onPageChange = jest.fn();
      const { rerender } = renderWithSetup(
        <Table<IRow>
          columns={BASIC_COLUMNS}
          data={ROWS}
          getRowId={(r) => String(r.id)}
          ariaLabel="Test"
          emptyContent={<div>empty</div>}
          pagination={{
            value: { pageIndex: 2, pageSize: 1 },
            onChange: onPageChange,
          }}
          search={{ value: "", onChange: jest.fn() }}
        />
      );
      rerender(
        <Table<IRow>
          columns={BASIC_COLUMNS}
          data={ROWS}
          getRowId={(r) => String(r.id)}
          ariaLabel="Test"
          emptyContent={<div>empty</div>}
          pagination={{
            value: { pageIndex: 2, pageSize: 1 },
            onChange: onPageChange,
          }}
          search={{ value: "foo", onChange: jest.fn() }}
        />
      );
      expect(onPageChange).not.toHaveBeenCalled();
    });

    it("client-side search shows emptyOnSearchContent when the filter matches nothing", () => {
      renderWithSetup(
        <Table<IRow>
          columns={BASIC_COLUMNS}
          data={ROWS}
          getRowId={(r) => String(r.id)}
          ariaLabel="Test"
          emptyContent={<div>No results exist.</div>}
          emptyOnSearchContent={<div>No matches.</div>}
          search={{ value: "nope-no-match", onChange: jest.fn() }}
        />
      );
      expect(screen.getByText("No matches.")).toBeInTheDocument();
      expect(screen.queryByText("No results exist.")).not.toBeInTheDocument();
    });

    it("preserves keyboard focus when the consumer echoes back a local search edit", () => {
      // Regression: an earlier fix keyed SearchField on `search.value`, which
      // remounted the input on EVERY value change — including the consumer's
      // echo of the user's own typing. Debounce fires → onChange → URL
      // updates → search.value prop changes → remount → focus lost. The
      // correct behavior is to remount only on EXTERNAL changes (URL nav,
      // other state restoration), not on echoes of local commits.
      jest.useFakeTimers();
      try {
        const ControlledWrapper = () => {
          const [v, setV] = React.useState("");
          return (
            <>
              <div data-testid="controlled-v">{v}</div>
              <Table<IRow>
                columns={BASIC_COLUMNS}
                data={ROWS}
                getRowId={(r) => String(r.id)}
                ariaLabel="Test"
                emptyContent={<div>empty</div>}
                search={{ value: v, onChange: setV, manual: true }}
              />
            </>
          );
        };
        renderWithSetup(<ControlledWrapper />);
        const input = screen.getByPlaceholderText("Search") as HTMLInputElement;
        input.focus();
        expect(document.activeElement).toBe(input);
        // Fire a change event on the input (bypassing userEvent's typing
        // because SearchField's internal debounce needs a real DOM event +
        // fake-timer advance). After the debounce flush, the consumer's
        // onChange runs, setV updates search.value, and Table re-renders
        // with the new value. The same input node must still be mounted
        // and focused.
        fireEvent.change(input, { target: { value: "h" } });
        act(() => {
          jest.advanceTimersByTime(1000);
        });
        // Prove the controlled echo roundtrip actually ran: if debounce
        // forwarding broke, the wrapper's `v` would stay empty and the
        // identity + focus assertions below could pass trivially from
        // SearchField's internal uncontrolled state.
        expect(screen.getByTestId("controlled-v")).toHaveTextContent("h");
        const inputAfter = screen.getByPlaceholderText(
          "Search"
        ) as HTMLInputElement;
        expect(inputAfter).toBe(input);
        expect(document.activeElement).toBe(input);
      } finally {
        jest.useRealTimers();
      }
    });
  });

  describe("pagination", () => {
    it("recovers when a controlled manual pageIndex goes out of range", () => {
      const onPageChange = jest.fn();
      const { rerender } = renderWithSetup(
        <Table<IRow>
          columns={BASIC_COLUMNS}
          data={ROWS}
          getRowId={(r) => String(r.id)}
          ariaLabel="Test"
          emptyContent={<div>empty</div>}
          pagination={{
            value: { pageIndex: 0, pageSize: 20 },
            onChange: onPageChange,
            manual: true,
            totalCount: 10,
          }}
        />
      );
      // Caller restores an out-of-range page (e.g. stale ?page=99 bookmark;
      // 10 total results at pageSize 20 → max pageIndex is 0).
      rerender(
        <Table<IRow>
          columns={BASIC_COLUMNS}
          data={ROWS}
          getRowId={(r) => String(r.id)}
          ariaLabel="Test"
          emptyContent={<div>empty</div>}
          pagination={{
            value: { pageIndex: 99, pageSize: 20 },
            onChange: onPageChange,
            manual: true,
            totalCount: 10,
          }}
        />
      );
      expect(onPageChange).toHaveBeenCalledWith({
        pageIndex: 0,
        pageSize: 20,
      });
    });

    it("recovery defers when manual search changes in the same cycle", async () => {
      // Regression: if the consumer restores search + page together but
      // totalCount still reflects the previous search, recovery used to snap
      // the restored page using the stale count. Wait for the refetch-fresh
      // totalCount (or isLoading) before clamping.
      const onPageChange = jest.fn();
      const Wrapper = () => {
        const [search, setSearch] = React.useState("");
        const [page, setPage] = React.useState(0);
        return (
          <>
            <button
              type="button"
              onClick={() => {
                setSearch("x");
                setPage(3);
              }}
            >
              restore
            </button>
            <Table<IRow>
              columns={BASIC_COLUMNS}
              data={ROWS}
              getRowId={(r) => String(r.id)}
              ariaLabel="Test"
              emptyContent={<div>empty</div>}
              search={{ value: search, onChange: setSearch, manual: true }}
              pagination={{
                value: { pageIndex: page, pageSize: 20 },
                onChange: (next) => {
                  setPage(next.pageIndex);
                  onPageChange(next);
                },
                manual: true,
                totalCount: 10,
              }}
            />
          </>
        );
      };
      const { user } = renderWithSetup(<Wrapper />);
      await user.click(screen.getByText("restore"));
      expect(onPageChange).not.toHaveBeenCalledWith({
        pageIndex: 0,
        pageSize: 20,
      });
    });
  });
});
