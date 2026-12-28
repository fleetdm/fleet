import { AxiosError } from "axios";
import React, { useCallback, useContext, useEffect } from "react";
import { useQuery } from "react-query";
import { InjectedRouter } from "react-router";
import { Params } from "react-router/lib/Router";

import AuthenticationFormWrapper from "components/AuthenticationFormWrapper";
import ConfirmSSOInviteForm from "components/forms/ConfirmSSOInviteForm";
import Spinner from "components/Spinner";
import { notify } from "components/ToastNotification";
import { AppContext } from "context/app";
import { getErrorReason } from "interfaces/errors";
import { IInvite } from "interfaces/invite";
import paths from "router/paths";
import inviteAPI, { IValidateInviteResponse } from "services/entities/invites";
import sessionsAPI from "services/entities/sessions";
import usersAPI from "services/entities/users";
import { DEFAULT_USE_QUERY_OPTIONS } from "utilities/constants";

interface IConfirmSSOInvitePageProps {
  params: Params;
  router: InjectedRouter;
}

const baseClass = "confirm-invite-page";

const ConfirmSSOInvitePage = ({
  params,
  router,
}: IConfirmSSOInvitePageProps) => {
  const { invite_token } = params;
  const { currentUser } = useContext(AppContext);

  useEffect(() => {
    if (currentUser) {
      router.push(paths.DASHBOARD);
    }
  }, [currentUser, router]);

  const {
    data: validInvite,
    error: validateInviteError,
    isLoading: isVerifyingInvite,
  } = useQuery<IValidateInviteResponse, AxiosError, IInvite>(
    ["invite", invite_token],
    () => inviteAPI.verify(invite_token),
    {
      ...DEFAULT_USE_QUERY_OPTIONS,
      select: (resp: IValidateInviteResponse) => resp.invite,
    }
  );

  const usePasswordInvite = validInvite?.sso_enabled === false;

  useEffect(() => {
    if (!currentUser && usePasswordInvite) {
      router.replace(
        `${paths.LOGIN}/invites/${encodeURIComponent(invite_token)}`
      );
    }
  }, [currentUser, invite_token, router, usePasswordInvite]);

  const onSubmit = useCallback(
    async (name: string) => {
      // The form is only rendered once the invite has been verified, so
      // validInvite is always defined here. The early return tightens
      // types and guards against future drift.
      if (!validInvite) return;

      try {
        await usersAPI.create({
          email: validInvite.email,
          invite_token,
          name,
          sso_invite: true,
        });
        const { url } = await sessionsAPI.initializeSSO(paths.DASHBOARD);
        window.location.href = url;
      } catch (error) {
        notify.error(getErrorReason(error), { response: error });
      }
    },
    [invite_token, validInvite]
  );

  const isInvalidInvite =
    !isVerifyingInvite && (!!validateInviteError || !validInvite);
  const isBlockedSSOInvite = !!getErrorReason(validateInviteError, {
    nameEquals: "sso_enabled",
  });
  const inviteHeader = isInvalidInvite
    ? "Invalid invite token"
    : "Welcome to Fleet";

  const renderContent = () => {
    if (isVerifyingInvite || usePasswordInvite) {
      return <Spinner />;
    }

    if (isBlockedSSOInvite) {
      return (
        <p className={`${baseClass}__description`}>
          Fleet has switched to a new sign-in method. Contact your Fleet
          administrator to set up access.
        </p>
      );
    }

    if (isInvalidInvite) {
      return (
        <p className={`${baseClass}__description`}>
          This invite token is invalid. Please confirm your invite link.
        </p>
      );
    }

    return (
      <>
        <p className={`${baseClass}__description`}>
          Please provide your name to get started.
        </p>
        <ConfirmSSOInviteForm
          defaultName={validInvite?.name}
          email={validInvite?.email}
          handleSubmit={onSubmit}
        />
      </>
    );
  };

  return (
    <AuthenticationFormWrapper
      header={isBlockedSSOInvite ? "Invitation unavailable" : inviteHeader}
      className={baseClass}
    >
      {renderContent()}
    </AuthenticationFormWrapper>
  );
};

export default ConfirmSSOInvitePage;
