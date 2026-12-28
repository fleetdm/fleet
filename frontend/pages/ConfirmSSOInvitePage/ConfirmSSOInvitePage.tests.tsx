import { screen, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import React from "react";
import { QueryClient, QueryClientProvider } from "react-query";

import { IUser } from "interfaces/user";
import paths from "router/paths";
import sessionsAPI from "services/entities/sessions";
import usersAPI from "services/entities/users";
import mockServer from "test/mock-server";
import { baseUrl, createMockRouter, renderWithSetup } from "test/test-utils";

import ConfirmSSOInvitePage from "./ConfirmSSOInvitePage";

jest.mock("services/entities/users");
jest.mock("services/entities/sessions");

const mockUsersAPI = usersAPI as jest.Mocked<typeof usersAPI>;
const mockSessionsAPI = sessionsAPI as jest.Mocked<typeof sessionsAPI>;

const renderPage = (token = "abc", router = createMockRouter()) => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, cacheTime: 0 } },
  });
  return renderWithSetup(
    <QueryClientProvider client={client}>
      <ConfirmSSOInvitePage params={{ invite_token: token }} router={router} />
    </QueryClientProvider>
  );
};

describe("ConfirmSSOInvitePage", () => {
  beforeEach(() => {
    jest.clearAllMocks();
  });

  it("calls usersAPI.create with the email resolved from the verified invite, then triggers SSO initialization", async () => {
    // The page eventually does `window.location.href = url` after
    // initializeSSO resolves, but JSDOM does not implement navigation.
    // Resolve usersAPI.create successfully (its payload is what we assert
    // on) and reject initializeSSO so the post-create code path
    // short-circuits before touching window.location. We still assert that
    // initializeSSO was called.
    mockServer.use(
      http.get(baseUrl("/invites/token-xyz"), () =>
        HttpResponse.json({
          invite: {
            created_at: "2026-05-07T00:00:00Z",
            updated_at: "2026-05-07T00:00:00Z",
            id: 1,
            invited_by: 1,
            email: "invitee@example.com",
            name: "Invitee Name",
            sso_enabled: true,
            global_role: "observer",
            fleets: [],
          },
        })
      )
    );
    mockUsersAPI.create.mockResolvedValue({} as IUser);
    mockSessionsAPI.initializeSSO.mockRejectedValue(
      new Error("redirect skipped")
    );

    const { user } = renderPage("token-xyz");

    expect(
      await screen.findByRole("textbox", { name: "Full name" })
    ).toBeInTheDocument();

    const emailInput = screen.getByLabelText("Email") as HTMLInputElement;
    expect(emailInput).toBeDisabled();
    expect(emailInput.value).toBe("invitee@example.com");

    await user.click(screen.getByRole("button", { name: "Submit" }));

    await waitFor(() => {
      expect(mockUsersAPI.create).toHaveBeenCalledWith({
        email: "invitee@example.com",
        invite_token: "token-xyz",
        name: "Invitee Name",
        sso_invite: true,
      });
    });

    await waitFor(() => {
      expect(mockSessionsAPI.initializeSSO).toHaveBeenCalled();
    });
  });

  it("opens password registration from the original SSO invitation link after conversion", async () => {
    mockServer.use(
      http.get(baseUrl("/invites/original-token"), () =>
        HttpResponse.json({
          invite: {
            created_at: "2026-05-07T00:00:00Z",
            updated_at: "2026-05-08T00:00:00Z",
            id: 1,
            invited_by: 1,
            email: "invitee@example.test",
            name: "Invitee Name",
            sso_enabled: false,
            global_role: "observer",
            fleets: [],
          },
        })
      )
    );
    const router = createMockRouter({ replace: jest.fn() });
    renderPage("original-token", router);

    await waitFor(() => {
      expect(router.replace).toHaveBeenCalledWith(
        `${paths.LOGIN}/invites/original-token`
      );
    });
    expect(screen.queryByRole("button", { name: "Submit" })).toBeNull();
  });

  it("asks the invitee to contact an administrator when Fleet has switched to OIDC", async () => {
    mockServer.use(
      http.get(baseUrl("/invites/pending-sso-token"), () =>
        HttpResponse.json(
          {
            errors: [
              {
                name: "sso_enabled",
                reason:
                  "OpenID Connect requires an existing Fleet user with a subject mapping. Use a password invitation or create the user directly.",
              },
            ],
          },
          { status: 422 }
        )
      )
    );
    const router = createMockRouter({ replace: jest.fn() });
    renderPage("pending-sso-token", router);

    expect(
      await screen.findByText(/contact your fleet administrator/i)
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Submit" })).toBeNull();
    expect(router.replace).not.toHaveBeenCalled();
  });

  it("renders the invalid invite token message when verification fails", async () => {
    // Reject with a 4xx-shaped error so DEFAULT_USE_QUERY_OPTIONS does not
    // trigger retries.
    mockServer.use(
      http.get(baseUrl("/invites/bad-token"), () =>
        HttpResponse.json({ message: "invalid" }, { status: 404 })
      )
    );

    renderPage("bad-token");

    expect(
      await screen.findByText(/this invite token is invalid/i)
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("textbox", { name: "Full name" })
    ).not.toBeInTheDocument();
  });
});
