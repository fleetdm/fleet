import { screen } from "@testing-library/react";
import type { Location as HistoryLocation } from "history";
import React from "react";

import { rememberSignInScreenStart } from "pages/MDMAppleSSOPage/helpers";
import { createCustomRenderer, createMockRouter } from "test/test-utils";

import MDMAppleSSOCallbackPage from "./MDMAppleSSOCallbackPage";

const render = createCustomRenderer();

interface ICallbackQuery {
  eula_token?: string;
  profile_token?: string;
  initiator?: string;
  error?: boolean;
  reason?: string;
}

describe("MDMAppleSSOCallbackPage", () => {
  beforeEach(() => sessionStorage.clear());

  const createMockLocation = (
    query: ICallbackQuery
  ): HistoryLocation<ICallbackQuery> => ({
    action: "PUSH",
    hash: "",
    key: "test-key",
    pathname: "/mdm/sso/callback",
    search: "",
    state: null,
    query,
  });

  const renderWithQuery = (query: ICallbackQuery) =>
    render(
      <MDMAppleSSOCallbackPage
        location={createMockLocation(query)}
        params={{}}
        router={createMockRouter()}
        routes={[]}
      />
    );

  it("explains the timeout when the SSO session expired", () => {
    renderWithQuery({ error: true, reason: "session_expired" });

    expect(
      screen.getByText(/Your session may have timed out/)
    ).toBeInTheDocument();
  });

  it("keeps the generic message for other failures", () => {
    renderWithQuery({ error: true });

    expect(screen.getByText(/If this keeps happening/)).toBeInTheDocument();
    expect(screen.queryByText(/timed out/)).not.toBeInTheDocument();
  });

  it("still confirms a successful setup experience sign-in", () => {
    renderWithQuery({ initiator: "setup_experience" });

    expect(screen.getByText(/You.{0,3}re done/)).toBeInTheDocument();
  });

  describe("from the Windows sign-in screen", () => {
    const start = "https://fleet.example.com/mdm/sso?sign_in_token=t";
    beforeEach(() => rememberSignInScreenStart(start));

    it.each([
      [{ error: true, reason: "session_expired" }, "Authentication timed out"],
      [{ error: true }, "Authentication failed"],
    ])("offers to sign in again after %j", (query, header) => {
      renderWithQuery(query);

      expect(screen.getByText(header)).toBeInTheDocument();
      expect(
        screen.getByRole("button", { name: "Sign in again" })
      ).toBeInTheDocument();
      expect(screen.queryByText(/exit and try again/)).not.toBeInTheDocument();
    });

    it("goes straight to the setup screen instead of asking to close the window", () => {
      renderWithQuery({ initiator: "setup_experience" });

      expect(screen.getByText("Setting up your device...")).toBeInTheDocument();
      expect(
        screen.queryByText("Authentication complete")
      ).not.toBeInTheDocument();
      expect(screen.queryByText(/close this window/)).not.toBeInTheDocument();
    });
  });
});
