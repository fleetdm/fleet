import React, { useContext, useMemo, useState } from "react";
import { useQueryClient } from "react-query";

import Button from "components/buttons/Button";
import EmptyState from "components/EmptyState";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import PageDescription from "components/PageDescription";
import PremiumFeatureMessage from "components/PremiumFeatureMessage";
import TableContainer from "components/TableContainer";
import { AppContext } from "context/app";
import { IConfig } from "interfaces/config";
import SettingsSection from "pages/admin/components/SettingsSection";
import { IAppConfigFormProps } from "pages/admin/OrgSettingsPage/cards/constants";

import generateTableHeaders, {
  IAssetManagementToolTableData,
} from "./AssetManagementTableConfig";
import AssetManagementToolModal from "./components/AssetManagementToolModal";
import DeleteAssetManagementToolModal from "./components/DeleteAssetManagementToolModal";

const baseClass = "asset-management";

const AssetManagement = ({ appConfig }: IAppConfigFormProps) => {
  const { isPremiumTier, setConfig } = useContext(AppContext);
  const queryClient = useQueryClient();

  const [showToolModal, setShowToolModal] = useState(false);
  const [showDeleteToolModal, setShowDeleteToolModal] = useState(false);

  const serviceNow = appConfig.integrations.servicenow;

  const tableHeaders = useMemo(
    () =>
      generateTableHeaders({
        onEdit: () => setShowToolModal(true),
        onDelete: () => setShowDeleteToolModal(true),
      }),
    []
  );

  const tableData = useMemo<IAssetManagementToolTableData[]>(
    () => (serviceNow ? [{ name: "ServiceNow", url: serviceNow.url }] : []),
    [serviceNow]
  );

  if (!isPremiumTier) {
    return (
      <SettingsSection title="Asset management">
        <PremiumFeatureMessage />
      </SettingsSection>
    );
  }

  // appConfig comes from IntegrationsPage's ["config"] query. Writing the
  // response there spares a refetch, which a replica can answer stale.
  const updateConfig = (updatedConfig: IConfig) => {
    queryClient.setQueryData(["config"], updatedConfig);
    setConfig(updatedConfig);
  };

  const onSavedTool = (updatedConfig: IConfig) => {
    setShowToolModal(false);
    updateConfig(updatedConfig);
  };

  const onDeletedTool = (updatedConfig: IConfig) => {
    setShowDeleteToolModal(false);
    updateConfig(updatedConfig);
  };

  return (
    <SettingsSection title="Asset management" className={baseClass}>
      <PageDescription
        content="Add or edit integrations to sync host vitals (e.g. end user, hardware, and software inventory) with your asset management tool."
        variant="right-panel"
      />
      <TableContainer
        columnConfigs={tableHeaders}
        data={tableData}
        defaultSortHeader="name"
        defaultSortDirection="asc"
        isLoading={false}
        emptyComponent={() => (
          <EmptyState
            header="No asset management tools"
            info="Sync host vitals every hour."
            primaryButton={
              <GitOpsModeTooltipWrapper
                renderChildren={(disableChildren) => (
                  <Button
                    disabled={disableChildren}
                    onClick={() => setShowToolModal(true)}
                  >
                    Add tool
                  </Button>
                )}
              />
            }
          />
        )}
        showMarkAllPages={false}
        isAllPagesSelected={false}
        disablePagination
      />
      {showToolModal && (
        <AssetManagementToolModal
          serviceNow={serviceNow}
          onCancel={() => setShowToolModal(false)}
          onSuccess={onSavedTool}
        />
      )}
      {showDeleteToolModal && (
        <DeleteAssetManagementToolModal
          onCancel={() => setShowDeleteToolModal(false)}
          onSuccess={onDeletedTool}
        />
      )}
    </SettingsSection>
  );
};

export default AssetManagement;
