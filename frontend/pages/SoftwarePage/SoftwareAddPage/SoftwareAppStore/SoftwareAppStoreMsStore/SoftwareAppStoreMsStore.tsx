import React, { useContext, useState } from "react";
import { useQuery } from "react-query";
import { InjectedRouter } from "react-router";

import PremiumFeatureMessage from "components/PremiumFeatureMessage";
import { notify } from "components/ToastNotification";
import { AppContext } from "context/app";
import { ILabelSummary } from "interfaces/label";
import SoftwareMsStoreForm, {
  ISoftwareMsStoreFormData,
} from "pages/SoftwarePage/components/forms/SoftwareMsStoreForm";
import PATHS from "router/paths";
import labelsAPI, { getCustomLabels } from "services/entities/labels";
import softwareAPI from "services/entities/software";
import { DEFAULT_USE_QUERY_OPTIONS } from "utilities/constants";
import { getPathWithQueryParams } from "utilities/url";

import { getErrorMessage } from "./helpers";

const baseClass = "software-app-store-ms-store";

interface ISoftwareAppStoreMsStoreProps {
  currentTeamId: number;
  router: InjectedRouter;
}

const SoftwareAppStoreMsStore = ({
  currentTeamId,
  router,
}: ISoftwareAppStoreMsStoreProps) => {
  const { isPremiumTier } = useContext(AppContext);

  const [isLoading, setIsLoading] = useState(false);

  const {
    data: labels,
    isLoading: isLoadingLabels,
    isError: isErrorLabels,
  } = useQuery<ILabelSummary[], Error>(
    ["custom_labels", currentTeamId],
    () =>
      labelsAPI
        .summary(currentTeamId)
        .then((res) => getCustomLabels(res.labels)),
    {
      ...DEFAULT_USE_QUERY_OPTIONS,
      enabled: !!isPremiumTier,
      staleTime: 10000,
    }
  );

  const goBackToSoftwareLibrary = () => {
    router.push(
      getPathWithQueryParams(PATHS.SOFTWARE_LIBRARY, {
        fleet_id: currentTeamId,
      })
    );
  };

  const onAddSoftware = async (formData: ISoftwareMsStoreFormData) => {
    if (!formData.applicationID) {
      return;
    }

    setIsLoading(true);

    try {
      const {
        software_title_id: softwareAppStoreTitleId,
        name: softwareTitleName,
      } = await softwareAPI.addAppStoreApp(currentTeamId, formData);

      notify.success(
        <>
          <strong>{softwareTitleName || "Microsoft Store app"}</strong>{" "}
          successfully added.
        </>
      );

      router.push(
        getPathWithQueryParams(
          PATHS.SOFTWARE_TITLE_DETAILS(softwareAppStoreTitleId.toString()),
          { fleet_id: currentTeamId }
        )
      );
    } catch (e) {
      notify.error(getErrorMessage(e), { response: e });
    }

    setIsLoading(false);
  };

  const renderContent = () => {
    if (!isPremiumTier) {
      return (
        <PremiumFeatureMessage className={`${baseClass}__premium-message`} />
      );
    }

    return (
      <div className={`${baseClass}__content`}>
        <SoftwareMsStoreForm
          labels={labels || []}
          isLoadingLabels={isLoadingLabels}
          isErrorLabels={isErrorLabels}
          onSubmit={onAddSoftware}
          onCancel={goBackToSoftwareLibrary}
          isLoading={isLoading}
        />
      </div>
    );
  };

  return <div className={baseClass}>{renderContent()}</div>;
};

export default SoftwareAppStoreMsStore;
