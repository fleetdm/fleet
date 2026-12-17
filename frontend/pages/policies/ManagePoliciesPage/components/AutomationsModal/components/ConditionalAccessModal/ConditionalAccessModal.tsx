import React, {
  forwardRef,
  useContext,
  useImperativeHandle,
  useState,
} from "react";

import CustomLink from "components/CustomLink";
import Checkbox from "components/forms/fields/Checkbox";
import InputField from "components/forms/fields/InputField";
import Slider from "components/forms/fields/Slider";
import InfoBanner from "components/InfoBanner/InfoBanner";
import { AppContext } from "context/app";
import { IAppleMobileCompliance } from "interfaces/integration";
import PATHS from "router/paths";
import { LEARN_MORE_ABOUT_BASE_LINK } from "utilities/constants";

import { IAutomationFormHandle } from "../../types";

export interface IConditionalAccessModalData {
  enabled: boolean;
  checks?: IAppleMobileCompliance;
}

interface IConditionalAccessModalProps {
  configured: boolean;
  entraConfigured: boolean;
  checks?: IAppleMobileCompliance;
  enabled: boolean;
  gitOpsModeEnabled?: boolean;
  providerText: string;
}

const ConditionalAccessModal = forwardRef<
  IAutomationFormHandle<IConditionalAccessModalData>,
  IConditionalAccessModalProps
>(
  (
    {
      configured,
      entraConfigured,
      checks,
      enabled,
      gitOpsModeEnabled = false,
      providerText,
    }: IConditionalAccessModalProps,
    ref
  ) => {
    const { isGlobalAdmin } = useContext(AppContext);

    const [formEnabled, setFormEnabled] = useState(enabled);
    const [mobileEnabled, setMobileEnabled] = useState(
      checks?.enabled ?? false
    );
    const [requireOS, setRequireOS] = useState(
      checks?.require_minimum_os_version ?? false
    );
    const [requireLostModeDisabled, setRequireLostModeDisabled] = useState(
      checks?.require_lost_mode_disabled ?? false
    );
    const [requireCheckIn, setRequireCheckIn] = useState(
      !!checks?.max_mdm_check_in_hours
    );
    const [hours, setHours] = useState(
      String(checks?.max_mdm_check_in_hours || 24)
    );
    const [hoursError, setHoursError] = useState("");
    const checkInHours = requireCheckIn ? Number(hours) : 0;
    const checksChanged =
      requireOS !== !!checks?.require_minimum_os_version ||
      requireLostModeDisabled !== !!checks?.require_lost_mode_disabled ||
      checkInHours !== (checks?.max_mdm_check_in_hours ?? 0);
    const showChecks = entraConfigured && mobileEnabled;
    const mobileChanged =
      entraConfigured &&
      (mobileEnabled !== !!checks?.enabled || (mobileEnabled && checksChanged));
    const mobileSettings = mobileEnabled
      ? {
          enabled: true,
          require_minimum_os_version: requireOS,
          max_mdm_check_in_hours: checkInHours,
          require_lost_mode_disabled: requireLostModeDisabled,
        }
      : checks && { ...checks, enabled: false };

    useImperativeHandle(ref, () => ({
      getFormData: () =>
        configured
          ? {
              enabled: formEnabled,
              checks: mobileChanged ? mobileSettings : undefined,
            }
          : null,
      validate: () => {
        if (
          showChecks &&
          requireCheckIn &&
          (!Number.isInteger(checkInHours) ||
            checkInHours < 1 ||
            checkInHours > 65535)
        ) {
          setHoursError("Enter a whole number of hours from 1 to 65535.");
          return false;
        }
        return true;
      },
      isDirty: () => configured && (formEnabled !== enabled || mobileChanged),
    }));

    return (
      <div className="form">
        {entraConfigured && <h3>Desktop policies</h3>}
        <p>
          Block single sign-on for end users failing policies.{" "}
          <CustomLink
            text="Learn more"
            url={`${LEARN_MORE_ABOUT_BASE_LINK}/conditional-access`}
            newTab
          />
        </p>
        {!configured && (
          <InfoBanner>
            {isGlobalAdmin ? (
              // Only global admins can access the Conditional Access settings page.
              <CustomLink
                url={PATHS.ADMIN_INTEGRATIONS_CONDITIONAL_ACCESS}
                text={`Connect Fleet to ${providerText}`}
                emphasized
              />
            ) : (
              <>
                Admin can connect Fleet to {providerText} via <b>Settings</b>{" "}
                &gt; <b>Integrations</b> &gt; <b>Conditional access</b>
              </>
            )}{" "}
            to use conditional access automations.
          </InfoBanner>
        )}
        {configured && (
          <Slider
            ariaLabel={
              entraConfigured
                ? "Desktop conditional access"
                : "Conditional access"
            }
            value={formEnabled}
            onChange={() => setFormEnabled(!formEnabled)}
            inactiveText="Disabled"
            activeText="Enabled"
            disabled={gitOpsModeEnabled}
          />
        )}
        {entraConfigured && (
          <div className="automations-modal__mobile-checks">
            <h3>iOS and iPadOS</h3>
            <p>
              Report verified iPhones and iPads to Microsoft Entra separately
              from desktop policies. Turning this off stops new reports.
            </p>
            <Slider
              ariaLabel="iOS and iPadOS conditional access"
              value={mobileEnabled}
              onChange={() => setMobileEnabled(!mobileEnabled)}
              inactiveText="Disabled"
              activeText="Enabled"
              disabled={gitOpsModeEnabled}
            />
            {showChecks && (
              <>
                <p>
                  Devices must pass every selected check. With no checks
                  selected, Fleet reports even unenrolled devices as compliant.
                  Fleet reports MDM enrollment separately.
                </p>
                <Checkbox
                  name="require_minimum_os_version"
                  ariaLabel="Require the minimum OS version"
                  value={requireOS}
                  onChange={setRequireOS}
                  disabled={gitOpsModeEnabled}
                  helpText="Uses the OS update target for this fleet immediately, even before the update deadline. A missing target fails this check."
                >
                  Require the minimum OS version
                </Checkbox>
                <Checkbox
                  name="require_lost_mode_disabled"
                  ariaLabel="Require Lost Mode to be off"
                  value={requireLostModeDisabled}
                  onChange={setRequireLostModeDisabled}
                  disabled={gitOpsModeEnabled}
                >
                  Require Lost Mode to be off
                </Checkbox>
                <Checkbox
                  name="require_recent_mdm_check_in"
                  ariaLabel="Require a recent MDM check-in"
                  value={requireCheckIn}
                  onChange={setRequireCheckIn}
                  disabled={gitOpsModeEnabled}
                >
                  Require a recent MDM check-in
                </Checkbox>
                {requireCheckIn && (
                  <InputField
                    name="max_mdm_check_in_hours"
                    label="Maximum hours since last MDM check-in"
                    type="number"
                    value={hours}
                    onChange={(value: string) => {
                      setHours(value);
                      setHoursError("");
                    }}
                    disabled={gitOpsModeEnabled}
                    error={hoursError}
                    min={1}
                    max={65535}
                  />
                )}
              </>
            )}
          </div>
        )}
      </div>
    );
  }
);

ConditionalAccessModal.displayName = "ConditionalAccessModal";

export default ConditionalAccessModal;
