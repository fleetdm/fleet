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
    tvos: 0,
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
