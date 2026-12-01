import { screen, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import React from "react";

import { createMockCertificateAuthorityPartial } from "__mocks__/certificatesMock";
import createMockUser from "__mocks__/userMock";
import AppProvider from "context/app";
import { createGetConfigHandler } from "test/handlers/config-handlers";
import mockServer from "test/mock-server";
import {
  baseUrl,
  createCustomRenderer,
  createMockRouter,
} from "test/test-utils";
import authToken from "utilities/auth_token";

import App, { getEarliestEJBCACertExpiry } from "./App";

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

  it("forgets the session when it has expired", async () => {
    mockServer.use(meHandler(401));

    renderApp();

    await waitFor(() => expect(authToken.get()).toBeNull());
  });
});
