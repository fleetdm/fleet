/* eslint-disable @typescript-eslint/no-empty-function, class-methods-use-this */

import { fireEvent, screen, waitFor } from "@testing-library/react";
import React from "react";

import { IFormattedDataPoint } from "interfaces/charts";
import { renderWithSetup } from "test/test-utils";

import CheckerboardViz, { PLOT_HEIGHT } from "./CheckerboardViz";

// Generate data points for a given number of days with 12 two-hour slots each
const generateData = (
  numDays: number,
  percentage = 50
): IFormattedDataPoint[] => {
  const points: IFormattedDataPoint[] = [];
  for (let d = 0; d < numDays; d += 1) {
    const dateStr = `2026-03-${String(d + 1).padStart(2, "0")}`;
    for (let h = 0; h < 24; h += 2) {
      const ts = `${dateStr}T${String(h).padStart(2, "0")}:00:00`;
      points.push({
        timestamp: ts,
        label: `Mar ${d + 1}, ${h}:00`,
        value: percentage,
        percentage,
      });
    }
  }
  return points;
};

// Mock ResizeObserver and getBoundingClientRect so the component
// gets a non-zero container width in jsdom. Individual tests can set
// mockWrapperWidth to drive responsive-sizing assertions.
let mockWrapperWidth = 600;

class MockResizeObserver {
  callback: ResizeObserverCallback;

  constructor(callback: ResizeObserverCallback) {
    this.callback = callback;
  }

  observe(target: Element) {
    this.callback(
      [
        {
          target,
          contentRect: {
            width: mockWrapperWidth,
            height: 400,
          } as DOMRectReadOnly,
          borderBoxSize: [],
          contentBoxSize: [],
          devicePixelContentBoxSize: [],
        },
      ],
      this
    );
  }

  unobserve() {}

  disconnect() {}
}

describe("CheckerboardViz", () => {
  const origGetBCR = Element.prototype.getBoundingClientRect;
  const origResizeObserver = global.ResizeObserver;

  beforeAll(() => {
    global.ResizeObserver = (MockResizeObserver as unknown) as typeof ResizeObserver;
    // Mock getBoundingClientRect so the initial measurement returns non-zero
    Element.prototype.getBoundingClientRect = function mockBCR() {
      return {
        width: mockWrapperWidth,
        height: 400,
        top: 0,
        left: 0,
        bottom: 400,
        right: mockWrapperWidth,
        x: 0,
        y: 0,
        toJSON: () => {},
      };
    };
  });

  afterAll(() => {
    Element.prototype.getBoundingClientRect = origGetBCR;
    global.ResizeObserver = origResizeObserver;
  });

  it("renders the correct number of cells for 3 days of data", async () => {
    const data = generateData(3);
    // selectedDays={14} → hoursPerSlot=2 → 12 hour rows per day.
    const { container } = renderWithSetup(
      <CheckerboardViz data={data} selectedDays={14} />
    );

    // 3 days × 12 hour rows = 36 cells
    await waitFor(() => {
      const rects = container.querySelectorAll("rect");
      expect(rects).toHaveLength(36);
    });
  });

  it("applies level-0 class for 0% data points", async () => {
    const data = generateData(1, 0);
    const { container } = renderWithSetup(
      <CheckerboardViz data={data} selectedDays={30} />
    );

    await waitFor(() => {
      const rects = container.querySelectorAll("rect");
      expect(rects.length).toBeGreaterThan(0);
    });

    const rects = container.querySelectorAll("rect");
    rects.forEach((rect) => {
      expect(rect.getAttribute("class")).toContain("--level-0");
    });
  });

  it("applies correct color level classes based on percentage", async () => {
    const points: IFormattedDataPoint[] = [
      {
        timestamp: "2026-03-01T00:00:00",
        label: "Mar 1, 12am",
        value: 10,
        percentage: 10,
      },
      {
        timestamp: "2026-03-01T02:00:00",
        label: "Mar 1, 2am",
        value: 30,
        percentage: 30,
      },
      {
        timestamp: "2026-03-01T04:00:00",
        label: "Mar 1, 4am",
        value: 50,
        percentage: 50,
      },
      {
        timestamp: "2026-03-01T06:00:00",
        label: "Mar 1, 6am",
        value: 70,
        percentage: 70,
      },
      {
        timestamp: "2026-03-01T08:00:00",
        label: "Mar 1, 8am",
        value: 90,
        percentage: 90,
      },
    ];

    // selectedDays={1} renders each point as its own cell without
    // slot-bucketing, so every percentage maps to a distinct color level.
    const { container } = renderWithSetup(
      <CheckerboardViz data={points} selectedDays={1} />
    );

    await waitFor(() => {
      expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
    });

    const rects = container.querySelectorAll("rect");
    const classNames = Array.from(rects).map(
      (r) => r.getAttribute("class") || ""
    );
    for (let level = 1; level <= 5; level += 1) {
      expect(classNames.some((c) => c.includes(`--level-${level}`))).toBe(true);
    }
  });

  it("stretches the color ramp across the dataset's min/max when relativeScale is true", async () => {
    // Relative scaling is based on absolute min/max, not percentage.
    // This test data validates that by setting the percentage to 1 for all non-zero points,
    // and verifying that we still get a color spread.
    const points: IFormattedDataPoint[] = [
      {
        timestamp: "2026-03-01T00:00:00",
        label: "Mar 1, 12am",
        value: 0,
        percentage: 0,
      },
      {
        timestamp: "2026-03-01T02:00:00",
        label: "Mar 1, 2am",
        value: 4,
        percentage: 1,
      },
      {
        timestamp: "2026-03-01T04:00:00",
        label: "Mar 1, 4am",
        value: 8,
        percentage: 1,
      },
      {
        timestamp: "2026-03-01T06:00:00",
        label: "Mar 1, 6am",
        value: 12,
        percentage: 1,
      },
      {
        timestamp: "2026-03-01T08:00:00",
        label: "Mar 1, 8am",
        value: 16,
        percentage: 1,
      },
      {
        timestamp: "2026-03-01T10:00:00",
        label: "Mar 1, 10am",
        value: 20,
        percentage: 1,
      },
    ];

    // Sanity check: with the default fixed ramp, every non-zero point lands
    // in level-1.
    const { container: defaultContainer } = renderWithSetup(
      <CheckerboardViz data={points} selectedDays={1} />
    );
    await waitFor(() => {
      expect(defaultContainer.querySelectorAll("rect").length).toBeGreaterThan(
        0
      );
    });
    const defaultClasses = Array.from(
      defaultContainer.querySelectorAll("rect")
    ).map((r) => r.getAttribute("class") || "");
    for (let level = 2; level <= 5; level += 1) {
      expect(defaultClasses.some((c) => c.includes(`--level-${level}`))).toBe(
        false
      );
    }

    const { container } = renderWithSetup(
      <CheckerboardViz data={points} selectedDays={1} relativeScale />
    );

    await waitFor(() => {
      expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
    });

    const classNames = Array.from(container.querySelectorAll("rect")).map(
      (r) => r.getAttribute("class") || ""
    );
    // 0% stays reserved for level-0 even when the ramp is stretched.
    expect(classNames.some((c) => c.includes("--level-0"))).toBe(true);
    // The remaining values should span all five non-zero levels.
    for (let level = 1; level <= 5; level += 1) {
      expect(classNames.some((c) => c.includes(`--level-${level}`))).toBe(true);
    }
  });

  it("ignores 0% data points when computing the relative scale's min", async () => {
    // 0% represents a "no data" cell that should always render at level-0
    // and must not pull the ramp's lower bound down. With the non-zero
    // values clustered at 80–100, including 0 in the min would stretch
    // the range to [0, 100] and collapse 80–100 into the top two levels.
    // Excluding 0 narrows the range to [80, 100] so the values span all
    // five non-zero levels.
    const points: IFormattedDataPoint[] = [
      {
        timestamp: "2026-03-01T00:00:00",
        label: "Mar 1, 12am",
        value: 0,
        percentage: 0,
      },
      {
        timestamp: "2026-03-01T02:00:00",
        label: "Mar 1, 2am",
        value: 80,
        percentage: 80,
      },
      {
        timestamp: "2026-03-01T04:00:00",
        label: "Mar 1, 4am",
        value: 85,
        percentage: 85,
      },
      {
        timestamp: "2026-03-01T06:00:00",
        label: "Mar 1, 6am",
        value: 90,
        percentage: 90,
      },
      {
        timestamp: "2026-03-01T08:00:00",
        label: "Mar 1, 8am",
        value: 95,
        percentage: 95,
      },
      {
        timestamp: "2026-03-01T10:00:00",
        label: "Mar 1, 10am",
        value: 100,
        percentage: 100,
      },
    ];

    const { container } = renderWithSetup(
      <CheckerboardViz data={points} selectedDays={1} relativeScale />
    );

    await waitFor(() => {
      expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
    });

    const classNames = Array.from(container.querySelectorAll("rect")).map(
      (r) => r.getAttribute("class") || ""
    );
    // 0% still renders at level-0.
    expect(classNames.some((c) => c.includes("--level-0"))).toBe(true);
    // The 80–100 cluster spans all five non-zero levels because 0% is
    // excluded from the min.
    for (let level = 1; level <= 5; level += 1) {
      expect(classNames.some((c) => c.includes(`--level-${level}`))).toBe(true);
    }
  });

  it("renders all non-zero cells at the brightest level when relativeScale has a single distinct value", async () => {
    // With only one distinct non-zero value there's no range to grade
    // against (min === max). Rather than collapsing everything to the
    // dimmest level, every non-zero cell should render at level-5.
    const points: IFormattedDataPoint[] = [
      {
        timestamp: "2026-03-01T00:00:00",
        label: "Mar 1, 12am",
        value: 0,
        percentage: 0,
      },
      {
        timestamp: "2026-03-01T02:00:00",
        label: "Mar 1, 2am",
        value: 7,
        percentage: 1,
      },
      {
        timestamp: "2026-03-01T04:00:00",
        label: "Mar 1, 4am",
        value: 7,
        percentage: 1,
      },
      {
        timestamp: "2026-03-01T06:00:00",
        label: "Mar 1, 6am",
        value: 7,
        percentage: 1,
      },
    ];

    const { container } = renderWithSetup(
      <CheckerboardViz data={points} selectedDays={1} relativeScale />
    );

    await waitFor(() => {
      expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
    });

    const classNames = Array.from(container.querySelectorAll("rect")).map(
      (r) => r.getAttribute("class") || ""
    );
    // 0% still renders at level-0.
    expect(classNames.some((c) => c.includes("--level-0"))).toBe(true);
    // Every non-zero cell renders at the brightest level (5)...
    classNames
      .filter((c) => !c.includes("--level-0"))
      .forEach((c) => {
        expect(c).toContain("--level-5");
      });
    // ...and none fall through to the dimmest non-zero level (1).
    expect(classNames.some((c) => c.includes("--level-1"))).toBe(false);
  });

  it("trims leading days when given more days than selectedDays", async () => {
    // Caller requests `selectedDays + 1` days of data so the trailing
    // `selectedDays` calendar days are full even for users west of UTC.
    // The grid should still render exactly `selectedDays` columns.
    const data = generateData(31);
    const { container } = renderWithSetup(
      <CheckerboardViz data={data} selectedDays={30} />
    );

    await waitFor(() => {
      expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
    });

    // 30-day view → hoursPerSlot=3 → 8 hour rows per day.
    // 30 days × 8 rows = 240 cells (not 31 × 8 = 248).
    const rects = container.querySelectorAll("rect");
    expect(rects).toHaveLength(240);

    // The first day in the input (Mar 1) should have been trimmed; the
    // earliest visible day should be Mar 2.
    expect(screen.getByText("Mar 2")).toBeInTheDocument();
    expect(screen.queryByText("Mar 1")).not.toBeInTheDocument();
  });

  it("renders the legend with all color levels", () => {
    const data = generateData(1);
    renderWithSetup(<CheckerboardViz data={data} selectedDays={30} />);

    expect(screen.getByText("No data")).toBeInTheDocument();
    expect(screen.getByText("Less")).toBeInTheDocument();
    expect(screen.getByText("More")).toBeInTheDocument();
  });

  it("applies the default green theme class when no theme prop is passed", async () => {
    const data = generateData(1);
    const { container } = renderWithSetup(
      <CheckerboardViz data={data} selectedDays={30} />
    );

    await waitFor(() => {
      expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
    });

    expect(
      container.querySelector(".checkerboard-viz--theme-green")
    ).toBeInTheDocument();
    expect(
      container.querySelector(".checkerboard-viz--theme-red")
    ).not.toBeInTheDocument();
  });

  it("applies the red theme class when theme='red' is passed", async () => {
    const data = generateData(1);
    const { container } = renderWithSetup(
      <CheckerboardViz data={data} selectedDays={30} theme="red" />
    );

    await waitFor(() => {
      expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
    });

    expect(
      container.querySelector(".checkerboard-viz--theme-red")
    ).toBeInTheDocument();
    expect(
      container.querySelector(".checkerboard-viz--theme-green")
    ).not.toBeInTheDocument();
  });

  it("renders the default '<percentage>% of hosts' tooltip when no formatter is provided", async () => {
    const points: IFormattedDataPoint[] = [
      {
        timestamp: "2026-03-01T00:00:00",
        label: "Mar 1, 12am",
        value: 42,
        percentage: 70,
        total: 60,
      },
    ];

    const { container } = renderWithSetup(
      <CheckerboardViz data={points} selectedDays={14} />
    );

    await waitFor(() => {
      expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
    });

    // The first cell (slot 0) is the one populated by the data point above.
    fireEvent.mouseEnter(container.querySelector("rect") as SVGRectElement);

    expect(await screen.findByText("70% of hosts")).toBeInTheDocument();
  });

  it("invokes tooltipFormatter with the cell's value, percentage, and total", async () => {
    const formatter = jest.fn(({ value, total, percentage }) => (
      <span data-testid="custom-tooltip">
        {percentage}% exposed ({value} / {total} hosts)
      </span>
    ));
    const points: IFormattedDataPoint[] = [
      {
        timestamp: "2026-03-01T00:00:00",
        label: "Mar 1, 12am",
        value: 12,
        percentage: 20,
        total: 60,
      },
    ];

    const { container } = renderWithSetup(
      <CheckerboardViz
        data={points}
        selectedDays={14}
        tooltipFormatter={formatter}
      />
    );

    await waitFor(() => {
      expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
    });

    fireEvent.mouseEnter(container.querySelector("rect") as SVGRectElement);

    const tooltip = await screen.findByTestId("custom-tooltip");
    expect(tooltip).toHaveTextContent("20% exposed (12 / 60 hosts)");
    expect(formatter).toHaveBeenCalledWith({
      value: 12,
      total: 60,
      percentage: 20,
    });
  });

  it("passes total=0 through to tooltipFormatter when the dataset reports zero hosts", async () => {
    const formatter = jest.fn(({ value, total, percentage }) => (
      <span data-testid="custom-tooltip">
        {percentage}% ({value} / {total} hosts)
      </span>
    ));
    const points: IFormattedDataPoint[] = [
      {
        timestamp: "2026-03-01T00:00:00",
        label: "Mar 1, 12am",
        value: 0,
        percentage: 0,
        total: 0,
      },
    ];

    const { container } = renderWithSetup(
      <CheckerboardViz
        data={points}
        selectedDays={14}
        tooltipFormatter={formatter}
      />
    );

    await waitFor(() => {
      expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
    });

    fireEvent.mouseEnter(container.querySelector("rect") as SVGRectElement);

    const tooltip = await screen.findByTestId("custom-tooltip");
    expect(tooltip).toHaveTextContent("0% (0 / 0 hosts)");
    expect(formatter).toHaveBeenCalledWith({
      value: 0,
      total: 0,
      percentage: 0,
    });
  });

  it("passes total=undefined through to tooltipFormatter when the data point omits it", async () => {
    const formatter = jest.fn(({ value, total, percentage }) => (
      <span data-testid="custom-tooltip">
        {percentage}% / value={value} / total=
        {total === undefined ? "n/a" : total}
      </span>
    ));
    const points: IFormattedDataPoint[] = [
      {
        timestamp: "2026-03-01T00:00:00",
        label: "Mar 1, 12am",
        value: 5,
        percentage: 50,
        // total intentionally omitted
      },
    ];

    const { container } = renderWithSetup(
      <CheckerboardViz
        data={points}
        selectedDays={14}
        tooltipFormatter={formatter}
      />
    );

    await waitFor(() => {
      expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
    });

    fireEvent.mouseEnter(container.querySelector("rect") as SVGRectElement);

    const tooltip = await screen.findByTestId("custom-tooltip");
    expect(tooltip).toHaveTextContent("50% / value=5 / total=n/a");
    expect(formatter).toHaveBeenCalledWith({
      value: 5,
      total: undefined,
      percentage: 50,
    });
  });

  it("falls back to value=0 when hovering a cell with no underlying data point", async () => {
    const formatter = jest.fn(({ value, total, percentage }) => (
      <span data-testid="custom-tooltip">
        v={value}/p={percentage}/t={total === undefined ? "n/a" : total}
      </span>
    ));
    // Single data point at slot 0; remaining 11 slots in the day are filled
    // with synthetic level-0 cells whose value/total fall back to 0/undefined.
    const points: IFormattedDataPoint[] = [
      {
        timestamp: "2026-03-01T00:00:00",
        label: "Mar 1, 12am",
        value: 80,
        percentage: 80,
        total: 100,
      },
    ];

    const { container } = renderWithSetup(
      <CheckerboardViz
        data={points}
        selectedDays={14}
        tooltipFormatter={formatter}
      />
    );

    await waitFor(() => {
      expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
    });

    const emptyCell = Array.from(container.querySelectorAll("rect")).find((r) =>
      (r.getAttribute("class") || "").includes("--level-0")
    );
    expect(emptyCell).toBeDefined();
    fireEvent.mouseEnter(emptyCell as Element);

    const tooltip = await screen.findByTestId("custom-tooltip");
    expect(tooltip).toHaveTextContent("v=0/p=0/t=n/a");
    expect(formatter).toHaveBeenCalledWith({
      value: 0,
      total: undefined,
      percentage: 0,
    });
  });

  it("fills empty hour slots with level-0 cells", async () => {
    const points: IFormattedDataPoint[] = [
      {
        timestamp: "2026-03-01T00:00:00",
        label: "Mar 1, 12am",
        value: 80,
        percentage: 80,
      },
    ];

    // selectedDays={14} → hoursPerSlot=2 → 12 hour rows per day.
    const { container } = renderWithSetup(
      <CheckerboardViz data={points} selectedDays={14} />
    );

    await waitFor(() => {
      expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
    });

    const rects = container.querySelectorAll("rect");
    const level0Count = Array.from(rects).filter((r) =>
      (r.getAttribute("class") || "").includes("--level-0")
    ).length;
    // 11 of 12 rows should be level-0 (only slot 0 has data)
    expect(level0Count).toBe(11);
  });

  describe("responsive cell sizing", () => {
    // Mirror the component's sizing constants so expected values stay
    // tied to the same source of truth.
    const CELL_W = 16.75;
    const COMPACT_MIN_SCALE = 0.93;
    const CELL_GAP = 2;
    // Rows share the fixed plot height, whatever the card's width.
    const CELL_H = (PLOT_HEIGHT - CELL_GAP * 7) / 8;

    const firstCellDims = (container: HTMLElement) => {
      const rect = container.querySelector("rect") as SVGRectElement;
      return {
        w: parseFloat(rect.getAttribute("width") || "0"),
        h: parseFloat(rect.getAttribute("height") || "0"),
      };
    };

    afterEach(() => {
      mockWrapperWidth = 600;
    });

    it("stretches cellW to fill the wrapper when it's wider than the floor", async () => {
      mockWrapperWidth = 800;
      const data = generateData(30);
      const { container } = renderWithSetup(
        <CheckerboardViz data={data} selectedDays={30} />
      );

      await waitFor(() => {
        expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
      });

      const { w, h } = firstCellDims(container);
      // 30 columns, 29 gaps → (800 - 58) / 30 ≈ 24.73
      const expected = (800 - CELL_GAP * 29) / 30;
      expect(w).toBeCloseTo(expected, 2);
      // Cells grow wider, not taller.
      expect(h).toBeCloseTo(CELL_H, 2);
    });

    it("clamps cellW at the baseline floor when the wrapper is narrower than the grid", async () => {
      // (400 - 58) / 30 ≈ 11.4, well below the 16.75 floor.
      mockWrapperWidth = 400;
      const data = generateData(30);
      const { container } = renderWithSetup(
        <CheckerboardViz data={data} selectedDays={30} />
      );

      await waitFor(() => {
        expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
      });

      const { w, h } = firstCellDims(container);
      expect(w).toBeCloseTo(CELL_W, 2);
      expect(h).toBeCloseTo(CELL_H, 2);
    });

    it("uses a lower floor in compact mode so narrow modals avoid horizontal scroll", async () => {
      // 500px wrapper: idealCellW ≈ 14.73. Dashboard mode would clamp at
      // 16.75 (causing overflow in a ~530px host-history modal); compact
      // mode floors at 15.5775, which fits.
      mockWrapperWidth = 500;
      const data = generateData(30);

      const { container: dashboard } = renderWithSetup(
        <CheckerboardViz data={data} selectedDays={30} />
      );
      await waitFor(() => {
        expect(dashboard.querySelectorAll("rect").length).toBeGreaterThan(0);
      });
      expect(firstCellDims(dashboard).w).toBeCloseTo(CELL_W, 2);

      const { container: modal } = renderWithSetup(
        <CheckerboardViz data={data} selectedDays={30} compact />
      );
      await waitFor(() => {
        expect(modal.querySelectorAll("rect").length).toBeGreaterThan(0);
      });
      expect(firstCellDims(modal).w).toBeCloseTo(CELL_W * COMPACT_MIN_SCALE, 2);
    });

    it("keeps filling the wrapper on wide layouts with few columns", async () => {
      // 7 columns × very wide wrapper → (1200 - 12) / 7 ≈ 169.7.
      mockWrapperWidth = 1200;
      const data = generateData(7);
      const { container } = renderWithSetup(
        <CheckerboardViz data={data} selectedDays={7} />
      );

      await waitFor(() => {
        expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
      });

      const { w, h } = firstCellDims(container);
      expect(w).toBeCloseTo((1200 - CELL_GAP * 6) / 7, 2);
      // Rows still share the fixed plot height.
      const rows = container.querySelectorAll("rect").length / 7;
      expect(h).toBeCloseTo((PLOT_HEIGHT - CELL_GAP * (rows - 1)) / rows, 2);
    });

    describe("right-edge snap on overflow", () => {
      // jsdom doesn't do layout, so scrollWidth/clientWidth default to 0.
      // Mock them at the prototype level for this block only (and restore
      // after) so the snap branch (scrollWidth > clientWidth) fires.
      const origScrollWidth = Object.getOwnPropertyDescriptor(
        HTMLElement.prototype,
        "scrollWidth"
      );
      const origClientWidth = Object.getOwnPropertyDescriptor(
        HTMLElement.prototype,
        "clientWidth"
      );

      beforeEach(() => {
        Object.defineProperty(HTMLElement.prototype, "scrollWidth", {
          configurable: true,
          get() {
            return 1000;
          },
        });
        Object.defineProperty(HTMLElement.prototype, "clientWidth", {
          configurable: true,
          get() {
            return 400;
          },
        });
      });

      afterEach(() => {
        if (origScrollWidth) {
          Object.defineProperty(
            HTMLElement.prototype,
            "scrollWidth",
            origScrollWidth
          );
        } else {
          delete ((HTMLElement.prototype as unknown) as Record<string, unknown>)
            .scrollWidth;
        }
        if (origClientWidth) {
          Object.defineProperty(
            HTMLElement.prototype,
            "clientWidth",
            origClientWidth
          );
        } else {
          delete ((HTMLElement.prototype as unknown) as Record<string, unknown>)
            .clientWidth;
        }
      });

      it("snaps scrollLeft to the grid's right edge when the initial grid overflows", async () => {
        mockWrapperWidth = 400;
        const data = generateData(30);
        const { container } = renderWithSetup(
          <CheckerboardViz data={data} selectedDays={30} />
        );

        await waitFor(() => {
          expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
        });

        const wrapper = container.querySelector(
          ".checkerboard-viz__scroll-wrapper"
        ) as HTMLElement;
        expect(wrapper.scrollLeft).toBe(1000);
      });

      it("re-snaps when a dataset switch grows the grid past the wrapper", async () => {
        mockWrapperWidth = 400;
        const { container, rerender } = renderWithSetup(
          <CheckerboardViz data={generateData(7)} selectedDays={7} />
        );

        await waitFor(() => {
          expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
        });

        const wrapper = container.querySelector(
          ".checkerboard-viz__scroll-wrapper"
        ) as HTMLElement;
        wrapper.scrollLeft = 0;

        // Switching to 30-day data grows the grid; the gridWidth-dep effect
        // should re-pin the viewer to the most recent slot.
        rerender(<CheckerboardViz data={generateData(30)} selectedDays={30} />);

        await waitFor(() => {
          expect(wrapper.scrollLeft).toBe(1000);
        });
      });
    });
  });

  describe("current timeframe and future cells", () => {
    beforeEach(() => {
      jest.useFakeTimers();
      // Pin "now" to 9am on Mar 2 — slot 4 (floor(9 / 2)) of the second day
      // in the generated data. Mar 1 is in the past, Mar 2 slot 4 is current,
      // and everything after (Mar 2 slots 5+ and all of Mar 3) is the future.
      jest.setSystemTime(new Date("2026-03-02T09:00:00"));
    });

    afterEach(() => {
      jest.useRealTimers();
    });

    it("outlines exactly the slot that contains 'now' with the current-cell class", async () => {
      const data = generateData(3);
      const { container } = renderWithSetup(
        <CheckerboardViz data={data} selectedDays={14} />
      );

      await waitFor(() => {
        expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
      });

      const currentCells = container.querySelectorAll(
        "rect.checkerboard-viz__cell--current"
      );
      expect(currentCells).toHaveLength(1);
    });

    it("shows 'No data' in the tooltip for the current timeframe even when it has a value", async () => {
      // The current slot carries a non-zero value in the generated data, but
      // it's still being collected, so the tooltip reads "No data".
      const data = generateData(3);
      const { container } = renderWithSetup(
        <CheckerboardViz data={data} selectedDays={14} />
      );

      await waitFor(() => {
        expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
      });

      const currentCell = container.querySelector(
        "rect.checkerboard-viz__cell--current"
      );
      fireEvent.mouseEnter(currentCell as Element);

      await waitFor(() => {
        expect(
          container.querySelector(".chart-card__tooltip-value")
        ).toHaveTextContent("No data");
      });
    });

    it("shows 'No data' (not the formatter output) for future timeframes", async () => {
      const formatter = jest.fn(
        ({ value }: { value: number }) => `${value} hosts`
      );
      const data = generateData(3);
      const { container } = renderWithSetup(
        <CheckerboardViz
          data={data}
          selectedDays={14}
          tooltipFormatter={formatter}
        />
      );

      await waitFor(() => {
        expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
      });

      // The last rendered cell is the final slot of the latest day (Mar 3),
      // which is entirely in the future.
      const rects = container.querySelectorAll("rect");
      const futureCell = rects[rects.length - 1];
      expect(futureCell.getAttribute("aria-label")).toContain("No data");

      fireEvent.mouseEnter(futureCell);

      await waitFor(() => {
        expect(
          container.querySelector(".chart-card__tooltip-value")
        ).toHaveTextContent("No data");
      });
    });

    it("renders the current timeframe cell at level-0 even when it carries a value", async () => {
      // The current slot has a non-zero value in the generated data, but it's
      // still being collected ("No data"), so its fill must match — level-0,
      // not a graded color. Regression test for #47977.
      const data = generateData(3); // every slot has percentage 50
      const { container } = renderWithSetup(
        <CheckerboardViz data={data} selectedDays={14} />
      );

      await waitFor(() => {
        expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
      });

      const currentCell = container.querySelector(
        "rect.checkerboard-viz__cell--current"
      );
      expect(currentCell).not.toBeNull();
      expect(currentCell).toHaveClass("checkerboard-viz__cell--level-0");
    });

    it("renders future timeframe cells at level-0", async () => {
      const data = generateData(3); // every slot has percentage 50
      const { container } = renderWithSetup(
        <CheckerboardViz data={data} selectedDays={14} />
      );

      await waitFor(() => {
        expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
      });

      // The last rendered cell is the final slot of the latest day (Mar 3),
      // entirely in the future — its fill should match its "No data" tooltip.
      const rects = container.querySelectorAll("rect");
      const futureCell = rects[rects.length - 1];
      expect(futureCell.getAttribute("aria-label")).toContain("No data");
      expect(futureCell.getAttribute("class")).toContain("--level-0");
    });

    it("still reports the value for past timeframes", async () => {
      const data = generateData(3); // every slot has percentage 50
      const { container } = renderWithSetup(
        <CheckerboardViz data={data} selectedDays={14} />
      );

      await waitFor(() => {
        expect(container.querySelectorAll("rect").length).toBeGreaterThan(0);
      });

      // The first rendered cell is Mar 1 slot 0 — comfortably in the past.
      const pastCell = container.querySelector("rect") as SVGRectElement;
      expect(pastCell.getAttribute("aria-label")).not.toContain("No data");

      fireEvent.mouseEnter(pastCell);

      await waitFor(() => {
        expect(
          container.querySelector(".chart-card__tooltip-value")
        ).toHaveTextContent("50% of hosts");
      });
    });
  });
});
