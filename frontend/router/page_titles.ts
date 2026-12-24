// Note: Dynamic page titles are constructed for host, software, query, and policy details on their respective *DetailsPage.tsx file

import PATHS from "router/paths";
import URL_PREFIX from "router/url_prefix";
import { DOCUMENT_TITLE_SUFFIX } from "utilities/constants";

// Note: Order matters for use of array.find() (specific subpaths must be listed before their parent path)
export default [
  { path: PATHS.DASHBOARD, title: `Dashboard | ${DOCUMENT_TITLE_SUFFIX}` },
  { path: PATHS.MANAGE_HOSTS, title: `Hosts | ${DOCUMENT_TITLE_SUFFIX}` },
  {
    path: PATHS.CONTROLS_CUSTOM_SETTINGS_NEW,
    title: `Add profile | ${DOCUMENT_TITLE_SUFFIX}`,
  },
  {
    // any other subpath of the profiles list is a profile's edit page
    path: `${PATHS.CONTROLS_CUSTOM_SETTINGS}/`,
    title: `Edit profile | ${DOCUMENT_TITLE_SUFFIX}`,
  },
  {
    path: PATHS.CONTROLS,
    title: `Controls | ${DOCUMENT_TITLE_SUFFIX}`,
  },
  {
    path: PATHS.SOFTWARE,
    title: `Software | ${DOCUMENT_TITLE_SUFFIX}`,
  },
  { path: PATHS.NEW_LABEL, title: `New label | ${DOCUMENT_TITLE_SUFFIX}` },
  { path: PATHS.MANAGE_LABELS, title: `Labels | ${DOCUMENT_TITLE_SUFFIX}` },
  {
    // any other subpath of the labels list is a label's edit page
    path: `${URL_PREFIX}/labels/`,
    title: `Edit label | ${DOCUMENT_TITLE_SUFFIX}`,
  },
  {
    path: PATHS.MANAGE_REPORTS,
    title: `Reports | ${DOCUMENT_TITLE_SUFFIX}`,
  },
  { path: PATHS.NEW_REPORT, title: `New report | ${DOCUMENT_TITLE_SUFFIX}` },
  {
    path: PATHS.MANAGE_POLICIES,
    title: `Policies | ${DOCUMENT_TITLE_SUFFIX}`,
  },
  { path: PATHS.NEW_POLICY, title: `New policy | ${DOCUMENT_TITLE_SUFFIX}` },
  {
    path: PATHS.ADMIN_SETTINGS,
    title: `Settings | ${DOCUMENT_TITLE_SUFFIX}`,
  },
  {
    path: PATHS.ACCOUNT,
    title: `Settings | My account | ${DOCUMENT_TITLE_SUFFIX}`,
  },
];
