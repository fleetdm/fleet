import { screen, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import React from "react";

import { createMockConfig } from "__mocks__/configMock";
import { notify } from "components/ToastNotification";
import mockServer from "test/mock-server";
import { baseUrl, createCustomRenderer } from "test/test-utils";

import GoogleWorkspaceSection from "./GoogleWorkspaceSection";

jest.mock("components/ToastNotification", () => ({
  notify: {
    success: jest.fn(),
    error: jest.fn(),
  },
}));

// Premium gating now lives in the parent IdentityProviders component, so this
// section always renders its form.
const renderWith = () =>
  createCustomRenderer({
    withBackendMock: true,
    context: { app: { config: createMockConfig() } },
  });

describe("GoogleWorkspaceSection", () => {
  it("renders the connect form", () => {
    const render = renderWith();
    render(<GoogleWorkspaceSection appConfig={createMockConfig()} />);

    expect(screen.getByText("Google Workspace")).toBeInTheDocument();
    expect(screen.getByLabelText("API key JSON")).toBeInTheDocument();
    expect(screen.getByLabelText("Primary domain")).toBeInTheDocument();
    expect(
      screen.getByLabelText("Admin email to impersonate")
    ).toBeInTheDocument();
    // Mutual-exclusion messaging.
    expect(screen.getByText(/SCIM provisioning/i)).toBeInTheDocument();
  });

  it("pre-fills the form and masks the API key from existing config", () => {
    const config = createMockConfig();
    config.integrations.google_workspace = [
      {
        domain: "example.com",
        impersonated_user_email: "admin@example.com",
        api_key_json: { client_email: "********", private_key: "********" },
      },
    ];

    const render = renderWith();
    render(<GoogleWorkspaceSection appConfig={config} />);

    expect(screen.getByDisplayValue("example.com")).toBeInTheDocument();
    expect(screen.getByDisplayValue("admin@example.com")).toBeInTheDocument();
    // Masked key shown as the unchanged-password placeholder.
    expect(screen.getByDisplayValue("********")).toBeInTheDocument();
  });

  describe("credentials managed in the server configuration", () => {
    // A bound integration with a key stored before the binding.
    const createManagedConfig = () => {
      const config = createMockConfig({
        outbound_identity: {
          google_workspace: {
            managed_in_server_config: true,
            profile: "google-directory",
            type: "google",
            principal: "fleet-directory@example.iam.gserviceaccount.com",
          },
        },
      });
      config.integrations.google_workspace = [
        {
          domain: "example.com",
          impersonated_user_email: "admin@example.com",
          api_key_json: { client_email: "********", private_key: "********" },
        },
      ];
      return config;
    };

    const renderManaged = () => {
      const config = createManagedConfig();
      const render = createCustomRenderer({
        withBackendMock: true,
        context: { app: { config } },
      });
      return render(<GoogleWorkspaceSection appConfig={config} />);
    };

    const recordPatches = () => {
      const bodies: unknown[] = [];
      mockServer.use(
        http.patch(baseUrl("/config"), async ({ request }) => {
          bodies.push(await request.json());
          return HttpResponse.json({});
        })
      );
      return bodies;
    };

    afterEach(() => {
      jest.clearAllMocks();
    });

    it("hides the key and admin email and names the profile", () => {
      renderManaged();

      expect(screen.queryByLabelText("API key JSON")).not.toBeInTheDocument();
      expect(
        screen.queryByLabelText("Admin email to impersonate")
      ).not.toBeInTheDocument();
      expect(screen.getByDisplayValue("example.com")).toBeInTheDocument();
      expect(screen.getByText("google-directory")).toBeInTheDocument();
      expect(
        screen.getByText("fleet-directory@example.iam.gserviceaccount.com")
      ).toBeInTheDocument();
    });

    it("saves only the domain, even with a stored key", async () => {
      const bodies = recordPatches();
      const { user } = renderManaged();

      const domain = screen.getByLabelText("Primary domain");
      await user.clear(domain);
      await user.type(domain, "example.org");
      await user.click(screen.getByRole("button", { name: "Save" }));

      await waitFor(() => expect(notify.success).toHaveBeenCalled());
      expect(bodies).toEqual([
        { integrations: { google_workspace: [{ domain: "example.org" }] } },
      ]);
    });

    it("disconnects when the domain is cleared", async () => {
      const bodies = recordPatches();
      const { user } = renderManaged();

      await user.clear(screen.getByLabelText("Primary domain"));
      await user.click(screen.getByRole("button", { name: "Save" }));

      await waitFor(() => expect(notify.success).toHaveBeenCalled());
      expect(bodies).toEqual([{ integrations: { google_workspace: [] } }]);
    });
  });
});
