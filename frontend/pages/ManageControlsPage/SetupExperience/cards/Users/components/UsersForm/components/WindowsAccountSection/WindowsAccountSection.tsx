import React from "react";

import CustomLink from "components/CustomLink";
import Checkbox from "components/forms/fields/Checkbox";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import { LEARN_MORE_ABOUT_BASE_LINK } from "utilities/constants";

import ManagedAccountCheckbox from "../ManagedAccountCheckbox";
import TurnOnMdmTooltipWrapper from "../TurnOnMdmTooltipWrapper";

const baseClass = "windows-account-section";

interface IWindowsAccountSectionProps {
  enableManagedLocalAccount: boolean;
  onEnableManagedLocalAccountChange: (value: boolean) => void;
  isWindowsMdmEnabledAndConfigured: boolean;
  enableWindowsZeroTouch: boolean;
  onEnableWindowsZeroTouchChange: (value: boolean) => void;
  isIdPConfigured: boolean;
}

/** Windows tab of the Users card. The managed account checkbox mirrors the macOS tab, including the disabled state that points admins at Windows MDM when it isn't turned on yet. */
const WindowsAccountSection = ({
  enableManagedLocalAccount,
  onEnableManagedLocalAccountChange,
  isWindowsMdmEnabledAndConfigured,
  enableWindowsZeroTouch,
  onEnableWindowsZeroTouchChange,
  isIdPConfigured,
}: IWindowsAccountSectionProps) => {
  return (
    <div className={baseClass}>
      <div className={`${baseClass}__field-group`}>
        <h3 className={`${baseClass}__sub-header`}>End user account</h3>
        <div className={`${baseClass}__end-user-help-text`}>
          End users get the default role for the host&apos;s platform.{" "}
          <CustomLink
            url={`${LEARN_MORE_ABOUT_BASE_LINK}/end-user-accounts`}
            text="Learn more"
            newTab
          />
        </div>

        <h3 className={`${baseClass}__sub-header`}>Managed account</h3>
        <TurnOnMdmTooltipWrapper
          platform="windows"
          isMdmEnabledAndConfigured={isWindowsMdmEnabledAndConfigured}
        >
          <GitOpsModeTooltipWrapper
            position="left"
            tipOffset={8}
            isInputField
            disableTooltip={!isWindowsMdmEnabledAndConfigured}
            renderChildren={(gitopsEnabled) => (
              <ManagedAccountCheckbox
                disabled={!!gitopsEnabled || !isWindowsMdmEnabledAndConfigured}
                value={enableManagedLocalAccount}
                onChange={onEnableManagedLocalAccountChange}
              />
            )}
          />
        </TurnOnMdmTooltipWrapper>

        <h3 className={`${baseClass}__sub-header`}>Sign-in screen</h3>
        <TurnOnMdmTooltipWrapper
          platform="windows"
          isMdmEnabledAndConfigured={isWindowsMdmEnabledAndConfigured}
        >
          <GitOpsModeTooltipWrapper
            position="left"
            tipOffset={8}
            isInputField
            disableTooltip={!isWindowsMdmEnabledAndConfigured}
            renderChildren={(gitopsEnabled) => (
              <Checkbox
                className={`${baseClass}__zero-touch`}
                disabled={
                  !!gitopsEnabled ||
                  !isWindowsMdmEnabledAndConfigured ||
                  // Turning it off is always allowed.
                  (!isIdPConfigured && !enableWindowsZeroTouch)
                }
                value={enableWindowsZeroTouch}
                onChange={onEnableWindowsZeroTouchChange}
                helpText={
                  isIdPConfigured
                    ? "New Windows hosts wait at the sign-in screen until the end user signs in with your identity provider (IdP), then install software there."
                    : "Connect your identity provider (IdP) to turn this on."
                }
                labelTooltipContent={
                  <>
                    Applies to hosts where fleetd, built with{" "}
                    <b>fleetctl package --windows-zero-touch</b>, is installed
                    before or during Windows setup. They get no configuration
                    profiles, scripts, or software until the end user signs in.
                  </>
                }
              >
                Set up new hosts at the sign-in screen
              </Checkbox>
            )}
          />
        </TurnOnMdmTooltipWrapper>
      </div>
    </div>
  );
};

export default WindowsAccountSection;
