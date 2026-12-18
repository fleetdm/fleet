import React, { ReactNode } from "react";

import EmptyState from "components/EmptyState";
import TableCount from "components/TableContainer/TableCount";
import stringUtils from "utilities/strings/stringUtils";

const { capitalize } = stringUtils;

interface IEntityChromeArgs {
  singular: string;
  plural: string;
  count: number;
}

// Default chrome prop bundle for a Table displaying a named entity.
// Spread it and override any slot that needs non-standard copy.
export const entityChrome = ({
  singular,
  plural,
  count,
}: IEntityChromeArgs): {
  ariaLabel: string;
  countContent: ReactNode;
  emptyContent: ReactNode;
  emptyOnSearchContent: ReactNode;
} => {
  const label = capitalize(plural);
  return {
    ariaLabel: label,
    countContent: <TableCount name={plural} count={count} />,
    emptyContent: <EmptyState header={`No ${plural}`} />,
    emptyOnSearchContent: (
      <EmptyState
        header={`No matching ${plural}`}
        info={`No ${plural} match those filters.`}
      />
    ),
  };
};

export default entityChrome;
