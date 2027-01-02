import { screen, waitFor } from "@testing-library/react";
import React from "react";

import createMockConfig from "__mocks__/configMock";
import {
  createMockSoftwareVersion,
  createMockSoftwareVersionResponse,
} from "__mocks__/softwareMock";
import createMockUser from "__mocks__/userMock";
import hostsCountAPI from "services/entities/host_count";
import softwareAPI from "services/entities/software";
import { createCustomRenderer, createMockRouter } from "test/test-utils";

import SoftwareVersionDetailsPage from "./SoftwareVersionDetailsPage";

jest.mock("../components/icons/SoftwareIcon", () => ({
  __esModule: true,
  default: () => <div data-testid="software-icon" />,
}));

type IPageProps = React.ComponentProps<typeof SoftwareVersionDetailsPage>;

const renderPage = (vendor: string) => {
  jest.spyOn(softwareAPI, "getSoftwareVersion").mockResolvedValue(
    createMockSoftwareVersionResponse({
      software: createMockSoftwareVersion({ id: 7, vendor }),
    })
  );
  jest.spyOn(hostsCountAPI, "load").mockResolvedValue({ count: 3 });

  const render = createCustomRenderer({
    withBackendMock: true,
    context: {
      app: {
        isPremiumTier: false,
        isGlobalAdmin: true,
        currentUser: createMockUser({ global_role: "admin" }),
        config: createMockConfig(),
      },
    },
  });
  const pageProps = ({
    router: createMockRouter(),
    routeParams: { id: "7" },
    params: { id: "7" },
    route: {},
    routes: [],
    location: {
      pathname: "/software/versions/7",
      search: "",
      query: {},
      hash: "",
    },
  } as unknown) as IPageProps;
  return render(<SoftwareVersionDetailsPage {...pageProps} />);
};

const getSummaryLabels = (container: HTMLElement) =>
  Array.from(
    container.querySelectorAll(".software-details-summary__description-list dt")
  ).map((dt) => dt.textContent);

describe("SoftwareVersionDetailsPage", () => {
  afterEach(() => jest.restoreAllMocks());

  it("shows the publisher right after Type", async () => {
    const { container } = renderPage("Mozilla Corporation");

    expect(await screen.findByText("Mozilla Corporation")).toBeInTheDocument();
    await waitFor(() =>
      expect(getSummaryLabels(container)).toEqual([
        "Type",
        "Publisher",
        "Hosts",
      ])
    );
  });

  it("hides the publisher when the vendor is empty", async () => {
    const { container } = renderPage("");

    await waitFor(() =>
      expect(getSummaryLabels(container)).toEqual(["Type", "Hosts"])
    );
    expect(screen.queryByText("Publisher")).not.toBeInTheDocument();
  });
});
