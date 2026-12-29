import React, { useMemo } from "react";
import { InjectedRouter } from "react-router";
import { Row } from "react-table";
import { Tab, Tabs, TabList, TabPanel } from "react-tabs";

import DataError from "components/DataError";
import EmptyState from "components/EmptyState";
import Spinner from "components/Spinner";
import TableContainer from "components/TableContainer";
import { ITableQueryData } from "components/TableContainer/TableContainer";
import TabNav from "components/TabNav";
import TabText from "components/TabText";
import EmptySoftwareTable from "pages/SoftwarePage/components/tables/EmptySoftwareTable";
import PATHS from "router/paths";
import { ISoftwareVersionsResponse } from "services/entities/software";
import { getPathWithQueryParams } from "utilities/url";

import generateTableHeaders from "./SoftwareTableConfig";

interface ISoftwareCardProps {
  errorSoftware: Error | null;
  isSoftwareFetching: boolean;
  isSoftwareEnabled?: boolean;
  software?: ISoftwareVersionsResponse;
  teamId?: number;
  navTabIndex: number;
  onTabChange: (index: number, last: number, event: Event) => boolean | void;
  onQueryChange?:
    | ((queryData: ITableQueryData) => void)
    | ((queryData: ITableQueryData) => number);
  router: InjectedRouter;
  softwarePageIndex: number;
}

interface IRowProps extends Row {
  original: {
    id?: number;
  };
}

const SOFTWARE_DEFAULT_SORT_DIRECTION = "desc";
const SOFTWARE_DEFAULT_SORT_HEADER = "hosts_count";
const SOFTWARE_DEFAULT_PAGE_SIZE = 4;

const baseClass = "home-software";

const Software = ({
  errorSoftware,
  isSoftwareFetching,
  isSoftwareEnabled,
  navTabIndex,
  onTabChange,
  onQueryChange,
  software,
  teamId,
  router,
  softwarePageIndex,
}: ISoftwareCardProps): JSX.Element => {
  const tableHeaders = useMemo(() => generateTableHeaders(teamId), [teamId]);

  const handleRowSelect = (row: IRowProps) => {
    const path = getPathWithQueryParams(PATHS.MANAGE_HOSTS, {
      software_version_id: row.original.id,
      fleet_id: teamId,
    });

    router.push(path);
  };

  // Renders opaque information as host information is loading
  const opacity = isSoftwareFetching ? { opacity: 0 } : { opacity: 1 };

  return (
    <div className={baseClass}>
      {isSoftwareFetching && (
        <div className="spinner">
          <Spinner />
        </div>
      )}
      <div style={opacity}>
        <TabNav secondary>
          <Tabs selectedIndex={navTabIndex} onSelect={onTabChange}>
            <TabList>
              <Tab>
                <TabText>All</TabText>
              </Tab>
              <Tab>
                <TabText>Vulnerable</TabText>
              </Tab>
            </TabList>
            <TabPanel>
              {!isSoftwareFetching && errorSoftware ? (
                <DataError verticalPaddingSize="pad-large" />
              ) : (
                <TableContainer
                  columnConfigs={tableHeaders}
                  data={(isSoftwareEnabled && software?.software) || []}
                  isLoading={isSoftwareFetching}
                  pageIndex={softwarePageIndex}
                  defaultSortHeader={SOFTWARE_DEFAULT_SORT_DIRECTION}
                  defaultSortDirection={SOFTWARE_DEFAULT_SORT_DIRECTION}
                  resultsTitle="software"
                  emptyComponent={() => <EmptySoftwareTable />}
                  showMarkAllPages={false}
                  isAllPagesSelected={false}
                  disableCount
                  numberedPagination
                  totalCount={software?.count}
                  pageSize={SOFTWARE_DEFAULT_PAGE_SIZE}
                  onQueryChange={onQueryChange}
                  disableMultiRowSelect
                  onSelectSingleRow={handleRowSelect}
                />
              )}
            </TabPanel>
            <TabPanel>
              {!isSoftwareFetching && errorSoftware ? (
                <DataError verticalPaddingSize="pad-large" />
              ) : (
                <TableContainer
                  columnConfigs={tableHeaders}
                  data={(isSoftwareEnabled && software?.software) || []}
                  isLoading={isSoftwareFetching}
                  pageIndex={softwarePageIndex}
                  defaultSortHeader={SOFTWARE_DEFAULT_SORT_HEADER}
                  defaultSortDirection={SOFTWARE_DEFAULT_SORT_DIRECTION}
                  resultsTitle="software"
                  emptyComponent={() => (
                    <EmptyState
                      header="No vulnerable software detected"
                      info="Vulnerability data will appear after the next scheduled check-in."
                    />
                  )}
                  showMarkAllPages={false}
                  isAllPagesSelected={false}
                  disableCount
                  numberedPagination
                  totalCount={software?.count}
                  pageSize={SOFTWARE_DEFAULT_PAGE_SIZE}
                  onQueryChange={onQueryChange}
                  disableMultiRowSelect
                  onSelectSingleRow={handleRowSelect}
                />
              )}
            </TabPanel>
          </Tabs>
        </TabNav>
      </div>
    </div>
  );
};

export default Software;
