import { isEqual } from "lodash";
import React, { useContext, useState } from "react";
import { useQuery, useQueryClient } from "react-query";
import { InjectedRouter } from "react-router";

import BackButton from "components/BackButton";
import DataError from "components/DataError";
import MainContent from "components/MainContent";
import PageLoadingSpinner from "components/PageLoadingSpinner";
import { notify } from "components/ToastNotification";
import { AppContext } from "context/app";
import { IFormErrors } from "hooks/useFormValidation";
import { IApiError } from "interfaces/errors";
import { IExternalIdentitiesResponse } from "interfaces/external_identity";
import { IInvite, IEditInviteFormData } from "interfaces/invite";
import { ITeam } from "interfaces/team";
import { IUser } from "interfaces/user";
import PATHS from "router/paths";
import invitesAPI from "services/entities/invites";
import teamsAPI, { ILoadTeamsResponse } from "services/entities/teams";
import usersAPI from "services/entities/users";

import ApiUserForm from "../components/ApiUserForm";
import { IApiUserFormData } from "../components/ApiUserForm/ApiUserForm";
import UserForm from "../components/UserForm";
import { IUserFormData } from "../components/UserForm/UserForm";
import { getUserFieldErrors } from "../helpers/userManagementHelpers";

const baseClass = "edit-user-page";

interface IEditUserPageProps {
  router: InjectedRouter;
  params: { user_id: string };
  location: {
    query?: { type?: string };
  };
}

const EditUserPage = ({ router, params, location }: IEditUserPageProps) => {
  const entityId = parseInt(params.user_id, 10);
  const isInvite = location.query?.type === "invite";
  const { config, isPremiumTier } = useContext(AppContext);

  const queryClient = useQueryClient();
  const [formErrors, setFormErrors] = useState<IFormErrors>({});
  const [isSubmitting, setIsSubmitting] = useState(false);

  // Fetch user (when not an invite)
  const { data: user, isLoading: isLoadingUser, error: userError } = useQuery<
    IUser,
    Error
  >(["user", entityId], () => usersAPI.getUserById(entityId), {
    enabled: !isInvite,
  });

  // Fetch invite (when editing an invite)
  const {
    data: invite,
    isLoading: isLoadingInvite,
    error: inviteError,
  } = useQuery<IInvite[], Error, IInvite | undefined>(
    ["invites", entityId],
    () => invitesAPI.loadAll({ globalFilter: "" }),
    {
      enabled: isInvite,
      select: (invites) => invites.find((i) => i.id === entityId),
    }
  );

  const { data: teams, isLoading: isLoadingTeams } = useQuery<
    ILoadTeamsResponse,
    Error,
    ITeam[]
  >(["teams"], () => teamsAPI.loadAll(), {
    enabled: !!isPremiumTier,
    select: (data: ILoadTeamsResponse) => data.fleets,
  });

  const isApiOnlyUser = !isInvite && !!user?.api_only;
  // On error (e.g. the server predates external identities) the section stays hidden.
  const {
    data: externalIdentities,
    isLoading: isLoadingExternalIdentities,
  } = useQuery<IExternalIdentitiesResponse, Error>(
    ["apiOnlyUserExternalIdentities", entityId],
    () => usersAPI.getApiOnlyUserExternalIdentities(entityId),
    { enabled: isApiOnlyUser, retry: false }
  );

  const isLoading =
    (isInvite ? isLoadingInvite : isLoadingUser) ||
    (isPremiumTier && isLoadingTeams) ||
    (isApiOnlyUser && isLoadingExternalIdentities);
  const hasError = isInvite ? !!inviteError : !!userError;
  const entityData = isInvite ? invite : user;

  const handleHumanUserSubmit = (formData: IUserFormData) => {
    if (!entityData) return undefined;
    setIsSubmitting(true);
    setFormErrors({});

    if (isInvite) {
      return invitesAPI
        .update(entityId, (formData as unknown) as IEditInviteFormData)
        .then(() => {
          let msg = `Successfully edited ${formData.name}`;
          if (entityData.email !== formData.email) {
            msg += `. A confirmation email was sent to ${formData.email}.`;
          }
          notify.success(msg);
          router.push(PATHS.ADMIN_USERS);
        })
        .catch((inviteErrors: { data: IApiError }) => {
          const fieldErrors = getUserFieldErrors(inviteErrors);
          if (fieldErrors) {
            setFormErrors(fieldErrors);
          } else {
            notify.error(
              `Could not edit ${entityData.name}. Please try again.`,
              { response: inviteErrors }
            );
          }
        })
        .finally(() => {
          setIsSubmitting(false);
        });
    }

    // Do not update password to empty string
    if (formData.new_password === "") {
      formData.new_password = null;
    }

    // Editing a regular user
    const requestData: Record<string, unknown> = {};
    if (formData.name !== entityData.name) requestData.name = formData.name;
    if (formData.email !== entityData.email) requestData.email = formData.email;
    if (formData.sso_enabled !== (entityData as IUser).sso_enabled)
      requestData.sso_enabled = formData.sso_enabled;
    if (formData.mfa_enabled !== (entityData as IUser).mfa_enabled)
      requestData.mfa_enabled = formData.mfa_enabled;
    if (formData.global_role !== entityData.global_role)
      requestData.global_role = formData.global_role;
    if (formData.fleets && formData.fleets.length > 0)
      requestData.fleets = formData.fleets;
    if (formData.new_password) requestData.new_password = formData.new_password;

    let successMessage = `Successfully edited ${formData.name}`;
    if (entityData.email !== formData.email) {
      successMessage += `. A confirmation email was sent to ${formData.email}.`;
    }

    return usersAPI
      .update(entityId, requestData)
      .then(() => {
        queryClient.invalidateQueries(["user", entityId]);
        notify.success(successMessage);
        router.push(PATHS.ADMIN_USERS);
      })
      .catch((userErrors: { data: IApiError }) => {
        const fieldErrors = getUserFieldErrors(userErrors);
        if (fieldErrors) {
          setFormErrors(fieldErrors);
        } else {
          notify.error(`Could not edit ${entityData.name}. Please try again.`, {
            response: userErrors,
          });
        }
      })
      .finally(() => {
        setIsSubmitting(false);
      });
  };

  const handleApiUserSubmit = (formData: IApiUserFormData) => {
    if (!entityData) return undefined;
    setIsSubmitting(true);
    setFormErrors({});

    return usersAPI
      .updateApiOnlyUser(entityId, {
        name: formData.name,
        global_role: formData.global_role,
        fleets: formData.fleets.map((f) => ({
          id: f.id,
          role: f.role ?? "observer",
        })),
        api_endpoints: formData.api_endpoints,
      })
      .then(
        () => {
          queryClient.invalidateQueries(["user", entityId]);
          const newIdentities = formData.external_identities;
          if (
            !newIdentities ||
            isEqual(newIdentities, externalIdentities?.external_identities)
          ) {
            return true;
          }
          return usersAPI
            .updateApiOnlyUserExternalIdentities(entityId, newIdentities)
            .then(() => {
              queryClient.invalidateQueries([
                "apiOnlyUserExternalIdentities",
                entityId,
              ]);
              return true;
            })
            .catch((response: unknown) => {
              // The user's other changes are saved; stay so the bindings can be fixed.
              notify.error(
                `Saved ${formData.name}, but could not update its external identities.`,
                { response }
              );
              return false;
            });
        },
        () => {
          notify.error(`Could not edit ${entityData.name}. Please try again.`);
          return false;
        }
      )
      .then((saved) => {
        if (saved) {
          notify.success(`Successfully edited ${formData.name}.`);
          router.push(PATHS.ADMIN_USERS);
        }
      })
      .finally(() => {
        setIsSubmitting(false);
      });
  };

  if (isLoading) {
    return (
      <MainContent className={baseClass}>
        <PageLoadingSpinner />
      </MainContent>
    );
  }

  if (hasError || !entityData) {
    return (
      <MainContent className={baseClass}>
        <BackButton text="Back to users" path={PATHS.ADMIN_USERS} />
        <DataError />
      </MainContent>
    );
  }

  const showApiForm = !isInvite && (entityData as IUser).api_only;

  return (
    <MainContent className={baseClass}>
      <BackButton text="Back to users" path={PATHS.ADMIN_USERS} />
      {showApiForm ? (
        <>
          <h1>Edit API-only user</h1>
          <ApiUserForm
            onCancel={() => router.push(PATHS.ADMIN_USERS)}
            onSubmit={handleApiUserSubmit}
            availableTeams={teams || []}
            defaultData={{
              name: entityData.name,
              global_role: entityData.global_role,
              fleets: entityData.fleets,
              api_endpoints: (entityData as IUser).api_endpoints,
              external_identities: externalIdentities?.external_identities,
            }}
            isSubmitting={isSubmitting}
            isPremiumTier={isPremiumTier}
            externalIdentityIssuers={externalIdentities?.issuers}
          />
        </>
      ) : (
        <>
          <h1>Edit user</h1>
          <UserForm
            onCancel={() => router.push(PATHS.ADMIN_USERS)}
            onSubmit={handleHumanUserSubmit}
            availableTeams={teams || []}
            isPremiumTier={isPremiumTier || false}
            smtpConfigured={config?.smtp_settings?.configured || false}
            sesConfigured={config?.email?.backend === "ses" || false}
            canUseSso={config?.sso_settings?.enable_sso || false}
            isSsoEnabled={entityData?.sso_enabled}
            isMfaEnabled={(entityData as IUser).mfa_enabled}
            isApiOnly={false}
            isInvitePending={isInvite}
            isModifiedByGlobalAdmin
            defaultName={entityData?.name}
            defaultEmail={entityData?.email}
            defaultGlobalRole={entityData?.global_role}
            defaultTeams={entityData?.fleets}
            serverErrors={formErrors}
            isUpdatingUsers={isSubmitting}
          />
        </>
      )}
    </MainContent>
  );
};

export default EditUserPage;
