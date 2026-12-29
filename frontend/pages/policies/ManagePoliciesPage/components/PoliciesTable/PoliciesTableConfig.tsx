import classnames from "classnames";
import { millisecondsToHours, millisecondsToMinutes } from "date-fns";
import React from "react";

import CriticalPolicyBadge from "components/CriticalPolicyBadge";
import Graphic from "components/Graphic";
import HiddenPolicyBadge from "components/HiddenPolicyBadge";
import Icon from "components/Icon";
import { PATCH_TOOLTIP_CONTENT } from "components/SoftwareInstallPolicyBadges/SoftwareInstallPolicyBadges";
import {
  createFleetColumnHelper,
  HeaderCell,
  LinkCell,
  TooltipTruncatedTextCell,
} from "components/Table";
import type { FleetColumnDef } from "components/Table";
// Pass/fail count cells link to hosts-filtered-by-policy, which is a different
// destination than the Name cell's policy details link; kept as the legacy
// LinkCell to isolate them from the new Table's cell-level link pattern.
import LegacyLinkCell from "components/TableContainer/DataTable/LinkCell/LinkCell";
import PlatformCell from "components/TableContainer/DataTable/PlatformCell";
import Tag from "components/Tag";
import TooltipWrapper from "components/TooltipWrapper";
import {
  CommaSeparatedPlatformString,
  isQueryablePlatform,
} from "interfaces/platform";
import { IPolicyStats, OtherAutomationType } from "interfaces/policy";
import SoftwareIcon from "pages/SoftwarePage/components/icons/SoftwareIcon";
import PATHS from "router/paths";
import { DEFAULT_EMPTY_CELL_VALUE, PolicyResponse } from "utilities/constants";
import { getPathWithQueryParams } from "utilities/url";

import { getAutomationsForPolicy, IAutomationData } from "../../helpers";
import PassingColumnHeader from "../PassingColumnHeader";

const AUTOMATION_ICON_RENDERERS: Record<
  IAutomationData["type"],
  (args: { name: string; iconName?: string; iconUrl?: string }) => JSX.Element
> = {
  software: ({ name, iconName, iconUrl }) => (
    <span className="automations__software-icon">
      <SoftwareIcon name={iconName ?? name} url={iconUrl} size="small" />
    </span>
  ),
  script: ({ name }) => (
    <Graphic
      name={name.toLowerCase().endsWith(".sh") ? "file-sh" : "file-ps1"}
      className="scale-40-24"
    />
  ),
  profile: () => (
    <Graphic name="file-configuration-profile" className="scale-40-24" />
  ),
  calendar: () => <Graphic name="calendar" />,
  conditional_access: () => <Graphic name="lock" />,
  other: () => <Icon name="settings" />,
};

interface IEditableAutomationsCellProps {
  ariaLabel: string;
  onEdit: () => void;
  className?: string;
  children: React.ReactNode;
}

const EditableAutomationsCell = ({
  ariaLabel,
  onEdit,
  className,
  children,
}: IEditableAutomationsCellProps): JSX.Element => {
  const handleKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (e.key === "Enter" || e.key === " ") {
      e.preventDefault();
      onEdit();
    }
  };

  return (
    <div
      role="button"
      tabIndex={0}
      className={classnames("automations__cell-content", className)}
      onClick={onEdit}
      onKeyDown={handleKeyDown}
      aria-label={ariaLabel}
    >
      {children}
      <span className="automations__edit-button" aria-hidden="true">
        <Icon name="pencil" />
      </span>
    </div>
  );
};

interface IAutomationsCellProps {
  policy: IPolicyStats;
  otherAutomationType?: OtherAutomationType;
  inheritedOtherAutomationType?: OtherAutomationType;
  onOpenManageAutomationsModal?: (policy: IPolicyStats) => void;
}

const AutomationsCell = ({
  policy,
  otherAutomationType,
  inheritedOtherAutomationType,
  onOpenManageAutomationsModal,
}: IAutomationsCellProps): JSX.Element => {
  const automations = getAutomationsForPolicy(
    policy,
    policy.fleet_id === null
      ? inheritedOtherAutomationType
      : otherAutomationType
  );
  const canEdit = !!onOpenManageAutomationsModal;
  const handleEdit = () => onOpenManageAutomationsModal?.(policy);

  const renderAutomationIcon = (automation: IAutomationData) =>
    AUTOMATION_ICON_RENDERERS[automation.type]({
      name: automation.name,
      iconName:
        automation.type === "software" ? automation.iconName : undefined,
      iconUrl: automation.iconUrl ?? undefined,
    });

  const isEmpty = automations.length === 0;

  const getContent = (): { label: string; node: React.ReactNode } => {
    if (isEmpty) {
      return {
        label: "Add automation",
        node: (
          <span className="automations__name">{DEFAULT_EMPTY_CELL_VALUE}</span>
        ),
      };
    }
    if (automations.length === 1) {
      const a = automations[0];
      return {
        label: `Edit automation: ${a.name}`,
        node: (
          <TooltipTruncatedTextCell
            prefix={renderAutomationIcon(a)}
            value={a.name}
            className="automations__name"
          />
        ),
      };
    }
    return {
      label: "Edit automations",
      node: (
        <TooltipWrapper
          className="automations__count"
          position="top"
          underline={false}
          fixedPositionStrategy
          tipOffset={8}
          tipContent={automations.map(({ name }) => name).join(", ")}
          showArrow
        >
          {automations.length} automations
        </TooltipWrapper>
      ),
    };
  };

  const { label, node } = getContent();

  if (!canEdit) {
    return (
      <span
        className={classnames(
          "automations__cell-content",
          "automations__cell-content--readonly",
          { "automations__cell-content--none": isEmpty }
        )}
      >
        {node}
      </span>
    );
  }

  return (
    <EditableAutomationsCell
      ariaLabel={label}
      onEdit={handleEdit}
      className={classnames({ "automations__cell-content--none": isEmpty })}
    >
      {node}
    </EditableAutomationsCell>
  );
};

const getPolicyRefreshTime = (ms: number): string => {
  const seconds = ms / 1000;
  if (seconds < 60) return `${seconds} seconds`;
  if (seconds < 3600) {
    const minutes = millisecondsToMinutes(ms);
    return `${minutes} minute${minutes > 1 ? "s" : ""}`;
  }
  const hours = millisecondsToHours(ms);
  return `${hours} hour${hours > 1 ? "s" : ""}`;
};

const getPendingTooltip = (osqueryPolicyMs: number): JSX.Element => (
  <>
    Fleet is collecting policy results. Try again
    <br />
    in about {getPolicyRefreshTime(osqueryPolicyMs)} as the system catches up.
  </>
);

// ─── Column definitions (v9 shape via Fleet's features-aware helper) ─
const helper = createFleetColumnHelper<IPolicyStats>();

// HeaderCell's tri-state: undefined = unsorted (no arrow), false = asc,
// true = desc. `getIsSorted() === "desc"` collapses unsorted + asc into
// `false`, so unsorted columns light up ascending arrows.
const sortedDesc = (sorted: "asc" | "desc" | false): boolean | undefined => {
  if (sorted === "desc") return true;
  if (sorted === "asc") return false;
  return undefined;
};

interface IGenerateColumnsArgs {
  selectedTeamId?: number | null;
  otherAutomationType?: OtherAutomationType;
  inheritedOtherAutomationType?: OtherAutomationType;
  onOpenManageAutomationsModal?: (policy: IPolicyStats) => void;
  isPremiumTier?: boolean;
  isPrimoMode?: boolean;
}

export const generatePoliciesColumns = ({
  selectedTeamId,
  otherAutomationType,
  inheritedOtherAutomationType,
  onOpenManageAutomationsModal,
  isPremiumTier,
  isPrimoMode,
}: IGenerateColumnsArgs): FleetColumnDef<IPolicyStats>[] => {
  const viewingTeamPolicies = selectedTeamId !== -1;

  return helper.columns([
    helper.accessor("name", {
      header: ({ column }) => (
        <HeaderCell
          value="Name"
          isSortedDesc={sortedDesc(column.getIsSorted())}
        />
      ),
      cell: ({ getValue, row }) => {
        const { critical, hidden, fleet_id, type } = row.original;
        const value = getValue();
        const showInheritedTag =
          viewingTeamPolicies && fleet_id === null && !isPrimoMode;
        const suffix = (
          <>
            {isPremiumTier && critical && <CriticalPolicyBadge />}
            {isPremiumTier && hidden && <HiddenPolicyBadge />}
            {type === "patch" && (
              <Tag tooltip={PATCH_TOOLTIP_CONTENT} size="small">
                Patch
              </Tag>
            )}
            {showInheritedTag && (
              <Tag tooltip="This policy runs on all hosts." size="small">
                Inherited
              </Tag>
            )}
          </>
        );
        // Cell-level nav: name links; Automations column has its own click targets.
        const detailsPath = getPathWithQueryParams(
          PATHS.POLICY_DETAILS(row.original.id),
          {
            fleet_id:
              fleet_id ?? (selectedTeamId !== -1 ? selectedTeamId : null),
          }
        );
        return (
          <LinkCell
            path={detailsPath}
            value={value}
            suffix={suffix}
            className="w250"
            tooltipTruncate
          />
        );
      },
      // Name column keeps the default "textCaseSensitive" sortFn + tie-breaker.
    }),
    helper.accessor("platform", {
      header: "Targeted platforms",
      enableSorting: false,
      cell: ({ getValue }) => {
        const platforms = (getValue() as CommaSeparatedPlatformString)
          .split(",")
          .map((s) => s.trim())
          .filter(isQueryablePlatform);
        return <PlatformCell platforms={platforms} />;
      },
    }),
    helper.display({
      id: "automations",
      header: "Automation",
      cell: ({ row }) => (
        <AutomationsCell
          policy={row.original}
          otherAutomationType={otherAutomationType}
          inheritedOtherAutomationType={inheritedOtherAutomationType}
          onOpenManageAutomationsModal={onOpenManageAutomationsModal}
        />
      ),
    }),
    helper.accessor("passing_host_count", {
      header: ({ column }) => (
        <HeaderCell
          value={<PassingColumnHeader isPassing />}
          isSortedDesc={sortedDesc(column.getIsSorted())}
        />
      ),
      cell: ({ getValue, row }) => {
        const { has_run, id, next_update_ms } = row.original;
        const value = getValue();
        if (!has_run) {
          return (
            <div className="policy-has-not-run">
              <TooltipWrapper
                tooltipClass="policy-has-not-run-tooltip"
                position="top"
                underline={false}
                fixedPositionStrategy
                tipOffset={8}
                tipContent={getPendingTooltip(next_update_ms)}
              >
                ---
              </TooltipWrapper>
            </div>
          );
        }
        return (
          <LegacyLinkCell
            value={`${value} host${value.toString() === "1" ? "" : "s"}`}
            path={getPathWithQueryParams(PATHS.MANAGE_HOSTS, {
              policy_id: id,
              policy_response: PolicyResponse.PASSING,
              fleet_id: selectedTeamId,
            })}
          />
        );
      },
    }),
    helper.accessor("failing_host_count", {
      header: ({ column }) => (
        <HeaderCell
          value={<PassingColumnHeader isPassing={false} />}
          isSortedDesc={sortedDesc(column.getIsSorted())}
        />
      ),
      cell: ({ getValue, row }) => {
        const { has_run, id, next_update_ms } = row.original;
        const value = getValue();
        if (!has_run) {
          return (
            <div className="policy-has-not-run">
              <TooltipWrapper
                tooltipClass="policy-has-not-run-tooltip"
                position="top"
                underline={false}
                fixedPositionStrategy
                tipOffset={8}
                tipContent={getPendingTooltip(next_update_ms)}
              >
                ---
              </TooltipWrapper>
            </div>
          );
        }
        return (
          <LegacyLinkCell
            value={`${value} host${value.toString() === "1" ? "" : "s"}`}
            path={getPathWithQueryParams(PATHS.MANAGE_HOSTS, {
              policy_id: id,
              policy_response: PolicyResponse.FAILING,
              fleet_id: selectedTeamId,
            })}
          />
        );
      },
      sortFn: "basic", // numeric column
    }),
  ]);
};

// ─── Data transform (unchanged — annotates has_run and next_update_ms) ─

const nextPolicyUpdateMs = (
  policyItemUpdatedAtMs: Date,
  nextHostCountUpdateMs: number,
  hostCountUpdateIntervalMs: number,
  osqueryPolicyMs: number
) => {
  let timeFromPolicyItemUpdateToNextHostCountUpdateMs =
    Date.now() - policyItemUpdatedAtMs.getTime() + nextHostCountUpdateMs;
  let additionalUpdateTimeMs = 0;
  while (timeFromPolicyItemUpdateToNextHostCountUpdateMs <= osqueryPolicyMs) {
    additionalUpdateTimeMs += hostCountUpdateIntervalMs;
    timeFromPolicyItemUpdateToNextHostCountUpdateMs += hostCountUpdateIntervalMs;
  }
  return nextHostCountUpdateMs + additionalUpdateTimeMs;
};

export const generateDataSet = (
  policiesList: IPolicyStats[] = [],
  osquery_policy?: number
): IPolicyStats[] => {
  // Server handles sorting now; no pre-sort here.
  let osqueryPolicyMs = 0;
  const policiesThatHaveRunHostCountUpdatedAt =
    policiesList.find((p) => !!p.host_count_updated_at)
      ?.host_count_updated_at || "";
  const hostCountUpdateIntervalMs = 60 * 60 * 1000;
  const hostCountUpdatedAtDate = policiesThatHaveRunHostCountUpdatedAt
    ? new Date(policiesThatHaveRunHostCountUpdatedAt)
    : new Date(Date.now() - hostCountUpdateIntervalMs);
  if (osquery_policy) {
    osqueryPolicyMs = osquery_policy / 1000000;
  }
  const nextHostCountUpdateMs =
    hostCountUpdateIntervalMs -
    (policiesThatHaveRunHostCountUpdatedAt
      ? (Date.now() - hostCountUpdatedAtDate.getTime()) %
        hostCountUpdateIntervalMs
      : 0);

  policiesList.forEach((policyItem) => {
    policyItem.has_run = !!policyItem.host_count_updated_at;
    if (!policyItem.has_run) {
      policyItem.next_update_ms = nextPolicyUpdateMs(
        new Date(policyItem.updated_at),
        nextHostCountUpdateMs,
        hostCountUpdateIntervalMs,
        osqueryPolicyMs
      );
    }
  });

  return policiesList;
};

export { nextPolicyUpdateMs };
