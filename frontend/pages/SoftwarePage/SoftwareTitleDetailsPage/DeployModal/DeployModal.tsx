import React, { useContext, useState } from "react";

import Button from "components/buttons/Button";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import Modal from "components/Modal";
import { notify } from "components/ToastNotification";
import { AppContext } from "context/app";
import useGitOpsMode from "hooks/useGitOpsMode";
import { getErrorReason } from "interfaces/errors";
import { isMacOS } from "interfaces/platform";
import {
  getInstallablePlatform,
  ISoftwareTitleDetails,
} from "interfaces/software";
import {
  EndUserExperience,
  getNextEndUserExperience,
  getPatchPolicyFlags,
  PatchOption,
  SoftwareDeploySelector,
} from "pages/SoftwarePage/components/forms/SoftwareDeploySelector";
import {
  getFleetAppPolicyDescription,
  getFleetAppPolicyName,
} from "pages/SoftwarePage/SoftwareAddPage/SoftwareFleetMaintained/FleetMaintainedAppDetailsPage/helpers";
import policiesAPI from "services/entities/policies";
import softwareAPI from "services/entities/software";

const baseClass = "deploy-modal";

const SOFTWARE_EXCEPTION_TIP =
  "Deploy options create or update policies, which are managed in GitOps even when the software exception is on.";

interface IDeployModalProps {
  softwareTitle: ISoftwareTitleDetails;
  teamId: number;
  onExit: () => void;
  onSuccess: () => void;
}

const DeployModal = ({
  softwareTitle,
  teamId,
  onExit,
  onSuccess,
}: IDeployModalProps) => {
  const { config } = useContext(AppContext);
  // No entity: Deploy writes policies, which the software exception doesn't cover.
  const { gitOpsModeEnabled } = useGitOpsMode();
  const exceptionTip = config?.gitops?.exceptions?.software
    ? SOFTWARE_EXCEPTION_TIP
    : undefined;
  const softwarePackage = softwareTitle.packages?.[0];
  const automaticInstallPolicies =
    softwarePackage?.automatic_install_policies ?? [];
  const patchPolicy = softwarePackage?.patch_policy;
  const forceInstallPolicy = automaticInstallPolicies.find(
    (policy) =>
      policy.type === "dynamic" &&
      policy.name === getFleetAppPolicyName(softwareTitle.name)
  );
  const patchHasAutomation =
    !!patchPolicy &&
    automaticInstallPolicies.some((policy) => policy.id === patchPolicy.id);
  // With no existing patch policy, default to the top option ("closed") so a
  // newly-checked Patch matches the Add software page. An existing policy
  // reflects its real state instead.
  let initialPatchOption: PatchOption = patchPolicy ? "manual" : "closed";
  if (patchPolicy?.patch_when_closed) {
    initialPatchOption = "closed";
  } else if (patchHasAutomation) {
    initialPatchOption = "force";
  }

  const platform = getInstallablePlatform(softwareTitle.source);

  // If a legacy policy stored multiple flags (invariant violation), Patch when
  // closed wins the radio and the dropdown stays hidden — carrying "notify" or
  // "deadline" in state would reveal it the moment the user picked Force patch.
  // Deadline is also the default when nothing is set on macOS, matching the
  // add form. Non-macOS titles never show the dropdown and never send
  // patch_deadline/notify_before_patching, so they default to "immediate".
  const getInitialEndUserExperience = (): EndUserExperience => {
    if (patchPolicy?.patch_when_closed) {
      return isMacOS(platform) ? "deadline" : "immediate";
    }
    if (patchPolicy?.patch_deadline) return "deadline";
    if (patchPolicy?.notify_before_patching) return "notify";
    if (patchPolicy) return "immediate";
    return isMacOS(platform) ? "deadline" : "immediate";
  };
  const initialEndUserExperience = getInitialEndUserExperience();

  const [forceInstall, setForceInstall] = useState(!!forceInstallPolicy);
  const [patch, setPatch] = useState(!!patchPolicy);
  const [patchOption, setPatchOption] = useState<PatchOption>(
    initialPatchOption
  );
  const [endUserExperience, setEndUserExperience] = useState<EndUserExperience>(
    initialEndUserExperience
  );
  const [isSaving, setIsSaving] = useState(false);

  const fleetMaintainedAppId = softwarePackage?.fleet_maintained_app_id;

  const onSave = async () => {
    setIsSaving(true);
    let savedAnyChange = false;
    const patchFlags = getPatchPolicyFlags(patchOption, endUserExperience);
    try {
      if (forceInstall !== !!forceInstallPolicy) {
        if (forceInstall) {
          const {
            fleet_maintained_app: fleetMaintainedApp,
          } = await softwareAPI.getFleetMaintainedApp(
            fleetMaintainedAppId as number,
            String(teamId)
          );
          if (!fleetMaintainedApp?.automatic_install_query) {
            // A plain Error wouldn't survive getErrorReason in the catch below
            // (it only unwraps API responses), so surface the toast directly
            // and bail — the finally resets isSaving.
            notify.error(
              "Couldn't create the Force install policy. Try again."
            );
            return;
          }
          await policiesAPI.create({
            fleet_id: teamId,
            name: getFleetAppPolicyName(softwareTitle.name),
            description: getFleetAppPolicyDescription(softwareTitle.name),
            query: fleetMaintainedApp.automatic_install_query,
            platform: fleetMaintainedApp.platform,
            software_title_id: softwareTitle.id,
          });
        } else if (forceInstallPolicy) {
          await policiesAPI.destroy([forceInstallPolicy.id]);
        }
        savedAnyChange = true;
      }

      if (patch !== !!patchPolicy) {
        if (patch) {
          await policiesAPI.create({
            fleet_id: teamId,
            type: "patch",
            software_title_id: softwareTitle.id,
            ...(patchOption !== "manual" && {
              automation_type: "software",
            }),
            ...patchFlags,
          });
        } else if (patchPolicy) {
          await policiesAPI.destroy([patchPolicy.id]);
        }
        savedAnyChange = true;
      } else if (patch && patchPolicy) {
        // A manual patch policy can run another automation (e.g. a script),
        // which owns automation_type and continuous; only turning patching
        // off clears them.
        const keepsOtherAutomation =
          patchOption === "manual" && !patchHasAutomation;
        const {
          continuous_automations_enabled: continuousEnabled,
          ...patchOnlyFlags
        } = patchFlags;
        // Normalize undefined to false on the stored side: legacy policies
        // (notify_before_patching, patch_deadline) can arrive without the
        // field at all, and strict !== would otherwise flag undefined vs
        // false as a change and fire a no-op PATCH.
        if (
          patchOption !== initialPatchOption ||
          endUserExperience !== initialEndUserExperience ||
          patchHasAutomation !== (patchOption !== "manual") ||
          (patchPolicy.patch_when_closed ?? false) !==
            patchFlags.patch_when_closed ||
          (patchPolicy.notify_before_patching ?? false) !==
            patchFlags.notify_before_patching ||
          (patchPolicy.patch_deadline ?? false) !== patchFlags.patch_deadline ||
          (!keepsOtherAutomation &&
            (patchPolicy.continuous_automations_enabled ?? false) !==
              continuousEnabled)
        ) {
          await policiesAPI.update(
            patchPolicy.id,
            keepsOtherAutomation
              ? patchOnlyFlags
              : {
                  automation_type: patchOption === "manual" ? null : "software",
                  ...patchFlags,
                }
          );
          savedAnyChange = true;
        }
      }

      if (savedAnyChange) {
        notify.success("Successfully updated deploy options.");
      }
      onSuccess();
      onExit();
    } catch (error) {
      if (savedAnyChange) {
        // A partial save (e.g. Force install created, then the patch policy
        // failed): tell the user some changes landed — mirroring the Add
        // flow — rather than only the raw error, then refresh + close so a
        // retry starts from the real state.
        notify.error(
          "Some changes were saved, but others couldn't be. Try again.",
          { response: error }
        );
        onSuccess();
        onExit();
      } else {
        notify.error(getErrorReason(error), { response: error });
      }
    } finally {
      setIsSaving(false);
    }
  };

  return (
    <Modal
      className={baseClass}
      title="Deploy"
      onExit={onExit}
      isContentDisabled={isSaving}
    >
      <>
        <SoftwareDeploySelector
          forceInstall={forceInstall}
          patch={patch}
          patchOption={patchOption}
          platform={platform}
          endUserExperience={endUserExperience}
          fleetId={teamId}
          onToggleForceInstall={setForceInstall}
          onTogglePatch={setPatch}
          onSelectPatchOption={(next) => {
            setPatchOption(next);
            setEndUserExperience(
              getNextEndUserExperience(next, endUserExperience, platform)
            );
          }}
          onSelectEndUserExperience={setEndUserExperience}
          disabled={gitOpsModeEnabled}
          showPatchWhenClosedNotice
          hideLabel
          renderControlWrapper={(renderControl, { isInputField }) => (
            <GitOpsModeTooltipWrapper
              customTipContent={exceptionTip}
              isInputField={isInputField}
              renderChildren={renderControl}
            />
          )}
        />
        <div className="modal-cta-wrap">
          <GitOpsModeTooltipWrapper
            position="top"
            tipOffset={8}
            customTipContent={exceptionTip}
            renderChildren={(disableChildren) => (
              <Button
                onClick={onSave}
                isLoading={isSaving}
                disabled={disableChildren}
              >
                Save
              </Button>
            )}
          />
          <Button variant="secondary" onClick={onExit}>
            Cancel
          </Button>
        </div>
      </>
    </Modal>
  );
};

export default DeployModal;
