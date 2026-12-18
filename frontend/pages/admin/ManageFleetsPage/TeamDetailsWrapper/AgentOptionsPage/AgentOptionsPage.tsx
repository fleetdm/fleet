import yaml from "js-yaml";
import React, { useContext, useState } from "react";
import { useErrorHandler } from "react-error-boundary";
import { useQuery } from "react-query";
import { useDebouncedCallback } from "use-debounce";

import Button from "components/buttons/Button";
import CustomLink from "components/CustomLink";
import { validateYaml } from "components/forms/validators";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import PageDescription from "components/PageDescription";
import PageLoadingSpinner from "components/PageLoadingSpinner";
import { notify } from "components/ToastNotification";
// @ts-ignore
import YamlAce from "components/YamlAce";
import { AppContext } from "context/app";
import useTeamIdParam from "hooks/useTeamIdParam";
import { IApiError } from "interfaces/errors";
import { ITeam } from "interfaces/team";
import { ITeamSubnavProps } from "interfaces/team_subnav";
import osqueryOptionsAPI from "services/entities/osquery_options";
import teamsAPI, { ILoadTeamResponse } from "services/entities/teams";
import { EMPTY_AGENT_OPTIONS } from "utilities/constants";
import { constructErrorString, agentOptionsToYaml } from "utilities/yaml";

const baseClass = "agent-options";

const AgentOptionsPage = ({
  location,
  router,
}: ITeamSubnavProps): JSX.Element => {
  const gitOpsModeEnabled = useContext(AppContext).config?.gitops
    .gitops_mode_enabled;

  const { isRouteOk, teamIdForApi } = useTeamIdParam({
    location,
    router,
    includeAllTeams: false,
    includeNoTeam: false,
    permittedAccessByTeamRole: {
      admin: true,
      maintainer: false,
      observer: false,
      observer_plus: false,
      technician: false,
    },
  });

  const [teamName, setTeamName] = useState("");
  const [formData, setFormData] = useState<{ agentOptions?: string }>({});
  const [formErrors, setFormErrors] = useState<any>({});
  const [isUpdatingAgentOptions, setIsUpdatingAgentOptions] = useState(false);

  const { agentOptions } = formData;

  const handlePageError = useErrorHandler();

  const runYamlValidation = (value?: string): any => {
    const errors: any = {};
    if (value) {
      const { error: yamlError, isValid: yamlValid } = validateYaml(value);
      if (!yamlValid) {
        errors.agent_options = constructErrorString(yamlError);
      }
    }
    return errors;
  };

  // 3s pause after the last keystroke surfaces the error without flashing
  // mid-token. Submit still validates immediately.
  const debounceValidate = useDebouncedCallback((value: string) => {
    setFormErrors(runYamlValidation(value));
  }, 3000);

  const {
    isFetching: isFetchingTeamOptions,
    refetch: refetchTeamOptions,
  } = useQuery<ILoadTeamResponse, Error, ITeam>(
    ["team_details", teamIdForApi],
    () => teamsAPI.load(teamIdForApi),
    {
      enabled: isRouteOk && !!teamIdForApi,
      select: (data: ILoadTeamResponse) => data.fleet,
      onSuccess: (data) => {
        // Switching fleets reuses this page, so stale errors and queued
        // validation from the previous fleet must be dropped before the new
        // fleet's options replace formData.
        debounceValidate.cancel();
        const nextAgentOptions = agentOptionsToYaml(data.agent_options);
        setFormData({ agentOptions: nextAgentOptions });
        setFormErrors(runYamlValidation(nextAgentOptions));
        setTeamName(data.name);
      },
      onError: (error) => handlePageError(error),
      refetchOnWindowFocus: false,
    }
  );

  const onFormSubmit = (evt: React.MouseEvent<HTMLFormElement>) => {
    evt.preventDefault();

    const errors = runYamlValidation(agentOptions);
    if (Object.keys(errors).length > 0) {
      setFormErrors(errors);
      return;
    }

    setIsUpdatingAgentOptions(true);

    // Formatting of API not UI and allows empty agent options
    const formDataToSubmit = agentOptions?.trim()
      ? yaml.load(agentOptions)
      : EMPTY_AGENT_OPTIONS;

    osqueryOptionsAPI
      .updateTeam(teamIdForApi, formDataToSubmit)
      .then(() => {
        notify.success(`Successfully updated ${teamName} fleet agent options.`);
        refetchTeamOptions();
      })
      .catch((response: { data: IApiError }) => {
        console.error(response);
        const reason = response.data.errors[0].reason;
        const agentOptionsInvalid =
          reason.includes("unsupported key provided") ||
          reason.includes("invalid value type");

        notify.error(
          <>
            Couldn&apos;t update {teamName} fleet agent options:
            {reason}
            {agentOptionsInvalid && (
              <>
                <br />
                If you&apos;re not using the latest osquery, use the fleetctl
                apply --force command to override validation.
              </>
            )}
          </>,
          { response }
        );
      })
      .finally(() => {
        setIsUpdatingAgentOptions(false);
      });
  };

  const handleAgentOptionsChange = (value: string) => {
    setFormData({ ...formData, agentOptions: value });
    if (formErrors.agent_options) {
      setFormErrors({});
    }
    debounceValidate(value);
  };

  return (
    <div className={`${baseClass}`}>
      <PageDescription
        content={
          <>
            Agent options configure Fleet&apos;s agent (fleetd). When you update
            agent options, they will be applied the next time a host checks in
            to Fleet.
            <br />
            <CustomLink
              url="https://fleetdm.com/learn-more-about/agent-options"
              text="Learn more about agent options"
              newTab
              multiline
            />
          </>
        }
      />

      {isFetchingTeamOptions ? (
        <PageLoadingSpinner />
      ) : (
        <form
          className={`${baseClass}__form`}
          onSubmit={onFormSubmit}
          autoComplete="off"
        >
          <YamlAce
            wrapperClassName={`${baseClass}__text-editor-wrapper`}
            onChange={handleAgentOptionsChange}
            name="agentOptions"
            value={agentOptions}
            parseTarget
            error={formErrors.agent_options}
            label="YAML"
            disabled={gitOpsModeEnabled}
          />
          <GitOpsModeTooltipWrapper
            renderChildren={(disableChildren) => (
              <Button
                type="submit"
                disabled={disableChildren || isUpdatingAgentOptions}
                className="save-loading"
                isLoading={isUpdatingAgentOptions}
              >
                Save
              </Button>
            )}
          />
        </form>
      )}
    </div>
  );
};

export default AgentOptionsPage;
