import { screen, waitFor, within } from "@testing-library/react";
import { noop } from "lodash";
import React from "react";

import {
  createMockAppStoreAppVersion,
  createMockSoftwarePackage,
  createMockSoftwareTitle,
} from "__mocks__/softwareMock";
import { SETUP_EXPERIENCE_PLATFORMS } from "interfaces/platform";
import mdmAPI from "services/entities/mdm";
import { createMockRouter, createCustomRenderer } from "test/test-utils";

import InstallSoftwareForm from "./InstallSoftwareForm";

const render = createCustomRenderer({ withBackendMock: true });

describe("InstallSoftware", () => {
  afterEach(() => {
    jest.restoreAllMocks();
  });

  it("should render the expected message if there are no software titles to select from", () => {
    render(
      <InstallSoftwareForm
        savedRequireAllSoftwareMacOS={false}
        currentTeamId={1}
        softwareTitles={null}
        hasManualAgentInstall={false}
        platform="macos"
        router={createMockRouter()}
        refetchSoftwareTitles={noop}
      />
    );

    expect(screen.getByText(/No software available to install/i)).toBeVisible();
    expect(screen.getByRole("button", { name: "Add software" })).toBeVisible();
  });

  it("should render the correct messaging when there are software titles but none have been selected to install at setup", () => {
    render(
      <InstallSoftwareForm
        savedRequireAllSoftwareMacOS={false}
        currentTeamId={1}
        softwareTitles={[createMockSoftwareTitle(), createMockSoftwareTitle()]}
        hasManualAgentInstall={false}
        platform="macos"
        router={createMockRouter()}
        refetchSoftwareTitles={noop}
      />
    );

    expect(screen.getByText(/0 software items/)).toBeVisible();
    expect(screen.getByText(/installed during setup/)).toBeVisible();
  });

  it("should render the correct messaging when there are software titles that have been selected to install at setup", async () => {
    const { user } = render(
      <InstallSoftwareForm
        savedRequireAllSoftwareMacOS={false}
        currentTeamId={1}
        softwareTitles={[
          createMockSoftwareTitle({
            packages: [
              createMockSoftwarePackage({
                install_during_setup: true,
              }),
            ],
          }),
          createMockSoftwareTitle(
            createMockSoftwareTitle({
              packages: [
                createMockSoftwarePackage({
                  install_during_setup: true,
                }),
              ],
            })
          ),
          createMockSoftwareTitle(),
        ]}
        hasManualAgentInstall={false}
        platform="macos"
        router={createMockRouter()}
        refetchSoftwareTitles={noop}
      />
    );

    expect(screen.getByText(/2 software items/)).toBeVisible();
    expect(screen.getByText(/installed during setup/)).toBeVisible();

    await user.hover(screen.getByText("installed during setup"));

    await waitFor(() => {
      const tooltip = screen.getByText(
        "Installation order will depend on software name, starting with 0-9 then A-Z."
      );
      expect(tooltip).toBeInTheDocument();
    });
  });

  it("should render the policy-aware order tooltip for Windows and Linux when there are software titles that have been selected to install at setup", async () => {
    const { user } = render(
      <InstallSoftwareForm
        savedRequireAllSoftwareMacOS={false}
        currentTeamId={1}
        softwareTitles={[
          createMockSoftwareTitle({
            packages: [
              createMockSoftwarePackage({
                install_during_setup: true,
              }),
            ],
          }),
          createMockSoftwareTitle(
            createMockSoftwareTitle({
              packages: [
                createMockSoftwarePackage({
                  install_during_setup: true,
                }),
              ],
            })
          ),
          createMockSoftwareTitle(),
        ]}
        hasManualAgentInstall={false}
        platform="windows"
        router={createMockRouter()}
        refetchSoftwareTitles={noop}
      />
    );

    expect(screen.getByText(/2 software items/)).toBeVisible();
    expect(screen.getByText(/installed during setup/)).toBeVisible();

    await user.hover(screen.getByText("installed during setup"));

    await waitFor(() => {
      const tooltip = screen.getByText(
        "Installation order will depend on software name (0-9, then A-Z). Software without a policy is installed first, then software with a policy."
      );
      expect(tooltip).toBeInTheDocument();
    });
  });

  it("should render the correct messaging for Android when there are software titles that have been selected to install at setup", async () => {
    const { user } = render(
      <InstallSoftwareForm
        savedRequireAllSoftwareMacOS={false}
        currentTeamId={1}
        softwareTitles={[
          createMockSoftwareTitle({
            packages: [
              createMockSoftwarePackage({
                install_during_setup: true,
              }),
            ],
          }),
          createMockSoftwareTitle(
            createMockSoftwareTitle({
              packages: [
                createMockSoftwarePackage({
                  install_during_setup: true,
                }),
              ],
            })
          ),
          createMockSoftwareTitle(),
        ]}
        hasManualAgentInstall={false}
        platform="android"
        router={createMockRouter()}
        refetchSoftwareTitles={noop}
      />
    );

    expect(screen.getByText(/2 software items/)).toBeVisible();
    expect(screen.getByText(/installed during setup/)).toBeVisible();

    await user.hover(screen.getByText("installed during setup"));

    await waitFor(() => {
      const tooltip = screen.getByText(/Software order will vary/i);
      expect(tooltip).toBeInTheDocument();
    });
  });

  it('should render the "Cancel setup if software fails" form for macos platform', async () => {
    render(
      <InstallSoftwareForm
        savedRequireAllSoftwareMacOS
        currentTeamId={1}
        softwareTitles={[
          createMockSoftwareTitle({
            packages: [
              createMockSoftwarePackage({
                install_during_setup: true,
              }),
            ],
          }),
          createMockSoftwareTitle(
            createMockSoftwareTitle({
              packages: [
                createMockSoftwarePackage({
                  install_during_setup: true,
                }),
              ],
            })
          ),
          createMockSoftwareTitle(),
        ]}
        hasManualAgentInstall={false}
        platform="macos"
        router={createMockRouter()}
        refetchSoftwareTitles={noop}
      />
    );

    await waitFor(() => {
      const checkbox = screen.getByRole("checkbox", {
        name: /Cancel setup if software fails/,
      });
      expect(checkbox).toBeVisible();
      expect(checkbox).toBeChecked();
    });
  });

  it('should render the "Cancel setup if software fails" form for windows platform', async () => {
    render(
      <InstallSoftwareForm
        savedRequireAllSoftwareWindows
        isWindowsMdmEnabled
        currentTeamId={1}
        softwareTitles={[
          createMockSoftwareTitle({
            packages: [
              createMockSoftwarePackage({
                install_during_setup: true,
              }),
            ],
          }),
          createMockSoftwareTitle(),
        ]}
        hasManualAgentInstall={false}
        platform="windows"
        router={createMockRouter()}
        refetchSoftwareTitles={noop}
      />
    );

    await waitFor(() => {
      const checkbox = screen.getByRole("checkbox", {
        name: /Cancel setup if software fails/,
      });
      expect(checkbox).toBeVisible();
      expect(checkbox).toBeChecked();
    });
  });

  it("tells the admin to reset a zero-touch host when software fails", async () => {
    const { user } = render(
      <InstallSoftwareForm
        savedRequireAllSoftwareWindows={false}
        isWindowsMdmEnabled
        currentTeamId={1}
        softwareTitles={[createMockSoftwareTitle()]}
        hasManualAgentInstall={false}
        platform="windows"
        router={createMockRouter()}
        refetchSoftwareTitles={noop}
      />
    );

    await user.hover(screen.getByText("Cancel setup if software fails"));

    expect(
      await screen.findByText(/For zero-touch, you'll need to reset the host/)
    ).toBeInTheDocument();
  });

  it("calls the Windows require-all API on Save when the Windows checkbox is toggled", async () => {
    const updateRequireAllSoftwareWindowsSpy = jest
      .spyOn(mdmAPI, "updateRequireAllSoftwareWindows")
      .mockResolvedValue({});

    const { user } = render(
      <InstallSoftwareForm
        savedRequireAllSoftwareWindows={false}
        isWindowsMdmEnabled
        currentTeamId={1}
        softwareTitles={[createMockSoftwareTitle()]}
        hasManualAgentInstall={false}
        platform="windows"
        router={createMockRouter()}
        refetchSoftwareTitles={noop}
      />
    );

    await user.click(
      screen.getByRole("checkbox", {
        name: /Cancel setup if software fails/,
      })
    );
    await user.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(updateRequireAllSoftwareWindowsSpy).toHaveBeenCalledWith(1, true);
    });
  });

  it("disables the Windows checkbox when Windows MDM is not configured", async () => {
    render(
      <InstallSoftwareForm
        savedRequireAllSoftwareWindows={false}
        isWindowsMdmEnabled={false}
        currentTeamId={1}
        softwareTitles={[createMockSoftwareTitle()]}
        hasManualAgentInstall={false}
        platform="windows"
        router={createMockRouter()}
        refetchSoftwareTitles={noop}
      />
    );

    const checkbox = screen.getByRole("checkbox", {
      name: /Cancel setup if software fails/,
    });
    expect(checkbox).toHaveAttribute("aria-disabled", "true");
  });

  it("explains how to turn on Windows MDM when the Windows checkbox is disabled", async () => {
    const { user } = render(
      <InstallSoftwareForm
        savedRequireAllSoftwareWindows={false}
        isWindowsMdmEnabled={false}
        currentTeamId={1}
        softwareTitles={[createMockSoftwareTitle()]}
        hasManualAgentInstall={false}
        platform="windows"
        router={createMockRouter()}
        refetchSoftwareTitles={noop}
      />
    );

    await user.hover(screen.getByText("Cancel setup if software fails"));

    expect(await screen.findByText(/to use this feature/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Windows MDM" })).toHaveAttribute(
      "href",
      "/settings/integrations/mdm/windows"
    );
    expect(
      screen.queryByText(/if any software fails, the end user will be prompted/)
    ).not.toBeInTheDocument();
  });

  it("should disable adding software for macos with manual agent install", async () => {
    render(
      <InstallSoftwareForm
        savedRequireAllSoftwareMacOS={false}
        currentTeamId={1}
        softwareTitles={[createMockSoftwareTitle(), createMockSoftwareTitle()]}
        hasManualAgentInstall
        platform="macos"
        router={createMockRouter()}
        refetchSoftwareTitles={noop}
      />
    );

    const saveButton = screen.getByRole("button", {
      name: "Save",
    });
    expect(saveButton).toBeVisible();
    expect(saveButton).toBeDisabled();
  });

  it("preselects a title when any of its app_store_apps has install_during_setup, and preserves it across a save that adds another title", async () => {
    const updateSetupExperienceSoftwareSpy = jest
      .spyOn(mdmAPI, "updateSetupExperienceSoftware")
      .mockResolvedValue({});

    const { user } = render(
      <InstallSoftwareForm
        savedRequireAllSoftwareMacOS={false}
        currentTeamId={1}
        softwareTitles={[
          createMockSoftwareTitle({
            id: 1,
            name: "Preselected app store title",
            packages: null,
            app_store_apps: [
              createMockAppStoreAppVersion({
                id: 10,
                install_during_setup: false,
              }),
              createMockAppStoreAppVersion({
                id: 11,
                install_during_setup: true,
              }),
            ],
          }),
          createMockSoftwareTitle({
            id: 2,
            name: "Other package title",
            packages: [
              createMockSoftwarePackage({
                install_during_setup: false,
              }),
            ],
          }),
        ]}
        hasManualAgentInstall={false}
        platform="macos"
        router={createMockRouter()}
        refetchSoftwareTitles={noop}
      />
    );

    const preselectedRow = screen.getByRole("row", {
      name: /Preselected app store title/,
    });
    expect(within(preselectedRow).getByRole("checkbox")).toBeChecked();
    expect(screen.getByText(/1 software item/)).toBeVisible();

    const otherRow = screen.getByRole("row", { name: /Other package title/ });
    await user.click(within(otherRow).getByRole("checkbox"));
    await user.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(updateSetupExperienceSoftwareSpy).toHaveBeenCalledTimes(1);
    });
    const [, , sentIds] = updateSetupExperienceSoftwareSpy.mock.calls[0];
    expect(sentIds).toEqual(expect.arrayContaining([1, 2]));
    expect(sentIds).toHaveLength(2);
  });

  it.each(SETUP_EXPERIENCE_PLATFORMS.filter((val) => val !== "macos"))(
    "should allow adding software for %s platform with manual agent install",
    async (platform) => {
      render(
        <InstallSoftwareForm
          savedRequireAllSoftwareMacOS={false}
          currentTeamId={1}
          softwareTitles={[
            createMockSoftwareTitle(),
            createMockSoftwareTitle(),
          ]}
          hasManualAgentInstall
          platform={platform}
          router={createMockRouter()}
          refetchSoftwareTitles={noop}
        />
      );

      const saveButton = screen.getByRole("button", {
        name: "Save",
      });
      expect(saveButton).toBeVisible();
      expect(saveButton).not.toBeDisabled();
    }
  );
});
