import React, { useContext, useEffect, useRef, useState } from "react";

import Button from "components/buttons/Button";
import CustomLink from "components/CustomLink";
import Checkbox from "components/forms/fields/Checkbox";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import Modal from "components/Modal";
import { notify } from "components/ToastNotification";
import { AppContext } from "context/app";
import useGitOpsMode from "hooks/useGitOpsMode";
import { APP_CONTEXT_ALL_TEAMS_ID } from "interfaces/team";
import PATHS from "router/paths";
import configAPI from "services/entities/config";
import { getPathWithQueryParams } from "utilities/url";

const baseClass = "conditional-access";

const EntraSettingsModal = ({ onExit }: { onExit: () => void }) => {
  const { config, currentTeam, setConfig } = useContext(AppContext);
  const { gitOpsModeEnabled } = useGitOpsMode();
  const settings = config?.integrations?.entra_conditional_access;
  const [enabled, setEnabled] = useState(settings?.enable_ios_ipados ?? false);
  const [additionalChecks, setAdditionalChecks] = useState(
    settings?.require_additional_checks ?? false
  );
  const [isSaving, setIsSaving] = useState(false);

  // Cancel doesn't abort the request, so a late result must not toast or close
  // a reopened modal.
  const isMountedRef = useRef(true);
  useEffect(() => {
    isMountedRef.current = true;
    return () => {
      isMountedRef.current = false;
    };
  }, []);

  const onChangeEnabled = (value: boolean) => {
    setEnabled(value);
    if (!value) {
      setAdditionalChecks(false);
    }
  };

  const onSubmit = async (evt: React.FormEvent) => {
    evt.preventDefault();
    if (!config || gitOpsModeEnabled || isSaving) return;

    setIsSaving(true);
    try {
      const updated = await configAPI.update({
        integrations: {
          entra_conditional_access: {
            enable_ios_ipados: enabled,
            require_additional_checks: additionalChecks,
          },
        },
      });
      // The Entra connection status is only populated by GET /config.
      setConfig({ ...config, integrations: updated.integrations });
      if (!isMountedRef.current) return;
      notify.success("Successfully updated conditional access settings.");
      onExit();
    } catch (e) {
      if (!isMountedRef.current) return;
      notify.error("Could not update conditional access settings.", {
        response: e,
      });
      setIsSaving(false);
    }
  };

  return (
    <Modal title="Microsoft Entra conditional access settings" onExit={onExit}>
      <form onSubmit={onSubmit}>
        <div className={`${baseClass}__entra-settings`}>
          <GitOpsModeTooltipWrapper
            renderChildren={(disabled) => (
              <Checkbox
                name="enable_ios_ipados"
                ariaLabel="Enable for iOS/iPadOS"
                value={enabled}
                onChange={onChangeEnabled}
                disabled={disabled || isSaving}
                helpText="Only iOS/iPadOS hosts enrolled to Fleet can access third-party apps."
              >
                Enable for iOS/iPadOS
              </Checkbox>
            )}
          />
          <div className={`${baseClass}__entra-additional-checks`}>
            <GitOpsModeTooltipWrapper
              renderChildren={(disabled) => (
                <Checkbox
                  name="require_additional_checks"
                  ariaLabel="Require additional checks"
                  value={additionalChecks}
                  onChange={setAdditionalChecks}
                  disabled={disabled || isSaving || !enabled}
                  helpText="Only iOS/iPadOS hosts that checked in within 24 hours, have Lost Mode off, and run the minimum OS version get access."
                >
                  Require additional checks
                </Checkbox>
              )}
            />
          </div>
          <p>
            To enable for macOS and Windows hosts and create custom checks, go
            to{" "}
            <CustomLink
              url={getPathWithQueryParams(PATHS.MANAGE_POLICIES, {
                manage_automations: 1,
                fleet_id:
                  currentTeam?.id === APP_CONTEXT_ALL_TEAMS_ID
                    ? undefined
                    : currentTeam?.id,
              })}
              text="Policies > Manage automations"
            />
            .
          </p>
        </div>
        <div className="modal-cta-wrap">
          <GitOpsModeTooltipWrapper
            renderChildren={(disabled) => (
              <Button
                type="submit"
                isLoading={isSaving}
                disabled={disabled || isSaving}
              >
                Save
              </Button>
            )}
          />
          <Button variant="secondary" onClick={onExit}>
            Cancel
          </Button>
        </div>
      </form>
    </Modal>
  );
};

export default EntraSettingsModal;
