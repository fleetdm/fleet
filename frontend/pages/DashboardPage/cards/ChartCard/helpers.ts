import { addHours, format, parseISO } from "date-fns";
import { isEmpty, isEqual, sortBy } from "lodash";

import {
  ANY_SEVERITY_VALUE,
  getSeverityBand,
  ISeverityFilterValue,
  severityFilters,
  severityForRange,
  severityValueLabel,
} from "components/SeverityFilter";
import {
  CVE_SOFTWARE_CATEGORIES,
  ALL_CVE_SOFTWARE_CATEGORY_VALUES,
  IFormattedDataPoint,
  ILineChartPoint,
  IVulnExposureFilterDefaults,
} from "interfaces/charts";
import { PLATFORM_DISPLAY_NAMES } from "interfaces/platform";
import { IChartApiParams, IChartResponse } from "services/entities/charts";

import type { IChartFilterState } from "./ChartFilterModal";
import { isEpssActive } from "./ChartFilterModal/SoftwareFilters/helpers";

const DEFAULT_CHART_FILTERS: IChartFilterState = {
  labelIDs: [],
  platforms: [],
  hostFilterMode: "none",
  selectedHosts: [],
  softwareFilters: [...ALL_CVE_SOFTWARE_CATEGORY_VALUES],
  knownExploit: false,
  epssMin: "",
  epssMax: "",
  // The chart is filtered to critical severity by default. The bounds always
  // mirror the selection (see IChartFilterState), so they carry critical's.
  severity: "critical",
  cvssMin: "9",
  cvssMax: "10",
  excludeCVEs: [],
};

// Bounds are materialized for every option except Any, which holds none — the
// same invariant SeverityFilter maintains when the user picks an option.
const seedSeverity = (defaults: IVulnExposureFilterDefaults) => {
  if (defaults.cvss_min === undefined && defaults.cvss_max === undefined) {
    return {
      severity: DEFAULT_CHART_FILTERS.severity,
      cvssMin: DEFAULT_CHART_FILTERS.cvssMin,
      cvssMax: DEFAULT_CHART_FILTERS.cvssMax,
    };
  }
  const severity = severityForRange(defaults.cvss_min, defaults.cvss_max);
  if (severity === ANY_SEVERITY_VALUE) {
    return { severity, cvssMin: "", cvssMax: "" };
  }
  // A Custom range widens a missing bound to that end of the scale. `??`, not
  // `||`: `cvss_max: 0` means "only 0.0", not "up to 10".
  const band = getSeverityBand(severity);
  return {
    severity,
    cvssMin: String(band?.min ?? defaults.cvss_min ?? 0),
    cvssMax: String(band?.max ?? defaults.cvss_max ?? 10),
  };
};

// Seeds from the GitOps-managed defaults, per field: an undefined field falls
// back to DEFAULT_CHART_FILTERS, while a present one is respected — including
// an explicit empty software_filters list, which means "no categories".
export const buildInitialChartFilters = (
  defaults?: IVulnExposureFilterDefaults
): IChartFilterState => {
  if (!defaults) return DEFAULT_CHART_FILTERS;
  return {
    ...DEFAULT_CHART_FILTERS,
    ...seedSeverity(defaults),
    softwareFilters:
      defaults.software_filters !== undefined
        ? [...defaults.software_filters]
        : DEFAULT_CHART_FILTERS.softwareFilters,
    knownExploit:
      defaults.has_known_exploit !== undefined
        ? defaults.has_known_exploit
        : DEFAULT_CHART_FILTERS.knownExploit,
    epssMin:
      defaults.epss_min !== undefined
        ? String(defaults.epss_min)
        : DEFAULT_CHART_FILTERS.epssMin,
    epssMax:
      defaults.epss_max !== undefined
        ? String(defaults.epss_max)
        : DEFAULT_CHART_FILTERS.epssMax,
    excludeCVEs:
      defaults.exclude_vulnerabilities !== undefined
        ? [...defaults.exclude_vulnerabilities]
        : DEFAULT_CHART_FILTERS.excludeCVEs,
  };
};

// The chart state spells the scores cvssMin/cvssMax; SeverityFilter's helpers
// take minScore/maxScore.
const severitySelection = (
  filters: IChartFilterState
): ISeverityFilterValue => ({
  severity: filters.severity,
  minScore: filters.cvssMin,
  maxScore: filters.cvssMax,
});

export const severityDefaultSentence = (
  filters: IChartFilterState
): string | null => {
  if (isEmpty(severityFilters(severitySelection(filters)))) return null;
  const filteredTo = getSeverityBand(filters.severity)
    ? filters.severity
    : `a CVSS score of ${filters.cvssMin || 0} to ${filters.cvssMax || 10}`;
  return `Severity is filtered to ${filteredTo} by default.`;
};

type IChartFilterApiParams = Omit<
  IChartApiParams,
  "days" | "resolution" | "tz_offset" | "fleet_id"
>;

const joinList = (values: (string | number)[]): string | undefined =>
  values.length ? values.join(",") : undefined;

/** The filter half of a chart request. */
export const chartFilterParams = (
  filters: IChartFilterState,
  isCVE: boolean
): IChartFilterApiParams => {
  const hostIDs = filters.selectedHosts.map((h) => h.id);
  // Only narrow categories when not all are selected; EPSS only narrows when
  // min > 0 or max < 100. The Software tab enters EPSS as 0–100 %, but the
  // API takes 0.0–1.0, so divide before sending.
  const narrowsCategories =
    isCVE &&
    filters.softwareFilters.length !== ALL_CVE_SOFTWARE_CATEGORY_VALUES.length;
  const epssMinActive =
    isCVE && filters.epssMin !== "" && Number(filters.epssMin) > 0;
  const epssMaxActive =
    isCVE && filters.epssMax !== "" && Number(filters.epssMax) < 100;
  // filterEmptyParams drops undefined/""/null, so a legitimate 0 survives.
  const severityBounds = isCVE
    ? severityFilters(severitySelection(filters))
    : {};

  return {
    label_ids: joinList(filters.labelIDs),
    platforms: joinList(filters.platforms),
    include_host_ids:
      filters.hostFilterMode === "include" ? joinList(hostIDs) : undefined,
    exclude_host_ids:
      filters.hostFilterMode === "exclude" ? joinList(hostIDs) : undefined,
    software_filters: narrowsCategories
      ? joinList(filters.softwareFilters)
      : undefined,
    has_known_exploit: isCVE && filters.knownExploit ? true : undefined,
    epss_min: epssMinActive ? Number(filters.epssMin) / 100 : undefined,
    epss_max: epssMaxActive ? Number(filters.epssMax) / 100 : undefined,
    severity_min: severityBounds.min,
    severity_max: severityBounds.max,
    exclude_vulnerabilities: isCVE ? joinList(filters.excludeCVEs) : undefined,
  };
};

// A selection asks for the same data in whatever order it was picked.
const withSortedLists = (filters: IChartFilterState): IChartFilterState => ({
  ...filters,
  labelIDs: sortBy(filters.labelIDs),
  platforms: sortBy(filters.platforms),
  selectedHosts: sortBy(filters.selectedHosts, "id"),
  softwareFilters: sortBy(filters.softwareFilters),
  excludeCVEs: sortBy(filters.excludeCVEs),
});

/**
 * Whether the filters ask for other data than the baseline. Requests are
 * compared, not states: the state can spell one filter more than one way (a
 * host mode with no hosts, a severity name for the same bounds).
 */
export const chartFiltersEdited = (
  filters: IChartFilterState,
  baseline: IChartFilterState,
  isCVE: boolean
): boolean =>
  !isEqual(
    chartFilterParams(withSortedLists(filters), isCVE),
    chartFilterParams(withSortedLists(baseline), isCVE)
  );

export const hasActiveHostFilters = (filters: IChartFilterState): boolean => {
  const hasHostFilter =
    filters.hostFilterMode !== "none" && filters.selectedHosts.length > 0;
  return (
    filters.labelIDs.length > 0 || filters.platforms.length > 0 || hasHostFilter
  );
};

export const hasActiveSoftwareFilters = (filters: IChartFilterState): boolean =>
  filters.softwareFilters.length !== ALL_CVE_SOFTWARE_CATEGORY_VALUES.length ||
  filters.knownExploit ||
  isEpssActive(filters.epssMin, filters.epssMax) ||
  !isEmpty(severityFilters(severitySelection(filters))) ||
  filters.excludeCVEs.length > 0;

// Human-readable "a, b, and c". Items must already be correctly cased —
// don't force-capitalize here or branded names like "macOS"/"iOS" break.
const formatList = (items: string[]): string => {
  if (items.length <= 1) return items.join("");
  if (items.length === 2) return `${items[0]} and ${items[1]}`;
  return `${items.slice(0, -1).join(", ")}, and ${items[items.length - 1]}`;
};

// String-indexable, since a platform filter value is an arbitrary string — an
// unknown one indexes to undefined and falls back to the raw value below.
const PLATFORM_LABELS: Record<string, string> = PLATFORM_DISPLAY_NAMES;

export const hostFilterLines = (filters: IChartFilterState): string[] => {
  const lines: string[] = [];
  if (filters.platforms.length > 0) {
    lines.push(
      formatList(filters.platforms.map((p) => PLATFORM_LABELS[p] ?? p))
    );
  }
  if (filters.labelIDs.length > 0) lines.push("Labels");
  if (
    filters.hostFilterMode === "include" &&
    filters.selectedHosts.length > 0
  ) {
    lines.push("Specific hosts");
  }
  if (
    filters.hostFilterMode === "exclude" &&
    filters.selectedHosts.length > 0
  ) {
    lines.push("Excluded hosts");
  }
  return lines;
};

export const softwareFilterLines = (filters: IChartFilterState): string[] => {
  const lines: string[] = [];
  // All categories are selected by default, so an unnarrowed selection is not
  // an active filter and gets no line.
  const categoriesNarrowed =
    filters.softwareFilters.length !== ALL_CVE_SOFTWARE_CATEGORY_VALUES.length;
  const cats = CVE_SOFTWARE_CATEGORIES.filter((c) =>
    filters.softwareFilters.includes(c.value)
  ).map((c) => c.tooltipLabel);
  if (categoriesNarrowed) {
    lines.push(cats.length ? formatList(cats) : "No software categories");
  }
  if (filters.knownExploit) lines.push("Known exploits only");
  const selection = severitySelection(filters);
  if (!isEmpty(severityFilters(selection))) {
    lines.push(`Severity: ${severityValueLabel(selection)}`);
  }
  if (
    isEpssActive(filters.epssMin, filters.epssMax) ||
    filters.excludeCVEs.length > 0
  ) {
    lines.push("Advanced filters");
  }
  return lines;
};

// The API's resolution label for one point per day.
export const DAILY_RESOLUTION = "daily";

/** Shapes the API's points for the visualizations. */
export const formatChartPoints = (
  chartData?: IChartResponse
): IFormattedDataPoint[] => {
  if (!chartData?.data) return [];
  const isDaily = chartData.resolution === DAILY_RESOLUTION;
  const totalHosts = chartData.total_hosts;
  return chartData.data.map((point) => {
    const counts = {
      value: point.value,
      percentage: totalHosts ? Math.round((point.value / totalHosts) * 100) : 0,
      total: totalHosts,
    };
    const start = parseISO(point.timestamp);
    if (!isDaily) {
      return {
        timestamp: point.timestamp,
        label: format(start, "MMM d, h:mm a"),
        ...counts,
      };
    }
    // A daily point's timestamp is the start of its day at the viewer's
    // current UTC offset. Across a DST change that is 11 PM of the day before,
    // so the point is placed at the middle of its day instead.
    const midday = addHours(start, 12);
    return {
      timestamp: midday.toISOString(),
      label: format(midday, "MMM d"),
      ...counts,
    };
  });
};

const DAY_MS = 24 * 60 * 60 * 1000;

/**
 * Gives a daily chart one slot per day of its range. On a large instance the
 * server reads the days in an order that spreads them over the range and
 * returns the ones it had time for, always including the last. A missing day
 * becomes a gap for the line to cross, so each point stays at its own date.
 */
export const fillMissingDays = (
  points: IFormattedDataPoint[],
  days: number
): ILineChartPoint[] => {
  if (points.length === 0 || points.length >= days) return points;
  const last = parseISO(points[points.length - 1].timestamp);
  const slots: ILineChartPoint[] = Array.from({ length: days }, (_, i) => {
    const day = addHours(last, -24 * (days - 1 - i));
    return {
      timestamp: day.toISOString(),
      label: format(day, "MMM d"),
      value: null,
    };
  });
  points.forEach((point) => {
    const daysBack = Math.round(
      (last.getTime() - parseISO(point.timestamp).getTime()) / DAY_MS
    );
    if (daysBack >= 0 && daysBack < days) slots[days - 1 - daysBack] = point;
  });
  return slots;
};
