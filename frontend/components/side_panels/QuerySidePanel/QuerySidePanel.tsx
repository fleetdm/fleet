import React from "react";

import CustomLink from "components/CustomLink";
import FleetMarkdown from "components/FleetMarkdown";
import DropdownWrapper from "components/forms/fields/DropdownWrapper";
import { CustomOptionType } from "components/forms/fields/DropdownWrapper/DropdownWrapper";
import Icon from "components/Icon/Icon";
import { IOsQueryTable } from "interfaces/osquery_table";
import { osqueryTableNames } from "utilities/osquery_tables";

import EventedTableTag from "./EventedTableTag";
import QueryTableColumns from "./QueryTableColumns";
import QueryTableExample from "./QueryTableExample";
import QueryTableNotes from "./QueryTableNotes";
import QueryTablePlatforms from "./QueryTablePlatforms";

interface IQuerySidePanel {
  selectedOsqueryTable: IOsQueryTable;
  onOsqueryTableSelect: (tableName: string) => void;
  onClose: () => void;
}

const baseClass = "query-side-panel";

const QuerySidePanel = ({
  selectedOsqueryTable,
  onOsqueryTableSelect,
  onClose,
}: IQuerySidePanel): JSX.Element => {
  const {
    name,
    description,
    platforms,
    columns,
    examples,
    notes,
    evented,
  } = selectedOsqueryTable;

  const mdmRequired = name === "managed_policies";

  const onSelectTable = (option: CustomOptionType | null) => {
    if (!option) {
      return;
    }

    onOsqueryTableSelect(option.value);
  };

  const renderTableSelect = () => {
    const tableNames: CustomOptionType[] = osqueryTableNames.map(
      (tableName: string) => ({
        label: tableName,
        value: tableName,
      })
    );

    return (
      <DropdownWrapper
        name="osquery-table-select"
        options={tableNames}
        value={name}
        onChange={onSelectTable}
        placeholder="Select a table"
        className={`${baseClass}__table-select`}
        isSearchable
      />
    );
  };

  return (
    <>
      <div
        role="button"
        className={`${baseClass}__close-button`}
        tabIndex={0}
        onClick={onClose}
        onKeyDown={(e) => {
          if (e.key === "Enter" || e.key === " ") {
            onClose();
          }
        }}
      >
        <Icon name="close" color="ui-fleet-black-50" />
      </div>
      <div className={baseClass}>
        <div className={`${baseClass}__choose-table`}>
          <h2 className={`${baseClass}__header`}>
            Tables
            <span className={`${baseClass}__table-count`}>
              {osqueryTableNames.length}
            </span>
          </h2>
          {renderTableSelect()}
        </div>
        {evented && <EventedTableTag selectedTableName={name} />}
        {mdmRequired && (
          <span className={`${baseClass}__mdm-required`}>Requires MDM</span>
        )}
        <div className={`${baseClass}__description`}>
          <FleetMarkdown markdown={description} />
        </div>
        <QueryTablePlatforms platforms={platforms} />
        <QueryTableColumns columns={columns} selectedTableName={name} />
        {examples && <QueryTableExample example={examples} />}
        {notes && <QueryTableNotes notes={notes} />}
        <CustomLink
          url={`https://www.fleetdm.com/tables/${name}`}
          text="Source"
          newTab
        />
      </div>
    </>
  );
};

export default QuerySidePanel;
