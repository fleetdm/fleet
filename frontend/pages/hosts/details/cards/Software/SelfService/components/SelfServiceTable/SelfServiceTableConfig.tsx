import React from "react";
import { CellProps, Column } from "react-table";

import { ISWUninstallDetailsParentState } from "components/ActivityDetails/InstallDetails/SoftwareUninstallDetailsModal/SoftwareUninstallDetailsModal";
import MsStoreLatestVersionWithTooltip from "components/MDM/MsStoreLatestVersionWithTooltip";
import HeaderCell from "components/TableContainer/DataTable/HeaderCell/HeaderCell";
import SoftwareNameCell from "components/TableContainer/DataTable/SoftwareNameCell";
import TextCell from "components/TableContainer/DataTable/TextCell";
import { IHeaderProps, IStringCellProps } from "interfaces/datatable_config";
import {
  IDeviceSoftware,
  IDeviceSoftwareWithUiStatus,
  IHostSoftware,
  isMsStoreApp,
  IVPPHostSoftware,
} from "interfaces/software";
import VersionCell, {
  VersionsColumnCell,
} from "pages/SoftwarePage/components/tables/VersionCell";
import { getDisplayedSoftwareName } from "pages/SoftwarePage/helpers";

import HostInstallerActionCell from "../../../../HostSoftwareLibrary/HostInstallerActionCell/HostInstallerActionCell";
import { installStatusSortType } from "../../../helpers";
import InstallStatusCell from "../../../InstallStatusCell/InstallStatusCell";

type ISelfServiceTableConfig = Column<IDeviceSoftwareWithUiStatus>;
type ITableHeaderProps = IHeaderProps<IDeviceSoftwareWithUiStatus>;
type ITableStringCellProps = IStringCellProps<IDeviceSoftwareWithUiStatus>;
type IStatusCellProps = CellProps<
  IDeviceSoftwareWithUiStatus,
  IDeviceSoftwareWithUiStatus["ui_status"]
>;
type IAvailableVersionCellProps = CellProps<
  IDeviceSoftwareWithUiStatus,
  | IDeviceSoftwareWithUiStatus["package"]
  | IDeviceSoftwareWithUiStatus["app_store_app"]
>;
type IActionCellProps = CellProps<
  IDeviceSoftwareWithUiStatus,
  IDeviceSoftwareWithUiStatus["status"]
>;

const baseClass = "self-service-table";

export const generateSoftwareTableData = (
  software: IDeviceSoftwareWithUiStatus[]
): IDeviceSoftwareWithUiStatus[] => {
  return software;
};

interface ISelfServiceTableHeaders {
  onShowUpdateDetails: (software: IDeviceSoftware) => void;
  onShowInstallDetails: (hostSoftware: IHostSoftware) => void;
  onShowIpaInstallDetails: (hostSoftware: IHostSoftware) => void;
  onShowScriptDetails: (hostSoftware: IHostSoftware) => void;
  onShowVPPInstallDetails: (hostSoftware: IVPPHostSoftware) => void;
  onShowUninstallDetails: (
    uninstallDetails: ISWUninstallDetailsParentState
  ) => void;
  onClickInstallAction: (
    softwareId: number,
    isScriptPackage?: boolean
  ) => Promise<boolean> | void;
  onClickUninstallAction: (software: IDeviceSoftwareWithUiStatus) => void;
  onClickOpenInstructionsAction: (
    software: IDeviceSoftwareWithUiStatus
  ) => void;
}

// NOTE: cellProps come from react-table
// more info here https://react-table.tanstack.com/docs/api/useTable#cell-properties
export const generateSoftwareTableHeaders = ({
  onShowUpdateDetails,
  onShowInstallDetails,
  onShowIpaInstallDetails,
  onShowScriptDetails,
  onShowVPPInstallDetails,
  onShowUninstallDetails,
  onClickInstallAction,
  onClickUninstallAction,
  onClickOpenInstructionsAction,
}: ISelfServiceTableHeaders): ISelfServiceTableConfig[] => {
  const tableHeaders: ISelfServiceTableConfig[] = [
    {
      Header: (cellProps: ITableHeaderProps) => (
        <HeaderCell value="Name" isSortedDesc={cellProps.column.isSortedDesc} />
      ),
      id: "name",
      // Client-side sort: the key must be the string the cell renders.
      accessor: (originalRow) =>
        getDisplayedSoftwareName(originalRow.name, originalRow.display_name),
      disableSortBy: false,
      disableGlobalFilter: false,
      Cell: (cellProps: ITableStringCellProps) => {
        const { name, display_name, source, icon_url } = cellProps.row.original;
        return (
          <SoftwareNameCell
            name={name}
            display_name={display_name}
            source={source}
            iconUrl={icon_url}
            pageContext="deviceUser"
            isSelfService
          />
        );
      },
      sortType: "caseInsensitive",
    },
    {
      Header: (cellProps: ITableHeaderProps) => (
        <HeaderCell
          value="Install status"
          isSortedDesc={cellProps.column.isSortedDesc}
        />
      ),
      sortType: installStatusSortType,
      disableSortBy: false,
      disableGlobalFilter: true,
      accessor: "ui_status",
      Cell: (cellProps: IStatusCellProps) => (
        <InstallStatusCell
          software={cellProps.row.original}
          onShowUpdateDetails={onShowUpdateDetails}
          onShowInstallDetails={onShowInstallDetails}
          onShowIpaInstallDetails={onShowIpaInstallDetails}
          onShowScriptDetails={onShowScriptDetails}
          onShowVPPInstallDetails={onShowVPPInstallDetails}
          onShowUninstallDetails={onShowUninstallDetails}
          isSelfService
        />
      ),
    },
    {
      Header: "Installed version",
      id: "version",
      disableSortBy: true,
      // we use function as accessor because we have two columns that
      // need to access the same data. This is not supported with a string
      // accessor.
      accessor: (originalRow) => originalRow.installed_versions,
      Cell: VersionsColumnCell,
    },
    {
      Header: "Available version",
      id: "available_version",
      disableSortBy: true,
      accessor: (originalRow) =>
        originalRow.package || originalRow.app_store_app,
      Cell: (cellProps: IAvailableVersionCellProps) => {
        const softwareTitle = cellProps.row.original;
        if (isMsStoreApp(softwareTitle.app_store_app)) {
          // Skip TextCell wrapping so the tooltip's 1px border-bottom underline
          // isn't clipped by .text-cell { overflow: hidden }.
          return <MsStoreLatestVersionWithTooltip />;
        }
        const installerData =
          softwareTitle.package ?? softwareTitle.app_store_app;
        return (
          <VersionCell
            versions={[{ version: installerData?.version || "" }]}
            source={cellProps.row.original.source}
          />
        );
      },
    },
    {
      Header: "Actions",
      accessor: "status",
      disableSortBy: true,
      Cell: (cellProps: IActionCellProps) => {
        return (
          <HostInstallerActionCell
            software={cellProps.row.original}
            baseClass={baseClass}
            onClickInstallAction={onClickInstallAction}
            onClickUninstallAction={() =>
              onClickUninstallAction(cellProps.row.original)
            }
            onClickOpenInstructionsAction={() =>
              onClickOpenInstructionsAction(cellProps.row.original)
            }
            isMyDevicePage
          />
        );
      },
    },
  ];

  return tableHeaders;
};

export default { generateSoftwareTableHeaders, generateSoftwareTableData };
