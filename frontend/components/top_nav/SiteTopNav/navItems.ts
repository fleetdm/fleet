import { IUser } from "interfaces/user";
import PATHS from "router/paths";
import URL_PREFIX from "router/url_prefix";

export interface INavItem {
  name: string;
  icon?: string;
  iconName?: string;
  location: {
    regex: RegExp;
    pathname: string;
  };
  exclude?: boolean;
  /** If `true`, this nav item will always navigate to the given `location.pathname`. This
   * is useful when you want to always navigate to a specific path no matter
   * which child page you are on (e.g. always navigate to /software/inventory/ when
   * clicking on the software nav item even if on /software/versions,
   * software/titles/:id, or /software/versions/:id). Defaults to `undefined`.
   */
  alwaysToPathname?: boolean;
  withParams?: { type: "query"; names: string[] };
}

export default (
  user: IUser | null,
  isGlobalAdmin = false,
  isAnyTeamAdmin = false,
  isAnyTeamMaintainer = false,
  isGlobalMaintainer = false,
  isNoAccess = false,
  isGlobalTechnician = false,
  isAnyTeamTechnician = false
): INavItem[] => {
  if (!user) {
    return [];
  }

  const logo = [
    {
      icon: "logo",
      name: "Home",
      iconName: "logo",
      location: {
        regex: new RegExp(`^${URL_PREFIX}/dashboard`),
        pathname: PATHS.DASHBOARD,
      },
    },
  ];

  const navItems: INavItem[] = [
    {
      name: "Hosts",
      location: {
        regex: new RegExp(`^${URL_PREFIX}/hosts/`),
        pathname: PATHS.MANAGE_HOSTS,
      },
      withParams: { type: "query", names: ["fleet_id"] },
    },
    {
      name: "Controls",
      location: {
        regex: new RegExp(`^${URL_PREFIX}/controls/`),
        pathname: PATHS.CONTROLS,
      },
      exclude: !(
        isGlobalMaintainer ||
        isAnyTeamMaintainer ||
        isGlobalAdmin ||
        isAnyTeamAdmin ||
        isGlobalTechnician ||
        isAnyTeamTechnician
      ),
      alwaysToPathname: true,
      withParams: { type: "query", names: ["fleet_id"] },
    },
    {
      name: "Software",
      location: {
        regex: new RegExp(`^${URL_PREFIX}/software/`),
        pathname: PATHS.SOFTWARE_INVENTORY,
      },
      alwaysToPathname: true,
      withParams: { type: "query", names: ["fleet_id"] },
    },
    {
      name: "Reports",
      location: {
        regex: new RegExp(`^${URL_PREFIX}/reports/`),
        pathname: PATHS.MANAGE_REPORTS,
      },
      alwaysToPathname: true,
      withParams: { type: "query", names: ["fleet_id"] },
    },
    {
      name: "Policies",
      location: {
        regex: new RegExp(`^${URL_PREFIX}/(policies)/`),
        pathname: PATHS.MANAGE_POLICIES,
      },
      withParams: { type: "query", names: ["fleet_id"] },
    },
    {
      name: "CryptoHealth",
      location: {
        regex: new RegExp(`^${URL_PREFIX}/crypto-health`),
        pathname: PATHS.CRYPTO_HEALTH,
      },
    },
  ];

  if (isNoAccess) {
    return [...logo];
  }

  return [
    ...logo,
    ...navItems.filter((item) => {
      return !item.exclude;
    }),
  ];
};
