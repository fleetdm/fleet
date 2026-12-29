import React from "react";

import Checkbox from "components/forms/fields/Checkbox";
import InputField from "components/forms/fields/InputField";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import SettingsSection from "pages/admin/components/SettingsSection";

import { IAdvancedSectionProps } from "../../Advanced";

const ServerAuthenticationSection = ({
  formData,
  onInputChange,
  formErrors = {},
  onInputBlur,
  appConfig,
}: IAdvancedSectionProps) => {
  const {
    ssoUserURL,
    mdmAppleServerURL,
    domain,
    verifySSLCerts,
    enableStartTLS,
  } = formData;
  return (
    <SettingsSection title="Server & authentication">
      <GitOpsModeTooltipWrapper
        position="left"
        isInputField
        renderChildren={(disableChildren) => (
          <InputField
            disabled={disableChildren}
            label="SSO user URL"
            onChange={onInputChange}
            onBlur={onInputBlur}
            name="ssoUserURL"
            value={ssoUserURL}
            parseTarget
            error={formErrors.ssoUserURL}
            tooltip={
              !disableChildren && (
                // Manual break: too long for `text-wrap: balance` (~6-line cap).
                <>
                  Update this URL if you want your Fleet users (admins,
                  maintainers, observers) to login via SSO using a URL
                  that&apos;s different than the base URL of your Fleet
                  instance.
                  <br />
                  <br />
                  If not configured, login via SSO will use the base URL of the
                  Fleet instance.
                </>
              )
            }
          />
        )}
      />
      {appConfig?.mdm.enabled_and_configured && (
        <GitOpsModeTooltipWrapper
          position="left"
          isInputField
          renderChildren={(disableChildren) => (
            <InputField
              disabled={disableChildren}
              label="Apple MDM server URL"
              onChange={onInputChange}
              onBlur={onInputBlur}
              name="mdmAppleServerURL"
              value={mdmAppleServerURL}
              parseTarget
              error={formErrors.mdmAppleServerURL}
              tooltip={
                !disableChildren &&
                "Update this URL if you're self-hosting Fleet and you want your hosts to talk to this URL for MDM features. If not configured, hosts will use the base URL of the Fleet instance."
              }
              helpText="If this URL changes and hosts already have MDM turned on, the end users will have to turn MDM off and back on to use MDM features."
            />
          )}
        />
      )}
      <GitOpsModeTooltipWrapper
        position="left"
        isInputField
        renderChildren={(disableChildren) => (
          <InputField
            disabled={disableChildren}
            label="Domain"
            onChange={onInputChange}
            onBlur={onInputBlur}
            name="domain"
            value={domain}
            parseTarget
            error={formErrors.domain}
            tooltip={
              !disableChildren && (
                <>
                  If you need to specify a HELO domain, you can do it here.
                  <br />
                  <i>
                    (Default: <strong>Blank</strong>)
                  </i>
                </>
              )
            }
          />
        )}
      />
      <GitOpsModeTooltipWrapper
        position="left"
        renderChildren={(disableChildren) => (
          <Checkbox
            disabled={disableChildren}
            onChange={onInputChange}
            name="verifySSLCerts"
            value={verifySSLCerts}
            parseTarget
            labelTooltipContent={
              !disableChildren && (
                <>
                  Turn this off (not recommended) if you use a self-signed
                  certificate.
                  <br />
                  <i>
                    (Default: <strong>On</strong>)
                  </i>
                </>
              )
            }
          >
            Verify SSL certs
          </Checkbox>
        )}
      />
      <GitOpsModeTooltipWrapper
        position="left"
        renderChildren={(disableChildren) => (
          <Checkbox
            disabled={disableChildren}
            onChange={onInputChange}
            name="enableStartTLS"
            value={enableStartTLS}
            parseTarget
            labelTooltipContent={
              !disableChildren && (
                <>
                  Detects if STARTTLS is enabled in your SMTP server and starts
                  to use it.
                  <br />
                  <i>
                    (Default: <strong>On</strong>)
                  </i>
                </>
              )
            }
          >
            Enable STARTTLS
          </Checkbox>
        )}
      />
    </SettingsSection>
  );
};

export default ServerAuthenticationSection;
