import { screen, waitFor } from "@testing-library/react";
import React from "react";

import { createMockConfig } from "__mocks__/configMock";
import configAPI from "services/entities/config";
import { createCustomRenderer } from "test/test-utils";

import GoogleWorkspaceSection from "./GoogleWorkspaceSection";

jest.mock("services/entities/config");
jest.mock("components/ToastNotification", () => ({
  notify: {
    success: jest.fn(),
    error: jest.fn(),
    batch: jest.fn(),
    dismiss: jest.fn(),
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
    expect(screen.getByLabelText("Customer ID")).toBeInTheDocument();
    expect(
      screen.getByText(/Sync every domain in the Workspace/)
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

  describe("customer ID", () => {
    const withCustomerID = () => {
      const config = createMockConfig();
      config.integrations.google_workspace = [
        {
          domain: "",
          customer_id: "C0123abcd",
          impersonated_user_email: "admin@example.com",
          api_key_json: { client_email: "********", private_key: "********" },
        },
      ];
      return config;
    };

    it("saves a customer ID without a primary domain", async () => {
      const render = renderWith();
      const { user } = render(
        <GoogleWorkspaceSection appConfig={withCustomerID()} />
      );

      expect(screen.getByDisplayValue("C0123abcd")).toBeInTheDocument();
      await user.click(screen.getByRole("button", { name: "Save" }));

      await waitFor(() => {
        expect(configAPI.update).toHaveBeenCalledWith({
          integrations: {
            google_workspace: [
              {
                domain: "",
                customer_id: "C0123abcd",
                impersonated_user_email: "admin@example.com",
              },
            ],
          },
        });
      });
      expect(
        screen.queryByText("Enter a primary domain or customer ID")
      ).not.toBeInTheDocument();
    });

    it("requires a primary domain or a customer ID", async () => {
      const render = renderWith();
      const { user } = render(
        <GoogleWorkspaceSection appConfig={withCustomerID()} />
      );

      await user.clear(screen.getByLabelText("Customer ID"));

      expect(
        screen.getByText("Enter a primary domain or customer ID")
      ).toBeInTheDocument();

      // Whitespace isn't a customer ID either.
      await user.type(screen.getByLabelText("Customer ID"), "   ");
      await user.tab();

      expect(
        screen.getByText("Enter a primary domain or customer ID")
      ).toBeInTheDocument();
      expect(
        screen.queryByText("Enter a valid Google customer ID")
      ).not.toBeInTheDocument();
    });

    it("saves a whitespace-only customer ID as none", async () => {
      const config = createMockConfig();
      config.integrations.google_workspace = [
        {
          domain: "example.com",
          impersonated_user_email: "admin@example.com",
          api_key_json: { client_email: "********", private_key: "********" },
        },
      ];
      const render = renderWith();
      const { user } = render(<GoogleWorkspaceSection appConfig={config} />);

      await user.type(screen.getByLabelText("Customer ID"), "   ");
      await user.click(screen.getByRole("button", { name: "Save" }));

      await waitFor(() => {
        expect(configAPI.update).toHaveBeenCalledWith({
          integrations: {
            google_workspace: [
              {
                domain: "example.com",
                customer_id: "",
                impersonated_user_email: "admin@example.com",
              },
            ],
          },
        });
      });
    });

    it("checks the customer ID's format on blur, not while it's typed", async () => {
      const render = renderWith();
      const { user } = render(
        <GoogleWorkspaceSection appConfig={withCustomerID()} />
      );

      await user.clear(screen.getByLabelText("Customer ID"));
      await user.type(screen.getByLabelText("Customer ID"), "0123abcd");

      expect(
        screen.queryByText("Enter a valid Google customer ID")
      ).not.toBeInTheDocument();

      await user.tab();

      expect(
        screen.getByText("Enter a valid Google customer ID")
      ).toBeInTheDocument();
    });
  });
});
