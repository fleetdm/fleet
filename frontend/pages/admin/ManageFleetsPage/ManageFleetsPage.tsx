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

// Primo and GitOps modes both disable creation; `disabledTooltip` carries
// the reason copy (null when enabled). Used as both the Table's
// actionButton and the empty-state primaryButton (with a layout className).
interface IAddFleetButtonProps {
  disabledTooltip: React.ReactNode;
  onClick: () => void;
  className?: string;
}

const AddFleetButton = ({
  disabledTooltip,
  onClick,
  className,
}: IAddFleetButtonProps): JSX.Element => {
  const button = (
    <Button
      disabled={!!disabledTooltip}
      onClick={onClick}
      className={className}
    >
      Add fleet
    </Button>
  );
  if (!disabledTooltip) return button;
  return (
    <TooltipWrapper
      tipContent={disabledTooltip}
      position="top"
      underline={false}
      showArrow
      tipOffset={8}
    >
      {button}
    </TooltipWrapper>
  );
};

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

  // Open the create modal when arriving with ?create_fleet=1 (e.g., from the
  // command palette). Gate on the same predicate as the in-page button, and
  // wait for config so a stale false can't slip through.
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

  const toggleCreateFleetModal = useCallback(() => {
    setShowCreateFleetModal((v) => !v);
    setBackendValidators({});
  }, []);

  const toggleDeleteFleetModal = useCallback((fleet?: IFleet) => {
    setShowDeleteFleetModal((v) => !v);
    setFleetEditing(fleet);
  }, []);

  const toggleRenameFleetModal = useCallback((fleet?: IFleet) => {
    setShowRenameFleetModal((v) => !v);
    setBackendValidators({});
    setFleetEditing(fleet);
  }, []);

  // Completion handlers close modals explicitly instead of toggling them.
  // Toggling is racy against user-initiated cancel mid-request: Cancel closes
  // the modal, then the request's success/error toggle flips closed -> open,
  // reopening the dismissed modal.
  const onCreateSubmit = useCallback(
    (formData: IFleetFormData) => {
      setIsUpdatingFleets(true);
      teamsAPI
        .create(formData)
        .then(() => {
          notify.success(`Successfully created ${formData.name}.`);
          setBackendValidators({});
          setShowCreateFleetModal(false);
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
            setShowCreateFleetModal(false);
            setBackendValidators({});
          }
        })
        .finally(() => {
          setIsUpdatingFleets(false);
        });
    },
    [refetchMe, refetchFleets]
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
          setShowDeleteFleetModal(false);
          setFleetEditing(undefined);
        });
    }
  }, [currentTeam, fleetEditing, refetchMe, refetchFleets, setCurrentTeam]);

  const onRenameSubmit = useCallback(
    (formData: IFleetFormData) => {
      if (formData.name === fleetEditing?.name) {
        setShowRenameFleetModal(false);
        setFleetEditing(undefined);
      } else if (fleetEditing) {
        setIsUpdatingFleets(true);
        teamsAPI
          .update(formData, fleetEditing.id)
          .then(() => {
            notify.success(
              `Successfully updated fleet name to ${formData.name}.`
            );
            setBackendValidators({});
            setShowRenameFleetModal(false);
            setFleetEditing(undefined);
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
    [fleetEditing, refetchFleets]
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

  const getDisabledPrimaryActionTooltip = (): React.ReactNode => {
    if (!isCreateFleetDisabled) return null;
    if (config?.partnerships?.enable_primo) return PRIMO_TOOLTIP;
    if (config?.gitops?.repository_url) {
      return getGitOpsModeTipContent(config.gitops.repository_url);
    }
    return null;
  };
  const disabledPrimaryActionTooltip = getDisabledPrimaryActionTooltip();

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
      {!loadingFleetsError && (
        <Table<IFleetTableData>
          ariaLabel="Fleets"
          columns={tableColumns}
          data={tableData}
          getRowId={(fleet) => String(fleet.id)}
          isLoading={isFetchingFleets}
          // Client-side pagination, uncontrolled. All columns unsortable today
          // (sort bundle omitted). Name cell has its own <Link>; no row-wide nav.
          pagination={{ defaultValue: { pageIndex: 0, pageSize: 20 } }}
          countContent={<TableCount name="fleets" count={fleets?.length} />}
          actionButton={
            <AddFleetButton
              disabledTooltip={disabledPrimaryActionTooltip}
              onClick={toggleCreateFleetModal}
            />
          }
          emptyContent={
            <EmptyState
              header="No fleets yet"
              info="Add a fleet to add hosts and assign users."
              primaryButton={
                <AddFleetButton
                  disabledTooltip={disabledPrimaryActionTooltip}
                  onClick={toggleCreateFleetModal}
                  className={`${noFleetsClass}__add-button`}
                />
              }
            />
          }
        />
      )}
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
