import React, { useState } from "react";
import { WithRouterProps } from "react-router";

import AuthenticationFormWrapper from "components/AuthenticationFormWrapper";
import Button from "components/buttons/Button";
import SSOError from "components/MDM/SSOError";
import Spinner from "components/Spinner/Spinner";
import LogoOnlyNav from "components/top_nav/LogoOnlyNav";
import SettingUpYourDevice from "pages/hosts/details/DeviceUserPage/components/SettingUpYourDevice";
import { getSignInScreenStart } from "pages/MDMAppleSSOPage/helpers";
import endpoints from "utilities/endpoints";

const baseClass = "mdm-apple-sso-callback-page";

const RedirectTo = ({ url }: { url: string }) => {
  window.location.href = url;
  return <Spinner />;
};

interface ISignInScreenRetryProps {
  startUrl: string;
  sessionExpired: boolean;
}

/** The Windows sign-in screen's view has no other way back to the start. */
const SignInScreenRetry = ({
  startUrl,
  sessionExpired,
}: ISignInScreenRetryProps) => {
  const onSignInAgain = () => {
    window.location.href = startUrl;
  };

  return (
    <AuthenticationFormWrapper
      header={
        sessionExpired ? "Authentication timed out" : "Authentication failed"
      }
    >
      <div className={`${baseClass} form`}>
        <p>
          {sessionExpired
            ? "Sign in again to continue."
            : "Sign in again to continue. If this keeps happening, contact IT support."}
        </p>
        <Button
          className={`${baseClass}__retry-btn`}
          type="button"
          onClick={onSignInAgain}
        >
          Sign in again
        </Button>
      </div>
    </AuthenticationFormWrapper>
  );
};

/**
 * The setup screen fleetd shows next, before its steps are known. fleetd replaces it with the full one once it learns
 * that the sign-in finished, at its next config fetch.
 */
const SignInScreenSetupStarting = () => (
  <div className={`${baseClass}__setup-starting app-wrap`}>
    <nav className="site-nav-container">
      <LogoOnlyNav />
    </nav>
    <div className="core-wrapper low-width-supported">
      <SettingUpYourDevice />
    </div>
  </div>
);

interface IEnrollmentGateProps {
  profileToken?: string;
  eulaToken?: string;
  initiator?: string;
  error?: boolean;
  reason?: string;
}

const EnrollmentGate = ({
  profileToken,
  eulaToken,
  initiator,
  error,
  reason,
}: IEnrollmentGateProps) => {
  const [showEULA, setShowEULA] = useState(Boolean(eulaToken));

  const deviceinfo = localStorage.getItem("deviceinfo") || "";

  const signInScreenStart = getSignInScreenStart();

  if ((!profileToken && initiator !== "setup_experience") || error) {
    if (signInScreenStart) {
      return (
        <SignInScreenRetry
          startUrl={signInScreenStart}
          sessionExpired={reason === "session_expired"}
        />
      );
    }
    return <SSOError sessionExpired={reason === "session_expired"} />;
  }

  if (initiator === "setup_experience") {
    if (signInScreenStart) {
      return <SignInScreenSetupStarting />;
    }
    return (
      <AuthenticationFormWrapper header="Authentication complete">
        <div className={`${baseClass} form`}>
          <p>You’re done! You may now close this window.</p>
        </div>
      </AuthenticationFormWrapper>
    );
  }

  if (showEULA && eulaToken) {
    return (
      <div className={`${baseClass}__eula-wrapper`}>
        <h3>Terms and conditions</h3>
        <iframe
          src={`/api${endpoints.MDM_EULA(eulaToken)}`}
          width="100%"
          title="eula"
        />
        <Button
          onClick={() => setShowEULA(false)}
          variant="oversized"
          className={`${baseClass}__agree-btn`}
        >
          Agree and continue
        </Button>
      </div>
    );
  }

  return (
    <RedirectTo
      url={endpoints.MDM_APPLE_ENROLLMENT_PROFILE(
        profileToken as string,
        deviceinfo
      )}
    />
  );
};

interface IMDMSSOCallbackQuery {
  eula_token?: string;
  profile_token?: string;
  initiator?: string;
  error?: boolean;
  reason?: string;
}

const MDMAppleSSOCallbackPage = (
  props: WithRouterProps<object, IMDMSSOCallbackQuery>
) => {
  const {
    eula_token,
    profile_token,
    initiator,
    error,
    reason,
  } = props.location.query;
  return (
    <div className={baseClass}>
      <EnrollmentGate
        eulaToken={eula_token}
        profileToken={profile_token}
        initiator={initiator}
        error={error}
        reason={reason}
      />
    </div>
  );
};

export default MDMAppleSSOCallbackPage;
