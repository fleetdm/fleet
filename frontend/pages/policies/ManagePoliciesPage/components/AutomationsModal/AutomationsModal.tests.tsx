import { screen, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import React from "react";

import createMockConfig from "__mocks__/configMock";
import createMockTeam from "__mocks__/teamMock";
import { IAppleMobileCompliance } from "interfaces/integration";
import mockServer from "test/mock-server";
import {
  baseUrl,
  createCustomRenderer,
  createMockRouter,
} from "test/test-utils";

import AutomationsModal from "./AutomationsModal";

const renderModal = (
  id: number,
  checks?: IAppleMobileCompliance,
  gitOpsModeEnabled = false,
  entra = true
) => {
  const config = createMockConfig({
    conditional_access: {
      microsoft_entra_tenant_id: "",
      microsoft_entra_connection_configured: entra,
      okta_idp_id: "",
      okta_assertion_consumer_service_url: "",
      okta_audience_uri: "",
      okta_certificate: "",
    },
  });
  const integrations = {
    jira: [],
    zendesk: [],
    conditional_access_enabled: true,
    apple_mobile_compliance: checks,
  };
  const team = {
    ...createMockTeam({ id }),
    webhook_settings: config.webhook_settings,
    integrations: id === 0 ? { jira: [], zendesk: [] } : integrations,
  };
  if (id === 0) {
    config.integrations = { ...config.integrations, ...integrations };
  }
  const save = jest.fn();
  const onExit = jest.fn();
  mockServer.use(
    http.patch(baseUrl(`/fleets/${id}`), async ({ request }) => {
      const body = await request.json();
      if (id) save(body);
      return HttpResponse.json({ fleet: team });
    }),
    http.patch(baseUrl("/config"), async ({ request }) => {
      save(await request.json());
      return HttpResponse.json(config);
    })
  );
  const render = createCustomRenderer({
    withBackendMock: true,
    context: {
      app: { isGlobalAdmin: true, isPremiumTier: true, setConfig: jest.fn() },
    },
  });
  const { user } = render(
    <AutomationsModal
      router={createMockRouter()}
      isAllTeamsSelected={false}
      teamIdForApi={id}
      globalConfig={config}
      teamConfig={team}
      gitOpsModeEnabled={gitOpsModeEnabled}
      refetchPolicies={jest.fn()}
      onExit={onExit}
    />
  );
  return { user, save, onExit };
};

describe("Microsoft Entra mobile checks", () => {
  const enabled = {
    enabled: true,
    require_minimum_os_version: true,
    require_lost_mode_disabled: true,
    max_mdm_check_in_hours: 12,
  };
  const os = () => screen.getByRole("checkbox", { name: /minimum OS version/ });
  const lost = () => screen.getByRole("checkbox", { name: /Lost Mode/ });
  const recent = () => screen.getByRole("checkbox", { name: /recent MDM/ });
  const mobile = () => screen.getByRole("switch", { name: /iOS and iPadOS/ });
  const desktop = () =>
    screen.getByRole("switch", { name: /Desktop conditional access/ });

  it.each([1, 0])(
    "defaults to no checks and saves the selected checks for fleet %i",
    async (id) => {
      const { user, save, onExit } = renderModal(id);
      expect(desktop()).toBeChecked();
      expect(mobile()).not.toBeChecked();
      expect(screen.queryByRole("checkbox", { name: /minimum OS/ })).toBeNull();
      await user.click(mobile());
      [os(), lost(), recent()].forEach((checkbox) => {
        expect(checkbox).not.toBeChecked();
      });
      await user.click(os());
      await user.click(lost());
      await user.click(recent());
      const hours = screen.getByRole("spinbutton");
      await user.clear(hours);
      await user.click(screen.getByRole("button", { name: "Save" }));
      expect(save).not.toHaveBeenCalled();
      await user.type(hours, "12");
      await user.click(screen.getByRole("button", { name: "Save" }));
      await waitFor(() => expect(onExit).toHaveBeenCalled());
      expect(save).toHaveBeenCalledWith(
        expect.objectContaining({
          integrations: expect.objectContaining({
            conditional_access_enabled: true,
            apple_mobile_compliance: enabled,
          }),
        })
      );
    }
  );

  it("enables mobile with no checks while desktop is off", async () => {
    const { user, save, onExit } = renderModal(1);
    await user.click(desktop());
    await user.click(mobile());
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(onExit).toHaveBeenCalled());
    expect(save).toHaveBeenCalledWith(
      expect.objectContaining({
        integrations: expect.objectContaining({
          conditional_access_enabled: false,
          apple_mobile_compliance: {
            enabled: true,
            require_minimum_os_version: false,
            require_lost_mode_disabled: false,
            max_mdm_check_in_hours: 0,
          },
        }),
      })
    );
  });

  it("turns off mobile without losing checks or changing desktop", async () => {
    const { user, save, onExit } = renderModal(1, enabled);
    await user.click(mobile());
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(onExit).toHaveBeenCalled());
    expect(save).toHaveBeenCalledWith(
      expect.objectContaining({
        integrations: expect.objectContaining({
          conditional_access_enabled: true,
          apple_mobile_compliance: { ...enabled, enabled: false },
        }),
      })
    );
  });

  it("clears all checks without disabling conditional access", async () => {
    const { user, save, onExit } = renderModal(1, enabled);
    [os(), lost(), recent()].forEach((checkbox) => {
      expect(checkbox).toBeChecked();
    });
    await user.click(os());
    await user.click(lost());
    await user.click(recent());
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(onExit).toHaveBeenCalled());
    expect(save).toHaveBeenCalledWith(
      expect.objectContaining({
        integrations: expect.objectContaining({
          conditional_access_enabled: true,
          apple_mobile_compliance: {
            enabled: true,
            require_minimum_os_version: false,
            require_lost_mode_disabled: false,
            max_mdm_check_in_hours: 0,
          },
        }),
      })
    );
  });

  it("shows saved settings as read-only in GitOps mode", () => {
    renderModal(0, enabled, true);
    expect(mobile()).toBeDisabled();
    [os(), lost(), recent()].forEach((checkbox) => {
      expect(checkbox).toBeChecked();
      expect(checkbox).toHaveAttribute("aria-disabled", "true");
    });
    expect(screen.getByRole("spinbutton")).toBeDisabled();
  });

  it("hides the checks without Entra", () => {
    renderModal(1, undefined, false, false);
    expect(screen.queryByRole("switch", { name: /iOS and iPadOS/ })).toBeNull();
  });
});
