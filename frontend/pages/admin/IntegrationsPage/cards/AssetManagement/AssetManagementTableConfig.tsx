import React from "react";

import Button from "components/buttons/Button";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import TextCell from "components/TableContainer/DataTable/TextCell";
import TooltipTruncatedTextCell from "components/TableContainer/DataTable/TooltipTruncatedTextCell";

export interface IAssetManagementToolTableData {
  name: string;
  url: string;
}

interface ICellProps {
  cell: { value: string };
  row: { original: IAssetManagementToolTableData };
}

interface IDataColumn {
  title: string;
  Header: string;
  accessor: string;
  Cell: (props: ICellProps) => JSX.Element;
  disableSortBy?: boolean;
}

interface IGenerateTableHeadersParams {
  onEdit: () => void;
  onDelete: () => void;
}

const generateTableHeaders = ({
  onEdit,
  onDelete,
}: IGenerateTableHeadersParams): IDataColumn[] => {
  return [
    {
      title: "Tool",
      Header: "Tool",
      disableSortBy: true,
      accessor: "name",
      Cell: (cellProps) => <TextCell value={cellProps.cell.value} />,
    },
    {
      title: "URL",
      Header: "URL",
      disableSortBy: true,
      accessor: "url",
      Cell: (cellProps) => (
        <TooltipTruncatedTextCell
          value={cellProps.cell.value}
          className="w400"
        />
      ),
    },
    {
      title: "Actions",
      Header: "",
      disableSortBy: true,
      accessor: "actions",
      Cell: (cellProps) => {
        const { name } = cellProps.row.original;
        return (
          <GitOpsModeTooltipWrapper
            fixedPositionStrategy
            renderChildren={(disableChildren) => (
              <div className="asset-management__actions">
                <Button
                  className="row-hover-button"
                  variant="subdued"
                  size="small"
                  icon="pencil"
                  ariaLabel={`Edit ${name}`}
                  disabled={disableChildren}
                  onClick={onEdit}
                />
                <Button
                  className="row-hover-button"
                  variant="subdued"
                  size="small"
                  icon="trash"
                  ariaLabel={`Delete ${name}`}
                  disabled={disableChildren}
                  onClick={onDelete}
                />
              </div>
            )}
          />
        );
      },
    },
  ];
};

export default generateTableHeaders;
