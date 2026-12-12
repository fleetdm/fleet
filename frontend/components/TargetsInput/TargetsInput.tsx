import React, { useId, useMemo, useState } from "react";
import { Row } from "react-table";

import Button from "components/buttons/Button";
import DataError from "components/DataError";
import EmptyState from "components/EmptyState";
import InputFieldWithIcon from "components/forms/fields/InputFieldWithIcon";
import TableContainer from "components/TableContainer";
import { ITableQueryData } from "components/TableContainer/TableContainer";
import { IHost } from "interfaces/host";
import { HOSTS_SEARCH_BOX_PLACEHOLDER } from "utilities/constants";

import { hostSearchMatcher } from "./helpers";
import { ITargestInputHostTableConfig } from "./TargetsInputHostsTableConfig";

interface ITargetsInputProps {
  searchText: string;
  /** Matching hosts that aren't selected yet. Selected hosts that match the
   * search are found in `targetedHosts`. */
  searchResults: IHost[];
  /** Total matching hosts returned by the search API, before its result cap. */
  searchResultsTotal?: number;
  isTargetsLoading: boolean;
  hasFetchError: boolean;
  targetedHosts: IHost[];
  /** Host columns; the remove column is added here. */
  tableConfig: ITargestInputHostTableConfig[];
  /** disabled pagination for the hosts table. The pagination is currently
   * client side pagination. Defaults to `false` */
  disablePagination?: boolean;
  label?: string;
  placeholder?: string;
  autofocus?: boolean;
  setSearchText: (value: string) => void;
  handleRowSelect: (value: Row<IHost>) => void;
  handleRowRemove: (value: Row<IHost>) => void;
}

const baseClass = "targets-input";

const DEFAULT_LABEL = "Target specific hosts";

const TargetsInput = ({
  searchText,
  searchResults,
  searchResultsTotal,
  isTargetsLoading,
  hasFetchError,
  targetedHosts,
  tableConfig,
  disablePagination = false,
  label = DEFAULT_LABEL,
  placeholder = HOSTS_SEARCH_BOX_PLACEHOLDER,
  autofocus = false,
  handleRowSelect,
  handleRowRemove,
  setSearchText,
}: ITargetsInputProps): JSX.Element => {
  const searchInputId = useId();
  const isSearching = searchText !== "";
  const selectedHostIds = useMemo(
    () => new Set(targetedHosts.map((host) => host.id)),
    [targetedHosts]
  );
  const isSelected = (row: Row<IHost>) => selectedHostIds.has(row.original.id);

  // The selected hosts' table remounts after each search, so its sort is kept
  // here, as it was when it stayed mounted under the search results.
  const [selectedSortHeader, setSelectedSortHeader] = useState<string>();
  const [selectedSortDirection, setSelectedSortDirection] = useState<string>();
  const onSelectedHostsQueryChange = ({
    sortHeader,
    sortDirection,
  }: ITableQueryData) => {
    setSelectedSortHeader(sortHeader);
    setSelectedSortDirection(sortDirection);
  };

  // Shown in reverse (react-table's fallback, since the default sort column
  // "name" isn't one of these), so hosts that can be added come first. Memoized
  // because a new array resets the table to its first page.
  const searchRows = useMemo(
    () =>
      isSearching
        ? [
            ...targetedHosts.filter(hostSearchMatcher(searchText)),
            // The previous results stay while a search loads, and can hold a
            // host selected since.
            ...searchResults.filter((host) => !selectedHostIds.has(host.id)),
          ]
        : [],
    [isSearching, searchResults, selectedHostIds, targetedHosts, searchText]
  );

  const columnConfigs: ITargestInputHostTableConfig[] = [
    ...tableConfig,
    {
      id: "delete",
      Header: "",
      Cell: ({ row }: { row: Row<IHost> }) =>
        isSelected(row) ? (
          <Button
            onClick={() => handleRowRemove(row)}
            variant="subdued"
            icon="close"
            ariaLabel="Remove"
          />
        ) : null,
    },
  ];

  const matchingSelectedHostCount = targetedHosts.filter(
    hostSearchMatcher(searchText)
  ).length;
  const totalSearchResults =
    searchResultsTotal === undefined
      ? undefined
      : searchResultsTotal + matchingSelectedHostCount;

  const searchLimitMessage =
    !isTargetsLoading &&
    searchResults.length === 10 &&
    totalSearchResults !== undefined &&
    totalSearchResults > searchRows.length ? (
      <p className={`${baseClass}__search-limit`}>
        Showing {searchRows.length} of{" "}
        {totalSearchResults.toLocaleString("en-US")} hosts. Refine your search
        or use a label instead.
      </p>
    ) : null;

  const renderTable = () => {
    if (!isSearching) {
      return (
        !!targetedHosts.length && (
          <TableContainer
            // A key per mode, so a column sort doesn't carry over into the
            // search results and mix selected hosts in with the others.
            key="selected-hosts"
            columnConfigs={columnConfigs}
            data={targetedHosts}
            defaultSortHeader={selectedSortHeader}
            defaultSortDirection={selectedSortDirection}
            onQueryChange={onSelectedHostsQueryChange}
            isLoading={false}
            showMarkAllPages={false}
            isAllPagesSelected={false}
            disableCount
            disablePagination={disablePagination}
            isClientSidePagination={!disablePagination}
            emptyComponent={() => <></>}
          />
        )
      );
    }

    // Hidden while a new search loads, so it doesn't flash between keystrokes.
    if (hasFetchError && !isTargetsLoading) {
      return <DataError />;
    }

    return (
      <>
        {searchLimitMessage}
        <TableContainer<Row<IHost>>
          key="search-results"
          columnConfigs={columnConfigs}
          data={searchRows}
          isLoading={isTargetsLoading}
          emptyComponent={() => (
            <EmptyState
              header="No matching hosts"
              info="Expecting to see hosts? Try again in a few seconds as the system catches up."
            />
          )}
          showMarkAllPages={false}
          isAllPagesSelected={false}
          disableCount
          disablePagination={disablePagination}
          isClientSidePagination={!disablePagination}
          disableMultiRowSelect
          onClickRow={handleRowSelect}
          // Rows kept from the previous search stay under the overlay while the
          // next one loads, so they can't be added from the keyboard either.
          canClickRow={(row) => !isTargetsLoading && !isSelected(row)}
          keyboardSelectableRows
        />
      </>
    );
  };

  const table = renderTable();

  return (
    <div className={baseClass}>
      <InputFieldWithIcon
        autofocus={autofocus}
        type="search"
        iconSvg="search"
        value={searchText}
        label={label}
        name={searchInputId}
        placeholder={placeholder}
        onChange={setSearchText}
        inputOptions={{ autoComplete: "off" }}
      />
      {table && <div className={`${baseClass}__hosts-table`}>{table}</div>}
    </div>
  );
};

export default TargetsInput;
