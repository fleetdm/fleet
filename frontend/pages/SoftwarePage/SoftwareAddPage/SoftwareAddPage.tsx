import { Location } from "history";
import React, { useCallback, useContext } from "react";
import { InjectedRouter } from "react-router";
import { Tab, TabList, Tabs } from "react-tabs";

import BackButton from "components/BackButton";
import MainContent from "components/MainContent";
import PageDescription from "components/PageDescription";
import QuerySidePanel from "components/side_panels/QuerySidePanel";
import SidePanelContent from "components/SidePanelContent";
import SidePanelPage from "components/SidePanelPage";
import TabNav from "components/TabNav";
import TabText from "components/TabText";
import { AppContext } from "context/app";
import { QueryContext } from "context/query";
import useToggleSidePanel from "hooks/useToggleSidePanel";
import { APP_CONTEXT_NO_TEAM_ID } from "interfaces/team";
import PATHS from "router/paths";
import { findOsqueryTable } from "utilities/osquery_tables";
import { getPathWithQueryParams } from "utilities/url";

import {
  FmaPlatformValue,
  FmaStatusValue,
} from "./SoftwareFleetMaintained/FleetMaintainedAppsTable/FmaFilters/FmaFilters";

const baseClass = "software-add-page";

interface IAddSoftwareSubNavItem {
  name: string;
  pathname: string;
}

const addSoftwareSubNav: IAddSoftwareSubNavItem[] = [
  {
    name: "Fleet-maintained",
    pathname: PATHS.SOFTWARE_ADD_FLEET_MAINTAINED,
  },
  {
    name: "App store",
    pathname: PATHS.SOFTWARE_ADD_APP_STORE,
  },
  {
    name: "Custom package",
    pathname: PATHS.SOFTWARE_ADD_PACKAGE,
  },
];

const getTabIndex = (path: string): number => {
  return addSoftwareSubNav.findIndex((navItem) => {
    // tab stays highlighted for paths that start with same pathname
    return path.startsWith(navItem.pathname);
  });
};

export interface ISoftwareAddPageQueryParams {
  fleet_id?: string;
  query?: string;
  page?: string;
  order_key?: string;
  order_direction?: "asc" | "desc";
  platform: FmaPlatformValue;
  status: FmaStatusValue;
}

interface ISoftwareAddPageProps {
  children: JSX.Element;
  location: Location<ISoftwareAddPageQueryParams>;
  router: InjectedRouter;
}

const SoftwareAddPage = ({
  children,
  location,
  router,
}: ISoftwareAddPageProps) => {
  const { selectedOsqueryTableName, setSelectedOsqueryTable } = useContext(
    QueryContext
  );
  const { availableTeams } = useContext(AppContext);
  const { isSidePanelOpen, setSidePanelOpen } = useToggleSidePanel(false);
  // Resolve the fleet name directly from availableTeams instead of via
  // useTeamIdParam. On Fleet Free, that hook strips any fleet_id from the URL,
  // but the page guard below immediately re-adds fleet_id=0, which loops.
  const currentTeamName = availableTeams?.find(
    (t) => t.id === parseInt(location.query.fleet_id ?? "", 10)
  )?.name;

  const navigateToNav = useCallback(
    (i: number): void => {
      setSidePanelOpen(false);
      // Only query param to persist between tabs is team id
      const navPath = getPathWithQueryParams(addSoftwareSubNav[i].pathname, {
        fleet_id: location.query.fleet_id,
      });
      router.replace(navPath);
    },
    [location.query.fleet_id, router, setSidePanelOpen]
  );

  // Quick exit if no fleet_id param. This page must have a team id to function
  // correctly. We redirect to the same page with the "No team" context if it
  // is not provieded.
  if (!location.query.fleet_id) {
    router.replace(
      getPathWithQueryParams(location.pathname, {
        fleet_id: APP_CONTEXT_NO_TEAM_ID,
      })
    );
    return null;
  }

  const onOsqueryTableSelect = (tableName: string) => {
    setSelectedOsqueryTable(tableName);
  };

  const backUrl = getPathWithQueryParams(PATHS.SOFTWARE_LIBRARY, {
    fleet_id: location.query.fleet_id,
  });

  return (
    <SidePanelPage>
      <>
        <MainContent className={baseClass}>
          <div className={`${baseClass}__header-links`}>
            <BackButton
              text="Back to software"
              path={backUrl}
              className={`${baseClass}__back-to-software`}
            />
          </div>
          <h1>Add software</h1>
          <PageDescription content="Add software to your library. You can add it to self service later." />
          <TabNav>
            <Tabs
              selectedIndex={getTabIndex(location?.pathname || "")}
              onSelect={navigateToNav}
            >
              <TabList>
                {addSoftwareSubNav.map((navItem) => {
                  return (
                    <Tab key={navItem.name} data-text={navItem.name}>
                      <TabText>{navItem.name}</TabText>
                    </Tab>
                  );
                })}
              </TabList>
            </Tabs>
          </TabNav>
          <div key={location?.pathname} className="tab-nav-routed-content">
            {React.cloneElement(children, {
              router,
              currentTeamId: parseInt(location.query.fleet_id, 10),
              currentTeamName,
              isSidePanelOpen,
              setSidePanelOpen,
            })}
          </div>
        </MainContent>
        {isSidePanelOpen && (
          <SidePanelContent>
            <QuerySidePanel
              key="query-side-panel"
              onOsqueryTableSelect={onOsqueryTableSelect}
              selectedOsqueryTable={findOsqueryTable(selectedOsqueryTableName)}
              onClose={() => setSidePanelOpen(false)}
            />
          </SidePanelContent>
        )}
      </>
    </SidePanelPage>
  );
};

export default SoftwareAddPage;
