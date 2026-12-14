/* eslint-disable jsx-a11y/no-noninteractive-element-to-interactive-role */
/* eslint-disable jsx-a11y/interactive-supports-focus */

import { Ace } from "ace-builds";
import { omit, size } from "lodash";
import React, { useState, useContext, useEffect, useRef } from "react";
import { useQuery, useQueryClient } from "react-query";
import { InjectedRouter } from "react-router";
import { useDebouncedCallback } from "use-debounce";

import Button from "components/buttons/Button";
import CustomLink from "components/CustomLink";
import Checkbox from "components/forms/fields/Checkbox";
// @ts-ignore
import InputField from "components/forms/fields/InputField";
import {
  validateQuery,
  EMPTY_QUERY_ERR,
} from "components/forms/validators/validate_query";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import Icon from "components/Icon/Icon";
import Spinner from "components/Spinner";
import SQLEditor from "components/SQLEditor";
import { TargetLabelSelector } from "components/TargetLabelSelector";
import { notify } from "components/ToastNotification";
import TooltipWrapper from "components/TooltipWrapper";
import { AppContext } from "context/app";
import { PolicyContext } from "context/policy";
import usePlatformCompatibility from "hooks/usePlatformCompatibility";
import usePlatformSelector from "hooks/usePlatformSelector";
import { CommaSeparatedPlatformString } from "interfaces/platform";
import { IPolicy, IPolicyFormData } from "interfaces/policy";
import {
  APP_CONTEXT_ALL_TEAMS_ID,
  APP_CONTEXT_ALL_TEAMS_SUMMARY,
  APP_CONTEXT_NO_TEAM_ID,
  APP_CONTEXT_NO_TEAM_SUMMARY,
} from "interfaces/team";
import { PatchAutomationCta } from "pages/policies/components";
import PolicyAutomationsFields, {
  IPolicyAutomationsFieldsHandle,
  IPolicyAutomationsPayload,
} from "pages/policies/components/PolicyAutomationsFields";
import {
  DEFAULT_POLICIES,
  POLICY_TARGET_EMPTY_STATE_DESCRIPTION,
} from "pages/policies/constants";
import {
  useUpdatePolicyAutomations,
  usePolicyLabelTargets,
} from "pages/policies/hooks";
import {
  EndUserExperience,
  getNextEndUserExperience,
  getPatchPolicyFlags,
  PatchOption,
  PatchOptionSelector,
} from "pages/SoftwarePage/components/forms/SoftwareDeploySelector";
import PATHS from "router/paths";
import policiesAPI from "services/entities/policies";
import teamsAPI, { ILoadTeamResponse } from "services/entities/teams";
import {
  LEARN_MORE_ABOUT_BASE_LINK,
  MAX_ENTITY_CHAR_LENGTH,
} from "utilities/constants";
import { getPathWithQueryParams } from "utilities/url";

import SaveNewPolicyModal from "../SaveNewPolicyModal";

import { getPolicyAutomationErrorMessage } from "./helpers";

const baseClass = "policy-form";

interface IPolicyFormProps {
  router: InjectedRouter;
  teamIdForApi?: number;
  policyIdForEdit: number | null;
  showOpenSchemaActionText: boolean;
  storedPolicy: IPolicy | undefined;
  isStoredPolicyLoading: boolean;
  isTeamObserver: boolean;
  isUpdatingPolicy: boolean;
  onCreatePolicy: (formData: IPolicyFormData) => void;
  onOsqueryTableSelect: (tableName: string) => void;
  goToSelectTargets: () => void;
  // Returns a Promise so the form can sequence the automations save AFTER the
  // core update completes (see the patch-policy save flow in promptSavePolicy).
  onUpdate: (formData: IPolicyFormData) => Promise<unknown>;
  onOpenSchemaSidebar: () => void;
  renderLiveQueryWarning: () => JSX.Element | null;
  backendValidators: { [key: string]: string };
  isFetchingAutofillDescription: boolean;
  isFetchingAutofillResolution: boolean;
  onClickAutofillDescription: () => Promise<void>;
  onClickAutofillResolution: () => Promise<void>;
  resetAiAutofillData: () => void;
}

const validateQuerySQL = (query: string) => {
  const errors: { [key: string]: any } = {};
  const { error: queryError, isValid: queryValid } = validateQuery(query);

  if (!queryValid) {
    errors.query = queryError;
  }

  const valid = !size(errors);
  return { valid, errors };
};

const PolicyForm = ({
  router,
  teamIdForApi,
  policyIdForEdit,
  showOpenSchemaActionText,
  storedPolicy,
  isStoredPolicyLoading,
  isTeamObserver,
  isUpdatingPolicy,
  onCreatePolicy,
  onOsqueryTableSelect,
  goToSelectTargets,
  onUpdate,
  onOpenSchemaSidebar,
  renderLiveQueryWarning,
  backendValidators,
  isFetchingAutofillDescription,
  isFetchingAutofillResolution,
  onClickAutofillDescription,
  onClickAutofillResolution,
  resetAiAutofillData,
}: IPolicyFormProps): JSX.Element => {
  const [errors, setErrors] = useState<{ [key: string]: any }>({}); // string | null | undefined or boolean | undefined
  const [platformError, setPlatformError] = useState<string | null>(null);
  const [showLabelsError, setShowLabelsError] = useState(false);
  const [isSaveNewPolicyModalOpen, setIsSaveNewPolicyModalOpen] = useState(
    false
  );

  const isPatchPolicy = storedPolicy?.type === "patch";
  const [isAddingAutomation, setIsAddingAutomation] = useState(false);
  const [patchOption, setPatchOption] = useState<PatchOption>("manual");
  const [endUserExperience, setEndUserExperience] = useState<EndUserExperience>(
    "deadline"
  );
  const storedPatchPolicyId = storedPolicy?.id;
  const storedPatchWhenClosed = storedPolicy?.patch_when_closed;
  const storedNotifyBeforePatching = storedPolicy?.notify_before_patching;
  const storedPatchDeadline = storedPolicy?.patch_deadline;
  const storedInstallSoftwareId =
    storedPolicy?.install_software?.software_title_id;

  useEffect(() => {
    if (!isPatchPolicy || !storedPatchPolicyId) return;
    let nextPatchOption: PatchOption = "manual";
    if (storedPatchWhenClosed) {
      nextPatchOption = "closed";
    } else if (storedInstallSoftwareId) {
      nextPatchOption = "force";
    }
    setPatchOption(nextPatchOption);
    let nextEndUserExperience: EndUserExperience = "deadline";
    if (storedNotifyBeforePatching) {
      nextEndUserExperience = "notify";
    } else if (!storedPatchDeadline) {
      // No notify, no deadline: this is a stored "Patch immediately" policy.
      // Deadline-less legacy Force patch policies also land here.
      nextEndUserExperience = "immediate";
    }
    setEndUserExperience(nextEndUserExperience);
  }, [
    isPatchPolicy,
    storedPatchPolicyId,
    storedPatchWhenClosed,
    storedNotifyBeforePatching,
    storedPatchDeadline,
    storedInstallSoftwareId,
  ]);

  // Note: The PolicyContext values should always be used for any mutable policy data such as query name
  // The storedPolicy prop should only be used to access immutable metadata such as author id
  const {
    lastEditedQueryId,
    lastEditedQueryName,
    lastEditedQueryDescription,
    lastEditedQueryBody,
    lastEditedQueryResolution,
    lastEditedQueryCritical,
    lastEditedQueryHidden,
    lastEditedQueryPlatform,
    lastEditedQueryLabelsIncludeAny,
    lastEditedQueryLabelsIncludeAll,
    lastEditedQueryLabelsExcludeAny,
    lastEditedQueryLabelsExcludeAll,
    defaultPolicy,
    setLastEditedQueryName,
    setLastEditedQueryDescription,
    setLastEditedQueryBody,
    setLastEditedQueryResolution,
    setLastEditedQueryCritical,
    setLastEditedQueryHidden,
    setLastEditedQueryPlatform,
  } = useContext(PolicyContext);

  const {
    selectorProps,
    selectedTargetType,
    hasCustomLabels,
    getLabelsPayload,
  } = usePolicyLabelTargets({
    includeAny: lastEditedQueryLabelsIncludeAny,
    includeAll: lastEditedQueryLabelsIncludeAll,
    excludeAny: lastEditedQueryLabelsExcludeAny,
    excludeAll: lastEditedQueryLabelsExcludeAll,
  });

  const queryClient = useQueryClient();

  const {
    currentTeam,
    isGlobalObserver,
    isTeamTechnician,
    isGlobalTechnician,
    isOnGlobalTeam,
    isPremiumTier,
    config,
    isFreeTier,
  } = useContext(AppContext);

  const disabledLiveQuery = config?.server_settings.live_reporting_disabled;
  const aiFeaturesDisabled =
    config?.server_settings.ai_features_disabled || false;
  const gitOpsModeEnabled = config?.gitops.gitops_mode_enabled;

  const platformCompatibility = usePlatformCompatibility();
  const { setCompatiblePlatforms } = platformCompatibility;

  const validateSqlOnBlur = (sql: string) => {
    const { errors: newErrors } = validateQuerySQL(sql);
    setErrors((prev) => ({ ...prev, query: newErrors.query ?? undefined }));
  };

  // Also validate 3s after the user stops typing, so a stale pause surfaces
  // an error without flashing mid-token. Blur / submit still fire immediately.
  const debounceValidateSql = useDebouncedCallback((sql: string) => {
    const { errors: newErrors } = validateQuerySQL(sql);
    setErrors((prev) => ({ ...prev, query: newErrors.query ?? undefined }));
  }, 3000);

  const platformSelectorDisabled =
    isFetchingAutofillDescription ||
    isFetchingAutofillResolution ||
    gitOpsModeEnabled;

  const platformSelector = usePlatformSelector(
    lastEditedQueryPlatform,
    baseClass,
    platformSelectorDisabled,
    storedPolicy?.install_software,
    currentTeam?.id
  );

  const { getSelectedPlatforms, isAnyPlatformSelected } = platformSelector;

  policyIdForEdit = policyIdForEdit || 0;

  const isEditMode = !!policyIdForEdit && !isTeamObserver && !isGlobalObserver;

  const labelsRequired = selectedTargetType === "Custom" && !hasCustomLabels;
  const labelsError =
    showLabelsError && labelsRequired ? "Select at least one label" : null;

  useEffect(() => {
    if (isAnyPlatformSelected) {
      setPlatformError(null);
    }
  }, [isAnyPlatformSelected]);

  useEffect(() => {
    if (!labelsRequired) {
      setShowLabelsError(false);
    }
  }, [labelsRequired]);

  const isNewTemplatePolicy =
    !policyIdForEdit &&
    DEFAULT_POLICIES.find((p) => p.name === lastEditedQueryName);

  // For an existing policy, ownership comes from the policy's stored fleet_id.
  // For a new policy, it comes from the team the user is currently viewing,
  // since that's where the policy will be created.
  const newPolicyTeamId =
    currentTeam?.id !== undefined && currentTeam.id !== APP_CONTEXT_ALL_TEAMS_ID
      ? currentTeam.id
      : undefined;
  const isGlobalPolicy = isEditMode
    ? storedPolicy?.fleet_id == null
    : newPolicyTeamId === undefined;
  const automationsTeamId = isEditMode
    ? storedPolicy?.fleet_id ?? undefined
    : newPolicyTeamId;

  const { data: automationsTeamData } = useQuery<ILoadTeamResponse, Error>(
    ["teams", automationsTeamId],
    () => teamsAPI.load(automationsTeamId as number),
    {
      enabled: !isGlobalPolicy && automationsTeamId !== undefined,
      staleTime: 5000,
    }
  );

  const automationsConfig =
    (isGlobalPolicy ? config : automationsTeamData?.fleet) ?? undefined;

  let automationsFleetName = "";
  if (isGlobalPolicy) {
    automationsFleetName = APP_CONTEXT_ALL_TEAMS_SUMMARY.name;
  } else if (automationsTeamId === APP_CONTEXT_NO_TEAM_ID) {
    automationsFleetName = APP_CONTEXT_NO_TEAM_SUMMARY.name;
  } else {
    automationsFleetName =
      automationsTeamData?.fleet?.name ?? currentTeam?.name ?? "";
  }

  const automationsRef = useRef<IPolicyAutomationsFieldsHandle>(null);
  const storedConditionalAccess =
    storedPolicy?.automation_type === "conditional_access";
  const [conditionalAccessOn, setConditionalAccessOn] = useState(
    storedConditionalAccess
  );
  useEffect(() => {
    setConditionalAccessOn(storedConditionalAccess);
  }, [storedConditionalAccess]);
  useEffect(() => {
    if (conditionalAccessOn) {
      setLastEditedQueryHidden(false);
    }
  }, [conditionalAccessOn, setLastEditedQueryHidden]);

  const {
    mutate: saveAutomations,
    isLoading: isSavingAutomations,
  } = useUpdatePolicyAutomations({
    policy: storedPolicy,
    onSuccess: () => {
      queryClient.invalidateQueries(["policy", policyIdForEdit]);
    },
    onError: (err) => {
      notify.error(getPolicyAutomationErrorMessage(err), { response: err });
    },
  });

  /* - Observer/Observer+ and Technicians cannot edit existing policies
     - Team users cannot edit inherited policies
    Reroute edit existing policy page (/:policyId/edit) to policy details page (/:policyId) */
  useEffect(() => {
    const isInheritedPolicy = isEditMode && storedPolicy?.fleet_id === null;

    const noEditPermissions =
      isTeamObserver ||
      isGlobalObserver ||
      isTeamTechnician ||
      isGlobalTechnician ||
      (!isOnGlobalTeam && isInheritedPolicy); // Team user viewing inherited policy

    if (
      !isStoredPolicyLoading && // Confirms teamId for storedQuery before RBAC reroute
      policyIdForEdit &&
      policyIdForEdit > 0 &&
      noEditPermissions
    ) {
      router.push(
        getPathWithQueryParams(PATHS.POLICY_DETAILS(policyIdForEdit), {
          fleet_id: teamIdForApi,
        })
      );
    }
  }, [
    policyIdForEdit,
    isEditMode,
    isStoredPolicyLoading,
    isTeamObserver,
    isGlobalObserver,
    isTeamTechnician,
    isGlobalTechnician,
    isOnGlobalTeam,
    storedPolicy?.fleet_id,
    router,
    teamIdForApi,
  ]);

  useEffect(() => {
    if (isNewTemplatePolicy) {
      setCompatiblePlatforms(lastEditedQueryBody);
    }
  }, []);

  // Compute compatibility once a policy loads. On-change updates happen
  // in onChangePolicySql; syntax validation runs on blur / submit, not on
  // every keystroke, so incomplete SQL doesn't flash "Syntax error".
  useEffect(() => {
    if (
      (policyIdForEdit && policyIdForEdit !== lastEditedQueryId) ||
      (isNewTemplatePolicy && !lastEditedQueryBody)
    ) {
      return;
    }
    setCompatiblePlatforms(lastEditedQueryBody);
    // Surface a syntax error in the stored policy as soon as it loads.
    if (lastEditedQueryBody?.trim()) {
      const { errors: loadErrors } = validateQuerySQL(lastEditedQueryBody);
      setErrors((prev) => ({ ...prev, query: loadErrors.query ?? undefined }));
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [policyIdForEdit, lastEditedQueryId, isNewTemplatePolicy]);

  const onLoad = (editor: Ace.Editor) => {
    editor.setOptions({
      enableLinking: true,
      enableMultiselect: false, // Disables command + click creating multiple cursors
    } as any);

    // @ts-expect-error
    // the string "linkClick" is not officially in the lib but we need it
    editor.on("linkClick", (data: EditorSession) => {
      const { type, value } = data.token;

      if (type === "osquery-token") {
        return onOsqueryTableSelect(value);
      }

      return false;
    });
  };

  const onChangePolicySql = (sqlString: string) => {
    setLastEditedQueryBody(sqlString);
    setCompatiblePlatforms(sqlString);
    resetAiAutofillData(); // Allows retry of AI autofill API if the SQL has changed
    // Clear any existing syntax error immediately on change — the 3s debounce
    // will re-add it if the query is still invalid once the user stops typing.
    if (errors.query) {
      setErrors({ ...errors, query: undefined });
    }
    debounceValidateSql(sqlString);
  };

  const onAddPatchAutomation = async () => {
    if (
      !storedPolicy?.patch_software?.software_title_id ||
      storedPolicy?.fleet_id == null
    ) {
      return;
    }
    setIsAddingAutomation(true);
    try {
      await policiesAPI.update(policyIdForEdit as number, {
        automation_type: "software",
        force_patch: true,
      });
      queryClient.invalidateQueries(["policy", policyIdForEdit]);
      notify.success("Automation added.");
    } catch (e) {
      notify.error("Couldn't set automation. Please try again.", {
        response: e,
      });
    } finally {
      setIsAddingAutomation(false);
    }
  };

  const promptSavePolicy = () => async (
    evt: React.MouseEvent<HTMLButtonElement>
  ) => {
    evt.preventDefault();

    if (isEditMode) {
      const nameInvalid = !lastEditedQueryName.trim();
      if (nameInvalid) {
        setErrors({ ...errors, name: "Enter a policy name" });
      }

      if (!isPatchPolicy) {
        const hasPlatform = isAnyPlatformSelected;
        setPlatformError(hasPlatform ? null : "Select at least one platform");
        setShowLabelsError(labelsRequired);
        if (nameInvalid || !hasPlatform || labelsRequired) {
          return;
        }
      } else if (nameInvalid) {
        return;
      }
    }

    // Capture + validate automation changes up front so an invalid selection
    // blocks the whole save before anything is persisted.
    let automations: IPolicyAutomationsPayload | undefined;
    if (isEditMode) {
      automations = automationsRef.current?.getAutomationsPayload();
      if (!automations && isPremiumTier && isPatchPolicy) {
        const patchFlags = getPatchPolicyFlags(patchOption, endUserExperience);
        // Like the loaded fields: manual patching keeps another automation
        // (e.g. a script) and its continuous setting.
        const keepsOtherAutomation =
          patchOption === "manual" &&
          storedPolicy?.automation_type !== "software";
        automations = {
          isValid: true,
          isDirty: true,
          policyUpdate: keepsOtherAutomation
            ? omit(patchFlags, "continuous_automations_enabled")
            : {
                automation_type: patchOption === "manual" ? null : "software",
                ...patchFlags,
              },
        };
      }
      if (automations && !automations.isValid) {
        return;
      }
    }

    // The core update (onUpdate) and the automations update both PATCH the policy.
    // We `await` the core update before firing the automations one so the
    // automations write is always the LAST write to the policy. This matters
    // for patch policies, where the backend re-links install_software to
    // patch_software whenever a patch policy is updated.
    // The core PATCH lands before the automations PATCH, and the backend
    // validates hidden against the stored conditional access value, so turning
    // conditional access off has to travel with the core update or hidden is
    // rejected.
    const disablesConditionalAccess =
      storedPolicy?.automation_type === "conditional_access" &&
      !!automations?.policyUpdate &&
      automations.policyUpdate.automation_type !== "conditional_access";
    const persistAutomations = () => {
      if (
        automations?.isDirty &&
        automations.policyUpdate &&
        !disablesConditionalAccess
      ) {
        saveAutomations({ policyUpdate: automations.policyUpdate });
      }
    };

    if (isPatchPolicy && isEditMode) {
      // Patch policies: only send editable fields, not query/platform
      const payload: IPolicyFormData = {
        name: lastEditedQueryName,
        description: lastEditedQueryDescription,
        resolution: lastEditedQueryResolution,
      };
      if (isPremiumTier) {
        payload.critical = lastEditedQueryCritical;
        payload.hidden = lastEditedQueryHidden;
        if (disablesConditionalAccess) {
          Object.assign(payload, automations?.policyUpdate);
        }
      }
      await onUpdate(payload);
      persistAutomations();
      return;
    }

    // Empty-query check: surface the inline error and return. Save stays
    // enabled per Fleet's form validation pattern; only this guard prevents
    // the submit.
    if (!lastEditedQueryBody?.trim()) {
      setErrors({ ...errors, query: EMPTY_QUERY_ERR });
      return;
    }

    const selectedPlatforms = getSelectedPlatforms();
    const newPlatformString = selectedPlatforms.join(
      ","
    ) as CommaSeparatedPlatformString;

    if (!isEditMode) {
      // Seed the save modal with the query's compatible platforms, mirroring
      // the "new report" flow in EditQueryForm.handleSaveQuery. Without this,
      // the modal opens with every platform unchecked because new policies
      // have no platform selector on the page.
      const compatiblePlatforms = platformCompatibility.getCompatiblePlatforms();
      // usePlatformSelector re-applies platformContext whenever it changes, so
      // set it to the seed too, not to the previous modal's selection.
      // null, not "": "" means "check all four" there.
      setLastEditedQueryPlatform(
        (compatiblePlatforms.join(",") as CommaSeparatedPlatformString) || null
      );
      platformSelector.setSelectedPlatforms(compatiblePlatforms);
      setIsSaveNewPolicyModalOpen(true);
    } else {
      if (!defaultPolicy) {
        // Empty string in platformContext is a legacy "no restriction → check
        // all four" signal in usePlatformSelector. Persist null so clicking
        // Save with zero platforms doesn't flip to "all platforms".
        setLastEditedQueryPlatform(newPlatformString || null);
      }
      const payload: IPolicyFormData = {
        name: lastEditedQueryName,
        description: lastEditedQueryDescription,
        query: lastEditedQueryBody,
        resolution: lastEditedQueryResolution,
        platform: newPlatformString,
      };
      if (isPremiumTier) {
        Object.assign(payload, getLabelsPayload());
        payload.critical = lastEditedQueryCritical;
        payload.hidden = lastEditedQueryHidden;
        if (disablesConditionalAccess) {
          Object.assign(payload, automations?.policyUpdate);
        }
      }
      await onUpdate(payload);
      persistAutomations();
    }
  };

  const renderLabelComponent = (): JSX.Element | null => {
    return (
      <div className={`${baseClass}__sql-editor-label-actions`}>
        {showOpenSchemaActionText && (
          <Button
            variant="subdued"
            onClick={onOpenSchemaSidebar}
            icon="info"
            iconPosition="right"
          >
            Schema
          </Button>
        )}
        {!policyIdForEdit && (
          // only when creating a new policy
          <CustomLink
            text="Examples"
            url={`${LEARN_MORE_ABOUT_BASE_LINK}/policy-templates`}
            newTab
          />
        )}
      </div>
    );
  };

  const renderName = () => {
    if (isEditMode) {
      return (
        <InputField
          name="policy-name"
          label="Name"
          placeholder="Add name here"
          value={lastEditedQueryName}
          error={errors && errors.name}
          onChange={(value: string) => setLastEditedQueryName(value)}
          onFocus={() => {
            if (errors.name) {
              setErrors({ ...errors, name: undefined });
            }
          }}
          onBlur={() => {
            const trimmed = lastEditedQueryName.trim();
            setLastEditedQueryName(trimmed);
            if (!trimmed) {
              setErrors({ ...errors, name: "Enter a policy name" });
            }
          }}
          disabled={gitOpsModeEnabled}
          inputOptions={{ maxLength: MAX_ENTITY_CHAR_LENGTH }}
        />
      );
    }

    return (
      <h1
        className={`${baseClass}__policy-name ${baseClass}__policy-name--new no-hover`}
      >
        New policy
      </h1>
    );
  };

  const renderDescription = () => {
    if (isEditMode) {
      return (
        <InputField
          name="policy-description"
          label="Description"
          placeholder="Add description here."
          value={lastEditedQueryDescription}
          type="textarea"
          helpText="How does this policy's failure put the organization at risk?"
          onChange={(value: string) => setLastEditedQueryDescription(value)}
          disabled={gitOpsModeEnabled}
        />
      );
    }

    return null;
  };

  const renderResolution = () => {
    if (isEditMode) {
      return (
        <InputField
          name="policy-resolution"
          label="Resolution"
          placeholder="Add resolution here."
          value={lastEditedQueryResolution}
          type="textarea"
          helpText="If this policy fails, what should the end user expect?"
          onChange={(value: string) => setLastEditedQueryResolution(value)}
          disabled={gitOpsModeEnabled}
        />
      );
    }

    return null;
  };

  const renderPlatformCompatibility = () => {
    if (
      isEditMode &&
      (isStoredPolicyLoading || policyIdForEdit !== lastEditedQueryId)
    ) {
      return null;
    }

    return platformCompatibility.render();
  };

  const renderCriticalPolicy = () => {
    return (
      <div className={`${baseClass}__critical-checkbox-wrapper`}>
        <Checkbox
          name="critical-policy"
          className="critical-policy"
          onChange={(value: boolean) => setLastEditedQueryCritical(value)}
          value={lastEditedQueryCritical}
          disabled={gitOpsModeEnabled}
        >
          <TooltipWrapper
            tipContent={
              <>
                If automations are turned on, this information is included. If
                Okta conditional access is configured, end users can never
                bypass critical policies.
              </>
            }
          >
            Critical
          </TooltipWrapper>
        </Checkbox>
      </div>
    );
  };

  const renderHiddenPolicy = () => {
    return (
      <div className={`${baseClass}__hidden-checkbox-wrapper`}>
        <Checkbox
          name="hidden-policy"
          className="hidden-policy"
          onChange={(value: boolean) => setLastEditedQueryHidden(value)}
          value={lastEditedQueryHidden}
          disabled={gitOpsModeEnabled || conditionalAccessOn}
        >
          <TooltipWrapper
            tipContent={
              conditionalAccessOn
                ? "This setting is not compatible with the conditional access automation."
                : "Does not require action from the end user and is hidden in Fleet Desktop."
            }
          >
            Hide from end user
          </TooltipWrapper>
        </Checkbox>
      </div>
    );
  };

  const renderPolicyFleetName = () => {
    if (isFreeTier) return null;

    // In edit mode, the displayed Fleet must reflect the policy's actual
    // owner, not the URL/navigation context: a user can land here by clicking
    // an inherited (global) policy from a team's policy list, in which case
    // currentTeam reflects the team URL, not the policy's true Fleet.
    let fleetName: string | undefined;
    if (isEditMode) {
      if (storedPolicy?.fleet_id === null) {
        fleetName = APP_CONTEXT_ALL_TEAMS_SUMMARY.name;
      } else if (storedPolicy?.fleet_id === 0) {
        fleetName = APP_CONTEXT_NO_TEAM_SUMMARY.name;
      } else {
        fleetName = currentTeam?.name;
      }
    } else {
      fleetName = currentTeam?.name;
    }

    if (!fleetName) return null;

    return isEditMode ? (
      <p className={`${baseClass}__fleet-name`}>
        Editing policy for <strong>{fleetName}</strong>.
      </p>
    ) : (
      <p className={`${baseClass}__fleet-name`}>
        Creating a new policy for <strong>{fleetName}</strong>.
      </p>
    );
  };

  const renderPolicyForm = () => {
    // Save stays enabled for any client-side validation error (name, platforms,
    // labels, empty or invalid query) — click reveals the inline errors via
    // promptSavePolicy, matching Fleet's form validation pattern.
    const disableSaveFormErrors = isAddingAutomation;

    // Single source of truth: patchOptions renders inside this block (patchSlot)
    // when shown, and standalone otherwise — the two must stay exact complements.
    const showAutomationsBlock =
      isEditMode && !!storedPolicy && !!automationsConfig;

    // Patch radios for patch policies (Premium). Rendered inside the Automations
    // block via patchSlot when it's shown, or standalone before the automations
    // config loads so the option stays settable.
    const patchOptions = isEditMode && isPremiumTier && isPatchPolicy && (
      <div className="form-field">
        <div className="form-field__label">Patch</div>
        <GitOpsModeTooltipWrapper
          renderChildren={(disableChildren) => (
            <PatchOptionSelector
              patchOption={patchOption}
              onSelectPatchOption={(next) => {
                setPatchOption(next);
                setEndUserExperience(
                  getNextEndUserExperience(
                    next,
                    endUserExperience,
                    storedPolicy?.platform
                  )
                );
              }}
              platform={storedPolicy?.platform}
              endUserExperience={endUserExperience}
              onSelectEndUserExperience={setEndUserExperience}
              fleetId={automationsTeamId}
              disabled={disableChildren}
            />
          )}
        />
      </div>
    );

    return (
      <>
        <form className={`${baseClass}__wrapper`} autoComplete="off">
          {isEditMode ? (
            <div className={`${baseClass}__page-header`}>
              <h1 className={`${baseClass}__page-title`}>Edit policy</h1>
              {renderPolicyFleetName()}
            </div>
          ) : (
            <div className={`${baseClass}__title-bar`}>
              <div className={`${baseClass}__policy-name-fleet-name`}>
                {renderName()}
                {renderPolicyFleetName()}
              </div>
            </div>
          )}
          {isEditMode && renderName()}
          {renderDescription()}
          {renderResolution()}
          {isEditMode &&
            !isPatchPolicy &&
            platformSelector.render(platformError)}
          {isEditMode && isPremiumTier && !isPatchPolicy && (
            <TargetLabelSelector
              {...selectorProps}
              className={`${baseClass}__target`}
              emptyStateDescription={POLICY_TARGET_EMPTY_STATE_DESCRIPTION}
              onAddLabel={() => router.push(PATHS.LABEL_NEW_DYNAMIC)}
              disableOptions={gitOpsModeEnabled}
              labelsError={labelsError}
            />
          )}
          {showAutomationsBlock && (
            <div className={`${baseClass}__automation`}>
              {!(isPremiumTier && isPatchPolicy) && (
                <PatchAutomationCta
                  storedPolicy={storedPolicy}
                  canEditPolicy={isEditMode}
                  onAddAutomation={onAddPatchAutomation}
                  isAddingAutomation={isAddingAutomation}
                />
              )}
              <PolicyAutomationsFields
                key={storedPolicy.updated_at}
                ref={automationsRef}
                policy={storedPolicy}
                isGlobalPolicy={isGlobalPolicy}
                teamIdForApi={automationsTeamId}
                automationsConfig={automationsConfig}
                globalConfig={config ?? undefined}
                fleetName={automationsFleetName}
                patchOption={
                  isPremiumTier && isPatchPolicy ? patchOption : undefined
                }
                endUserExperience={
                  isPremiumTier && isPatchPolicy ? endUserExperience : undefined
                }
                patchSlot={patchOptions}
                selectedPlatforms={getSelectedPlatforms()}
                onConditionalAccessChange={setConditionalAccessOn}
              />
            </div>
          )}
          {!showAutomationsBlock && patchOptions}
          {isEditMode &&
            isPremiumTier &&
            !isPatchPolicy &&
            renderCriticalPolicy()}
          {isEditMode && isPremiumTier && renderHiddenPolicy()}
          <SQLEditor
            value={lastEditedQueryBody}
            error={errors.query}
            label="Query"
            labelActionComponent={
              isPatchPolicy ? (
                <TooltipWrapper
                  tipContent="Query is read-only for patch policies."
                  position="top"
                  underline={false}
                  showArrow
                  tipOffset={12}
                >
                  <Icon name="info" />
                </TooltipWrapper>
              ) : (
                renderLabelComponent()
              )
            }
            name="query editor"
            onLoad={onLoad}
            wrapperClassName={`${baseClass}__text-editor-wrapper form-field`}
            onChange={onChangePolicySql}
            onBlur={() => validateSqlOnBlur(lastEditedQueryBody)}
            handleSubmit={promptSavePolicy}
            wrapEnabled
            focus={!isEditMode}
            readOnly={isPatchPolicy}
          />
          {renderPlatformCompatibility()}
          {renderLiveQueryWarning()}
          <div className="button-wrap">
            <GitOpsModeTooltipWrapper
              renderChildren={(disableChildren) => (
                <Button
                  onClick={promptSavePolicy()}
                  disabled={disableSaveFormErrors || disableChildren}
                  className="save-loading"
                  isLoading={isUpdatingPolicy || isSavingAutomations}
                >
                  Save
                </Button>
              )}
            />
            <TooltipWrapper
              tipContent={
                disabledLiveQuery ? (
                  <>Live reports are disabled in organization settings.</>
                ) : (
                  <>
                    Select the platforms this policy will be checked on to save
                    or run the policy.
                  </>
                )
              }
              disableTooltip={
                (!isEditMode || isAnyPlatformSelected) && !disabledLiveQuery
              }
              underline={false}
              showArrow
              position="top"
            >
              <span className={`${baseClass}__button-wrap--tooltip`}>
                <Button
                  onClick={goToSelectTargets}
                  disabled={
                    isAddingAutomation ||
                    (isEditMode && !isAnyPlatformSelected) ||
                    disabledLiveQuery
                  }
                  variant="secondary"
                  icon="run"
                  iconPosition="right"
                >
                  Run policy
                </Button>
              </span>
            </TooltipWrapper>
          </div>
        </form>
        {isSaveNewPolicyModalOpen && (
          <SaveNewPolicyModal
            baseClass={baseClass}
            queryValue={lastEditedQueryBody}
            onCreatePolicy={onCreatePolicy}
            setIsSaveNewPolicyModalOpen={setIsSaveNewPolicyModalOpen}
            backendValidators={backendValidators}
            platformSelector={platformSelector}
            isUpdatingPolicy={isUpdatingPolicy}
            aiFeaturesDisabled={aiFeaturesDisabled}
            isFetchingAutofillDescription={isFetchingAutofillDescription}
            isFetchingAutofillResolution={isFetchingAutofillResolution}
            onClickAutofillDescription={onClickAutofillDescription}
            onClickAutofillResolution={onClickAutofillResolution}
            isGlobalPolicy={isGlobalPolicy}
            policyTeamId={automationsTeamId}
            automationsConfig={automationsConfig}
            globalConfig={config ?? undefined}
            fleetName={automationsFleetName}
            router={router}
          />
        )}
      </>
    );
  };

  if (isStoredPolicyLoading) {
    return <Spinner />;
  }

  return renderPolicyForm();
};

export default PolicyForm;
