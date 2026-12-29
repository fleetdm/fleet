import React from "react";

import Button from "components/buttons/Button";
import CopyButton from "components/buttons/CopyButton";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import { HumanTimeDiffWithDateTip } from "components/HumanTimeDiffWithDateTip";
import {
  createFleetColumnHelper,
  HeaderCell,
  TooltipTruncatedTextCell,
} from "components/Table";
import type { FleetColumnDef } from "components/Table";
import { ICustomHostVital } from "interfaces/custom_host_vitals";

export const getTokenFromVitalId = (id: number): string =>
  `$FLEET_HOST_VITAL_${id}`;

interface IGenerateColumnsArgs {
  canEdit: boolean;
  onEdit: (vital: ICustomHostVital) => void;
  onDelete: (vital: ICustomHostVital) => void;
}

const helper = createFleetColumnHelper<ICustomHostVital>();

export const generateCustomHostVitalsColumns = ({
  canEdit,
  onEdit,
  onDelete,
}: IGenerateColumnsArgs): FleetColumnDef<ICustomHostVital>[] =>
  helper.columns([
    helper.accessor("name", {
      header: ({ column }) => (
        <HeaderCell
          value="Name"
          isSortedDesc={column.getIsSorted() === "desc"}
        />
      ),
      cell: ({ getValue }) => (
        <TooltipTruncatedTextCell value={getValue()} className="w250" />
      ),
      // Name uses the default "textCaseSensitive" sortFn + tie-breaker.
    }),
    helper.accessor("id", {
      header: "Variable",
      enableSorting: false,
      cell: ({ row }) => (
        <TooltipTruncatedTextCell
          value={getTokenFromVitalId(row.original.id)}
          className="w400"
        />
      ),
    }),
    helper.accessor("updated_at", {
      header: "Updated",
      enableSorting: false,
      cell: ({ getValue }) => (
        <HumanTimeDiffWithDateTip timeString={getValue()} />
      ),
    }),
    helper.display({
      id: "actions",
      header: "",
      cell: ({ row }) => {
        const vital = row.original;
        return (
          <div className="custom-host-vitals-tab__actions">
            <CopyButton
              copyText={getTokenFromVitalId(vital.id)}
              variant="secondary"
              size="small"
              ariaLabel={`Copy ${vital.name}`}
              tooltip="Copy the variable"
            />
            {/* In GitOps mode edit/delete are shown but disabled with the
                standard GitOps tooltip (matching the "Add vital" button), since
                custom host vitals are then managed via the config file. */}
            {canEdit && (
              <GitOpsModeTooltipWrapper
                position="top"
                fixedPositionStrategy
                renderChildren={(disableChildren) => (
                  <div className="custom-host-vitals-tab__actions">
                    <Button
                      variant="secondary"
                      size="small"
                      icon="pencil"
                      disabled={disableChildren}
                      onClick={() => onEdit(vital)}
                      ariaLabel={`Edit ${vital.name}`}
                    />
                    <Button
                      variant="secondary"
                      size="small"
                      icon="trash"
                      disabled={disableChildren}
                      onClick={() => onDelete(vital)}
                      ariaLabel={`Delete ${vital.name}`}
                    />
                  </div>
                )}
              />
            )}
          </div>
        );
      },
    }),
  ]);

export default generateCustomHostVitalsColumns;
