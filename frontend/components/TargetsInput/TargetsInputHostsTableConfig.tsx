/* eslint-disable react/prop-types */

import React from "react";
import { Column } from "react-table";

import StatusIndicator from "components/StatusIndicator";
import LiveQueryIssueCell from "components/TableContainer/DataTable/LiveQueryIssueCell/LiveQueryIssueCell";
import TextCell from "components/TableContainer/DataTable/TextCell";
import TooltipTruncatedTextCell from "components/TableContainer/DataTable/TooltipTruncatedTextCell";
import { IStringCellProps } from "interfaces/datatable_config";
import { IHost } from "interfaces/host";
import { getHostOSDisplayName } from "utilities/helpers";

export type ITargestInputHostTableConfig = Column<IHost>;
type ITableStringCellProps = IStringCellProps<IHost>;

// Empty values keep TextCell's grey italic placeholder. Rows add their host on
// click, so the tooltip renders outside the row, as it does inside a link.
export const renderTruncatedCell = (value?: string) =>
  value ? (
    <TooltipTruncatedTextCell value={value} className="w250" isInsideLink />
  ) : (
    <TextCell />
  );

// NOTE: cellProps come from react-table
// more info here https://react-table.tanstack.com/docs/api/useTable#cell-properties
export const generateTableHeaders = (): ITargestInputHostTableConfig[] => {
  return [
    {
      Header: "Host",
      accessor: "display_name",
      Cell: (cellProps: ITableStringCellProps) => {
        return (
          <LiveQueryIssueCell
            displayName={cellProps.cell.value}
            distributedInterval={cellProps.row.original.distributed_interval}
            status={cellProps.row.original.status}
          />
        );
      },
    },
    // TODO: Consider removing status column from selected hosts table because
    // status info is not refreshed once a target has been selected
    {
      Header: "Status",
      disableSortBy: true,
      accessor: "status",
      Cell: (cellProps) => <StatusIndicator value={cellProps.cell.value} />,
    },
    {
      Header: "Private IP address",
      accessor: "primary_ip",
      Cell: (cellProps) => renderTruncatedCell(cellProps.cell.value),
    },
    {
      Header: "MAC address",
      accessor: "primary_mac",
      Cell: (cellProps) => renderTruncatedCell(cellProps.cell.value),
    },
    {
      Header: "OS",
      id: "os_version",
      // These tables sort client-side, so sort on the name and version shown, not the bare version.
      accessor: (host) => getHostOSDisplayName(host.os_name, host.os_version),
      Cell: (cellProps: ITableStringCellProps) =>
        renderTruncatedCell(cellProps.cell.value),
    },
    {
      Header: "Osquery",
      accessor: "osquery_version",
      Cell: (cellProps) => renderTruncatedCell(cellProps.cell.value),
    },
  ];
};

export default null;
