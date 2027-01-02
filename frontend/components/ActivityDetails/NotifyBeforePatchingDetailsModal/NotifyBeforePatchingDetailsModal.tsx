import { AxiosError } from "axios";
import React, { useState } from "react";
import { useQuery } from "react-query";

import Button from "components/buttons/Button";
import RevealButton from "components/buttons/RevealButton";
import CustomLink from "components/CustomLink";
import DataError from "components/DataError";
import DataSet from "components/DataSet";
import IconStatusMessage from "components/IconStatusMessage";
import Modal from "components/Modal";
import ModalFooter from "components/ModalFooter";
import Spinner from "components/Spinner";
import Textarea from "components/Textarea";
import TooltipWrapper from "components/TooltipWrapper";
import { IActivityDetails } from "interfaces/activity";
import { getDisplayedSoftwareName } from "pages/SoftwarePage/helpers";
import scriptsAPI, { IScriptResultResponse } from "services/entities/scripts";
import { DEFAULT_USE_QUERY_OPTIONS } from "utilities/constants";

import {
  getCaveatMessage,
  EXIT_CODES_NEEDING_EUE_LINK,
  INLINE_APP_LIMIT,
  PATCHING_END_USER_EXPERIENCE_URL,
  renderNotifyTitleList,
  formatNotifyTimeLabel,
  isNotifyFailure,
  retryUnless404,
  toSoftwareTitle,
} from "./helpers";

const baseClass = "notify-before-patching-details-modal";

interface INotifyBeforePatchingDetailsModalProps {
  details: IActivityDetails;
  onCancel: () => void;
}

const NotifyBeforePatchingDetailsModal = ({
  details,
  onCancel,
}: INotifyBeforePatchingDetailsModalProps) => {
  const {
    host_display_name: hostName,
    software_titles: legacyTitles = [],
    software,
    status,
    time_before: timeBefore,
    script_execution_id: scriptExecutionId,
  } = details;

  // Prefer the richer `software` field on new activities; fall back to the
  // legacy flat `software_titles` for pre-override activity rows.
  const titles = software ?? legacyTitles;

  const timeLabel =
    timeBefore === null ? null : formatNotifyTimeLabel(timeBefore);
  const failed = isNotifyFailure(status);

  const [showDetails, setShowDetails] = useState(false);

  const { data: scriptResult, isLoading, isError } = useQuery<
    IScriptResultResponse,
    AxiosError
  >(
    ["notify-script-result", scriptExecutionId],
    () => scriptsAPI.getScriptResult(scriptExecutionId as string),
    {
      ...DEFAULT_USE_QUERY_OPTIONS,
      // Skip the fetch on dispatcher-caught deferrals (no execution id).
      enabled: !!scriptExecutionId,
      retry: retryUnless404,
    }
  );

  const explanation = getCaveatMessage(
    failed ? "failed" : "success",
    scriptExecutionId,
    scriptResult?.exit_code,
    timeBefore
  );

  const renderContent = () => {
    if (scriptExecutionId && isLoading) {
      return <Spinner />;
    }
    if (scriptExecutionId && isError) {
      return <DataError description="Close this modal and try again." />;
    }

    const verb = failed ? "failed to notify" : "notified";
    // On a silent success (exit 0, no output) the output block would just read
    // "Exit code: 0" — noise, skip it.
    const outputBlock = (() => {
      const code = scriptResult?.exit_code;
      const output = scriptResult?.output;
      if (code == null) return null;
      if (code === 0 && !output) return null;
      return output ? `Exit code: ${code}\n${output}` : `Exit code: ${code}`;
    })();
    // Nothing to reveal for a dispatcher-caught deferral (no script ran) or a
    // silent success (no script contents, no output).
    const hasDetailsContent = !!scriptResult?.script_contents || !!outputBlock;

    const titleList = renderNotifyTitleList(titles);
    // Apps row is redundant when the intro already lists everything.
    const hasOverflowApps = titles.length > INLINE_APP_LIMIT;

    return (
      <div className={`${baseClass}__content`}>
        <IconStatusMessage
          className={`${baseClass}__status-message`}
          iconName={failed ? "error" : "success"}
          message={
            <span>
              Fleet {verb} end user{" "}
              {timeBefore === null
                ? "about the patch deadline"
                : `${timeLabel} before patching`}
              {titleList && (
                <>
                  {timeBefore === null && " for"} {titleList}
                </>
              )}{" "}
              on <strong>{hostName || "this host"}</strong>.
            </span>
          }
        />
        {explanation && (
          <p className={`${baseClass}__explanation`}>
            {explanation}
            {scriptResult?.exit_code != null &&
              EXIT_CODES_NEEDING_EUE_LINK.has(scriptResult.exit_code) && (
                <>
                  {" "}
                  <CustomLink
                    url={PATCHING_END_USER_EXPERIENCE_URL}
                    text="End user experience"
                    newTab
                  />
                </>
              )}
          </p>
        )}
        {hasOverflowApps && (
          <DataSet
            title="Apps"
            value={titles
              .map(toSoftwareTitle)
              .map((t) => getDisplayedSoftwareName(t.title, t.display_name))
              .join(", ")}
            multiline
          />
        )}
        {hasDetailsContent && (
          <RevealButton
            isShowing={showDetails}
            showText="Details"
            hideText="Details"
            caretPosition="after"
            onClick={() => setShowDetails((s) => !s)}
          />
        )}
        {showDetails && scriptResult?.script_contents && (
          <Textarea label="Notification script:" variant="code">
            {scriptResult.script_contents}
          </Textarea>
        )}
        {showDetails && outputBlock && (
          <div className={`${baseClass}__output-section`}>
            <p className={`${baseClass}__output-label`}>
              The{" "}
              <TooltipWrapper
                tipContent="Fleet records the last 10,000 characters to prevent downtime."
                tooltipClass={`${baseClass}__output-tooltip`}
                delayInMs={500}
                position="bottom-start"
              >
                output recorded
              </TooltipWrapper>{" "}
              when Fleet ran the script above:
            </p>
            <Textarea variant="code">{outputBlock}</Textarea>
          </div>
        )}
      </div>
    );
  };

  return (
    <Modal
      className={baseClass}
      title="Details"
      onExit={onCancel}
      onEnter={onCancel}
    >
      {renderContent()}
      <ModalFooter primaryButtons={<Button onClick={onCancel}>Done</Button>} />
    </Modal>
  );
};

export default NotifyBeforePatchingDetailsModal;
