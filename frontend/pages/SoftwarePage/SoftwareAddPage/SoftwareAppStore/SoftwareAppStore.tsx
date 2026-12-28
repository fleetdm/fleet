import React from "react";
import { InjectedRouter } from "react-router";
import { SingleValue } from "react-select-5";

import DropdownWrapper from "components/forms/fields/DropdownWrapper";
import { CustomOptionType } from "components/forms/fields/DropdownWrapper/DropdownWrapper";
import PATHS from "router/paths";
import { getPathWithQueryParams } from "utilities/url";

import SoftwareAppStoreAndroid from "./SoftwareAppStoreAndroid";
import SoftwareAppStoreMsStore from "./SoftwareAppStoreMsStore";
import SoftwareAppStoreVpp from "./SoftwareAppStoreVpp";

const baseClass = "software-app-store";

interface ISoftwareAppStoreProps {
  currentTeamId: number;
  currentTeamName?: string;
  router: InjectedRouter;
  location: {
    pathname: string;
    query: {
      fleet_id?: string;
      platform?: string;
    };
    search?: string;
  };
}

const platformOptions = [
  { label: "Apple (macOS, iOS, iPadOS, and tvOS)", value: "apple" },
  { label: "Android", value: "android" },
  { label: "Windows", value: "windows" },
];

const SoftwareAppStore = ({
  currentTeamId,
  currentTeamName,
  router,
  location,
}: ISoftwareAppStoreProps) => {
  const platform = location.query.platform || "apple";

  const onDestinationChange = (
    selectedPlatform: SingleValue<CustomOptionType>
  ) => {
    router.push(
      getPathWithQueryParams(PATHS.SOFTWARE_ADD_APP_STORE, {
        fleet_id: currentTeamId,
        platform: selectedPlatform?.value,
      })
    );
  };

  const renderDropdown = () => (
    <DropdownWrapper
      ariaLabel="Select platform"
      name="platform"
      label="Platform"
      onChange={onDestinationChange}
      value={platform}
      options={platformOptions}
      className={`${baseClass}__platform-dropdown`}
      wrapperClassname={`${baseClass}__form-field ${baseClass}__form-field--platform`}
    />
  );

  const renderContent = () => {
    if (platform === "apple") {
      return (
        <SoftwareAppStoreVpp
          currentTeamId={currentTeamId}
          currentTeamName={currentTeamName}
          router={router}
        />
      );
    }
    if (platform === "windows") {
      return (
        <SoftwareAppStoreMsStore
          currentTeamId={currentTeamId}
          router={router}
        />
      );
    }
    return (
      <SoftwareAppStoreAndroid currentTeamId={currentTeamId} router={router} />
    );
  };

  return (
    <div className={baseClass}>
      {renderDropdown()}
      {renderContent()}
    </div>
  );
};

export default SoftwareAppStore;
