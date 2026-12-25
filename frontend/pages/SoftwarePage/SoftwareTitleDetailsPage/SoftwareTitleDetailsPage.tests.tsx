import { act, screen, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import React from "react";

import createMockConfig from "__mocks__/configMock";
import {
  createMockAppStoreApp,
  createMockSoftwarePackage,
  createMockSoftwareTitleDetails,
} from "__mocks__/softwareMock";
import { createMockTeamSummary } from "__mocks__/teamMock";
import createMockUser from "__mocks__/userMock";
import { notify } from "components/ToastNotification";
import softwareAPI from "services/entities/software";
import mockServer from "test/mock-server";
import { createCustomRenderer, createMockRouter } from "test/test-utils";

import SoftwareTitleDetailsPage from "./SoftwareTitleDetailsPage";

type IPageProps = React.ComponentProps<typeof SoftwareTitleDetailsPage>;

const TITLES_URL = "/api/latest/fleet/software/titles";

interface IRecordedDownload {
  pathname: string;
  download: string;
}

const renderPage = (titleId: number) => {
  const render = createCustomRenderer({
    withBackendMock: true,
    context: {
      app: {
        isPremiumTier: true,
        isGlobalAdmin: true,
        currentUser: createMockUser({ global_role: "admin" }),
        availableTeams: [
          createMockTeamSummary({ id: 3, name: "Workstations" }),
        ],
        setCurrentTeam: jest.fn(),
        config: createMockConfig(),
      },
    },
  });
  const pageProps = ({
    router: createMockRouter(),
    routeParams: { id: String(titleId) },
    params: { id: String(titleId) },
    route: {},
    routes: [],
    location: {
      pathname: `/software/titles/${titleId}`,
      search: "?fleet_id=3",
      query: { fleet_id: "3" },
      hash: "",
    },
  } as unknown) as IPageProps;
  return render(<SoftwareTitleDetailsPage {...pageProps} />);
};

describe("SoftwareTitleDetailsPage", () => {
  beforeEach(() => {
    jest.spyOn(softwareAPI, "deleteSoftwarePackage").mockResolvedValue({});
    jest.spyOn(softwareAPI, "deleteAppStoreApp").mockResolvedValue({});
  });

  afterEach(() => jest.restoreAllMocks());

  it("shows the Microsoft Store icon in the Library header of a Store app", async () => {
    jest.spyOn(softwareAPI, "getSoftwareTitle").mockResolvedValue({
      software_title: createMockSoftwareTitleDetails({
        id: 5,
        source: "programs",
        packages: null,
        app_store_apps: [
          {
            ...createMockAppStoreApp({
              platform: "windows",
              app_store_id: "9NBLGGH4NNS1",
            }),
            version: "1.0.0",
          },
        ],
      }),
    });
    const { container } = renderPage(5);

    await waitFor(() =>
      expect(
        container.querySelector(
          '.software-title-details-page__app-versions-header-icon path[fill="#f25022"]'
        )
      ).toBeInTheDocument()
    );
  });

  it("deletes the in-house app of an iOS title by its package id", async () => {
    const inHouseApp = createMockSoftwarePackage({
      id: 10,
      name: "HelloWorld.ipa",
    });
    jest.spyOn(softwareAPI, "getSoftwareTitle").mockResolvedValue({
      software_title: createMockSoftwareTitleDetails({
        id: 1,
        source: "ios_apps",
        packages: [inHouseApp],
      }),
    });
    const { user } = renderPage(1);

    await user.click(await screen.findByText("HelloWorld.ipa"));
    await user.click(screen.getByRole("button", { name: "Delete software" }));
    await user.click(screen.getByRole("button", { name: "Delete" }));

    await waitFor(() =>
      expect(softwareAPI.deleteSoftwarePackage).toHaveBeenCalledWith(1, 3, 10)
    );
  });

  it("deletes a custom package of a macOS title with its installer_id", async () => {
    const customPackage = createMockSoftwarePackage({
      id: 20,
      name: "Package.pkg",
    });
    jest.spyOn(softwareAPI, "getSoftwareTitle").mockResolvedValue({
      software_title: createMockSoftwareTitleDetails({
        id: 2,
        source: "apps",
        packages: [customPackage],
      }),
    });
    const { user } = renderPage(2);

    await user.click(await screen.findByText("Package.pkg"));
    await user.click(screen.getByRole("button", { name: "Delete version" }));
    await user.click(screen.getByRole("button", { name: "Delete" }));

    await waitFor(() =>
      expect(softwareAPI.deleteSoftwarePackage).toHaveBeenCalledWith(2, 3, 20)
    );
  });

  it("doesn't retarget an open edit to another package when the selected one disappears", async () => {
    const pkg = (id: number, name: string) =>
      createMockSoftwarePackage({ id, name });
    const getTitle = jest.spyOn(softwareAPI, "getSoftwareTitle");
    getTitle.mockResolvedValue({
      software_title: createMockSoftwareTitleDetails({
        id: 4,
        source: "apps",
        packages: [pkg(1, "A.pkg"), pkg(2, "B.pkg"), pkg(3, "C.pkg")],
      }),
    });
    const editSpy = jest
      .spyOn(softwareAPI, "editSoftwarePackage")
      .mockResolvedValue({});
    const { user } = renderPage(4);

    await user.click(await screen.findByText("B.pkg"));
    await user.click(screen.getByRole("button", { name: "Edit version" }));
    expect(await screen.findByRole("switch")).toBeInTheDocument();

    // Another admin deletes B; a reconnect refetch replaces the cached title.
    getTitle.mockResolvedValue({
      software_title: createMockSoftwareTitleDetails({
        id: 4,
        source: "apps",
        packages: [pkg(1, "A.pkg"), pkg(3, "C.pkg")],
      }),
    });
    act(() => {
      window.dispatchEvent(new Event("online"));
    });

    await waitFor(() => expect(screen.queryByRole("switch")).toBeNull());
    expect(editSpy).not.toHaveBeenCalled();
  });

  describe("download button", () => {
    let tokenRequests: URL[] = [];
    let downloads: IRecordedDownload[] = [];

    beforeEach(() => {
      tokenRequests = [];
      downloads = [];
      mockServer.use(
        http.post(
          `${TITLES_URL}/:titleId/packages/:packageId/token`,
          ({ request, params }) => {
            tokenRequests.push(new URL(request.url));
            return HttpResponse.json({ token: `token-${params.packageId}` });
          }
        )
      );
      jest
        .spyOn(HTMLAnchorElement.prototype, "click")
        .mockImplementation(function recordDownload(this: HTMLAnchorElement) {
          downloads.push({
            pathname: new URL(this.href).pathname,
            download: this.download,
          });
        });
    });

    it("clicks the download button on each row of a macOS title with two custom packages", async () => {
      jest.spyOn(softwareAPI, "getSoftwareTitle").mockResolvedValue({
        software_title: createMockSoftwareTitleDetails({
          id: 6,
          source: "apps",
          packages: [
            createMockSoftwarePackage({ id: 61, name: "First.pkg" }),
            createMockSoftwarePackage({ id: 62, name: "Second.pkg" }),
          ],
        }),
      });
      const { user } = renderPage(6);

      // expand the second package and click its download button, the token should be for that package
      await user.click(await screen.findByText("Second.pkg"));
      await user.click(
        screen.getByRole("button", { name: "Download installer" })
      );
      await waitFor(() => expect(downloads).toHaveLength(1));
      expect(tokenRequests).toHaveLength(1);
      expect(tokenRequests[0].pathname).toBe(
        `${TITLES_URL}/6/packages/62/token`
      );
      expect(tokenRequests[0].search).toBe("?alt=media&fleet_id=3");
      expect(downloads[0].pathname).toBe(
        `${TITLES_URL}/6/package/token/token-62`
      );
      expect(downloads[0].download).toBe("Second.pkg");

      // collapse the second package, expand the first and click its download button,
      // the token should be for the first package
      await user.click(screen.getByText("Second.pkg"));
      await user.click(screen.getByText("First.pkg"));
      await user.click(
        screen.getByRole("button", { name: "Download installer" })
      );
      await waitFor(() => expect(downloads).toHaveLength(2));
      expect(tokenRequests).toHaveLength(2);
      expect(tokenRequests[1].pathname).toBe(
        `${TITLES_URL}/6/packages/61/token`
      );
      expect(tokenRequests[1].search).toBe("?alt=media&fleet_id=3");
      expect(downloads[1].pathname).toBe(
        `${TITLES_URL}/6/package/token/token-61`
      );
      expect(downloads[1].download).toBe("First.pkg");
    });

    it("clicks the download button on the in-house app of an iOS title", async () => {
      jest.spyOn(softwareAPI, "getSoftwareTitle").mockResolvedValue({
        software_title: createMockSoftwareTitleDetails({
          id: 7,
          source: "ios_apps",
          packages: [
            createMockSoftwarePackage({ id: 71, name: "HelloWorld.ipa" }),
          ],
        }),
      });
      const { user } = renderPage(7);

      // expand the in-house app and click download, the token should be for the in-house app
      await user.click(await screen.findByText("HelloWorld.ipa"));
      await user.click(
        screen.getByRole("button", { name: "Download installer" })
      );
      await waitFor(() => expect(downloads).toHaveLength(1));
      expect(tokenRequests).toHaveLength(1);
      expect(tokenRequests[0].pathname).toBe(
        `${TITLES_URL}/7/packages/71/token`
      );
      expect(tokenRequests[0].search).toBe("?alt=media&fleet_id=3");
      expect(downloads[0].pathname).toBe(
        `${TITLES_URL}/7/package/token/token-71`
      );
      expect(downloads[0].download).toBe("HelloWorld.ipa");
    });

    it("clicks the download button on a custom package whose token request fails", async () => {
      mockServer.use(
        http.post(`${TITLES_URL}/:titleId/packages/:packageId/token`, () => {
          return HttpResponse.json({}, { status: 500 });
        })
      );
      const notifyError = jest.spyOn(notify, "error").mockImplementation();
      jest.spyOn(softwareAPI, "getSoftwareTitle").mockResolvedValue({
        software_title: createMockSoftwareTitleDetails({
          id: 8,
          source: "apps",
          packages: [createMockSoftwarePackage({ id: 81, name: "App.pkg" })],
        }),
      });
      const { user } = renderPage(8);

      // click download with a failing token request, the error toast should show
      // and no download should start
      await user.click(await screen.findByText("App.pkg"));
      await user.click(
        screen.getByRole("button", { name: "Download installer" })
      );
      await waitFor(() =>
        expect(notifyError).toHaveBeenCalledWith(
          "Couldn't download. Please try again."
        )
      );
      expect(downloads).toHaveLength(0);
    });
  });
});
