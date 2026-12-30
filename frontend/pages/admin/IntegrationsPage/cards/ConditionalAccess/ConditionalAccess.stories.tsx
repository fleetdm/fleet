/* eslint-disable @typescript-eslint/no-explicit-any */

import { Meta, StoryObj } from "@storybook/react";
import React from "react";
import {
  QueryClient,
  QueryClientProvider,
  QueryClientProviderProps,
} from "react-query";

import createMockConfig from "__mocks__/configMock";
import { AppContext } from "context/app";
import { ConditionalAccessGoogleState } from "interfaces/config";

import ConditionalAccess from "./ConditionalAccess";

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      retry: false,
    },
  },
});

// Workaround for React Query v3 with React 18 - explicitly add children prop
// See frontend/router/index.tsx for the same pattern
type CustomQueryClientProviderProps = React.PropsWithChildren<QueryClientProviderProps>;
const CustomQueryClientProvider: React.FC<CustomQueryClientProviderProps> = QueryClientProvider;

const meta: Meta<typeof ConditionalAccess> = {
  title: "Components/ConditionalAccess",
  component: ConditionalAccess,
};

export default meta;

type Story = StoryObj<typeof ConditionalAccess>;

export const NotConfigured: Story = {
  name: "Not configured (premium tier)",
  decorators: [
    (Story) => {
      const appContextValue = {
        isPremiumTier: true,
        config: createMockConfig({
          conditional_access: {
            microsoft_entra_tenant_id: "",
            microsoft_entra_connection_configured: false,
            okta_idp_id: "",
            okta_assertion_consumer_service_url: "",
            okta_audience_uri: "",
            okta_certificate: "",
          },
        }),
        setConfig: () => {
          // Mock function for stories
        },
      };

      return (
        <CustomQueryClientProvider client={queryClient}>
          <AppContext.Provider value={appContextValue as any}>
            <Story />
          </AppContext.Provider>
        </CustomQueryClientProvider>
      );
    },
  ],
};

export const EntraConfigured: Story = {
  name: "Microsoft Entra configured",
  decorators: [
    (Story) => {
      const appContextValue = {
        isPremiumTier: true,
        config: createMockConfig({
          conditional_access: {
            microsoft_entra_tenant_id: "abcd-1234-efgh-5678",
            microsoft_entra_connection_configured: true,
            okta_idp_id: "",
            okta_assertion_consumer_service_url: "",
            okta_audience_uri: "",
            okta_certificate: "",
          },
        }),
        setConfig: () => {
          // Mock function for stories
        },
      };

      return (
        <CustomQueryClientProvider client={queryClient}>
          <AppContext.Provider value={appContextValue as any}>
            <Story />
          </AppContext.Provider>
        </CustomQueryClientProvider>
      );
    },
  ],
};

export const OktaConfigured: Story = {
  name: "Okta configured",
  decorators: [
    (Story) => {
      const appContextValue = {
        isPremiumTier: true,
        config: createMockConfig({
          conditional_access: {
            microsoft_entra_tenant_id: "",
            microsoft_entra_connection_configured: false,
            okta_idp_id: "okta-idp-123456",
            okta_assertion_consumer_service_url:
              "https://fleet.example.com/api/v1/saml/acs",
            okta_audience_uri: "https://fleet.example.com",
            okta_certificate:
              "-----BEGIN CERTIFICATE-----\nMIIC...\n-----END CERTIFICATE-----",
          },
        }),
        setConfig: () => {
          // Mock function for stories
        },
      };

      return (
        <CustomQueryClientProvider client={queryClient}>
          <AppContext.Provider value={appContextValue as any}>
            <Story />
          </AppContext.Provider>
        </CustomQueryClientProvider>
      );
    },
  ],
};

export const BothConfigured: Story = {
  name: "Both providers configured",
  decorators: [
    (Story) => {
      const appContextValue = {
        isPremiumTier: true,
        config: createMockConfig({
          conditional_access: {
            microsoft_entra_tenant_id: "abcd-1234-efgh-5678",
            microsoft_entra_connection_configured: true,
            okta_idp_id: "okta-idp-123456",
            okta_assertion_consumer_service_url:
              "https://fleet.example.com/api/v1/saml/acs",
            okta_audience_uri: "https://fleet.example.com",
            okta_certificate:
              "-----BEGIN CERTIFICATE-----\nMIIC...\n-----END CERTIFICATE-----",
          },
        }),
        setConfig: () => {
          // Mock function for stories
        },
      };

      return (
        <CustomQueryClientProvider client={queryClient}>
          <AppContext.Provider value={appContextValue as any}>
            <Story />
          </AppContext.Provider>
        </CustomQueryClientProvider>
      );
    },
  ],
};

// Okta and Entra connected, Google configured in the given state.
const withAllProvidersConfigured = (
  googleState: ConditionalAccessGoogleState,
  googleErrorMessage: string | null = null
) => (Story: React.ComponentType) => {
  const appContextValue = {
    isPremiumTier: true,
    config: createMockConfig({
      integrations: {
        ...createMockConfig().integrations,
        google_conditional_access: {
          customer_id: "C01234567",
          admin_email: "admin@example.com",
        },
      },
      conditional_access: {
        microsoft_entra_tenant_id: "abcd-1234-efgh-5678",
        microsoft_entra_connection_configured: true,
        okta_idp_id: "okta-idp-123456",
        okta_assertion_consumer_service_url:
          "https://fleet.example.com/api/v1/saml/acs",
        okta_audience_uri: "https://fleet.example.com",
        okta_certificate:
          "-----BEGIN CERTIFICATE-----\nMIIC...\n-----END CERTIFICATE-----",
        google: {
          service_account_key_configured: true,
          state: googleState,
          error_message: googleErrorMessage,
        },
      },
    }),
    setConfig: () => {
      // Mock function for stories
    },
  };

  return (
    <CustomQueryClientProvider client={queryClient}>
      <AppContext.Provider value={appContextValue as any}>
        <Story />
      </AppContext.Provider>
    </CustomQueryClientProvider>
  );
};

export const AllConnected: Story = {
  name: "All providers connected",
  decorators: [withAllProvidersConfigured("connected")],
};

export const GooglePending: Story = {
  name: "Google pending",
  decorators: [withAllProvidersConfigured("pending")],
};

export const GoogleError: Story = {
  name: "Google error",
  decorators: [
    withAllProvidersConfigured(
      "delegation_failed",
      "Fleet couldn't connect to Google: the service account doesn't have domain-wide delegation for the required scopes."
    ),
  ],
};

export const FreeTier: Story = {
  name: "Free tier (premium feature)",
  decorators: [
    (Story) => {
      const appContextValue = {
        isPremiumTier: false,
        config: createMockConfig({}),
        setConfig: () => {
          // Mock function for stories
        },
      };

      return (
        <CustomQueryClientProvider client={queryClient}>
          <AppContext.Provider value={appContextValue as any}>
            <Story />
          </AppContext.Provider>
        </CustomQueryClientProvider>
      );
    },
  ],
};
