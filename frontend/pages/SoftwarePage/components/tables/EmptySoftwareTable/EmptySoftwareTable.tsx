import React from "react";

import CustomLink from "components/CustomLink";
import EmptyState from "components/EmptyState";
import { IEmptyStateProps } from "interfaces/empty_state";
import { HostPlatform, isAndroid } from "interfaces/platform";
import {
  getFilterRenderDetails,
  ISoftwareFilters,
} from "pages/SoftwarePage/SoftwareInventory/SoftwareInventoryTable/helpers";

export interface IEmptySoftwareTableProps {
  filters?: ISoftwareFilters;
  tableName?: string;
  isSoftwareDisabled?: boolean;
  noSearchQuery?: boolean;
  installableSoftwareExists?: boolean;
  platform?: HostPlatform;
}

/** Maps tableName to the info text shown when the table is empty. */
const EMPTY_INFO_BY_TABLE: Record<string, string> = {
  software:
    "Recently installed software will appear after the next scheduled check-in.",
  "operating systems":
    "Operating system data will appear after the next scheduled check-in.",
  vulnerabilities:
    "Vulnerability data will appear after the next scheduled check-in.",
};

const ANDROID_REPORTING_DELAY_INFO =
  "It may take up to 24 hours for Android to report the software.";

const EmptySoftwareTable = ({
  filters,
  tableName = "software",
  isSoftwareDisabled,
  noSearchQuery = true,
  installableSoftwareExists,
  platform,
}: IEmptySoftwareTableProps): JSX.Element => {
  const isFiltered =
    getFilterRenderDetails(filters).isFiltered || !noSearchQuery;

  const isAndroidHost = isAndroid(platform || "");

  const getTableInfo = () => {
    const info = EMPTY_INFO_BY_TABLE[tableName] ?? EMPTY_INFO_BY_TABLE.software;
    return isAndroidHost ? `${info} ${ANDROID_REPORTING_DELAY_INFO}` : info;
  };

  const getEmptyStateProps = (): IEmptyStateProps => {
    if (isSoftwareDisabled) {
      return {
        header: "Software inventory disabled",
        info: (
          <>
            Users with the admin role can{" "}
            <CustomLink
              url="https://fleetdm.com/docs/using-fleet/vulnerability-processing#configuration"
              text="turn on software inventory"
              newTab
            />
            .
          </>
        ),
      };
    }

    if (!isFiltered) {
      if (installableSoftwareExists) {
        return {
          header: `No ${tableName} detected`,
          info: "Install software on your hosts to see versions.",
        };
      }

      return {
        header: `No ${tableName} detected`,
        info: getTableInfo(),
      };
    }

    if (filters?.vulnerable) {
      return {
        header: "No vulnerable software matches your filters",
        // Fleet doesn't check Android apps for vulnerabilities, so don't
        // suggest that data is on its way.
        info: isAndroidHost ? undefined : EMPTY_INFO_BY_TABLE.vulnerabilities,
      };
    }

    return {
      header: "No software matches your filters",
      info: getTableInfo(),
    };
  };

  const emptyState = getEmptyStateProps();

  return <EmptyState header={emptyState.header} info={emptyState.info} />;
};

export default EmptySoftwareTable;
