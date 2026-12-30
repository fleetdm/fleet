import { act, screen, waitFor } from "@testing-library/react";
import { delay, http, HttpResponse } from "msw";
import React from "react";

import { createMockCertificateAuthorityPartial } from "__mocks__/certificatesMock";
import { createMockVppToken } from "__mocks__/mdmMock";
import createMockUser from "__mocks__/userMock";
import AppProvider from "context/app";
import { IUser } from "interfaces/user";
import configAPI from "services/entities/config";
import { createGetConfigHandler } from "test/handlers/config-handlers";
import mockServer from "test/mock-server";
import {
  baseUrl,
  createCustomRenderer,
  createMockRouter,
} from "test/test-utils";
import authToken from "utilities/auth_token";
import * as permissions from "utilities/permissions/permissions";

import App, {
  getEarliestEJBCACertExpiry,
  getExpiredVppTokenOrgUnits,
} from "./App";

describe("getEarliestEJBCACertExpiry", () => {
  const ejbca = (mtls_cert_expires_at: string) =>
    createMockCertificateAuthorityPartial({
      type: "ejbca",
      mtls_cert_expires_at,
    });

  it("is the earliest client certificate expiry of the EJBCA certificate authorities, in any order", () => {
    const early = ejbca("2028-02-01T00:00:00Z");
    const late = ejbca("2030-05-01T00:00:00Z");
    // Other types and EJBCA CAs without an expiry don't count.
    const ignored = [
      createMockCertificateAuthorityPartial({
        type: "digicert",
        mtls_cert_expires_at: "2020-01-01T00:00:00Z",
      }),
      createMockCertificateAuthorityPartial({ type: "ejbca" }),
    ];
    expect(getEarliestEJBCACertExpiry([late, early, ...ignored])).toBe(
      "2028-02-01T00:00:00.000Z"
    );
    expect(getEarliestEJBCACertExpiry([early, late, ...ignored])).toBe(
      "2028-02-01T00:00:00.000Z"
    );
  });

  it("is empty when there is no EJBCA certificate authority with an expiry", () => {
    expect(
      getEarliestEJBCACertExpiry([
        createMockCertificateAuthorityPartial({ type: "digicert" }),
      ])
    ).toBe("");
  });
});

describe("getExpiredVppTokenOrgUnits", () => {
  it("names expired tokens by organization unit, which tells apart tokens from the same organization", () => {
    const tokens = [
      createMockVppToken({
        org_name: "Acme Inc.",
        location: "Engineering",
        renew_date: "2020-01-01T00:00:00Z",
      }),
      createMockVppToken({
        org_name: "Acme Inc.",
        location: "Sales",
        renew_date: "2021-01-01T00:00:00Z",
      }),
      createMockVppToken({
        org_name: "Acme Inc.",
        location: "Marketing",
        renew_date: "2099-01-01T00:00:00Z",
      }),
    ];
    expect(getExpiredVppTokenOrgUnits(tokens)).toEqual([
      "Engineering",
      "Sales",
    ]);
  });
});

describe("App fetching the current user", () => {
  const meHandler = (status: number) =>
    http.get(baseUrl("/me"), () =>
      status === 200
        ? HttpResponse.json({
            // An observer, so no admin-only requests follow a successful /me
            user: createMockUser({ global_role: "observer" }),
            available_fleets: [],
            settings: {},
          })
        : HttpResponse.json({ message: "error" }, { status })
    );

  const appAt = (pathname: string) => (
    <AppProvider>
      <App
        router={createMockRouter()}
        location={{ pathname, search: "", query: {} }}
      >
        <div>Page content</div>
      </App>
    </AppProvider>
  );

  const renderApp = () =>
    createCustomRenderer({ withBackendMock: true })(appAt("/dashboard"));

  beforeEach(() => {
    authToken.save("session-token");
    mockServer.use(createGetConfigHandler());
  });

  afterEach(() => {
    authToken.remove();
  });

  it("keeps the session and shows the error page when the server fails", async () => {
    mockServer.use(meHandler(500));

    renderApp();

    expect(
      await screen.findByText("Oh, something went wrong.")
    ).toBeInTheDocument();
    expect(authToken.get()).toBe("session-token");
  });

  it("shows the page again once the server recovers", async () => {
    mockServer.use(meHandler(500));
    const { rerender } = renderApp();
    await screen.findByText("Oh, something went wrong.");

    mockServer.use(meHandler(200));
    rerender(appAt("/hosts/manage"));

    expect(await screen.findByText("Page content")).toBeInTheDocument();
    expect(screen.queryByText("Oh, something went wrong.")).toBeNull();
  });

  it("ignores a server error that arrives after a newer success", async () => {
    let requests = 0;
    mockServer.use(
      http.get(baseUrl("/me"), async () => {
        requests += 1;
        if (requests === 1) {
          await delay(200);
          return HttpResponse.json({ message: "error" }, { status: 500 });
        }
        return HttpResponse.json({
          user: createMockUser({ global_role: "observer" }),
          available_fleets: [],
          settings: {},
        });
      })
    );
    const { rerender } = renderApp();
    rerender(appAt("/hosts/manage"));

    expect(await screen.findByText("Page content")).toBeInTheDocument();
    await act(() => delay(300));
    expect(screen.queryByText("Oh, something went wrong.")).toBeNull();
  });

  it("ignores a server error that arrives after opening the logout page", async () => {
    mockServer.use(
      http.get(baseUrl("/me"), async () => {
        await delay(200);
        return HttpResponse.json({ message: "error" }, { status: 500 });
      })
    );
    const { rerender } = renderApp();
    rerender(appAt("/logout"));

    await act(() => delay(300));
    expect(screen.queryByText("Oh, something went wrong.")).toBeNull();
    expect(screen.getByText("Page content")).toBeInTheDocument();
  });

  it("shows the logout page when signing out from the error page", async () => {
    mockServer.use(meHandler(500));
    const { rerender } = renderApp();
    await screen.findByText("Oh, something went wrong.");

    rerender(appAt("/logout"));

    expect(await screen.findByText("Page content")).toBeInTheDocument();
    expect(screen.queryByText("Oh, something went wrong.")).toBeNull();
  });

  it("drops the error page when the session expires after a server error", async () => {
    mockServer.use(meHandler(500));
    const { rerender } = renderApp();
    await screen.findByText("Oh, something went wrong.");

    mockServer.use(meHandler(401));
    rerender(appAt("/hosts/manage"));

    await waitFor(() => expect(authToken.get()).toBeNull());
    expect(screen.queryByText("Oh, something went wrong.")).toBeNull();
  });

  it("forgets the session when it has expired", async () => {
    mockServer.use(meHandler(401));

    renderApp();

    await waitFor(() => expect(authToken.get()).toBeNull());
  });
});

describe("App global enroll secret", () => {
  const renderAppAs = (global_role: IUser["global_role"]) => {
    const user = createMockUser({ global_role });
    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          currentUser: user,
          isGlobalAdmin: permissions.isGlobalAdmin(user),
          isGlobalMaintainer: permissions.isGlobalMaintainer(user),
          isGlobalObserver: permissions.isGlobalObserver(user),
          isGlobalTechnician: permissions.isGlobalTechnician(user),
          isOnlyObserver: permissions.isOnlyObserver(user),
          isAnyTeamMaintainerOrTeamAdmin: permissions.isAnyTeamMaintainerOrTeamAdmin(
            user
          ),
          setEnrollSecret: jest.fn(),
          setHostCount: jest.fn(),
        },
      },
    });
    render(
      <App
        router={createMockRouter()}
        location={{ pathname: "/dashboard", search: "", query: {} }}
      >
        <div>page content</div>
      </App>
    );
  };

  let loadEnrollSecret: jest.SpyInstance;
  beforeEach(() => {
    loadEnrollSecret = jest
      .spyOn(configAPI, "loadEnrollSecret")
      .mockResolvedValue({ spec: { secrets: [] } });
  });
  afterEach(() => {
    loadEnrollSecret.mockRestore();
  });

  it("doesn't request the global enroll secret for a global technician", async () => {
    renderAppAs("technician");

    await screen.findByText("page content");
    // let the effects settle
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(loadEnrollSecret).not.toHaveBeenCalled();
  });

  it.each(["admin", "maintainer"] as const)(
    "requests the global enroll secret for a global %s",
    async (role) => {
      renderAppAs(role);

      await waitFor(() => expect(loadEnrollSecret).toHaveBeenCalledTimes(1));
    }
  );
});
