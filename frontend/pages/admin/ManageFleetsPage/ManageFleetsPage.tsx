import React, {
  useState,
  useCallback,
  useContext,
  useEffect,
  useMemo,
} from "react";
import { useErrorHandler } from "react-error-boundary";
import { useQuery } from "react-query";
import { InjectedRouter } from "react-router";

import Button from "components/buttons/Button";
import CustomLink from "components/CustomLink";
import TableDataError from "components/DataError";
import EmptyState from "components/EmptyState";
import PageDescription from "components/PageDescription";
import { Table } from "components/Table";
import TableCount from "components/TableContainer/TableCount";
import { notify } from "components/ToastNotification";
import TooltipWrapper from "components/TooltipWrapper";
import { AppContext } from "context/app";
import { ITeam as IFleet } from "interfaces/team";
import PATHS from "router/paths";
import teamsAPI, {
  ILoadTeamsResponse,
  ITeamFormData as IFleetFormData,
} from "services/entities/teams";
import usersAPI, { IGetMeResponse } from "services/entities/users";
import { LEARN_MORE_ABOUT_BASE_LINK, PRIMO_TOOLTIP } from "utilities/constants";
import { getGitOpsModeTipContent } from "utilities/helpers";

import CreateFleetModal from "./components/CreateFleetModal";
import DeleteFleetModal from "./components/DeleteFleetModal";
import RenameFleetModal from "./components/RenameFleetModal";
import {
  generateFleetsColumns,
  generateDataSet,
  IFleetTableData,
} from "./FleetTableConfig";
import { getFleetNameError } from "./helpers";

const baseClass = "manage-fleets";
const noFleetsClass = "no-fleets";

interface IManageFleetsPageProps {
  router: InjectedRouter;
  location: {
    pathname: string;
    query: { create_fleet?: string };
  };
}

const ManageFleetsPage = ({
  router,
  location,
}: IManageFleetsPageProps): JSX.Element => {
  const {
    currentTeam,
    setCurrentTeam,
    setCurrentUser,
    setAvailableTeams,
    setUserSettings,
    config,
  } = useContext(AppContext);

  const [isUpdatingFleets, setIsUpdatingFleets] = useState(false);
  const [showCreateFleetModal, setShowCreateFleetModal] = useState(false);

  // Mirror the gate used by the in-page "Add fleet" button:
  // Primo mode and GitOps mode both disable creation.
  const isCreateFleetDisabled =
    !!config?.partnerships?.enable_primo ||
    !!(config?.gitops?.gitops_mode_enabled && config?.gitops?.repository_url);

  // Open the create modal when arriving with ?create_fleet=1 (e.g., from
  // the command palette). Gate on the same predicate as the in-page
  // button — the param alone must not bypass Primo/GitOps restrictions.
  // Wait for config to load before evaluating so the deep link can't
  // slip through while isCreateFleetDisabled is still a stale false.
  useEffect(() => {
    if (location.query.create_fleet !== "1") return;
    if (!config) return;
    if (!isCreateFleetDisabled) {
      setShowCreateFleetModal(true);
    }
    const rest = { ...location.query };
    delete rest.create_fleet;
    router.replace({ pathname: location.pathname, query: rest });
  }, [
    location.query,
    location.pathname,
    router,
    isCreateFleetDisabled,
    config,
  ]);
  const [showDeleteFleetModal, setShowDeleteFleetModal] = useState(false);
  const [showRenameFleetModal, setShowRenameFleetModal] = useState(false);
  const [fleetEditing, setFleetEditing] = useState<IFleet>();
  const [backendValidators, setBackendValidators] = useState<{
    [key: string]: string;
  }>({});
  const handlePageError = useErrorHandler();

  const { refetch: refetchMe } = useQuery(["me"], () => usersAPI.me(), {
    enabled: false,
    onSuccess: ({ user, available_fleets, settings }: IGetMeResponse) => {
      setCurrentUser(user);
      setAvailableTeams(user, available_fleets);
      setUserSettings(settings);
    },
  });

  const {
    data: fleets,
    isFetching: isFetchingFleets,
    error: loadingFleetsError,
    refetch: refetchFleets,
  } = useQuery<ILoadTeamsResponse, Error, IFleet[]>(
    ["teams"],
    () => teamsAPI.loadAll(),
    {
      select: (data: ILoadTeamsResponse) => data.fleets,
      onError: (error) => handlePageError(error),
    }
  );

  // TODO: Cleanup useCallbacks, add missing dependencies, use state setter functions, e.g.,
  // `setShowCreateFleetModal((prevState) => !prevState)`, instead of including state
  // variables as dependencies for toggles, etc.

  const toggleCreateFleetModal = useCallback(() => {
    setShowCreateFleetModal(!showCreateFleetModal);
    setBackendValidators({});
  }, [showCreateFleetModal, setShowCreateFleetModal, setBackendValidators]);

  const toggleDeleteFleetModal = useCallback(
    (fleet?: IFleet) => {
      setShowDeleteFleetModal(!showDeleteFleetModal);
      fleet ? setFleetEditing(fleet) : setFleetEditing(undefined);
    },
    [showDeleteFleetModal, setShowDeleteFleetModal, setFleetEditing]
  );

  const toggleRenameFleetModal = useCallback(
    (fleet?: IFleet) => {
      setShowRenameFleetModal(!showRenameFleetModal);
      setBackendValidators({});
      fleet ? setFleetEditing(fleet) : setFleetEditing(undefined);
    },
    [
      showRenameFleetModal,
      setShowRenameFleetModal,
      setFleetEditing,
      setBackendValidators,
    ]
  );

  const onCreateSubmit = useCallback(
    (formData: IFleetFormData) => {
      setIsUpdatingFleets(true);
      teamsAPI
        .create(formData)
        .then(() => {
          notify.success(`Successfully created ${formData.name}.`);
          setBackendValidators({});
          toggleCreateFleetModal();
          refetchMe();
          refetchFleets();
        })
        .catch((createError: unknown) => {
          const nameError = getFleetNameError(createError, formData.name);
          if (nameError) {
            setBackendValidators({ name: nameError });
          } else {
            notify.error("Could not create fleet. Please try again.", {
              response: createError,
            });
            toggleCreateFleetModal();
          }
        })
        .finally(() => {
          setIsUpdatingFleets(false);
        });
    },
    [toggleCreateFleetModal, refetchMe, refetchFleets]
  );

  const onDeleteSubmit = useCallback(() => {
    if (fleetEditing) {
      setIsUpdatingFleets(true);
      teamsAPI
        .destroy(fleetEditing.id)
        .then(() => {
          notify.success(`Successfully deleted ${fleetEditing.name}.`);
          if (currentTeam?.id === fleetEditing.id) {
            setCurrentTeam(undefined);
          }
        })
        .catch(() => {
          notify.error(
            `Could not delete ${fleetEditing.name}. Please try again.`
          );
        })
        .finally(() => {
          setIsUpdatingFleets(false);
          refetchMe();
          refetchFleets();
          toggleDeleteFleetModal();
        });
    }
  }, [
    currentTeam,
    fleetEditing,
    refetchMe,
    refetchFleets,
    setCurrentTeam,
    toggleDeleteFleetModal,
  ]);

  const onRenameSubmit = useCallback(
    (formData: IFleetFormData) => {
      if (formData.name === fleetEditing?.name) {
        toggleRenameFleetModal();
      } else if (fleetEditing) {
        setIsUpdatingFleets(true);
        teamsAPI
          .update(formData, fleetEditing.id)
          .then(() => {
            notify.success(
              `Successfully updated fleet name to ${formData.name}.`
            );
            setBackendValidators({});
            toggleRenameFleetModal();
            refetchFleets();
          })
          .catch((updateError: unknown) => {
            const nameError = getFleetNameError(updateError, formData.name);
            if (nameError) {
              setBackendValidators({ name: nameError });
            } else {
              notify.error(
                `Could not rename ${fleetEditing.name}. Please try again.`,
                { response: updateError }
              );
            }
          })
          .finally(() => {
            setIsUpdatingFleets(false);
          });
      }
    },
    [fleetEditing, toggleRenameFleetModal, refetchFleets]
  );

  const onActionSelection = useCallback(
    (action: string, fleet: IFleet): void => {
      switch (action) {
        case "rename":
          toggleRenameFleetModal(fleet);
          break;
        case "delete":
          toggleDeleteFleetModal(fleet);
          break;
        default:
      }
    },
    [toggleRenameFleetModal, toggleDeleteFleetModal]
  );

  const tableColumns = useMemo(() => generateFleetsColumns(onActionSelection), [
    onActionSelection,
  ]);
  const tableData = useMemo(() => (fleets ? generateDataSet(fleets) : []), [
    fleets,
  ]);

  const renderFleetCount = useCallback(() => {
    return <TableCount name="fleets" count={fleets?.length} />;
  }, [fleets]);

  const disabledPrimaryActionTooltip = (() => {
    if (!isCreateFleetDisabled) return null;
    if (config?.partnerships?.enable_primo) return PRIMO_TOOLTIP;
    if (config?.gitops?.repository_url) {
      return getGitOpsModeTipContent(config.gitops.repository_url);
    }
    return null;
  })();

  return (
    <div className={baseClass}>
      <PageDescription
        content={
          <>
            Use fleets to group hosts together with their own controls, reports,
            and policies.{" "}
            <CustomLink
              text="Learn more"
              url={`${LEARN_MORE_ABOUT_BASE_LINK}/fleets`}
              newTab
            />
          </>
        }
      />
      {loadingFleetsError && <TableDataError />}
      {!loadingFleetsError &&
        (() => {
          // "Add fleet" moves OUT of the table (per migration playbook) so the
          // Table doesn't need to carry actionButton anymore. Rendered in a
          // header row above the Table, plus inside the empty-state.
          const rawAddButton = (
            <Button
              disabled={!!disabledPrimaryActionTooltip}
              onClick={toggleCreateFleetModal}
            >
              Add fleet
            </Button>
          );
          const addFleetButton = disabledPrimaryActionTooltip ? (
            <TooltipWrapper
              tipContent={disabledPrimaryActionTooltip}
              position="top"
              underline={false}
              showArrow
              tipOffset={8}
            >
              {rawAddButton}
            </TooltipWrapper>
          ) : (
            rawAddButton
          );

          const emptyStatePrimaryButton = disabledPrimaryActionTooltip ? (
            <TooltipWrapper
              tipContent={disabledPrimaryActionTooltip}
              position="top"
              underline={false}
              showArrow
              tipOffset={8}
            >
              <Button
                disabled
                onClick={toggleCreateFleetModal}
                className={`${noFleetsClass}__create-button`}
              >
                Add fleet
              </Button>
            </TooltipWrapper>
          ) : (
            <Button
              onClick={toggleCreateFleetModal}
              className={`${noFleetsClass}__create-button`}
            >
              Add fleet
            </Button>
          );

          return (
            <>
              <div className={`${baseClass}__add-fleet-row`}>
                {addFleetButton}
              </div>
              <Table<IFleetTableData>
                ariaLabel="Fleets"
                columns={tableColumns}
                data={tableData}
                getRowId={(fleet) => String(fleet.id)}
                isLoading={isFetchingFleets}
                // Client-side paging, uncontrolled. All columns are unsortable
                // today (sort bundle omitted entirely).
                pagination={{ defaultValue: { pageIndex: 0, pageSize: 20 } }}
                rowLinkTo={(fleet) => PATHS.FLEET_DETAILS_USERS(fleet.id)}
                router={router}
                countContent={renderFleetCount()}
                emptyContent={
                  <EmptyState
                    header="No fleets yet"
                    info="Add a fleet to add hosts and assign users."
                    primaryButton={emptyStatePrimaryButton}
                  />
                }
              />
            </>
          );
        })()}
      {showCreateFleetModal && (
        <CreateFleetModal
          onCancel={toggleCreateFleetModal}
          onSubmit={onCreateSubmit}
          backendValidators={backendValidators}
          isUpdatingFleets={isUpdatingFleets}
        />
      )}
      {showDeleteFleetModal && (
        <DeleteFleetModal
          onCancel={toggleDeleteFleetModal}
          onSubmit={onDeleteSubmit}
          name={fleetEditing?.name || ""}
          isUpdatingFleets={isUpdatingFleets}
        />
      )}
      {showRenameFleetModal && (
        <RenameFleetModal
          onCancel={toggleRenameFleetModal}
          onSubmit={onRenameSubmit}
          defaultName={fleetEditing?.name || ""}
          backendValidators={backendValidators}
          isUpdatingFleets={isUpdatingFleets}
        />
      )}
    </div>
  );
};

export default ManageFleetsPage;
