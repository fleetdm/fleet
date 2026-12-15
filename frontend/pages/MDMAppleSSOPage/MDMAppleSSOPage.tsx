import { AxiosError } from "axios";
import React, { useState } from "react";
import { useQuery } from "react-query";
import { WithRouterProps } from "react-router";
import { Params } from "react-router/lib/Router";

import AuthenticationFormWrapper from "components/AuthenticationFormWrapper";
import Button from "components/buttons/Button";
import CustomLink from "components/CustomLink";
import SSOError from "components/MDM/SSOError";
import Spinner from "components/Spinner/Spinner";
import { IMdmSSOResponse } from "interfaces/mdm";
import mdmAPI, { IMDMSSOParams } from "services/entities/mdm";

import {
  forgetSignInScreenStart,
  getSignInStartErrorMessage,
  getSignInStartErrorReason,
  rememberSignInScreenStart,
} from "./helpers";

const baseClass = "mdm-apple-sso-page";

export interface IMDMSSOPageQuery extends IMDMSSOParams {
  /** Set on the Windows sign-in screen's link when the IdP can't be used. */
  sign_in_error?: string;
}

const DEPSSOLoginPage = ({
  location: { pathname, query },
  params,
}: WithRouterProps<Params, IMDMSSOPageQuery>) => {
  const [redirecting, setRedirecting] = useState(false);
  const { sign_in_error: initialSignInError, ...ssoParams } = query;
  localStorage.setItem("deviceinfo", query.deviceinfo || "");
  let initiator = query.initiator;
  if (!initiator) {
    if (pathname.startsWith("/mdm/apple/account_driven_enroll/sso")) {
      // While I acknowledge startsWith for route matching is a bit brittle
      // I couldn't find a better way, since the pathname is the actual resolved value and not the placeholder route.
      if (params.token) {
        initiator = `account_driven_enroll:${params.token}`;
      } else {
        initiator = "account_driven_enroll";
      }
    } else {
      initiator = "mdm_sso";
    }
  }
  // setup_experience waits for Sign in, which also retries a failed attempt:
  // the Windows sign-in screen has no way to reload the page.
  const { error, refetch, isFetching } = useQuery<IMdmSSOResponse, AxiosError>(
    ["dep_sso"],
    () => mdmAPI.initiateMDMAppleSSO({ ...ssoParams, initiator }),
    {
      enabled: initiator !== "setup_experience",
      retry: false,
      refetchOnWindowFocus: false,
      onSuccess: ({ url }) => {
        setRedirecting(true);
        window.location.href = url;
      },
    }
  );

  // Only the Windows sign-in screen's link carries a sign-in token. Any other start page in this tab is a different sign-in,
  // whose callback mustn't offer to go back to that screen.
  const isSignInScreen =
    initiator === "setup_experience" && !!query.sign_in_token;
  if (isSignInScreen) {
    rememberSignInScreenStart(window.location.href);
  } else {
    forgetSignInScreenStart();
  }

  if (initiator === "setup_experience") {
    // Before the first attempt, the reason Fleet put in the link applies.
    const signInErrorReason = error
      ? getSignInStartErrorReason(error)
      : initialSignInError;
    const showSignInError =
      !isFetching && !redirecting && (!!error || !!initialSignInError);
    return (
      <AuthenticationFormWrapper header="Authentication required">
        <div className={`${baseClass} form`}>
          <p>
            Your organization requires you to authenticate before setting up
            your device. Please sign in to continue.
          </p>
          <Button
            className={`${baseClass}__sso-btn`}
            type="button"
            title="Single sign-on"
            onClick={() => refetch()}
            isLoading={isFetching || redirecting}
            disabled={isFetching || redirecting}
          >
            <div>Sign in</div>
          </Button>
          {showSignInError && (
            <p className={`${baseClass}__error`} role="alert">
              {getSignInStartErrorMessage(signInErrorReason)}
            </p>
          )}
          {/* Links do nothing in the sign-in screen's view. */}
          {!isSignInScreen && (
            <p className={`${baseClass}__transparency-link`}>
              <CustomLink
                text="Why am I seeing this?"
                url="https://fleetdm.com/better"
                newTab
              />
            </p>
          )}
        </div>
      </AuthenticationFormWrapper>
    );
  }

  return <div className={baseClass}>{error ? <SSOError /> : <Spinner />}</div>;
};

export default DEPSSOLoginPage;
