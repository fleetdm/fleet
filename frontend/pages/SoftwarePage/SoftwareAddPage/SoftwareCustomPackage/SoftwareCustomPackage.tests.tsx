import { act, render, screen, waitFor } from "@testing-library/react";
import React from "react";

import { notify } from "components/ToastNotification";
import softwareAPI from "services/entities/software";
import { getLabelsSummaryHandler } from "test/handlers/label-handlers";
import mockServer from "test/mock-server";
import { createCustomRenderer, createMockRouter } from "test/test-utils";

import SoftwareCustomPackage, {
  GitOpsCustomPackageBanner,
} from "./SoftwareCustomPackage";

type AddPackageResponse = Awaited<
  ReturnType<typeof softwareAPI.addSoftwarePackage>
>;

const ADDED_PACKAGE = ({
  package: { title_id: 99 },
} as unknown) as AddPackageResponse;

const renderPage = () => {
  const renderWithContext = createCustomRenderer({
    withBackendMock: true,
    context: { app: { isPremiumTier: true, isGlobalAdmin: true } },
  });
  const router = createMockRouter({ push: jest.fn() });
  const utils = renderWithContext(
    <SoftwareCustomPackage
      currentTeamId={3}
      router={router}
      isSidePanelOpen={false}
      setSidePanelOpen={jest.fn()}
    />
  );
  return { ...utils, router };
};

describe("SoftwareCustomPackage", () => {
  let success: jest.SpyInstance;

  beforeEach(() => {
    mockServer.use(getLabelsSummaryHandler([]));
    success = jest.spyOn(notify, "success").mockReturnValue("toast-id");
  });

  afterEach(() => jest.restoreAllMocks());

  const submitPackage = async ({
    user,
    container,
  }: ReturnType<typeof renderPage>) => {
    await screen.findByRole("button", { name: "Add software" });
    await user.upload(
      container.querySelector("#upload-file") as HTMLInputElement,
      new File(["installer"], "test.pkg")
    );
    await user.click(screen.getByRole("button", { name: "Add software" }));
    await waitFor(() =>
      expect(softwareAPI.addSoftwarePackage).toHaveBeenCalledTimes(1)
    );
  };

  it("goes to the added software when the upload finishes on the page", async () => {
    jest
      .spyOn(softwareAPI, "addSoftwarePackage")
      .mockResolvedValue(ADDED_PACKAGE);
    const page = renderPage();

    await submitPackage(page);

    await waitFor(() => {
      expect(page.router.push).toHaveBeenCalledWith(
        expect.stringMatching(/\/software\/titles\/99.*fleet_id=3/)
      );
    });
    expect(success).toHaveBeenCalledTimes(1);
  });

  it("stays where the user is when the upload finishes after they left the page", async () => {
    let finishUpload: () => void = () => undefined;
    jest.spyOn(softwareAPI, "addSoftwarePackage").mockReturnValue(
      new Promise<AddPackageResponse>((resolve) => {
        finishUpload = () => resolve(ADDED_PACKAGE);
      })
    );
    const page = renderPage();

    await submitPackage(page);
    page.unmount();
    await act(async () => finishUpload());

    await waitFor(() => expect(success).toHaveBeenCalledTimes(1));
    expect(page.router.push).not.toHaveBeenCalled();
  });
});

describe("GitOpsCustomPackageBanner", () => {
  it("renders the shared GitOps banner copy", () => {
    render(<GitOpsCustomPackageBanner />);
    expect(
      screen.getByText(/Add custom packages in GitOps mode/i)
    ).toBeInTheDocument();
    expect(
      screen.getByText(
        /copy its SHA-256 hash into your YAML so the next GitOps workflow doesn.t delete it/i
      )
    ).toBeInTheDocument();
  });

  it("renders the YAML docs link pointing at learn-more-about/yaml-software", () => {
    render(<GitOpsCustomPackageBanner />);
    const link = screen.getByRole("link", { name: /YAML docs/i });
    expect(link).toHaveAttribute(
      "href",
      expect.stringMatching(/learn-more-about\/yaml-software$/)
    );
    expect(link).toHaveAttribute("target", "_blank");
  });
});
