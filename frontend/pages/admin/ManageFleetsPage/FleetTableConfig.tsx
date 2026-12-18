import React from "react";

import ActionsDropdown from "components/ActionsDropdown";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import {
  createFleetColumnHelper,
  LinkCell,
  TextCell,
  TooltipTruncatedTextCell,
} from "components/Table";
import type { FleetColumnDef } from "components/Table";
import { IDropdownOption } from "interfaces/dropdownOption";
import { ITeam as IFleet } from "interfaces/team";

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
      cell: ({ getValue }) => (
        <LinkCell
          className="w400"
          value={<TooltipTruncatedTextCell value={getValue()} />}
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

export const generateDataSet = (fleets: IFleet[]): IFleetTableData[] =>
  Object.values(fleets).map((fleet) => ({
    description: fleet.description,
    name: fleet.name,
    host_count: fleet.host_count,
    user_count: fleet.user_count,
    actions: generateActionDropdownOptions(),
    id: fleet.id,
  }));
