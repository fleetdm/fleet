import React, { useContext, useEffect, useState } from "react";
import { useQueryClient } from "react-query";
import { Tab, TabList, TabPanel, Tabs } from "react-tabs";

import Button from "components/buttons/Button";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import TabNav from "components/TabNav";
import TabText from "components/TabText";
import { notify } from "components/ToastNotification";
import { AppContext } from "context/app";
import { EndUserLocalAccountType } from "interfaces/mdm";
import { APP_CONTEXT_NO_TEAM_ID } from "interfaces/team";
import mdmAPI from "services/entities/mdm";

import EndUserAuthSection from "./components/EndUserAuthSection";
import LocalAccountSection, {
  effectiveEnableManagedLocalAccount,
} from "./components/LocalAccountSection/LocalAccountSection";
import WindowsAccountSection from "./components/WindowsAccountSection";

const baseClass = "users-form";

export interface IUsersFormData {
  endUserAuthEnabled: boolean;
  lockEndUserInfo: boolean;
  enableManagedLocalAccount: boolean;
  localAccountType: EndUserLocalAccountType;
  enableManagedLocalAccountWindows: boolean;
  enableWindowsZeroTouch: boolean;
}

interface IUsersFormProps {
  currentTeamId: number;
  defaultIsEndUserAuthEnabled: boolean;
  defaultLockEndUserInfo: boolean;
  defaultEnableManagedLocalAccount: boolean;
  /** The radio value to start from. Defaults to the option that doesn't
   * force the managed local account on. */
  defaultLocalAccountType?: EndUserLocalAccountType;
  defaultEnableManagedLocalAccountWindows: boolean;
  defaultEnableWindowsZeroTouch: boolean;
  isIdPConfigured: boolean;
}

const UsersForm = ({
  currentTeamId,
  defaultIsEndUserAuthEnabled,
  defaultLockEndUserInfo,
  defaultEnableManagedLocalAccount,
  defaultLocalAccountType = EndUserLocalAccountType.ADMIN,
  defaultEnableManagedLocalAccountWindows,
  defaultEnableWindowsZeroTouch,
  isIdPConfigured,
}: IUsersFormProps) => {
  const {
    config,
    isMacMdmEnabledAndConfigured,
    isWindowsMdmEnabledAndConfigured,
  } = useContext(AppContext);
  const gitOpsModeEnabled = !!config?.gitops.gitops_mode_enabled;
  const queryClient = useQueryClient();

  const [formData, setFormData] = useState<IUsersFormData>({
    endUserAuthEnabled: defaultIsEndUserAuthEnabled,
    lockEndUserInfo: defaultLockEndUserInfo,
    enableManagedLocalAccount: defaultEnableManagedLocalAccount,
    localAccountType: defaultLocalAccountType,
    enableManagedLocalAccountWindows: defaultEnableManagedLocalAccountWindows,
    enableWindowsZeroTouch: defaultEnableWindowsZeroTouch,
  });
  const [isUpdating, setIsUpdating] = useState(false);

  // Re-sync local state when the parent refetches config (e.g. team switch).
  // useState initializers only run on first mount, so without this the form
  // would show and save the previous team's settings.
  useEffect(() => {
    setFormData({
      endUserAuthEnabled: defaultIsEndUserAuthEnabled,
      lockEndUserInfo: defaultLockEndUserInfo,
      enableManagedLocalAccount: defaultEnableManagedLocalAccount,
      localAccountType: defaultLocalAccountType,
      enableManagedLocalAccountWindows: defaultEnableManagedLocalAccountWindows,
      enableWindowsZeroTouch: defaultEnableWindowsZeroTouch,
    });
  }, [
    defaultIsEndUserAuthEnabled,
    defaultLockEndUserInfo,
    defaultEnableManagedLocalAccount,
    defaultLocalAccountType,
    defaultEnableManagedLocalAccountWindows,
    defaultEnableWindowsZeroTouch,
  ]);

  const onEndUserAuthChange = (value: boolean) => {
    // Sync lock end user info with EUA only when Apple MDM is configured.
    // Without Apple MDM the field is read-only, so we leave whatever value
    // came from the backend untouched.
    setFormData((prev) => ({
      ...prev,
      endUserAuthEnabled: value,
      lockEndUserInfo: isMacMdmEnabledAndConfigured
        ? value
        : prev.lockEndUserInfo,
    }));
  };

  const onLockEndUserInfoChange = (value: boolean) => {
    setFormData((prev) => ({ ...prev, lockEndUserInfo: value }));
  };

  const onEnableManagedLocalAccountChange = (value: boolean) => {
    setFormData((prev) => ({ ...prev, enableManagedLocalAccount: value }));
  };

  const onEnableManagedLocalAccountWindowsChange = (value: boolean) => {
    setFormData((prev) => ({
      ...prev,
      enableManagedLocalAccountWindows: value,
    }));
  };

  const onEnableWindowsZeroTouchChange = (value: boolean) => {
    setFormData((prev) => ({ ...prev, enableWindowsZeroTouch: value }));
  };

  const onLocalAccountTypeChange = (value: EndUserLocalAccountType) => {
    setFormData((prev) => ({ ...prev, localAccountType: value }));
  };

  const onSubmit = async (e: React.FormEvent<HTMLFormElement>) => {
    e.preventDefault();

    setIsUpdating(true);
    const canLockEndUserInfo =
      formData.endUserAuthEnabled && formData.lockEndUserInfo;

    try {
      await mdmAPI.updateSetupExperienceSettings({
        fleet_id: currentTeamId,
        enable_end_user_authentication: formData.endUserAuthEnabled,
        // Each platform's fields are omitted when its MDM is off, because the
        // server rejects the whole request otherwise.
        ...(isMacMdmEnabledAndConfigured && {
          lock_end_user_info: canLockEndUserInfo,
          macos_managed_local_account_enabled: effectiveEnableManagedLocalAccount(
            formData
          ),
          macos_end_user_local_account_type: formData.localAccountType,
        }),
        ...(isWindowsMdmEnabledAndConfigured && {
          windows_managed_local_account_enabled:
            formData.enableManagedLocalAccountWindows,
          windows_zero_touch_enabled: formData.enableWindowsZeroTouch,
        }),
      });

      // The request writes into the app config or the fleet, which several
      // other cards read from the same cache keys, so drop them.
      await queryClient.invalidateQueries(["config"]);
      if (currentTeamId !== APP_CONTEXT_NO_TEAM_ID) {
        await queryClient.invalidateQueries(["team", currentTeamId]);
      }

      notify.success("Successfully updated.");
    } catch (err) {
      notify.error("Couldn't update settings. Please try again.", {
        response: err,
      });
    }

    setIsUpdating(false);
    if (isMacMdmEnabledAndConfigured) {
      setFormData((prev) => ({ ...prev, lockEndUserInfo: canLockEndUserInfo }));
    }
  };

  return (
    <div className={baseClass}>
      <form onSubmit={onSubmit}>
        <EndUserAuthSection
          endUserAuthEnabled={formData.endUserAuthEnabled}
          lockEndUserInfo={formData.lockEndUserInfo}
          onEndUserAuthChange={onEndUserAuthChange}
          onLockEndUserInfoChange={onLockEndUserInfoChange}
          isIdPConfigured={isIdPConfigured}
          isMacMdmEnabledAndConfigured={!!isMacMdmEnabledAndConfigured}
          gitOpsModeEnabled={gitOpsModeEnabled}
        />
        <TabNav secondary>
          <Tabs>
            <TabList>
              <Tab>
                <TabText>macOS</TabText>
              </Tab>
              <Tab>
                <TabText>Windows</TabText>
              </Tab>
            </TabList>
            <TabPanel>
              <LocalAccountSection
                formData={formData}
                onLocalAccountTypeChange={onLocalAccountTypeChange}
                onEnableManagedLocalAccountChange={
                  onEnableManagedLocalAccountChange
                }
                isMacMdmEnabledAndConfigured={!!isMacMdmEnabledAndConfigured}
              />
            </TabPanel>
            <TabPanel>
              <WindowsAccountSection
                enableManagedLocalAccount={
                  formData.enableManagedLocalAccountWindows
                }
                onEnableManagedLocalAccountChange={
                  onEnableManagedLocalAccountWindowsChange
                }
                isWindowsMdmEnabledAndConfigured={
                  !!isWindowsMdmEnabledAndConfigured
                }
                enableWindowsZeroTouch={formData.enableWindowsZeroTouch}
                onEnableWindowsZeroTouchChange={onEnableWindowsZeroTouchChange}
                isIdPConfigured={isIdPConfigured}
              />
            </TabPanel>
          </Tabs>
        </TabNav>
        <GitOpsModeTooltipWrapper
          renderChildren={(disableChildren) => (
            <Button
              disabled={disableChildren}
              isLoading={isUpdating}
              type="submit"
            >
              Save
            </Button>
          )}
        />
      </form>
    </div>
  );
};

export default UsersForm;
