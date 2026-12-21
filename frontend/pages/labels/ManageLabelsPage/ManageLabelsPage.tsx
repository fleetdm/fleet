import React, { useContext, useCallback, useState } from "react";
import { useQuery } from "react-query";
import { InjectedRouter } from "react-router";

import Button from "components/buttons/Button";
import DataError from "components/DataError";
import MainContent from "components/MainContent";
import PageDescription from "components/PageDescription";
import PageLoadingSpinner from "components/PageLoadingSpinner";
import { notify } from "components/ToastNotification";
import { AppContext } from "context/app";
import useGitOpsMode from "hooks/useGitOpsMode";
import { ILabel } from "interfaces/label";
import DeleteLabelModal from "pages/hosts/ManageHostsPage/components/DeleteLabelModal";
import getDeleteLabelErrorMessages from "pages/labels/helpers";
import PATHS from "router/paths";
import labelsAPI, { ILabelsResponse } from "services/entities/labels";

import LabelsTable from "./LabelsTable";

const baseClass = "manage-labels-page";

interface IManageLabelsPageProps {
  router: InjectedRouter;
}

const ManageLabelsPage = ({ router }: IManageLabelsPageProps): JSX.Element => {
  const {
    currentUser,
    isGlobalAdmin,
    isGlobalMaintainer,
    isAnyTeamMaintainerOrTeamAdmin,
    isGlobalTechnician,
    isAnyTeamTechnician,
  } = useContext(AppContext);

  const { gitOpsModeEnabled: labelsGitOpsManaged, repoURL } = useGitOpsMode(
    "labels"
  );
  const [labelToDelete, setLabelToDelete] = useState<ILabel | null>(null);
  const [isUpdating, setIsUpdating] = useState(false);

  const { data: labels, isLoading, error, refetch } = useQuery<
    ILabelsResponse,
    Error,
    ILabel[]
  >(["labels"], () => labelsAPI.loadAll(), {
    select: (data: ILabelsResponse) => data.labels,
  });

  const onCreateLabelClick = useCallback(() => {
    router.push(PATHS.NEW_LABEL);
  }, [router]);

  const onConfirmDelete = useCallback(async () => {
    if (labelToDelete) {
      // there will always be one at this point
      try {
        setIsUpdating(true);
        await labelsAPI.destroy(labelToDelete);
        notify.success(`Successfully deleted ${labelToDelete.name}.`);
        refetch();
      } catch (err) {
        notify.error(getDeleteLabelErrorMessages(err), { response: err });
      } finally {
        setLabelToDelete(null);
        setIsUpdating(false);
      }
    }
  }, [labelToDelete, refetch]);

  const onClickAction = useCallback(
    (action: string, label: ILabel): void => {
      switch (action) {
        case "view_hosts":
          router.push(PATHS.MANAGE_HOSTS_LABEL(label.id));
          break;
        case "edit":
          router.push(PATHS.EDIT_LABEL(label.id));
          break;
        case "delete":
          setLabelToDelete(label);
          break;
        default:
      }
    },
    [router]
  );

  const canAddLabel =
    isGlobalAdmin ||
    isGlobalMaintainer ||
    isAnyTeamMaintainerOrTeamAdmin ||
    isGlobalTechnician ||
    isAnyTeamTechnician;

  const renderTable = useCallback(() => {
    if (isLoading || !currentUser || !labels) {
      return <PageLoadingSpinner />;
    }
    if (error) {
      return <DataError />;
    }
    return (
      <LabelsTable
        currentUser={currentUser}
        labels={labels}
        onClickAction={onClickAction}
        labelsGitOpsManaged={labelsGitOpsManaged}
        repoURL={repoURL}
      />
    );
  }, [currentUser, error, isLoading, labels, onClickAction]);

  return (
    <MainContent className={baseClass}>
      <div className={`${baseClass}__header-wrap`}>
        <div className={`${baseClass}__header`}>
          <div className={`${baseClass}__text`}>
            <div className={`${baseClass}__title`}>
              <h1>Labels</h1>
            </div>
          </div>
          {canAddLabel && (
            <div className={`${baseClass}__action-button-container`}>
              <Button
                className={`${baseClass}__create-button`}
                onClick={onCreateLabelClick}
              >
                Add label
              </Button>
            </div>
          )}
        </div>
        <PageDescription content="Group hosts for targeting and filtering." />
      </div>
      {renderTable()}
      {labelToDelete && (
        <DeleteLabelModal
          onSubmit={onConfirmDelete}
          onCancel={() => {
            setLabelToDelete(null);
          }}
          isUpdatingLabel={isUpdating}
        />
      )}
    </MainContent>
  );
};

export default ManageLabelsPage;
