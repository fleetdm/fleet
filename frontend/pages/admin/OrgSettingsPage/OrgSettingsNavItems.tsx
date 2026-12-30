import PATHS from "router/paths";

import { ISideNavItem } from "../components/SideNav/SideNav";

import Advanced from "./cards/Advanced";
import Agents from "./cards/Agents";
import AiAndMcp from "./cards/AiAndMcp";
import { IAppConfigFormProps } from "./cards/constants";
import FleetDesktop from "./cards/FleetDesktop";
import Info from "./cards/Info";
import Smtp from "./cards/Smtp";
import Statistics from "./cards/Statistics";
import WebAddress from "./cards/WebAddress";

const ORG_SETTINGS_NAV_ITEMS: ISideNavItem<IAppConfigFormProps>[] = [
  {
    title: "Organization info",
    urlSection: "organization",
    path: PATHS.ADMIN_ORGANIZATION_INFO,
    Card: Info,
  },
  {
    title: "Fleet web address",
    urlSection: "webaddress",
    path: PATHS.ADMIN_ORGANIZATION_WEBADDRESS,
    Card: WebAddress,
  },
  {
    title: "Mail (SMTP)",
    urlSection: "smtp",
    path: PATHS.ADMIN_ORGANIZATION_SMTP,
    Card: Smtp,
  },
  {
    title: "Agent options",
    urlSection: "agents",
    path: PATHS.ADMIN_ORGANIZATION_AGENTS,
    Card: Agents,
  },
  {
    title: "Usage statistics",
    urlSection: "statistics",
    path: PATHS.ADMIN_ORGANIZATION_STATISTICS,
    Card: Statistics,
  },
  {
    title: "Fleet Desktop",
    urlSection: "fleet-desktop",
    path: PATHS.ADMIN_ORGANIZATION_FLEET_DESKTOP,
    // isPremium: true,
    Card: FleetDesktop,
  },
  {
    title: "AI and MCP",
    urlSection: "ai-and-mcp",
    path: PATHS.ADMIN_ORGANIZATION_AI_AND_MCP,
    Card: AiAndMcp,
  },
  {
    title: "Advanced",
    urlSection: "advanced",
    path: PATHS.ADMIN_ORGANIZATION_ADVANCED,
    Card: Advanced,
  },
];

export default ORG_SETTINGS_NAV_ITEMS;
