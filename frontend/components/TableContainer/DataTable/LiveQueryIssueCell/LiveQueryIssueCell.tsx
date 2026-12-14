import React from "react";

import Icon from "components/Icon";
import TooltipTruncatedTextCell from "components/TableContainer/DataTable/TooltipTruncatedTextCell";
import TooltipWrapper from "components/TooltipWrapper";

interface ILiveQueryIssueCellProps {
  displayName: string;
  distributedInterval: number;
  status: string;
}

const LiveQueryIssueCell = ({
  displayName,
  distributedInterval,
  status,
}: ILiveQueryIssueCellProps): JSX.Element => {
  if (distributedInterval < 60 && status === "online") {
    // Clicking the tooltip must not click the row, as inside a link.
    return (
      <TooltipTruncatedTextCell
        value={displayName}
        className="w250"
        isInsideLink
      />
    );
  }

  const issueIcon = (
    <TooltipWrapper
      tipContent={
        <span className="tooltip__tooltip-text">
          {status === "offline" ? (
            <>Offline hosts will not respond to a live report.</>
          ) : (
            <>
              This host might take up to {distributedInterval} seconds to
              respond.
            </>
          )}
        </span>
      }
      position="top"
      underline={false}
      showArrow
      tipOffset={8}
    >
      <span className="host-issue tooltip tooltip__tooltip-icon">
        <Icon
          name="error"
          color={status === "offline" ? "status-error" : "status-warning"}
        />
      </span>
    </TooltipWrapper>
  );

  return (
    <TooltipTruncatedTextCell
      value={displayName}
      suffix={issueIcon}
      className="w250"
      isInsideLink
    />
  );
};

export default LiveQueryIssueCell;
