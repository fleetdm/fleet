import { IHostSummaryPlatforms } from "interfaces/host_summary";
import { isLinuxLike } from "interfaces/platform";

import { IHostPlatformCounts } from "./cards/HostsEnrolledCard";

/** Host counts for the enrolled hosts card. Every Linux distribution adds to `linux`. */
const getPlatformHostCounts = (
  platforms?: IHostSummaryPlatforms[] | null
): IHostPlatformCounts => {
  const counts: IHostPlatformCounts = {
    darwin: 0,
    windows: 0,
    linux: 0,
    chrome: 0,
    ios: 0,
    ipados: 0,
    android: 0,
  };
  (platforms ?? []).forEach((item) => {
    if (isLinuxLike(item.platform)) {
      counts.linux += item.hosts_count || 0;
    } else if (item.platform in counts) {
      counts[item.platform as keyof IHostPlatformCounts] =
        item.hosts_count || 0;
    }
  });
  return counts;
};

export default getPlatformHostCounts;

// Cards snap to 80px grid rows: a card spanning n rows is n × 80px minus the
// 16px gap, so cards side by side or stacked always line up, and every height
// lands on the 8px spacing scale.
export const GRID_ROW_HEIGHT = 80;
export const GRID_GAP = 16;
const HALF_CARD_ROWS = 5;
const ACTIVITY_ROWS = 10;

/** Rounds a card's natural height up to the next whole number of grid rows. */
export const snapToGridRows = (height: number): number =>
  Math.ceil((height + GRID_GAP) / GRID_ROW_HEIGHT) * GRID_ROW_HEIGHT - GRID_GAP;

// The Vulnerability exposure chart reads history that grows with host count
// and can time out on large instances, so the dashboard leaves it out above
// this many hosts.
export const EXPOSURE_CHART_MAX_HOSTS = 500;

export type ExposureChartState = "shown" | "pending" | "hidden";

export const getExposureChartState = ({
  isPremiumTier,
  instanceHostCount,
  hostCountError = false,
}: {
  isPremiumTier: boolean;
  /** Hosts in the whole instance, not the selected fleet. */
  instanceHostCount?: number;
  hostCountError?: boolean;
}): ExposureChartState => {
  if (!isPremiumTier || hostCountError) return "hidden";
  if (instanceHostCount === undefined) return "pending";
  return instanceHostCount > EXPOSURE_CHART_MAX_HOSTS ? "hidden" : "shown";
};

export type DashboardGridCard =
  | "exposure"
  | "software"
  | "activity"
  | "hostsEnrolled"
  | "hostsOnline";

export interface IDashboardGridPlacement {
  card: DashboardGridCard;
  column: "full" | "left" | "right";
  /** First grid row, 1-based. */
  row: number;
  rowSpan: number;
  /** Visual row, used to stagger the entrance animation. */
  band: number;
}

/**
 * Half-width cards fill two columns, and Activity takes the right column
 * beside two of them. With an odd number of half-width cards, the first one
 * spans the full width so no slot is left empty.
 */
export const getDashboardGridLayout = ({
  showExposure,
  showSoftware,
  showActivity,
}: {
  showExposure: boolean;
  showSoftware: boolean;
  showActivity: boolean;
}): IDashboardGridPlacement[] => {
  const halfCards: DashboardGridCard[] = [
    ...(showExposure ? (["exposure"] as const) : []),
    ...(showSoftware ? (["software"] as const) : []),
    "hostsEnrolled",
    "hostsOnline",
  ];
  const placements: IDashboardGridPlacement[] = [];
  let row = 1;
  let band = 1;

  if (halfCards.length % 2 === 1) {
    const card = halfCards.shift() as DashboardGridCard;
    placements.push({
      card,
      column: "full",
      row,
      rowSpan: HALF_CARD_ROWS,
      band,
    });
    row += HALF_CARD_ROWS;
    band += 1;
  }

  if (showActivity) {
    halfCards.splice(0, 2).forEach((card, i) => {
      placements.push({
        card,
        column: "left",
        row: row + i * HALF_CARD_ROWS,
        rowSpan: HALF_CARD_ROWS,
        band: band + i,
      });
    });
    // After its left-hand neighbors, so stacked and keyboard order read
    // left to right.
    placements.push({
      card: "activity",
      column: "right",
      row,
      rowSpan: ACTIVITY_ROWS,
      band,
    });
    row += ACTIVITY_ROWS;
    band += 2;
  }

  halfCards.forEach((card, i) => {
    const pairIndex = Math.floor(i / 2);
    placements.push({
      card,
      column: i % 2 === 0 ? "left" : "right",
      row: row + pairIndex * HALF_CARD_ROWS,
      rowSpan: HALF_CARD_ROWS,
      band: band + pairIndex,
    });
  });

  return placements;
};
