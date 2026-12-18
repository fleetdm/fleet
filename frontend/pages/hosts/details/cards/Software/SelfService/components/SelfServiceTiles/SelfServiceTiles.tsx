import React from "react";

import Card from "components/Card";
import CustomLink from "components/CustomLink";
import EmptyState from "components/EmptyState";
import Spinner from "components/Spinner";
import TooltipTruncatedText from "components/TooltipTruncatedText";
import {
  IDeviceSoftwareWithUiStatus,
  isMsStoreApp,
  SCRIPT_PACKAGE_SOURCES,
} from "interfaces/software";
import SoftwareIcon from "pages/SoftwarePage/components/icons/SoftwareIcon";
import { getDisplayedSoftwareName } from "pages/SoftwarePage/helpers";

import TileActionStatus from "../TileActionStatus";

const baseClass = "self-service-tiles-list";

const tileBaseClass = "self-service-tile";

interface SelfServiceTilesProps {
  enhancedSoftware: IDeviceSoftwareWithUiStatus[];
  contactUrl: string;
  onClickInstallAction: (
    softwareId: number,
    isSoftwarePackage?: boolean
  ) => Promise<boolean> | void;
  isEmptySearch?: boolean;
  /** Category filter produced no results; takes precedence under isEmptySearch */
  isEmptyCategory?: boolean;
  isFetching?: boolean;
}

const SelfServiceTiles = ({
  enhancedSoftware,
  contactUrl,
  onClickInstallAction,
  isEmptySearch,
  isEmptyCategory,
  isFetching,
}: SelfServiceTilesProps) => {
  if (isFetching) {
    return <Spinner />;
  }

  if (isEmptySearch) {
    return (
      <EmptyState
        variant="list"
        header="No items match your search"
        info={
          <>
            Not finding what you&apos;re looking for?{" "}
            <CustomLink url={contactUrl} text="Reach out to IT" newTab />
          </>
        }
      />
    );
  }

  if (isEmptyCategory) {
    return <EmptyState variant="list" header="No items in this category" />;
  }

  return (
    <div className={baseClass}>
      {enhancedSoftware.map((software) => (
        <Card className={tileBaseClass} key={software.id}>
          <div className={`${tileBaseClass}__item`}>
            <div className={`${tileBaseClass}__item-icon`}>
              <SoftwareIcon
                url={software.icon_url}
                name={software.name}
                source={software.source}
                size="medium"
              />
            </div>
            <div className={`${tileBaseClass}__item-name-version`}>
              <div className={`${tileBaseClass}__item-name`}>
                <TooltipTruncatedText
                  isMobileView
                  value={getDisplayedSoftwareName(
                    software.name,
                    software.display_name
                  )}
                />
              </div>
              <div className={`${tileBaseClass}__item-version`}>
                {isMsStoreApp(software.app_store_app)
                  ? "Latest"
                  : software.package?.version ||
                    software.app_store_app?.version}
              </div>
            </div>
          </div>
          <TileActionStatus
            software={software}
            onActionClick={() =>
              onClickInstallAction(
                software.id,
                SCRIPT_PACKAGE_SOURCES.includes(software.source)
              )
            }
          />
        </Card>
      ))}
    </div>
  );
};

export default SelfServiceTiles;
