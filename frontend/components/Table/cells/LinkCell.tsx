import classnames from "classnames";
import React, { ReactNode } from "react";

import { baseClass } from "../Table";

// Styling-only link cell: renders a <span>, NOT an <a>. The enclosing Table
// row is the nav target (via `rowLinkTo`); a dev warning fires if a real <a>
// lives inside a row that also has `rowLinkTo`.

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
  <span className={classnames(`${baseClass}__link-cell`, className)}>
    {prefix}
    {value}
    {suffix}
  </span>
);

export default LinkCell;
