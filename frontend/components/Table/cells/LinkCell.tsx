import classnames from "classnames";
import React, { ReactNode } from "react";

// Styling-only link cell. Does NOT render an <a>. Use inside a <Table> whose
// row is a nav target via rowLinkTo; the row itself handles navigation and
// keyboard focus. This cell just applies Fleet's link color + hover underline
// via CSS scoped to `.fleet-table tr[role="link"]:hover .fleet-table__link-cell`.
// Never set `rowLinkTo` AND wrap a real <a> in the primary column; see dev warning.

interface ILinkCellProps {
  value: ReactNode;
  className?: string;
  prefix?: ReactNode;
  suffix?: ReactNode;
}

const LinkCell = ({
  value,
  className,
  prefix,
  suffix,
}: ILinkCellProps): JSX.Element => (
  <span className={classnames("fleet-table__link-cell", className)}>
    {prefix}
    {value}
    {suffix}
  </span>
);

export default LinkCell;
