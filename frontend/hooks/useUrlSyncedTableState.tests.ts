import { renderHook } from "@testing-library/react";

import useUrlSyncedTableState from "./useUrlSyncedTableState";

const makeRouter = () => ({
  push: jest.fn(),
  replace: jest.fn(),
  go: jest.fn(),
  goBack: jest.fn(),
  goForward: jest.fn(),
  setRouteLeaveHook: jest.fn(),
  isActive: jest.fn(),
  createPath: jest.fn(),
  createHref: jest.fn(),
});

const render = (query: Record<string, string | undefined>) =>
  renderHook(() =>
    useUrlSyncedTableState({
      router: makeRouter() as never,
      location: { query },
      pathPrefix: "/x",
      defaults: { sort: { id: "name", desc: false } },
    })
  );

describe("useUrlSyncedTableState", () => {
  describe("parseSort — key and direction resolve independently", () => {
    it("neither param present: inherits full default", () => {
      const { result } = render({});
      expect(result.current[0].sort).toEqual({ id: "name", desc: false });
    });

    it("key only: id from URL, direction from default (asc)", () => {
      const { result } = render({ order_key: "count" });
      expect(result.current[0].sort).toEqual({ id: "count", desc: false });
    });

    it("direction only: id from default, direction from URL (the pilot regression)", () => {
      // User clicks the default-sorted column header a second time:
      // order_key is omitted (matches default id), but order_direction=desc
      // must round-trip to desc instead of silently resetting to asc.
      const { result } = render({ order_direction: "desc" });
      expect(result.current[0].sort).toEqual({ id: "name", desc: true });
    });

    it("both params present: both parsed from URL", () => {
      const { result } = render({
        order_key: "count",
        order_direction: "desc",
      });
      expect(result.current[0].sort).toEqual({ id: "count", desc: true });
    });
  });
});
