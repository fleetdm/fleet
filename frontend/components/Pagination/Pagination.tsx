import classnames from "classnames";
import React from "react";

import Button from "components/buttons/Button";

const baseClass = "pagination";

export interface IPaginationProps {
  /**  Disable next page is usually passed through from api metadata, or on loading */
  disableNext?: boolean;
  /**  Disable prev page is usually passed through from api meta data, on page 0, or on loading */
  disablePrev?: boolean;
  onNextPage: () => void;
  onPrevPage: () => void;
  className?: string;
  /** UI Pattern: Hide pagination iff there's one page of results */
  hidePagination?: boolean;
  /**
   * Numbered mode: pass all of pageIndex, pageSize, totalCount, and
   * onPageChange to show a range label and page numbers instead of
   * Previous / Next text buttons.
   */
  pageIndex?: number;
  pageSize?: number;
  totalCount?: number;
  onPageChange?: (pageIndex: number) => void;
  /** Numbered mode: index of the first item shown, when pages don't start
   * at pageIndex × pageSize. */
  startIndex?: number;
}

type PageSlot = number | "ellipsis-start" | "ellipsis-end";

/**
 * 1-based page numbers to show. The first or last 4 pages at either end,
 * the current page ±1 in the middle, and always the first and last page.
 */
export const getPageSlots = (current: number, total: number): PageSlot[] => {
  if (total <= 7) return Array.from({ length: total }, (_, i) => i + 1);
  if (current <= 3) return [1, 2, 3, 4, "ellipsis-end", total];
  if (current === 4) return [1, 2, 3, 4, 5, "ellipsis-end", total];
  if (current >= total - 2)
    return [1, "ellipsis-start", total - 3, total - 2, total - 1, total];
  if (current === total - 3)
    return [
      1,
      "ellipsis-start",
      total - 4,
      total - 3,
      total - 2,
      total - 1,
      total,
    ];
  return [
    1,
    "ellipsis-start",
    current - 1,
    current,
    current + 1,
    "ellipsis-end",
    total,
  ];
};

const Pagination = ({
  disableNext,
  disablePrev,
  onNextPage,
  onPrevPage,
  className,
  hidePagination = false,
  pageIndex,
  pageSize,
  totalCount,
  onPageChange,
  startIndex,
}: IPaginationProps) => {
  if (hidePagination) {
    return null;
  }

  const isNumbered =
    pageIndex !== undefined &&
    !!pageSize &&
    totalCount !== undefined &&
    !!onPageChange;

  if (isNumbered) {
    const pageCount = Math.max(1, Math.ceil(totalCount / pageSize));
    const current = pageIndex + 1;
    const firstIndex = startIndex ?? pageIndex * pageSize;
    const rangeStart = totalCount === 0 ? 0 : firstIndex + 1;
    const rangeEnd = Math.min(firstIndex + pageSize, totalCount);

    return (
      <div
        className={classnames(baseClass, `${baseClass}--numbered`, className)}
      >
        <span className={`${baseClass}__range`}>
          {rangeStart.toLocaleString()}–{rangeEnd.toLocaleString()} of{" "}
          {totalCount.toLocaleString()}
        </span>
        <nav aria-label="Pagination" className={`${baseClass}__pages`}>
          <Button
            variant="subdued"
            size="small"
            icon="chevron-left"
            ariaLabel="Previous page"
            disabled={disablePrev || firstIndex === 0}
            onClick={onPrevPage}
          />
          {getPageSlots(current, pageCount).map((slot) =>
            typeof slot === "number" ? (
              <button
                key={slot}
                type="button"
                className={classnames(`${baseClass}__page`, {
                  [`${baseClass}__page--current`]: slot === current,
                })}
                aria-current={slot === current ? "page" : undefined}
                aria-label={`Page ${slot}`}
                onClick={() => slot !== current && onPageChange(slot - 1)}
              >
                {slot}
              </button>
            ) : (
              <span
                key={slot}
                className={`${baseClass}__ellipsis`}
                aria-hidden="true"
              >
                …
              </span>
            )
          )}
          <Button
            variant="subdued"
            size="small"
            icon="chevron-right"
            ariaLabel="Next page"
            disabled={disableNext || rangeEnd >= totalCount}
            onClick={onNextPage}
          />
        </nav>
      </div>
    );
  }

  return (
    <div className={classnames(baseClass, className)}>
      <Button
        variant="subdued"
        disabled={disablePrev}
        onClick={onPrevPage}
        className={`${baseClass}__pagination-button`}
        icon="chevron-left"
      >
        Previous
      </Button>
      <Button
        variant="subdued"
        disabled={disableNext}
        onClick={onNextPage}
        className={`${baseClass}__pagination-button`}
        icon="chevron-right"
        iconPosition="right"
      >
        Next
      </Button>
    </div>
  );
};

export default Pagination;
