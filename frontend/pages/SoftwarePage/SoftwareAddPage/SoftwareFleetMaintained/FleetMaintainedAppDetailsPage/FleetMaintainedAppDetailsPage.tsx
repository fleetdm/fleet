import { AxiosResponse } from "axios";
import { Location } from "history";
import React, { useContext, useEffect, useRef, useState } from "react";
import { useErrorHandler } from "react-error-boundary";
import { useQuery, useQueryClient } from "react-query";
import { InjectedRouter } from "react-router";

import BackButton from "components/BackButton";
import Button from "components/buttons/Button";
import Card from "components/Card";
import DataError from "components/DataError";
import MainContent from "components/MainContent";
import PageDescription from "components/PageDescription";
import PageLoadingSpinner from "components/PageLoadingSpinner";
import PremiumFeatureMessage from "components/PremiumFeatureMessage";
import SidePanelPage from "components/SidePanelPage";
import { notify } from "components/ToastNotification";
import { AppContext } from "context/app";
import useBlockNavigation from "hooks/useBlockNavigation";
import { getErrorReason, hasStatusKey } from "interfaces/errors";
import { Platform, PLATFORM_DISPLAY_NAMES } from "interfaces/platform";
import { getPatchPolicyFlags } from "pages/SoftwarePage/components/forms/SoftwareDeploySelector";
import SoftwareIcon from "pages/SoftwarePage/components/icons/SoftwareIcon";
import PATHS from "router/paths";
import policiesAPI from "services/entities/policies";
import softwareAPI from "services/entities/software";
import { DEFAULT_USE_QUERY_OPTIONS } from "utilities/constants";
import { getPathWithQueryParams } from "utilities/url";

import TooltipWrapper from "../../../../../components/TooltipWrapper";

import AddFleetAppSoftwareModal from "./AddFleetAppSoftwareModal";
import FleetAppDetailsForm from "./FleetAppDetailsForm";
import { IFleetMaintainedAppFormData } from "./FleetAppDetailsForm/FleetAppDetailsForm";
import FleetAppDetailsModal from "./FleetAppDetailsModal";
import { getErrorMessage } from "./helpers";

const baseClass = "fleet-maintained-app-details-page";

interface IFleetAppSummaryProps {
  name: string;
  platform: string;
  version: string;
  onClickShowAppDetails: (event: MouseEvent) => void;
}

const FleetAppSummary = ({
  name,
  platform,
  version,
  onClickShowAppDetails,
}: IFleetAppSummaryProps) => {
  let versionElement = <>{version}</>;

  if (version === "latest") {
    versionElement = (
      <TooltipWrapper
        tipContent={
          <>
            To preview the version, select <strong>Show details</strong> and
            download {name} using the URL.
          </>
        }
      >
        Latest
      </TooltipWrapper>
    );
  }

  return (
    <Card className={`${baseClass}__fleet-app-summary`}>
      <div className={`${baseClass}__fleet-app-summary--left`}>
        <SoftwareIcon name={name} size="medium" />
        <div className={`${baseClass}__fleet-app-summary--details`}>
          <div className={`${baseClass}__fleet-app-summary--title`}>{name}</div>
          <div className={`${baseClass}__fleet-app-summary--info`}>
            <div
              className={`${baseClass}__fleet-app-summary--details--platform`}
            >
              {PLATFORM_DISPLAY_NAMES[platform as Platform]}
            </div>
            &bull;
            <div
              className={`${baseClass}__fleet-app-summary--details--version`}
            >
              {versionElement}
            </div>
          </div>
        </div>
      </div>
      <div className={`${baseClass}__fleet-app-summary--show-details`}>
        <Button variant="subdued" onClick={onClickShowAppDetails} icon="info">
          Show details
        </Button>
      </div>
    </Card>
  );
};

export interface IFleetMaintainedAppDetailsQueryParams {
  fleet_id?: string;
}

interface IFleetMaintainedAppDetailsRouteParams {
  id: string;
}

interface IFleetMaintainedAppDetailsPageProps {
  location: Location<IFleetMaintainedAppDetailsQueryParams>;
  router: InjectedRouter;
  routeParams: IFleetMaintainedAppDetailsRouteParams;
}

/** This type includes the editable form data as well as the fleet maintained
 * app id */
export type IAddFleetMaintainedData = IFleetMaintainedAppFormData & {
  appId: number;
};

const FleetMaintainedAppDetailsPage = ({
  location,
  router,
  routeParams,
}: IFleetMaintainedAppDetailsPageProps) => {
  const teamId = location.query.fleet_id;
  const appId = parseInt(routeParams.id, 10);
  if (isNaN(appId)) {
    router.push(PATHS.SOFTWARE_ADD_FLEET_MAINTAINED);
  }

  const queryClient = useQueryClient();

  const handlePageError = useErrorHandler();
  const { isPremiumTier } = useContext(AppContext);

  const [
    showAddFleetAppSoftwareModal,
    setShowAddFleetAppSoftwareModal,
  ] = useState(false);
  const [showAppDetailsModal, setShowAppDetailsModal] = useState(false);

  // Leaving the page doesn't stop the add, so a result that arrives after the
  // user left must not take them away from where they are now.
  const isMountedRef = useRef(true);
  useEffect(() => {
    isMountedRef.current = true;
    return () => {
      isMountedRef.current = false;
    };
  }, []);

  // Block tab close / hard navigation while the add is in progress.
  useBlockNavigation(showAddFleetAppSoftwareModal);

  const {
    data: fleetApp,
    isLoading: isLoadingFleetApp,
    isError: isErrorFleetApp,
    error: errorFleetApp,
  } = useQuery(
    ["fleet-maintained-app", appId],
    () => softwareAPI.getFleetMaintainedApp(appId, teamId),
    {
      ...DEFAULT_USE_QUERY_OPTIONS,
      enabled: isPremiumTier,
      retry: false,
      select: (res) => res.fleet_maintained_app,
      onError: (error) => {
        // Show the server's message on the page when Fleet can't reach the Fleet-maintained apps manifest
        if (hasStatusKey(error) && error.status === 502) {
          return;
        }
        handlePageError(error);
      },
    }
  );

  const onClickShowAppDetails = () => {
    setShowAppDetailsModal(true);
  };

  const backToAddSoftwareUrl = getPathWithQueryParams(
    PATHS.SOFTWARE_ADD_FLEET_MAINTAINED,
    { fleet_id: teamId }
  );

  const onCancel = () => {
    router.push(backToAddSoftwareUrl);
  };

  const onSubmit = async (formData: IFleetMaintainedAppFormData) => {
    // this should not happen but we need to handle the type correctly
    if (!teamId) return;

    setShowAddFleetAppSoftwareModal(true);

    // Refresh the software caches and, if the user is still on this page,
    // land on the new title's details. Shared by the success path and the
    // partial-success path (title added, but the patch policy failed) so the
    // two can't drift apart.
    const refreshAndGoToTitle = (titleId: number) => {
      queryClient.invalidateQueries({
        queryKey: [{ scope: "software-titles" }],
      });
      queryClient.invalidateQueries({
        queryKey: [{ scope: "software-library" }],
      });
      queryClient.invalidateQueries({
        queryKey: [{ scope: "fleet-maintained-apps" }],
      });
      if (!isMountedRef.current) return;
      router.push(
        getPathWithQueryParams(
          PATHS.SOFTWARE_TITLE_DETAILS(titleId.toString()),
          { fleet_id: teamId }
        )
      );
    };

    let softwareFmaTitleId: number | undefined;
    try {
      const response = await softwareAPI.addFleetMaintainedApp(
        parseInt(teamId, 10),
        {
          ...formData,
          appId,
        }
      );
      const addedSoftwareTitleId = response.software_title_id;
      softwareFmaTitleId = addedSoftwareTitleId;

      if (formData.patch) {
        await policiesAPI.create({
          fleet_id: parseInt(teamId, 10),
          type: "patch",
          software_title_id: addedSoftwareTitleId,
          ...(formData.patchOption !== "manual" && {
            automation_type: "software",
          }),
          ...getPatchPolicyFlags(
            formData.patchOption,
            formData.endUserExperience
          ),
        });
      }

      // Toast first, then navigate, so the toast lands on the next page.
      notify.success(
        <>
          <b>{fleetApp?.name}</b> successfully added.
        </>
      );
      refreshAndGoToTitle(addedSoftwareTitleId);
    } catch (error) {
      const ae = (typeof error === "object" ? error : {}) as AxiosResponse;

      if (softwareFmaTitleId) {
        notify.error(
          "Software was added, but the deployment settings couldn't be saved. Try again from Actions > Deploy.",
          { response: error }
        );
        refreshAndGoToTitle(softwareFmaTitleId);
      } else {
        notify.error(getErrorMessage(ae), { response: error });
      }
    }

    setShowAddFleetAppSoftwareModal(false);
  };

  const renderContent = () => {
    if (!isPremiumTier) {
      return <PremiumFeatureMessage />;
    }

    if (isLoadingFleetApp) {
      return <PageLoadingSpinner />;
    }

    if (isErrorFleetApp) {
      return (
        <DataError
          verticalPaddingSize="pad-xxxlarge"
          description={getErrorReason(errorFleetApp) || undefined}
          excludeIssueLink
        />
      );
    }

    if (fleetApp) {
      return (
        <>
          <BackButton
            text="Back to add software"
            path={backToAddSoftwareUrl}
            className={`${baseClass}__back-to-add-software`}
          />
          <h1>{fleetApp.name}</h1>
          <PageDescription content="Add software to your library." />
          <div className={`${baseClass}__page-content`}>
            <FleetAppSummary
              name={fleetApp.name}
              platform={fleetApp.platform}
              version={fleetApp.version}
              onClickShowAppDetails={onClickShowAppDetails}
            />
            <FleetAppDetailsForm
              categories={fleetApp.categories}
              defaultInstallScript={fleetApp.install_script}
              defaultPostInstallScript={fleetApp.post_install_script}
              defaultUninstallScript={fleetApp.uninstall_script}
              teamId={teamId}
              onCancel={onCancel}
              onSubmit={onSubmit}
              softwareTitleId={fleetApp.software_title_id}
              platform={fleetApp.platform}
            />
          </div>
        </>
      );
    }

    return null;
  };

  return (
    <SidePanelPage>
      <MainContent className={baseClass}>
        <>{renderContent()}</>
        {showAddFleetAppSoftwareModal && <AddFleetAppSoftwareModal />}
        {showAppDetailsModal && fleetApp && (
          <FleetAppDetailsModal
            name={fleetApp.name}
            platform={fleetApp.platform}
            version={fleetApp.version}
            slug={fleetApp.slug}
            url={fleetApp.url}
            onCancel={() => setShowAppDetailsModal(false)}
          />
        )}
      </MainContent>
    </SidePanelPage>
  );
};

export default FleetMaintainedAppDetailsPage;
