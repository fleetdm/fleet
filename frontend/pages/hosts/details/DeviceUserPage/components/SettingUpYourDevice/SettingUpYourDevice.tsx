import React, { useState } from "react";

import RevealButton from "components/buttons/RevealButton";
import Card from "components/Card";
import Icon from "components/Icon";
import Spinner from "components/Spinner";
import Textarea from "components/Textarea";
import TooltipWrapper from "components/TooltipWrapper";
import { ISetupStep } from "interfaces/setup";
import { getDisplayedSoftwareName } from "pages/SoftwarePage/helpers";

import {
  hasRemainingSetupSteps,
  getFailedSoftwareInstall,
  hasCancelledSoftwareInstall,
} from "../../helpers";
import InfoButton from "../InfoButton";

import SetupStatusTable from "./SetupStatusTable";

const baseClass = "setting-up-your-device";

interface ISettingUpYourDevice {
  /** Undefined until the steps are known: the in-progress message shows with a spinner. */
  setupSteps?: ISetupStep[];
  toggleInfoModal?: () => void;
  requireAllSoftware?: boolean;
  platform?: string;
  /** Windows sign-in screen during zero-touch setup, where a restart doesn't retry setup. */
  onSignInScreen?: boolean;
}

const SettingUpYourDevice = ({
  setupSteps,
  toggleInfoModal,
  requireAllSoftware = false,
  platform,
  onSignInScreen = false,
}: ISettingUpYourDevice) => {
  const [showError, setShowError] = useState(false);
  let title;
  let message;
  const failedSoftware =
    setupSteps && requireAllSoftware
      ? getFailedSoftwareInstall(setupSteps)
      : null;
  // fleetd fails zero-touch setup on a cancelled required step too, e.g. when
  // Fleet cancels the remaining steps at the time limit.
  const setupDidNotFinish =
    !failedSoftware &&
    onSignInScreen &&
    requireAllSoftware &&
    !!setupSteps &&
    !hasRemainingSetupSteps(setupSteps) &&
    hasCancelledSoftwareInstall(setupSteps);
  const setupFailed = !!failedSoftware || setupDidNotFinish;
  if (setupDidNotFinish) {
    title = "Device setup failed";
    message = (
      <>
        <p>
          Your organization requires that critical software be installed before
          you use your device. Setup didn&rsquo;t finish.
        </p>
        <p>
          <Icon name="error" color="status-error" /> Please contact your IT
          admin.
        </p>
      </>
    );
  } else if (failedSoftware) {
    title = "Device setup failed";
    message = (
      <>
        <p>
          Your organization requires that critical software be installed before
          you use your device.{" "}
          <b>
            {getDisplayedSoftwareName(
              failedSoftware.name,
              failedSoftware.display_name
            )}
          </b>{" "}
          failed to install.
        </p>
        {onSignInScreen ? (
          <p>
            <Icon name="error" color="status-error" /> Please contact your IT
            admin.
          </p>
        ) : (
          <p>
            <Icon name="error" color="status-error" />{" "}
            <TooltipWrapper
              tipContent={<>Hold down power button/Touch ID for 5 seconds</>}
            >
              Restart your device
            </TooltipWrapper>{" "}
            to try again. If this keeps happening, please contact your IT admin.
          </p>
        )}
      </>
    );
  } else if (!setupSteps || hasRemainingSetupSteps(setupSteps)) {
    title = "Setting up your device...";
    message = (
      <p>
        Your computer is currently being configured by your organization. Please
        don&rsquo;t attempt to restart or shut down the computer unless prompted
        to do so.
      </p>
    );
  } else {
    title = "Configuration complete";
    message = (
      <p>
        Your computer has been successfully configured. Setup will continue
        momentarily.
      </p>
    );
  }

  return (
    <div className={`${baseClass} main-content device-user`}>
      <Card paddingSize="xlarge">
        <div className={`${baseClass}__header`}>
          <h2>{title}</h2>
          {!setupFailed && toggleInfoModal && platform !== "darwin" && (
            <InfoButton onClick={toggleInfoModal} />
          )}
        </div>
        {message}
        {!setupSteps && <Spinner delay={0} verticalPadding="small" />}
        {setupSteps && !failedSoftware && (
          <SetupStatusTable statuses={setupSteps} />
        )}
        {failedSoftware && (
          <div className={`${baseClass}__failure-state`}>
            <RevealButton
              className={`${baseClass}__accordion-title`}
              isShowing={showError}
              showText="Details"
              hideText="Details"
              caretPosition="after"
              onClick={() => setShowError(!showError)}
            />
            {showError && (
              <Textarea variant="code">{failedSoftware.error}</Textarea>
            )}
          </div>
        )}
      </Card>
    </div>
  );
};

export default SettingUpYourDevice;
