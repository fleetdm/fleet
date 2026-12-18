import classnames from "classnames";
import { noop } from "lodash";
import React, { useState, useCallback, useRef, useEffect } from "react";
import { Row } from "react-table";

import Button from "components/buttons/Button";
import SearchField from "components/forms/fields/SearchField";
import Icon from "components/Icon/Icon";
import Pagination from "components/Pagination";
import TooltipWrapper from "components/TooltipWrapper";
import useDeepEffect from "hooks/useDeepEffect";

import { IActionButtonProps } from "./DataTable/ActionButton/ActionButton";
import DataTable from "./DataTable/DataTable";
import TableLayoutContext from "./TableLayoutContext";

export interface ITableQueryData {
  pageIndex: number;
  pageSize: number;
  searchQuery: string;
  sortHeader: string;
  sortDirection: string;
}
interface IRowProps extends Row {
  original: {
    id?: number;
    os_version_id?: string; // Required for onSelectSingleRow of SoftwareOSTable.tsx
    cve?: string; // Required for onSelectSingleRow of SoftwareVulnerabilityTable.tsx
  };
}

// TODO - there are 2 `IActionButtonProps` - reconcile
interface ITableContainerActionButtonProps extends IActionButtonProps {
  disabledTooltipContent?: React.ReactNode;
}

interface ITableContainerProps<T = any> {
  columnConfigs: any; // TODO: Figure out type
  data: any; // TODO: Figure out type
  isLoading: boolean;
  manualSortBy?: boolean;
  defaultSortHeader?: string;
  defaultSortDirection?: string;
  defaultSearchQuery?: string;
  /**  Used for client-side filtering with a search query controlled outside TableContainer */
  searchQuery?: string;
  /**  When page index is externally managed like from the URL, this prop must be set to control currentPageIndex */
  pageIndex?: number;
  defaultSelectedRows?: Record<string, boolean>;
  /** Button visible above the table container next to search bar */
  actionButton?: ITableContainerActionButtonProps;
  inputPlaceHolder?: string;
  disableActionButton?: boolean;
  disableMultiRowSelect?: boolean;
  /** resultsTitle used in DataTable for matching results text */
  resultsTitle?: string;
  additionalQueries?: string;
  emptyComponent: React.ElementType;
  className?: string;
  showMarkAllPages: boolean;
  isAllPagesSelected: boolean; // TODO: make dependent on showMarkAllPages
  toggleAllPagesSelected?: any; // TODO: an event type and make it dependent on showMarkAllPages
  totalCount?: number;
  searchable?: boolean;
  disableSearch?: boolean;
  wideSearch?: boolean;
  disablePagination?: boolean;
  /**
   * Disables the "Next" button when the last page contains exactly the page size items.
   * This is determined using either the API's `meta.has_next_page` response
   * or by calculating `isLastPage` in the frontend.
   */
  disableNextPage?: boolean;
  disableCount?: boolean;
  /** Shows page numbers and a range label in server-side pagination. Needs totalCount. */
  numberedPagination?: boolean;
  /** Main button after selecting a row */
  primarySelectAction?: IActionButtonProps;
  /** Secondary button/s after selecting a row */
  secondarySelectActions?: IActionButtonProps[]; // TODO: Combine with primarySelectAction as these are all rendered in the same spot
  searchToolTipText?: JSX.Element;
  // TODO - consolidate this functionality within `filters`
  searchQueryColumn?: string;
  // TODO - consolidate this functionality within `filters`
  selectedDropdownFilter?: string;
  isClientSidePagination?: boolean;
  /** Only used on self-service page client side pagination because clicking on a action re-orders the data and we don't want that to trigger reset to page 0 */
  disableAutoResetPage?: boolean;
  /** Used to set URL to correct path and include page query param */
  onClientSidePaginationChange?: (pageIndex: number) => void;
  /** Sets the table to filter the data on the client */
  isClientSideFilter?: boolean;
  /** isMultiColumnFilter is used to preserve the table headers
  in lieu of displaying the empty component when client-side filtering yields zero results */
  isMultiColumnFilter?: boolean;
  disableHighlightOnHover?: boolean;
  pageSize?: number;
  onQueryChange?:
    | ((queryData: ITableQueryData) => void)
    | ((queryData: ITableQueryData) => number);
  customControl?: () => JSX.Element | null;
  stackControls?: boolean;
  onSelectSingleRow?: (value: Row | IRowProps) => void;
  /** This is called when you click on a row. This was added as `onSelectSingleRow`
   * only work if `disableMultiRowSelect` is also set to `true`. TODO: figure out
   * if we want to keep this
   */
  onClickRow?: (row: T) => void;
  canClickRow?: (row: T) => boolean;
  /** Used if users can click the row and another child element does not have the same onClick functionality */
  keyboardSelectableRows?: boolean;
  /** Use for clientside filtering: Use key global for filtering on any column, or use column id as
   * key */
  filters?: Record<string, string | number | boolean>;
  renderCount?: () => JSX.Element | null;
  /** Optional help text to render on bottom-left of the table. Hidden when table is loading and no
   * rows of data are present. */
  renderTableHelpText?: () => JSX.Element | null;
  setExportRows?: (rows: Row[]) => void;
  disableTableHeader?: boolean;
  /** Set to true to persist row selection across client-side filters and pagination */
  persistSelectedRows?: boolean;
  /** Set to `true` to not display the footer section of the table */
  hideFooter?: boolean;
  /** handler called when the  `clear selection` button is called */
  onClearSelection?: () => void;
  /** don't show the Clear selection button and selected item count when items are selected */
  suppressHeaderActions?: boolean;
  getRowId?: (row: any, index: number) => string;
}

const baseClass = "table-container";

export const DEFAULT_PAGE_SIZE = 20;
const DEFAULT_PAGE_INDEX = 0;

const TableContainer = <T,>({
  columnConfigs,
  data,
  filters,
  isLoading,
  manualSortBy = false,
  defaultSearchQuery = "",
  searchQuery: controlledSearchQuery,
  pageIndex = DEFAULT_PAGE_INDEX,
  defaultSortHeader = "name",
  defaultSortDirection = "asc",
  defaultSelectedRows,
  inputPlaceHolder = "Search",
  additionalQueries,
  resultsTitle,
  emptyComponent,
  className,
  disableActionButton,
  disableMultiRowSelect = false,
  actionButton,
  showMarkAllPages,
  isAllPagesSelected,
  toggleAllPagesSelected,
  totalCount,
  searchable,
  disableSearch,
  wideSearch,
  disablePagination,
  disableNextPage,
  disableCount,
  numberedPagination = false,
  primarySelectAction,
  secondarySelectActions,
  searchToolTipText,
  isClientSidePagination,
  disableAutoResetPage = false,
  onClientSidePaginationChange,
  isClientSideFilter,
  isMultiColumnFilter,
  disableHighlightOnHover,
  pageSize = DEFAULT_PAGE_SIZE,
  selectedDropdownFilter,
  searchQueryColumn,
  hideFooter,
  onQueryChange,
  customControl,
  stackControls,
  onSelectSingleRow,
  canClickRow,
  onClickRow,
  keyboardSelectableRows,
  renderCount,
  renderTableHelpText,
  setExportRows,
  disableTableHeader,
  persistSelectedRows,
  onClearSelection = noop,
  suppressHeaderActions,
  getRowId,
}: ITableContainerProps<T>) => {
  const isControlledSearchQuery = controlledSearchQuery !== undefined;
  const [searchQuery, setSearchQuery] = useState(defaultSearchQuery);
  const [sortHeader, setSortHeader] = useState(defaultSortHeader || "");
  const [sortDirection, setSortDirection] = useState(
    defaultSortDirection || ""
  );
  const [currentPageIndex, setCurrentPageIndex] = useState<number>(pageIndex);
  const [clientFilterCount, setClientFilterCount] = useState<number>();

  // If using a clientside search query outside of TableContainer,
  // we need to set the searchQuery state to the controlledSearchQuery prop anytime it changes
  useEffect(() => {
    if (isControlledSearchQuery) {
      setSearchQuery(controlledSearchQuery);
    }
  }, [controlledSearchQuery, isControlledSearchQuery]);

  // Client side pagination is being overridden to previous page without this
  useEffect(() => {
    if (
      isClientSidePagination &&
      currentPageIndex !== DEFAULT_PAGE_INDEX &&
      !disableAutoResetPage
    ) {
      setCurrentPageIndex(DEFAULT_PAGE_INDEX);
    }
  }, [currentPageIndex, isClientSidePagination, disableAutoResetPage]);

  // pageIndex must update currentPageIndex anytime it's changed or else it causes bugs
  // e.g. bug of filter dd not reverting table to page 0
  useEffect(() => {
    if (!isClientSidePagination) {
      setCurrentPageIndex(pageIndex);
    }
  }, [pageIndex, isClientSidePagination]);

  const prevPageIndex = useRef(0);

  const wrapperClasses = classnames(baseClass, className);

  const EmptyComponent = emptyComponent;

  const onSortChange = useCallback(
    (id?: string, isDesc?: boolean) => {
      if (id === undefined) {
        setSortHeader(defaultSortHeader || "");
        setSortDirection(defaultSortDirection || "");
      } else {
        setSortHeader(id);
        const direction = isDesc ? "desc" : "asc";
        setSortDirection(direction);
      }
    },
    [defaultSortHeader, defaultSortDirection, setSortHeader, setSortDirection]
  );

  const onSearchQueryChange = (value: string) => {
    setSearchQuery(value.trim());
  };

  const onPaginationChange = useCallback(
    (newPage: number) => {
      if (!isClientSidePagination) {
        setCurrentPageIndex(newPage);
      }
    },
    [isClientSidePagination]
  );

  // When server-side pagination lands on an empty page beyond the first page
  // (e.g. the last row on the current page was just deleted, or the URL points
  // to a page that no longer exists), navigate back to a page with data instead
  // of stranding the user on the empty state.
  useEffect(() => {
    if (
      isClientSidePagination ||
      disablePagination ||
      isLoading ||
      isMultiColumnFilter ||
      data.length !== 0 ||
      pageIndex === 0
    ) {
      return;
    }
    // When the total count is known (including a known-empty 0), jump straight
    // to the last page that has data; when it's unknown, step back one page.
    const lastValidPageIndex =
      totalCount !== undefined
        ? Math.max(0, Math.ceil(totalCount / pageSize) - 1)
        : pageIndex - 1;
    const targetPageIndex = Math.max(
      0,
      Math.min(lastValidPageIndex, pageIndex - 1)
    );
    onPaginationChange(targetPageIndex);
  }, [
    isClientSidePagination,
    disablePagination,
    isLoading,
    isMultiColumnFilter,
    data.length,
    pageIndex,
    totalCount,
    pageSize,
    onPaginationChange,
  ]);

  useDeepEffect(() => {
    if (!onQueryChange) {
      return;
    }

    const queryData = {
      searchQuery,
      sortHeader,
      sortDirection,
      pageSize,
      pageIndex: currentPageIndex,
    };

    if (prevPageIndex.current === currentPageIndex) {
      setCurrentPageIndex(0);
    }

    // NOTE: used to reset page number to 0 when modifying filters
    const newPageIndex = onQueryChange(queryData);
    if (newPageIndex === 0) {
      setCurrentPageIndex(0);
    }

    prevPageIndex.current = currentPageIndex;
  }, [
    searchQuery,
    sortHeader,
    sortDirection,
    pageSize,
    currentPageIndex,
    additionalQueries,
  ]);

  /** This is server side pagination. Clientside pagination is handled in
   * data table using react-table builtins */
  const renderServersidePagination = useCallback(() => {
    if (disablePagination || isClientSidePagination) {
      return null;
    }
    return (
      <Pagination
        disablePrev={pageIndex === 0}
        disableNext={disableNextPage || data.length < pageSize}
        onPrevPage={() => onPaginationChange(pageIndex - 1)}
        onNextPage={() => onPaginationChange(pageIndex + 1)}
        hidePagination={
          (disableNextPage || data.length < pageSize) && pageIndex === 0
        }
        {...(numberedPagination && totalCount !== undefined
          ? {
              pageIndex,
              pageSize,
              totalCount,
              onPageChange: onPaginationChange,
            }
          : {})}
      />
    );
  }, [
    data,
    numberedPagination,
    totalCount,
    disablePagination,
    isClientSidePagination,
    disableNextPage,
    pageIndex,
    pageSize,
    onPaginationChange,
  ]);

  const renderFilterActionButton = () => {
    // always !!actionButton here, this is for type checker
    if (actionButton) {
      const resolvedButtonText =
        typeof actionButton.buttonText === "function"
          ? actionButton.buttonText(actionButton.targetIds ?? [])
          : actionButton.buttonText;
      const button = (
        <Button
          disabled={
            !!actionButton.disabledTooltipContent || disableActionButton
          }
          onClick={actionButton.onClick}
          variant={actionButton.variant || "default"}
          className={`${baseClass}__table-action-button`}
        >
          <>
            {actionButton.iconPosition === "left" && actionButton.iconSvg && (
              <Icon
                name={actionButton.iconSvg}
                color={actionButton.iconColor || "ui-fleet-black-75"}
              />
            )}
            {resolvedButtonText}
            {actionButton.iconPosition !== "left" && actionButton.iconSvg && (
              <Icon
                name={actionButton.iconSvg}
                color={actionButton.iconColor || "ui-fleet-black-75"}
              />
            )}
          </>
        </Button>
      );
      return actionButton.disabledTooltipContent ? (
        <TooltipWrapper
          tipContent={actionButton.disabledTooltipContent}
          position="top"
          underline={false}
          showArrow
          tipOffset={8}
        >
          {button}
        </TooltipWrapper>
      ) : (
        button
      );
    }
  };

  const renderFilters = useCallback(() => {
    const opacity = isLoading ? { opacity: 0.4 } : { opacity: 1 };

    // New preferred pattern uses grid container/box to allow for more dynamic responsiveness
    // At low widths, right header stacks on top of left header
    if (stackControls) {
      return (
        <div className="container">
          <div className="stackable-header">
            {renderCount && !disableCount && (
              <div
                className={`${baseClass}__results-count ${
                  stackControls ? "stack-table-controls" : ""
                }`}
                style={opacity}
              >
                {renderCount()}
              </div>
            )}
          </div>

          {actionButton && !actionButton.hideButton && (
            <div className="stackable-header">{renderFilterActionButton()}</div>
          )}
          <div className="stackable-header top-shift-header">
            {customControl && customControl()}
            {searchable && !wideSearch && (
              <div className={`${baseClass}__search`}>
                <TooltipWrapper
                  tipContent={
                    <span className={`tooltip ${baseClass}__tooltip-text`}>
                      {searchToolTipText}
                    </span>
                  }
                  disableTooltip={!searchToolTipText}
                  underline={false}
                  position="top"
                  tipOffset={8}
                  showArrow
                >
                  <div className={`${baseClass}__search-input`}>
                    <SearchField
                      placeholder={inputPlaceHolder}
                      defaultValue={searchQuery}
                      onChange={onSearchQueryChange}
                      disabled={disableSearch}
                    />
                  </div>
                </TooltipWrapper>
              </div>
            )}
          </div>
        </div>
      );
    }

    return (
      <>
        {wideSearch && searchable && (
          <div className={`${baseClass}__search-input wide-search`}>
            <SearchField
              placeholder={inputPlaceHolder}
              defaultValue={searchQuery}
              onChange={onSearchQueryChange}
              disabled={disableSearch}
            />
          </div>
        )}
        {!disableTableHeader && (
          <div
            className={`${baseClass}__header ${
              stackControls ? "stack-table-controls" : ""
            }`}
          >
            <div
              className={`${baseClass}__header-left ${
                stackControls ? "stack-table-controls" : ""
              }`}
            >
              {renderCount && !disableCount && (
                <div
                  className={`${baseClass}__results-count  ${
                    stackControls ? "stack-table-controls" : ""
                  }`}
                  style={opacity}
                >
                  {renderCount()}
                </div>
              )}
              {/* `.controls` shape is load-bearing: the collapse rule in
                  TableContainer/_styles.scss uses `:has(.controls > *)` to
                  hide the header when this element renders no children.
                  Renaming or restructuring this span needs a matching
                  update to the selector. */}
              <span className="controls">
                {actionButton &&
                  !actionButton.hideButton &&
                  renderFilterActionButton()}
                {customControl && customControl()}
              </span>
            </div>

            {/* Render search bar only if not empty component */}
            {searchable && !wideSearch && (
              <div className={`${baseClass}__search`}>
                <TooltipWrapper
                  tipContent={
                    <span className={`tooltip ${baseClass}__tooltip-text`}>
                      {searchToolTipText}
                    </span>
                  }
                  disableTooltip={!searchToolTipText}
                  underline={false}
                  position="top"
                  tipOffset={8}
                  showArrow
                >
                  <div
                    className={`${baseClass}__search-input ${
                      stackControls ? "stack-table-controls" : ""
                    }`}
                  >
                    <SearchField
                      placeholder={inputPlaceHolder}
                      defaultValue={searchQuery}
                      onChange={onSearchQueryChange}
                      disabled={disableSearch}
                    />
                  </div>
                </TooltipWrapper>
              </div>
            )}
          </div>
        )}
      </>
    );
  }, [
    actionButton,
    customControl,
    disableActionButton,
    disableCount,
    disableSearch,
    disableTableHeader,
    inputPlaceHolder,
    isLoading,
    renderCount,
    searchQuery,
    searchToolTipText,
    searchable,
    stackControls,
    wideSearch,
  ]);

  return (
    <div className={wrapperClasses}>
      {renderFilters()}
      <TableLayoutContext.Provider value={{ insideTable: true }}>
        <div className={`${baseClass}__data-table-block`}>
          {/* No entities for this result. */}
          {(!isLoading && data.length === 0 && !isMultiColumnFilter) ||
          (searchQuery.length &&
            data.length === 0 &&
            !isMultiColumnFilter &&
            !isLoading) ? (
            <EmptyComponent pageIndex={currentPageIndex} />
          ) : (
            <>
              {/* TODO: Fix this hacky solution to clientside search being 0 rendering emptycomponent but
            no longer accesses rows.length because DataTable is not rendered */}
              {!isLoading &&
                clientFilterCount === 0 &&
                !isMultiColumnFilter && (
                  <EmptyComponent pageIndex={currentPageIndex} />
                )}
              <div
                className={
                  isClientSideFilter && !isMultiColumnFilter
                    ? `client-result-count-${clientFilterCount}`
                    : ""
                }
              >
                <DataTable
                  isLoading={isLoading}
                  columns={columnConfigs}
                  data={data}
                  filters={filters}
                  manualSortBy={manualSortBy}
                  sortHeader={sortHeader}
                  sortDirection={sortDirection}
                  onSort={onSortChange}
                  disableMultiRowSelect={disableMultiRowSelect}
                  showMarkAllPages={showMarkAllPages}
                  isAllPagesSelected={isAllPagesSelected}
                  toggleAllPagesSelected={toggleAllPagesSelected}
                  totalCount={totalCount}
                  resultsTitle={resultsTitle}
                  defaultPageSize={pageSize}
                  defaultPageIndex={pageIndex}
                  defaultSelectedRows={defaultSelectedRows}
                  autoResetPage={!disableAutoResetPage}
                  primarySelectAction={primarySelectAction}
                  secondarySelectActions={secondarySelectActions}
                  onSelectSingleRow={onSelectSingleRow}
                  canClickRow={canClickRow}
                  onClickRow={onClickRow}
                  keyboardSelectableRows={keyboardSelectableRows}
                  onResultsCountChange={setClientFilterCount}
                  isClientSidePagination={isClientSidePagination}
                  onClientSidePaginationChange={onClientSidePaginationChange}
                  isClientSideFilter={isClientSideFilter}
                  disableHighlightOnHover={disableHighlightOnHover}
                  searchQuery={searchQuery}
                  searchQueryColumn={searchQueryColumn}
                  selectedDropdownFilter={selectedDropdownFilter}
                  renderTableHelpText={renderTableHelpText}
                  renderNoResultsInBody={
                    // Only fire when there IS data and the client filter
                    // reduced it to zero — otherwise the overlay flashes on
                    // the initial empty render before data arrives.
                    isMultiColumnFilter &&
                    data.length > 0 &&
                    clientFilterCount === 0 &&
                    !isLoading
                      ? () => (
                          <h3>No items match the current search criteria</h3>
                        )
                      : undefined
                  }
                  renderPagination={
                    isClientSidePagination
                      ? undefined
                      : renderServersidePagination
                  }
                  setExportRows={setExportRows}
                  onClearSelection={onClearSelection}
                  suppressHeaderActions={suppressHeaderActions}
                  getRowId={getRowId}
                  persistSelectedRows={persistSelectedRows}
                  hideFooter={hideFooter}
                />
              </div>
            </>
          )}
        </div>
      </TableLayoutContext.Provider>
    </div>
  );
};

export default TableContainer;
