import { screen, waitFor } from "@testing-library/react";
import React from "react";

import { createMockCertificateAuthorityPartial } from "__mocks__/certificatesMock";
import createMockUser from "__mocks__/userMock";
import { IUser } from "interfaces/user";
import configAPI from "services/entities/config";
import { createCustomRenderer, createMockRouter } from "test/test-utils";
import * as permissions from "utilities/permissions/permissions";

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
