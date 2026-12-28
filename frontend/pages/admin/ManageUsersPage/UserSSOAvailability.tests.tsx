import { screen } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import React from "react";

import createMockConfig from "__mocks__/configMock";
import mockServer from "test/mock-server";
import {
  baseUrl,
  createCustomRenderer,
  createMockRouter,
} from "test/test-utils";

import CreateUserPage from "./CreateUserPage/CreateUserPage";
import EditUserPage from "./EditUserPage/EditUserPage";

describe("Console SSO availability on user management pages", () => {
  const cases = [
    { name: "OIDC only", oidc: true, saml: false },
    { name: "SAML only", oidc: false, saml: true },
    { name: "neither provider", oidc: false, saml: false },
  ];

  const defaultConfig = createMockConfig();
  const renderPage = (oidc: boolean, saml: boolean, smtp = false) =>
    createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          config: {
            ...defaultConfig,
            auth: oidc ? { console_oidc_enabled: true } : undefined,
            smtp_settings: { ...defaultConfig.smtp_settings, configured: smtp },
            sso_settings: { ...defaultConfig.sso_settings, enable_sso: saml },
          },
        },
      },
    });

  it.each(cases)("shows the create form with $name", async ({ oidc, saml }) => {
    const { user } = renderPage(
      oidc,
      saml
    )(<CreateUserPage router={createMockRouter()} />);
    const sso = screen.getByRole("radio", { name: "Single sign-on" });
    if (oidc || saml) {
      expect(sso).toBeEnabled();
      await user.click(sso);
      expect(sso).toBeChecked();
    } else {
      expect(sso).toBeDisabled();
      expect(sso).not.toBeChecked();
    }
  });

  it.each([
    { name: "OpenID Connect", oidc: true, saml: false },
    { name: "SAML", oidc: false, saml: true },
  ])(
    "switches from direct creation to an invitation with $name",
    async ({ oidc, saml }) => {
      const { user } = renderPage(
        oidc,
        saml,
        true
      )(<CreateUserPage router={createMockRouter()} />);
      const sso = screen.getByRole("radio", { name: "Single sign-on" });
      await user.click(sso);
      expect(sso).toBeChecked();
      await user.click(screen.getByRole("radio", { name: "Invite user" }));
      if (oidc) {
        expect(sso).toBeDisabled();
        expect(screen.getByRole("radio", { name: "Password" })).toBeChecked();
      } else {
        expect(sso).toBeEnabled();
        expect(sso).toBeChecked();
      }
      await user.click(screen.getByRole("radio", { name: "Add user" }));
      expect(sso).toBeEnabled();
      await user.click(sso);
      expect(sso).toBeChecked();
    }
  );

  it.each(cases)("shows the edit form with $name", async ({ oidc, saml }) => {
    mockServer.use(
      http.get(baseUrl("/users/42"), () =>
        HttpResponse.json({
          user: {
            id: 42,
            name: "Demo User",
            email: "demo@example.test",
            global_role: "observer",
            fleets: [],
            sso_enabled: true,
          },
        })
      )
    );
    renderPage(
      oidc,
      saml
    )(
      <EditUserPage
        router={createMockRouter()}
        params={{ user_id: "42" }}
        location={{}}
      />
    );
    const sso = await screen.findByRole("radio", { name: "Single sign-on" });
    if (oidc || saml) {
      expect(sso).toBeEnabled();
      expect(sso).toBeChecked();
    } else {
      expect(sso).toBeDisabled();
      expect(sso).not.toBeChecked();
    }
  });

  it.each([
    { name: "OpenID Connect overrides SAML", oidc: true, saml: true },
    { name: "SAML only", oidc: false, saml: true },
  ])("shows the invitation form when $name", async ({ oidc, saml }) => {
    mockServer.use(
      http.get(baseUrl("/invites"), () =>
        HttpResponse.json({
          invites: [
            {
              id: 42,
              name: "Demo User",
              email: "demo@example.test",
              global_role: "observer",
              fleets: [],
              sso_enabled: true,
            },
          ],
        })
      )
    );
    renderPage(
      oidc,
      saml
    )(
      <EditUserPage
        router={createMockRouter()}
        params={{ user_id: "42" }}
        location={{ query: { type: "invite" } }}
      />
    );
    const sso = await screen.findByRole("radio", { name: "Single sign-on" });
    if (oidc) {
      expect(sso).toBeDisabled();
      expect(screen.getByRole("radio", { name: "Password" })).toBeChecked();
    } else {
      expect(sso).toBeEnabled();
      expect(sso).toBeChecked();
    }
  });
});
