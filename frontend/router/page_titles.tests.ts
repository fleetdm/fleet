import PATHS from "router/paths";
import { DOCUMENT_TITLE_SUFFIX } from "utilities/constants";

import pageTitles from "./page_titles";

// Mirrors the lookup App uses to set document.title on navigation
const getTitle = (pathname: string) =>
  pageTitles.find((item) => pathname.startsWith(item.path))?.title;

describe("page_titles", () => {
  it("returns the Labels title for the manage labels page", () => {
    expect(getTitle(PATHS.MANAGE_LABELS)).toBe(
      `Labels | ${DOCUMENT_TITLE_SUFFIX}`
    );
  });

  it("returns the New label title for the new label page and its legacy routes", () => {
    expect(getTitle(PATHS.NEW_LABEL)).toBe(
      `New label | ${DOCUMENT_TITLE_SUFFIX}`
    );
    expect(getTitle(PATHS.LABEL_NEW_DYNAMIC)).toBe(
      `New label | ${DOCUMENT_TITLE_SUFFIX}`
    );
    expect(getTitle(PATHS.LABEL_NEW_MANUAL)).toBe(
      `New label | ${DOCUMENT_TITLE_SUFFIX}`
    );
  });

  it("returns the Edit label title for a label's edit page", () => {
    expect(getTitle(PATHS.EDIT_LABEL(12))).toBe(
      `Edit label | ${DOCUMENT_TITLE_SUFFIX}`
    );
  });

  it("keeps the Hosts title for hosts filtered by a label", () => {
    expect(getTitle(PATHS.MANAGE_HOSTS_LABEL(5))).toBe(
      `Hosts | ${DOCUMENT_TITLE_SUFFIX}`
    );
  });
});
