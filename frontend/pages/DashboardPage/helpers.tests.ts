import getPlatformHostCounts, {
  EXPOSURE_CHART_MAX_HOSTS,
  getDashboardGridLayout,
  getExposureChartState,
  snapToGridRows,
} from "./helpers";

describe("getPlatformHostCounts", () => {
  it("adds every Linux distribution to the Linux total", () => {
    expect(
      getPlatformHostCounts([
        { platform: "linux", hosts_count: 1 },
        { platform: "debian", hosts_count: 2 },
        { platform: "ubuntu", hosts_count: 4 },
        { platform: "darwin", hosts_count: 5 },
      ])
    ).toEqual({
      darwin: 5,
      windows: 0,
      linux: 7,
      chrome: 0,
      ios: 0,
      ipados: 0,
      android: 0,
    });
  });

  it("returns zeros without platforms", () => {
    expect(getPlatformHostCounts(null).linux).toBe(0);
  });
});

describe("snapToGridRows", () => {
  it("rounds up to whole 80px rows minus the gap", () => {
    expect(snapToGridRows(300)).toBe(304);
    expect(snapToGridRows(384)).toBe(384);
    expect(snapToGridRows(385)).toBe(464);
    expect(snapToGridRows(503)).toBe(544);
  });
});

describe("getExposureChartState", () => {
  it("shows the chart on a Premium instance at the host limit", () => {
    expect(
      getExposureChartState({
        isPremiumTier: true,
        instanceHostCount: EXPOSURE_CHART_MAX_HOSTS,
      })
    ).toBe("shown");
  });

  it("hides the chart on a Premium instance over the host limit", () => {
    expect(
      getExposureChartState({
        isPremiumTier: true,
        instanceHostCount: EXPOSURE_CHART_MAX_HOSTS + 1,
      })
    ).toBe("hidden");
  });

  it("is pending until the host count loads", () => {
    expect(getExposureChartState({ isPremiumTier: true })).toBe("pending");
  });

  it("hides the chart when the host count fails to load", () => {
    expect(
      getExposureChartState({ isPremiumTier: true, hostCountError: true })
    ).toBe("hidden");
  });

  it("hides the chart on Fleet Free at any size", () => {
    expect(
      getExposureChartState({ isPremiumTier: false, instanceHostCount: 1 })
    ).toBe("hidden");
    expect(getExposureChartState({ isPremiumTier: false })).toBe("hidden");
  });
});

describe("getDashboardGridLayout", () => {
  const summarize = (args: Parameters<typeof getDashboardGridLayout>[0]) =>
    getDashboardGridLayout(args).map(
      ({ card, column, row, rowSpan }) => `${card}:${column}:${row}+${rowSpan}`
    );

  it("puts exposure and software beside Activity, then the host cards", () => {
    expect(
      summarize({ showExposure: true, showSoftware: true, showActivity: true })
    ).toEqual([
      "exposure:left:1+5",
      "software:left:6+5",
      "activity:right:1+10",
      "hostsEnrolled:left:11+5",
      "hostsOnline:right:11+5",
    ]);
  });

  it("pairs cards side by side without Activity", () => {
    expect(
      summarize({ showExposure: true, showSoftware: true, showActivity: false })
    ).toEqual([
      "exposure:left:1+5",
      "software:right:1+5",
      "hostsEnrolled:left:6+5",
      "hostsOnline:right:6+5",
    ]);
  });

  it("stretches the first card when there's an odd card out, with Activity below", () => {
    expect(
      summarize({ showExposure: true, showSoftware: false, showActivity: true })
    ).toEqual([
      "exposure:full:1+5",
      "hostsEnrolled:left:6+5",
      "hostsOnline:left:11+5",
      "activity:right:6+10",
    ]);
    expect(
      summarize({
        showExposure: false,
        showSoftware: true,
        showActivity: false,
      })
    ).toEqual([
      "software:full:1+5",
      "hostsEnrolled:left:6+5",
      "hostsOnline:right:6+5",
    ]);
  });

  it("stacks the host cards beside Activity when they're the only cards", () => {
    expect(
      summarize({
        showExposure: false,
        showSoftware: false,
        showActivity: true,
      })
    ).toEqual([
      "hostsEnrolled:left:1+5",
      "hostsOnline:left:6+5",
      "activity:right:1+10",
    ]);
  });
});
