import createMockHost from "__mocks__/hostMock";
import { SeverityValue } from "components/SeverityFilter";
import { ALL_CVE_SOFTWARE_CATEGORY_VALUES } from "interfaces/charts";

import {
  buildInitialChartFilters,
  chartFilterParams,
  chartFiltersEdited,
  fillMissingDays,
  formatChartPoints,
  hostFilterLines,
  severityDefaultSentence,
  softwareFilterLines,
} from "./helpers";

describe("buildInitialChartFilters", () => {
  it("uses built-in defaults when no persisted defaults are provided", () => {
    const filters = buildInitialChartFilters(undefined);
    expect(filters.softwareFilters).toEqual([
      ...ALL_CVE_SOFTWARE_CATEGORY_VALUES,
    ]);
    expect(filters.knownExploit).toBe(false);
    expect(filters.epssMin).toBe("");
    expect(filters.epssMax).toBe("");
    expect(filters.severity).toBe("critical");
    expect(filters.cvssMin).toBe("9");
    expect(filters.cvssMax).toBe("10");
    expect(filters.excludeCVEs).toEqual([]);
  });

  it("keeps the critical severity default when no CVSS bounds are persisted", () => {
    const filters = buildInitialChartFilters({ has_known_exploit: true });
    expect(filters.severity).toBe("critical");
    expect(filters.cvssMin).toBe("9");
    expect(filters.cvssMax).toBe("10");
  });

  it("seeds a preset with its own bounds, which is what gets sent to the API", () => {
    expect(
      buildInitialChartFilters({ cvss_min: 7, cvss_max: 8.9 })
    ).toMatchObject({ severity: "high", cvssMin: "7", cvssMax: "8.9" });
    // Any narrows nothing, so it carries no bounds.
    expect(
      buildInitialChartFilters({ cvss_min: 0, cvss_max: 10 })
    ).toMatchObject({ severity: "any", cvssMin: "", cvssMax: "" });
  });

  it("seeds a custom range when only one CVSS bound is persisted", () => {
    expect(buildInitialChartFilters({ cvss_min: 7 })).toMatchObject({
      severity: "custom",
      cvssMin: "7",
      cvssMax: "10",
    });
    expect(buildInitialChartFilters({ cvss_max: 6 })).toMatchObject({
      severity: "custom",
      cvssMin: "0",
      cvssMax: "6",
    });
  });

  it("seeds present fields and falls back per-field for absent ones", () => {
    const filters = buildInitialChartFilters({
      software_filters: ["browsers"],
      has_known_exploit: true,
    });
    expect(filters.softwareFilters).toEqual(["browsers"]);
    expect(filters.knownExploit).toBe(true);
    expect(filters.epssMin).toBe("");
    expect(filters.epssMax).toBe("");
    expect(filters.excludeCVEs).toEqual([]);
  });

  it("converts numeric EPSS bounds (0-100) to strings", () => {
    const filters = buildInitialChartFilters({ epss_min: 0, epss_max: 90 });
    expect(filters.epssMin).toBe("0");
    expect(filters.epssMax).toBe("90");
  });

  it("honors an explicit empty software_filters list as 'none'", () => {
    const filters = buildInitialChartFilters({ software_filters: [] });
    expect(filters.softwareFilters).toEqual([]);
  });

  it("seeds the exclude-CVE list", () => {
    const filters = buildInitialChartFilters({
      exclude_vulnerabilities: ["CVE-2025-50897"],
    });
    expect(filters.excludeCVEs).toEqual(["CVE-2025-50897"]);
  });
});

describe("severityDefaultSentence", () => {
  const cases: {
    label: string;
    filters: ReturnType<typeof buildInitialChartFilters>;
    expected: string | null;
  }[] = [
    {
      label: "the built-in critical default",
      filters: buildInitialChartFilters(),
      expected: "Severity is filtered to critical by default.",
    },
    {
      label: "a seeded band",
      filters: buildInitialChartFilters({ cvss_min: 7, cvss_max: 8.9 }),
      expected: "Severity is filtered to high by default.",
    },
    {
      label: "a seeded custom range",
      filters: buildInitialChartFilters({ cvss_min: 0, cvss_max: 6.5 }),
      expected: "Severity is filtered to a CVSS score of 0 to 6.5 by default.",
    },
    {
      label: "a default that narrows nothing",
      filters: buildInitialChartFilters({ cvss_min: 0, cvss_max: 10 }),
      expected: null,
    },
  ];

  it.each(cases)("describes $label", ({ filters, expected }) => {
    expect(severityDefaultSentence(filters)).toBe(expected);
  });
});

describe("chartFilterParams", () => {
  it("builds the filter part of the request from the selection", () => {
    expect(
      chartFilterParams(
        {
          ...buildInitialChartFilters(),
          labelIDs: [3],
          platforms: ["darwin"],
          hostFilterMode: "include",
          selectedHosts: [createMockHost({ id: 4 })],
          softwareFilters: ["os"],
          knownExploit: true,
          epssMin: "5",
          epssMax: "90",
          severity: "high",
          cvssMin: "7",
          cvssMax: "8.9",
          excludeCVEs: ["CVE-2025-0001"],
        },
        true
      )
    ).toEqual({
      label_ids: "3",
      platforms: "darwin",
      include_host_ids: "4",
      software_filters: "os",
      has_known_exploit: true,
      // Entered as a percentage, sent as a probability.
      epss_min: 0.05,
      epss_max: 0.9,
      severity_min: 7,
      severity_max: 8.9,
      exclude_vulnerabilities: "CVE-2025-0001",
    });
  });

  it("sends only the host filters for a dataset without software filters", () => {
    expect(
      chartFilterParams(
        {
          ...buildInitialChartFilters(),
          hostFilterMode: "exclude",
          selectedHosts: [createMockHost({ id: 4 })],
          knownExploit: true,
          excludeCVEs: ["CVE-2025-0001"],
        },
        false
      )
    ).toEqual({ exclude_host_ids: "4" });
  });
});

describe("chartFiltersEdited", () => {
  type Filters = ReturnType<typeof buildInitialChartFilters>;
  const baseline = buildInitialChartFilters();
  const hosts = [createMockHost({ id: 9 }), createMockHost({ id: 4 })];

  const sameRequestCases: { label: string; filters: Partial<Filters> }[] = [
    {
      label: "Specific hosts is opened with no host picked",
      filters: { hostFilterMode: "include" },
    },
    {
      label: "Exclude hosts is opened with no host picked",
      filters: { hostFilterMode: "exclude" },
    },
    {
      label: "the same severity bounds go by another name",
      filters: { severity: "custom" },
    },
    {
      label: "an EPSS range narrows nothing",
      filters: { epssMin: "0", epssMax: "100" },
    },
  ];

  it.each(sameRequestCases)("is false when $label", ({ filters }) => {
    expect(
      chartFiltersEdited({ ...baseline, ...filters }, baseline, true)
    ).toBe(false);
  });

  const reorderedCases: {
    label: string;
    picked: Partial<Filters>;
    reordered: Partial<Filters>;
  }[] = [
    {
      label: "labels",
      picked: { labelIDs: [12, 3] },
      reordered: { labelIDs: [3, 12] },
    },
    {
      label: "platforms",
      picked: { platforms: ["windows", "darwin"] },
      reordered: { platforms: ["darwin", "windows"] },
    },
    {
      label: "hosts",
      picked: { hostFilterMode: "exclude", selectedHosts: hosts },
      reordered: {
        hostFilterMode: "exclude",
        selectedHosts: [...hosts].reverse(),
      },
    },
    {
      label: "categories",
      picked: { softwareFilters: ["os", "browsers"] },
      reordered: { softwareFilters: ["browsers", "os"] },
    },
    {
      label: "excluded CVEs",
      picked: { excludeCVEs: ["CVE-2025-0002", "CVE-2025-0001"] },
      reordered: { excludeCVEs: ["CVE-2025-0001", "CVE-2025-0002"] },
    },
  ];

  it.each(reorderedCases)(
    "is false for the same $label picked in another order",
    ({ picked, reordered }) => {
      expect(
        chartFiltersEdited(
          { ...baseline, ...reordered },
          { ...baseline, ...picked },
          true
        )
      ).toBe(false);
    }
  );

  const editedCases: { label: string; filters: Partial<Filters> }[] = [
    {
      label: "a host is picked",
      filters: { hostFilterMode: "exclude", selectedHosts: [hosts[0]] },
    },
    {
      label: "a category is unchecked",
      filters: { softwareFilters: ["os", "browsers", "office"] },
    },
    {
      label: "the severity bounds change",
      filters: { severity: "high", cvssMin: "7", cvssMax: "8.9" },
    },
  ];

  it.each(editedCases)("is true when $label", ({ filters }) => {
    expect(
      chartFiltersEdited({ ...baseline, ...filters }, baseline, true)
    ).toBe(true);
  });

  it("ignores the software filters for a dataset without them", () => {
    expect(
      chartFiltersEdited({ ...baseline, knownExploit: true }, baseline, false)
    ).toBe(false);
  });
});

describe("softwareFilterLines", () => {
  // The bounds always mirror the selection, so a preset here is given its own —
  // the same state the app can actually produce.
  const filtersWithSeverity = (
    severity: SeverityValue,
    cvssMin = "",
    cvssMax = ""
  ) => ({
    ...buildInitialChartFilters(undefined),
    severity,
    cvssMin,
    cvssMax,
  });

  // How a selection reads is severityValueLabel's contract, covered by its own
  // tests. What belongs here is the line: its prefix, and the gate deciding
  // whether there is one at all.
  it("gives the active severity a prefixed line of its own", () => {
    expect(
      softwareFilterLines(filtersWithSeverity("critical", "9", "10"))
    ).toEqual(["Severity: Critical"]);
    expect(
      softwareFilterLines(filtersWithSeverity("custom", "2.5", "6"))
    ).toEqual(["Severity: Custom (2.5 to 6)"]);
  });

  it("omits the severity line for Any severity", () => {
    expect(softwareFilterLines(filtersWithSeverity("any"))).toEqual([]);
  });

  it("omits the severity line for a Custom range that narrows nothing", () => {
    // Nothing is sent to the API in either state, so claiming a severity filter
    // would describe the chart as narrower than it is.
    expect(softwareFilterLines(filtersWithSeverity("custom"))).toEqual([]);
    // Typing both ends of the scale into Custom is the same as not filtering,
    // even though the dropdown still reads Custom — typing never re-derives it.
    expect(
      softwareFilterLines(filtersWithSeverity("custom", "0", "10"))
    ).toEqual([]);
    // A single bound is enough to be a real filter.
    expect(
      softwareFilterLines(filtersWithSeverity("custom", "", "6"))
    ).toEqual(["Severity: Custom (0 to 6)"]);
  });

  it("keeps severity separate from the generic Advanced filters line", () => {
    expect(
      softwareFilterLines({
        ...filtersWithSeverity("high", "7", "8.9"),
        excludeCVEs: ["CVE-2025-0001"],
      })
    ).toEqual(["Severity: High", "Advanced filters"]);
  });
});

describe("hostFilterLines", () => {
  const filtersWithPlatforms = (platforms: string[]) => ({
    ...buildInitialChartFilters(undefined),
    platforms,
  });

  it("preserves branded platform casing (macOS, iOS, iPadOS)", () => {
    const [line] = hostFilterLines(
      filtersWithPlatforms(["darwin", "ios", "ipados"])
    );
    expect(line).toBe("macOS, iOS, and iPadOS");
    // Guards the reported bug: no word-capitalized variants.
    expect(line).not.toMatch(/MacOS|Ios|Ipados/);
  });

  it("renders a single platform without mangling its casing", () => {
    expect(hostFilterLines(filtersWithPlatforms(["darwin"]))).toEqual([
      "macOS",
    ]);
  });

  it("maps every filterable platform to its correct display name", () => {
    const [line] = hostFilterLines(
      filtersWithPlatforms([
        "darwin",
        "windows",
        "linux",
        "chrome",
        "ios",
        "ipados",
        "android",
      ])
    );
    expect(line).toBe(
      "macOS, Windows, Linux, ChromeOS, iOS, iPadOS, and Android"
    );
  });
});

describe("formatChartPoints", () => {
  const response = (resolution: string, timestamps: string[]) => ({
    metric: "cve",
    visualization: "line",
    total_hosts: 200,
    resolution,
    days: timestamps.length,
    filters: {},
    data: timestamps.map((timestamp) => ({ timestamp, value: 50 })),
  });

  it("returns no points before the chart has loaded", () => {
    expect(formatChartPoints(undefined)).toEqual([]);
  });

  it("labels sub-daily points with their time of day", () => {
    const timestamp = new Date(2026, 2, 8, 15).toISOString();
    expect(formatChartPoints(response("3-hour", [timestamp]))).toEqual([
      {
        timestamp,
        label: "Mar 8, 3:00 PM",
        value: 50,
        percentage: 25,
        total: 200,
      },
    ]);
  });

  it("labels daily points with their day only", () => {
    const points = formatChartPoints(
      response("daily", [
        new Date(2026, 2, 7).toISOString(),
        new Date(2026, 2, 8).toISOString(),
      ])
    );
    expect(points.map((p) => p.label)).toEqual(["Mar 7", "Mar 8"]);
  });

  it("keeps a daily point on its day when a DST change puts its start an hour early", () => {
    // The server aligns days with the viewer's current UTC offset, so the days
    // before a spring DST change start at 11 PM local time the evening before.
    const [point] = formatChartPoints(
      response("daily", [new Date(2026, 2, 7, 23).toISOString()])
    );
    expect(point.label).toBe("Mar 8");
    expect(new Date(point.timestamp).getDate()).toBe(8);
  });
});

describe("fillMissingDays", () => {
  const DAY_MS = 24 * 60 * 60 * 1000;
  const today = new Date(2026, 2, 10);
  // Daily points `daysBack` days before Mar 10, 24 hours apart as the server
  // returns them.
  const points = (daysBack: number[]) =>
    formatChartPoints({
      metric: "cve",
      visualization: "line",
      total_hosts: 200,
      resolution: "daily",
      days: 10,
      filters: {},
      data: daysBack.map((back) => ({
        timestamp: new Date(today.getTime() - back * DAY_MS).toISOString(),
        value: 100 - back,
      })),
    });

  it("returns nothing when there are no points", () => {
    expect(fillMissingDays([], 10)).toEqual([]);
  });

  it("returns the points as they are when every day is there", () => {
    const all = points([2, 1, 0]);
    expect(fillMissingDays(all, 3)).toBe(all);
  });

  it("gives every day of the range a slot, with gaps for the missing days", () => {
    const filled = fillMissingDays(points([9, 5, 0]), 10);

    expect(filled.map((p) => p.value)).toEqual([
      91,
      null,
      null,
      null,
      95,
      null,
      null,
      null,
      null,
      100,
    ]);
    // Each slot is a day later than the one before it.
    filled.slice(1).forEach((slot, i) => {
      expect(
        new Date(slot.timestamp).getTime() -
          new Date(filled[i].timestamp).getTime()
      ).toBe(DAY_MS);
    });
    expect(filled[9].label).toBe("Mar 10");
    expect(filled[8].label).toBe("Mar 9");
  });

  it("puts a lone point on the last day of the range", () => {
    const filled = fillMissingDays(points([0]), 10);

    expect(filled).toHaveLength(10);
    expect(filled.filter((p) => p.value !== null)).toEqual(points([0]));
    expect(filled[9].value).toBe(100);
  });
});
