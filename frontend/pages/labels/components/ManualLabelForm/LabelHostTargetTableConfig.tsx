import { Column } from "react-table";

import { renderTruncatedCell } from "components/TargetsInput/TargetsInputHostsTableConfig";
import { IHost } from "interfaces/host";

export type ITargestInputHostTableConfig = Column<IHost>;

// NOTE: cellProps come from react-table
// more info here https://react-table.tanstack.com/docs/api/useTable#cell-properties
export const generateTableHeaders = (): ITargestInputHostTableConfig[] => {
  return [
    {
      Header: "Host",
      accessor: "display_name",
      Cell: (cellProps) => renderTruncatedCell(cellProps.cell.value),
    },
    {
      Header: "Hostname",
      accessor: "hostname",
      Cell: (cellProps) => renderTruncatedCell(cellProps.cell.value),
    },
    {
      Header: "Serial number",
      accessor: "hardware_serial",
      Cell: (cellProps) => renderTruncatedCell(cellProps.cell.value),
    },
  ];
};

export default null;
