import React, { useMemo } from "react";

import EmptyState from "components/EmptyState";
import TableContainer from "components/TableContainer";
import { SetupExperiencePlatform } from "interfaces/platform";
import { ISoftwareTitle } from "interfaces/software";

import generateTableConfig from "./InstallSoftwareTableConfig";

const DEFAULT_PAGE_SIZE = 10;

const baseClass = "select-software-table";

const generateHelpText = (platform: SetupExperiencePlatform) => {
  switch (platform) {
    case "windows":
      return "Policies are checked before install for custom packages and Fleet-maintained apps. Currently, custom targets (labels) don't apply during setup experience, so the first-added version will always be installed.";
    case "linux":
      return "Policies are checked before software is installed on compatible platforms. Currently, custom targets (labels) don't apply during setup experience.";
    case "ios":
    case "ipados":
    case "tvos":
    case "android":
      // Versioned platforms: disclaim that labels don't apply during setup.
      return "Software will be installed on all hosts. Currently, custom targets (labels) don't apply during setup experience, so the first-added version will always be installed.";
    default:
      return "Software will be installed on all hosts. Currently, custom targets (labels) don't apply during setup experience.";
  }
};

const generateSelectedRows = (softwareTitles: ISoftwareTitle[]) => {
  return softwareTitles.reduce<Record<string, boolean>>((acc, software) => {
    if (
      software.packages?.some((p) => p.install_during_setup) ||
      software.app_store_apps?.some((v) => v.install_during_setup)
    ) {
      if (software.id != null) {
        acc[String(software.id)] = true; // key must match DataTable getRowId(row) for selection to persist
      }
    }
    return acc;
  }, {});
};

interface IInstallSoftwareTableProps {
  softwareTitles: ISoftwareTitle[];
  onChangeSoftwareSelect: (select: boolean, id: number) => void;
  platform: SetupExperiencePlatform;
  renderCustomCount?: () => JSX.Element;
  manualAgentInstallBlockingSoftware?: boolean;
}

const InstallSoftwareTable = ({
  softwareTitles,
  onChangeSoftwareSelect,
  platform,
  renderCustomCount,
  manualAgentInstallBlockingSoftware = false,
}: IInstallSoftwareTableProps) => {
  const tableConfig = useMemo(() => {
    return generateTableConfig(
      platform,
      onChangeSoftwareSelect,
      manualAgentInstallBlockingSoftware
    );
  }, [onChangeSoftwareSelect, platform, manualAgentInstallBlockingSoftware]);

  const initialSelectedSoftwareRows = useMemo(() => {
    return generateSelectedRows(softwareTitles);
  }, [softwareTitles]);

  return (
    <TableContainer
      className={baseClass}
      data={softwareTitles}
      columnConfigs={tableConfig}
      isLoading={false}
      emptyComponent={() => (
        <EmptyState
          header="No software available"
          info=" There are no results to your query."
          className={baseClass}
        />
      )}
      renderCount={renderCustomCount}
      defaultSelectedRows={initialSelectedSoftwareRows}
      showMarkAllPages
      isAllPagesSelected={false}
      persistSelectedRows // Keeps selected rows across pagination (client-side)
      isClientSidePagination
      pageSize={DEFAULT_PAGE_SIZE}
      searchable
      searchQueryColumn="name"
      isClientSideFilter
      renderTableHelpText={() => (
        <p className={`${baseClass}__help-text`}>
          {generateHelpText(platform)}
        </p>
      )}
      suppressHeaderActions
    />
  );
};

export default InstallSoftwareTable;
