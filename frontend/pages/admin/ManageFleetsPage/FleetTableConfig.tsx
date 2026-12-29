import React from "react";

import ActionsDropdown from "components/ActionsDropdown";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import { createFleetColumnHelper, LinkCell, TextCell } from "components/Table";
import type { FleetColumnDef } from "components/Table";
import { IDropdownOption } from "interfaces/dropdownOption";
import { ITeam as IFleet } from "interfaces/team";
import PATHS from "router/paths";

export interface IFleetTableData extends IFleet {
  actions: IDropdownOption[];
}

const helper = createFleetColumnHelper<IFleetTableData>();

export const generateFleetsColumns = (
  actionSelectHandler: (value: string, fleet: IFleet) => void
): FleetColumnDef<IFleetTableData>[] =>
  helper.columns([
    helper.accessor("name", {
      header: "Name",
      enableSorting: false,
      // Cell-level nav: name links; Actions dropdown owns its column.
      cell: ({ getValue, row }) => (
        <LinkCell
          path={PATHS.FLEET_DETAILS_USERS(row.original.id)}
          value={getValue()}
          className="w400"
          tooltipTruncate
        />
      ),
    }),
    helper.accessor("host_count", {
      header: "Hosts",
      enableSorting: false,
      cell: ({ getValue }) => <TextCell value={getValue()} />,
    }),
    helper.accessor("user_count", {
      header: "Users",
      enableSorting: false,
      cell: ({ getValue }) => <TextCell value={getValue()} />,
    }),
    helper.display({
      id: "actions",
      header: "",
      cell: ({ row }) => (
        <GitOpsModeTooltipWrapper
          position="left"
          renderChildren={(disableChildren) => (
            <div
              className={
                disableChildren
                  ? "disabled-by-gitops-mode fleet-actions-wrapper"
                  : "fleet-actions-wrapper"
              }
            >
              <ActionsDropdown
                options={row.original.actions}
                onChange={(value: string) =>
                  actionSelectHandler(value, row.original)
                }
                placeholder="Actions"
                disabled={disableChildren}
                variant="secondary"
              />
            </div>
          )}
        />
      ),
    }),
  ]);

const generateActionDropdownOptions = (): IDropdownOption[] => [
  { label: "Rename", disabled: false, value: "rename" },
  { label: "Delete", disabled: false, value: "delete" },
];

// Sort by lowercased name before pagination slices the list; mirrors the
// legacy TableContainer's comparator so first-load ordering and page
// membership stay stable regardless of API response order. Intentionally NOT
// localeCompare: locale-aware collation reorders diacritics (`Éclair` sorts
// before `Zoo` in most locales, after under the lowercased-string compare).
export const generateDataSet = (fleets: IFleet[]): IFleetTableData[] =>
  [...fleets]
    .sort((a, b) => {
      const aLower = a.name.toLowerCase();
      const bLower = b.name.toLowerCase();
      if (aLower < bLower) return -1;
      if (aLower > bLower) return 1;
      return 0;
    })
    .map((fleet) => ({
      ...fleet,
      actions: generateActionDropdownOptions(),
    }));
