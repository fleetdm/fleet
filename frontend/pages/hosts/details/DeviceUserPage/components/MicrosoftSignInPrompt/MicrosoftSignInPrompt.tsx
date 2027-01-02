import React from "react";

import Button from "components/buttons/Button";
import { HostPlatform } from "interfaces/platform";

const baseClass = "microsoft-sign-in-prompt";

interface IMicrosoftSignInPromptProps {
  platform: HostPlatform;
  onSignIn: () => void;
  isStarting: boolean;
  isError: boolean;
}

const MicrosoftSignInPrompt = ({
  platform,
  onSignIn,
  isStarting,
  isError,
}: IMicrosoftSignInPromptProps) => {
  const deviceName = platform === "ipados" ? "iPad" : "iPhone";
  return (
    <div className={baseClass}>
      <p className={`${baseClass}__text`}>
        Sign in to Microsoft to get access to work apps on this {deviceName}.
      </p>
      <Button onClick={onSignIn} isLoading={isStarting} disabled={isStarting}>
        Sign in to Microsoft
      </Button>
      {isError && (
        <p className={`${baseClass}__error`} role="alert">
          Couldn&apos;t start the sign-in. Try again later or contact your IT
          department.
        </p>
      )}
    </div>
  );
};

export default MicrosoftSignInPrompt;
