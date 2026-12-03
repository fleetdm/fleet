import getPlatformHostCounts, {
  getDashboardGridLayout,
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
      tvos: 0,
      android: 0,
    });
  });

  it("returns zeros without platforms", () => {
    expect(getPlatformHostCounts(null).linux).toBe(0);
  });
});

describe("snapToGridRows", () => {
  it("rounds up to whole 100px rows minus the gap", () => {
    expect(snapToGridRows(300)).toBe(384);
    expect(snapToGridRows(384)).toBe(384);
    expect(snapToGridRows(385)).toBe(484);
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
      "activity:right:1+8",
      "exposure:left:1+4",
      "software:left:5+4",
      "hostsEnrolled:left:9+4",
      "hostsOnline:right:9+4",
    ]);
  });

  it("pairs cards side by side without Activity", () => {
    expect(
      summarize({ showExposure: true, showSoftware: true, showActivity: false })
    ).toEqual([
      "exposure:left:1+4",
      "software:right:1+4",
      "hostsEnrolled:left:5+4",
      "hostsOnline:right:5+4",
    ]);
  });

  it("stretches the first card when there's an odd card out, with Activity below", () => {
    expect(
      summarize({ showExposure: true, showSoftware: false, showActivity: true })
    ).toEqual([
      "exposure:full:1+4",
      "activity:right:5+8",
      "hostsEnrolled:left:5+4",
      "hostsOnline:left:9+4",
    ]);
    expect(
      summarize({
        showExposure: false,
        showSoftware: true,
        showActivity: false,
      })
    ).toEqual([
      "software:full:1+4",
      "hostsEnrolled:left:5+4",
      "hostsOnline:right:5+4",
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
      "activity:right:1+8",
      "hostsEnrolled:left:1+4",
      "hostsOnline:left:5+4",
    ]);
  });
});
