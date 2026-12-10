import { screen, waitFor } from "@testing-library/react";
import type { Location as HistoryLocation } from "history";
import { http, HttpResponse } from "msw";
import React from "react";

import { IMDMSSOParams } from "services/entities/mdm";
import mockServer from "test/mock-server";
import {
  baseUrl,
  createCustomRenderer,
  createMockRouter,
} from "test/test-utils";

import { getSignInScreenStart, rememberSignInScreenStart } from "./helpers";
import DEPSSOLoginPage from "./MDMAppleSSOPage";

const mdmSSOUrl = baseUrl("/mdm/sso");

const render = createCustomRenderer({ withBackendMock: true });

describe("MDMAppleSSOPage", () => {
  beforeEach(() => sessionStorage.clear());

  const createMockLocation = (
    overrides?: Partial<HistoryLocation<IMDMSSOParams>>
  ): HistoryLocation<IMDMSSOParams> => {
    return {
      action: "PUSH",
      hash: "",
      key: "test-key",
      pathname: "/mdm/sso",
      search: "",
      state: null,
      query: { initiator: "", deviceinfo: "" },
      ...overrides,
    };
  };

  it("calls the SSO API with initiator from the query string when auto-triggered", async () => {
    // An earlier Windows sign-in screen in this tab.
    rememberSignInScreenStart(
      "https://fleet.example.com/mdm/sso?sign_in_token=old"
    );
    let requestBody: Record<string, unknown> = {};

    mockServer.use(
      http.post(mdmSSOUrl, async ({ request }) => {
        requestBody = (await request.json()) as Record<string, unknown>;
        return HttpResponse.json({ url: "https://sso.example.com/login" });
      })
    );

    render(
      <DEPSSOLoginPage
        location={createMockLocation({
          pathname: "/mdm/sso",
          query: { initiator: "mdm_sso", deviceinfo: "testdeviceinfo" },
        })}
        params={{}}
        router={createMockRouter()}
        routes={[]}
      />
    );

    await waitFor(() => {
      expect(requestBody.initiator).toBe("mdm_sso");
    });
    expect(requestBody.deviceinfo).toBe("testdeviceinfo");
    expect(getSignInScreenStart()).toBeNull();
  });

  it("does not call the SSO API automatically for the setup_experience initiator", async () => {
    const postSpy = jest.fn();

    mockServer.use(
      http.post(mdmSSOUrl, () => {
        postSpy();
        return HttpResponse.json({ url: "https://sso.example.com/login" });
      })
    );

    render(
      <DEPSSOLoginPage
        location={createMockLocation({
          pathname: "/mdm/sso",
          query: {
            initiator: "setup_experience",
            deviceinfo: "testdeviceinfo",
          },
        })}
        params={{}}
        router={createMockRouter()}
        routes={[]}
      />
    );

    // The setup_experience flow shows a sign-in button instead of auto-redirecting
    await waitFor(() => {
      expect(screen.getByText("Sign in")).toBeInTheDocument();
    });

    expect(postSpy).not.toHaveBeenCalled();
    expect(getSignInScreenStart()).toBeNull();
  });

  it("remembers the start page when the Windows sign-in screen opens it", async () => {
    render(
      <DEPSSOLoginPage
        location={createMockLocation({
          pathname: "/mdm/sso",
          query: {
            initiator: "setup_experience",
            deviceinfo: "",
            sign_in_token: "the-token",
          },
        })}
        params={{}}
        router={createMockRouter()}
        routes={[]}
      />
    );

    expect(await screen.findByText("Sign in")).toBeInTheDocument();
    expect(getSignInScreenStart()).toBe(window.location.href);
  });

  it("fallbacks to mdm_sso initiator when no initiator is provided", async () => {
    let requestBody: Record<string, unknown> = {};

    mockServer.use(
      http.post(mdmSSOUrl, async ({ request }) => {
        requestBody = (await request.json()) as Record<string, unknown>;
        return HttpResponse.json({ url: "https://sso.example.com/login" });
      })
    );

    render(
      <DEPSSOLoginPage
        location={createMockLocation({
          pathname: "/mdm/sso",
          query: { deviceinfo: "testdeviceinfo" },
        })}
        params={{}}
        router={createMockRouter()}
        routes={[]}
      />
    );

    await waitFor(() => {
      expect(requestBody.initiator).toBe("mdm_sso");
    });
    expect(requestBody.deviceinfo).toBe("testdeviceinfo");
  });

  it("uses account_driven_enroll initiator when on the account driven enroll route", async () => {
    let requestBody: Record<string, unknown> = {};

    mockServer.use(
      http.post(mdmSSOUrl, async ({ request }) => {
        requestBody = (await request.json()) as Record<string, unknown>;
        return HttpResponse.json({ url: "https://sso.example.com/login" });
      })
    );

    render(
      <DEPSSOLoginPage
        location={createMockLocation({
          pathname: "/mdm/apple/account_driven_enroll/sso",
          query: { deviceinfo: "testdeviceinfo" },
        })}
        params={{}}
        router={createMockRouter()}
        routes={[]}
      />
    );

    await waitFor(() => {
      expect(requestBody.initiator).toBe("account_driven_enroll");
    });
  });
  it("uses account_driven_enroll initiator with token when on the account driven enroll route with token", async () => {
    let requestBody: Record<string, unknown> = {};

    mockServer.use(
      http.post(mdmSSOUrl, async ({ request }) => {
        requestBody = (await request.json()) as Record<string, unknown>;
        return HttpResponse.json({ url: "https://sso.example.com/login" });
      })
    );

    render(
      <DEPSSOLoginPage
        location={createMockLocation({
          pathname: "/mdm/apple/account_driven_enroll/sso",
          query: { deviceinfo: "testdeviceinfo" },
        })}
        params={{ token: "testtoken" }}
        router={createMockRouter()}
        routes={[]}
      />
    );

    await waitFor(() => {
      expect(requestBody.initiator).toBe("account_driven_enroll:testtoken");
    });
  });
});
