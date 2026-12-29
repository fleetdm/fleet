import classnames from "classnames";
import React, { ReactNode } from "react";
import { Link } from "react-router";

import TooltipTruncatedTextCell from "components/TableContainer/DataTable/TooltipTruncatedTextCell";

import { baseClass } from "../Table";

// Clickable or styling-only. Two shapes:
//
// - With `path`: renders a real react-router <Link>, the recommended pattern
//   for cell-level navigation (name cell is the only click target, row isn't
//   clickable). `tooltipTruncate` auto-wires isInsideLink so the floating
//   tooltip portals out of the <a> and doesn't inherit Fleet's global `a`
//   bolding.
//
// - Without `path`: styling-only <span>, used when the Table itself owns
//   row navigation via `rowLinkTo`. A nested <a> would double-navigate; a
//   dev warning fires if a consumer passes a Link anyway.

interface ILinkCellProps {
  value: ReactNode;
  className?: string;
  prefix?: ReactNode;
  suffix?: ReactNode;
  /** Set to make the cell a real link; omit for styling-only inside
   *  a `rowLinkTo` row. */
  path?: string;
  /** Wrap `value` in TooltipTruncatedTextCell so overflow shows a tooltip. */
  tooltipTruncate?: boolean;
}

const LinkCell = ({
  value,
  className,
  prefix,
  suffix,
  path,
  tooltipTruncate,
}: ILinkCellProps): JSX.Element => {
  const classes = classnames(`${baseClass}__link-cell`, className);
  const content = tooltipTruncate ? (
    <TooltipTruncatedTextCell
      value={value}
      prefix={prefix}
      suffix={suffix}
      isInsideLink={!!path}
    />
  ) : (
    <>
      {prefix}
      {value}
      {suffix}
    </>
  );
  if (path) {
    return (
      <Link to={path} className={classes}>
        {content}
      </Link>
    );
  }
  return <span className={classes}>{content}</span>;
};

export default LinkCell;
