import { render as rtlRender, screen, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import React from "react";
import { QueryClient, QueryClientProvider } from "react-query";

import createMockConfig from "__mocks__/configMock";
import { AppContext } from "context/app";
import { IConfig } from "interfaces/config";
import mockServer from "test/mock-server";
import { createCustomRenderer, baseUrl } from "test/test-utils";

import ChangeManagement from "./ChangeManagement";

jest.mock("components/ToastNotification", () => ({
  notify: {
    success: jest.fn(),
    error: jest.fn(),
    batch: jest.fn(),
    dismiss: jest.fn(),
  },
}));

const configUrl = baseUrl("/config");

const createGetConfigHandler = (overrides?: Partial<IConfig>) => {
  return http.get(configUrl, () => {
    return HttpResponse.json(createMockConfig(overrides));
  });
};

const createPatchConfigHandler = (spy: jest.Mock) => {
  return http.patch(configUrl, async ({ request }) => {
    const body = await request.json();
    spy(body);
    // Echo back a full config with the gitops fields from the request
    return HttpResponse.json(
      createMockConfig({ gitops: (body as any).gitops })
    );
  });
};

describe("ChangeManagement", () => {
  const render = createCustomRenderer({
    withBackendMock: true,
    context: {
      app: { isPremiumTier: true, setConfig: jest.fn() },
    },
  });

  const appConfig = createMockConfig();

  beforeEach(() => {
    jest.clearAllMocks();
  });

  describe("GitOps mode checkbox", () => {
    it("keeps the saved values when the card remounts before the refetch lands", async () => {
      // Regression: switching tabs remounts this card while the ["integrations"]
      // query is still cached. The form used to flash the dummy defaults until
      // the fresh response arrived.
      const savedConfig = createMockConfig({
        gitops: {
          gitops_mode_enabled: true,
          repository_url: "https://github.com/org/repo",
          exceptions: { labels: true, software: false, secrets: false },
        },
      });
      mockServer.use(createGetConfigHandler(savedConfig));

      const client = new QueryClient({
        defaultOptions: { queries: { retry: false } },
      });
      const wrapper = ({ children }: { children?: React.ReactNode }) => (
        <QueryClientProvider client={client}>
          <AppContext.Provider
            value={{ isPremiumTier: true, setConfig: jest.fn() } as never}
          >
            {children}
          </AppContext.Provider>
        </QueryClientProvider>
      );

      // First mount: the query resolves and populates the cache.
      const first = rtlRender(<ChangeManagement appConfig={savedConfig} />, {
        wrapper,
      });
      await screen.findByRole("checkbox", { name: "gitOpsModeEnabled" });
      first.unmount();

      // Second mount (the tab switch): the refetch is in flight, but the form
      // must show the values from the previous response right away.
      rtlRender(<ChangeManagement appConfig={savedConfig} />, { wrapper });

      expect(
        screen.getByRole("checkbox", { name: "gitOpsModeEnabled" })
      ).toHaveAttribute("aria-checked", "true");
      expect(
        screen.getByRole("checkbox", { name: "exceptLabels" })
      ).toHaveAttribute("aria-checked", "true");
      expect(
        screen.getByRole("checkbox", { name: "exceptSecrets" })
      ).not.toHaveAttribute("aria-checked", "true");
      expect(
        screen.getByDisplayValue("https://github.com/org/repo")
      ).toBeInTheDocument();
    });

    it("is checked when API returns gitops_mode_enabled: true", async () => {
      mockServer.use(
        createGetConfigHandler({
          gitops: {
            gitops_mode_enabled: true,
            repository_url: "https://github.com/org/repo",
            exceptions: { labels: false, software: false, secrets: true },
          },
        })
      );

      render(<ChangeManagement appConfig={appConfig} />);

      await waitFor(() => {
        expect(
          screen.getByRole("checkbox", { name: "gitOpsModeEnabled" })
        ).toHaveAttribute("aria-checked", "true");
      });
    });

    it("is unchecked when API returns gitops_mode_enabled: false", async () => {
      mockServer.use(
        createGetConfigHandler({
          gitops: {
            gitops_mode_enabled: false,
            repository_url: "",
            exceptions: { labels: false, software: false, secrets: true },
          },
        })
      );

      render(<ChangeManagement appConfig={appConfig} />);

      await waitFor(() => {
        expect(
          screen.getByRole("checkbox", { name: "gitOpsModeEnabled" })
        ).not.toHaveAttribute("aria-checked", "true");
      });
    });
  });

  describe("GitOps URL field", () => {
    it("populates with repository_url from API response", async () => {
      mockServer.use(
        createGetConfigHandler({
          gitops: {
            gitops_mode_enabled: true,
            repository_url: "https://github.com/org/repo",
            exceptions: { labels: false, software: false, secrets: true },
          },
        })
      );

      render(<ChangeManagement appConfig={appConfig} />);

      expect(
        await screen.findByDisplayValue("https://github.com/org/repo")
      ).toBeInTheDocument();
    });

    it("is disabled when GitOps mode is off", async () => {
      mockServer.use(
        createGetConfigHandler({
          gitops: {
            gitops_mode_enabled: false,
            repository_url: "",
            exceptions: { labels: false, software: false, secrets: true },
          },
        })
      );

      render(<ChangeManagement appConfig={appConfig} />);

      await waitFor(() => {
        expect(screen.getByLabelText(/git repository url/i)).toBeDisabled();
      });
    });

    it("is enabled when GitOps mode is on", async () => {
      mockServer.use(
        createGetConfigHandler({
          gitops: {
            gitops_mode_enabled: true,
            repository_url: "https://github.com/org/repo",
            exceptions: { labels: false, software: false, secrets: true },
          },
        })
      );

      render(<ChangeManagement appConfig={appConfig} />);

      await waitFor(() => {
        expect(screen.getByLabelText(/git repository url/i)).not.toBeDisabled();
      });
    });
  });

  describe("Form validation", () => {
    it("shows error when saving with GitOps mode enabled and no URL", async () => {
      mockServer.use(
        createGetConfigHandler({
          gitops: {
            gitops_mode_enabled: true,
            repository_url: "",
            exceptions: { labels: false, software: false, secrets: true },
          },
        })
      );

      const { user } = render(<ChangeManagement appConfig={appConfig} />);

      const saveButton = await screen.findByRole("button", { name: /save/i });
      await user.click(saveButton);

      await waitFor(() => {
        expect(
          screen.getByText(
            /git repository url is required when gitops mode is enabled/i
          )
        ).toBeInTheDocument();
      });
    });
  });

  describe("Exception checkboxes", () => {
    it("populates from API response", async () => {
      mockServer.use(
        createGetConfigHandler({
          gitops: {
            gitops_mode_enabled: false,
            repository_url: "",
            exceptions: { labels: true, software: false, secrets: true },
          },
        })
      );

      render(<ChangeManagement appConfig={appConfig} />);

      await waitFor(() => {
        expect(
          screen.getByRole("checkbox", { name: "exceptLabels" })
        ).toHaveAttribute("aria-checked", "true");
        expect(
          screen.getByRole("checkbox", { name: "exceptSoftware" })
        ).not.toHaveAttribute("aria-checked", "true");
        expect(
          screen.getByRole("checkbox", { name: "exceptSecrets" })
        ).toHaveAttribute("aria-checked", "true");
      });
    });

    it("reflects all false when API returns all false", async () => {
      mockServer.use(
        createGetConfigHandler({
          gitops: {
            gitops_mode_enabled: false,
            repository_url: "",
            exceptions: { labels: false, software: false, secrets: false },
          },
        })
      );

      render(<ChangeManagement appConfig={appConfig} />);

      await waitFor(() => {
        expect(
          screen.getByRole("checkbox", { name: "exceptLabels" })
        ).not.toHaveAttribute("aria-checked", "true");
        expect(
          screen.getByRole("checkbox", { name: "exceptSoftware" })
        ).not.toHaveAttribute("aria-checked", "true");
        expect(
          screen.getByRole("checkbox", { name: "exceptSecrets" })
        ).not.toHaveAttribute("aria-checked", "true");
      });
    });
  });

  describe("Form submission", () => {
    it("sends correct data to API on save", async () => {
      const patchSpy = jest.fn();
      mockServer.use(
        createGetConfigHandler({
          gitops: {
            gitops_mode_enabled: false,
            repository_url: "",
            exceptions: { labels: false, software: false, secrets: true },
          },
        }),
        createPatchConfigHandler(patchSpy)
      );

      const { user } = render(<ChangeManagement appConfig={appConfig} />);

      // Wait for form to load with API data
      await screen.findByRole("checkbox", { name: "exceptLabels" });

      // Toggle the labels exception on
      const labelsCheckbox = screen.getByRole("checkbox", {
        name: "exceptLabels",
      });
      await user.click(labelsCheckbox);

      const saveButton = screen.getByRole("button", { name: /save/i });
      await user.click(saveButton);

      await waitFor(() => {
        expect(patchSpy).toHaveBeenCalledWith({
          gitops: {
            gitops_mode_enabled: false,
            repository_url: "",
            exceptions: {
              labels: true,
              software: false,
              secrets: true,
            },
          },
        });
      });
    });

    it("sends updated URL to API on save", async () => {
      const patchSpy = jest.fn();
      mockServer.use(
        createGetConfigHandler({
          gitops: {
            gitops_mode_enabled: true,
            repository_url: "https://github.com/org/repo",
            exceptions: { labels: false, software: false, secrets: true },
          },
        }),
        createPatchConfigHandler(patchSpy)
      );

      const { user } = render(<ChangeManagement appConfig={appConfig} />);

      const urlInput = await screen.findByDisplayValue(
        "https://github.com/org/repo"
      );
      await user.clear(urlInput);
      await user.type(urlInput, "https://github.com/org/new-repo");

      const saveButton = screen.getByRole("button", { name: /save/i });
      await user.click(saveButton);

      await waitFor(() => {
        expect(patchSpy).toHaveBeenCalledWith({
          gitops: {
            gitops_mode_enabled: true,
            repository_url: "https://github.com/org/new-repo",
            exceptions: {
              labels: false,
              software: false,
              secrets: true,
            },
          },
        });
      });
    });
  });
});
