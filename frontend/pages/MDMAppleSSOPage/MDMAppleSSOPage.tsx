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

const baseClass = "mdm-apple-sso-page";

const DEPSSOLoginPage = ({
  location: { pathname, query },
  params,
}: WithRouterProps<Params, IMDMSSOParams>) => {
  const [redirecting, setRedirecting] = useState(false);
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
  // The setup_experience page waits for the Sign in button, which also retries a failed attempt: on the Windows sign-in
  // screen there's no way to reload the page.
  const { error, refetch, isFetching } = useQuery<IMdmSSOResponse, AxiosError>(
    ["dep_sso"],
    () => mdmAPI.initiateMDMAppleSSO({ ...query, initiator }),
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

  if (initiator === "setup_experience") {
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
          >
            <div>Sign in</div>
          </Button>
          {error && !isFetching && (
            <p className={`${baseClass}__error`} role="alert">
              Couldn&apos;t start signing in. Try again. If this keeps
              happening, contact your IT team.
            </p>
          )}
          <p className={`${baseClass}__transparency-link`}>
            <CustomLink
              text="Why am I seeing this?"
              url="https://fleetdm.com/better"
              newTab
            />
          </p>
        </div>
      </AuthenticationFormWrapper>
    );
  }

  return <div className={baseClass}>{error ? <SSOError /> : <Spinner />}</div>;
};

export default DEPSSOLoginPage;
