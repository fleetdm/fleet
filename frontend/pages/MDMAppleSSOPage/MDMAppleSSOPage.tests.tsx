import { screen, waitFor } from "@testing-library/react";
import type { Location as HistoryLocation } from "history";
import { http, HttpResponse } from "msw";
import React from "react";

import mockServer from "test/mock-server";
import {
  baseUrl,
  createCustomRenderer,
  createMockRouter,
} from "test/test-utils";

import { getSignInStart, rememberSignInStart } from "./helpers";
import DEPSSOLoginPage, { IMDMSSOPageQuery } from "./MDMAppleSSOPage";

const mdmSSOUrl = baseUrl("/mdm/sso");

const render = createCustomRenderer({ withBackendMock: true });

describe("MDMAppleSSOPage", () => {
  beforeEach(() => sessionStorage.clear());

  const createMockLocation = (
    overrides?: Partial<HistoryLocation<IMDMSSOPageQuery>>
  ): HistoryLocation<IMDMSSOPageQuery> => {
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
    rememberSignInStart("https://fleet.example.com/mdm/sso?sign_in_token=old");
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
    expect(getSignInStart()).toBeNull();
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
    // The callback page offers to start over from here.
    expect(getSignInStart()).toBe(window.location.href);
    expect(
      screen.getByRole("link", { name: /Why am I seeing this\?/ })
    ).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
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
    expect(getSignInStart()).toBe(window.location.href);
    // Links can't open from the sign-in screen's view.
    expect(
      screen.queryByRole("link", { name: /Why am I seeing this\?/ })
    ).not.toBeInTheDocument();
  });

  const signInScreenQuery = {
    initiator: "setup_experience",
    deviceinfo: "",
    host_uuid: "the-host",
    sign_in_token: "the-token",
  };

  const NOT_CONFIGURED_MESSAGE =
    "Your IT team needs to connect an identity provider (IdP) in Fleet before you can sign in. Once they do, select Sign in again.";
  const UNAVAILABLE_MESSAGE =
    "There's an issue with your organization's IdP setup. Please contact your IT admin.";
  const DEFAULT_MESSAGE =
    "Couldn't start signing in. Try again. If this keeps happening, contact your IT team.";

  it.each([
    ["idp_not_configured", NOT_CONFIGURED_MESSAGE],
    ["idp_unavailable", UNAVAILABLE_MESSAGE],
    ["something_new", DEFAULT_MESSAGE],
    ["constructor", DEFAULT_MESSAGE],
  ])(
    "shows the %s error from the link before the end user tries",
    async (reason, message) => {
      render(
        <DEPSSOLoginPage
          location={createMockLocation({
            query: { ...signInScreenQuery, sign_in_error: reason },
          })}
          params={{}}
          router={createMockRouter()}
          routes={[]}
        />
      );

      expect(await screen.findByRole("alert")).toHaveTextContent(message);
    }
  );

  it.each([
    [409, { sign_in_error: "idp_not_configured" }, NOT_CONFIGURED_MESSAGE],
    [400, { sign_in_error: "idp_unavailable" }, UNAVAILABLE_MESSAGE],
    [500, {}, DEFAULT_MESSAGE],
  ])("shows why a %i sign-in start failed", async (status, reason, message) => {
    mockServer.use(
      http.post(mdmSSOUrl, () =>
        HttpResponse.json(
          { message: "failed", errors: [], ...reason },
          { status }
        )
      )
    );
    const { user } = render(
      <DEPSSOLoginPage
        location={createMockLocation({ query: signInScreenQuery })}
        params={{}}
        router={createMockRouter()}
        routes={[]}
      />
    );

    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Sign in" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(message);
  });

  it("lets the setup_experience sign-in be tried again after it fails", async () => {
    const requestBodies: Record<string, unknown>[] = [];
    mockServer.use(
      http.post(mdmSSOUrl, async ({ request }) => {
        requestBodies.push((await request.json()) as Record<string, unknown>);
        return HttpResponse.json(
          { message: "failed", errors: [], sign_in_error: "idp_unavailable" },
          { status: 400 }
        );
      })
    );
    const { user } = render(
      <DEPSSOLoginPage
        location={createMockLocation({
          query: { ...signInScreenQuery, sign_in_error: "idp_not_configured" },
        })}
        params={{}}
        router={createMockRouter()}
        routes={[]}
      />
    );

    const signIn = screen.getByRole("button", { name: "Sign in" });
    await user.click(signIn);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      UNAVAILABLE_MESSAGE
    );
    await user.click(signIn);

    await waitFor(() => expect(requestBodies).toHaveLength(2));
    // The link's error is for the page, not the server.
    expect(requestBodies[1]).toEqual({
      ...signInScreenQuery,
      initiator: "setup_experience",
    });
  });

  it("ignores clicks while the sign-in is starting", async () => {
    let requests = 0;
    let respond: () => void = () => undefined;
    mockServer.use(
      http.post(mdmSSOUrl, async () => {
        requests += 1;
        await new Promise<void>((resolve) => {
          respond = resolve;
        });
        return HttpResponse.json(
          { message: "failed", errors: [], sign_in_error: "idp_unavailable" },
          { status: 400 }
        );
      })
    );
    const { user } = render(
      <DEPSSOLoginPage
        location={createMockLocation({
          query: { ...signInScreenQuery, sign_in_error: "idp_not_configured" },
        })}
        params={{}}
        router={createMockRouter()}
        routes={[]}
      />
    );

    expect(screen.getByRole("alert")).toHaveTextContent(NOT_CONFIGURED_MESSAGE);
    const signIn = screen.getByRole("button", { name: "Sign in" });
    await user.click(signIn);
    await waitFor(() => expect(signIn).toBeDisabled());
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    await user.click(signIn);
    respond();

    expect(await screen.findByRole("alert")).toHaveTextContent(
      UNAVAILABLE_MESSAGE
    );
    expect(signIn).toBeEnabled();
    expect(requests).toBe(1);
  });

  it("shows a request's own error over the link's", async () => {
    mockServer.use(
      http.post(mdmSSOUrl, () =>
        HttpResponse.json({ message: "failed", errors: [] }, { status: 500 })
      )
    );
    const { user } = render(
      <DEPSSOLoginPage
        location={createMockLocation({
          query: { ...signInScreenQuery, sign_in_error: "idp_not_configured" },
        })}
        params={{}}
        router={createMockRouter()}
        routes={[]}
      />
    );

    expect(screen.getByRole("alert")).toHaveTextContent(NOT_CONFIGURED_MESSAGE);
    await user.click(screen.getByRole("button", { name: "Sign in" }));

    await waitFor(() =>
      expect(screen.getByRole("alert")).toHaveTextContent(DEFAULT_MESSAGE)
    );
  });

  it.each([
    ["/mdm/sso", "mdm_sso"],
    ["/mdm/apple/account_driven_enroll/sso", "account_driven_enroll"],
  ])(
    "keeps the error page on %s and doesn't send the link's error",
    async (pathname, initiator) => {
      let requestBody: Record<string, unknown> = {};
      mockServer.use(
        http.post(mdmSSOUrl, async ({ request }) => {
          requestBody = (await request.json()) as Record<string, unknown>;
          return HttpResponse.json(
            { message: "failed", errors: [], sign_in_error: "idp_unavailable" },
            { status: 400 }
          );
        })
      );
      render(
        <DEPSSOLoginPage
          location={createMockLocation({
            pathname,
            query: {
              deviceinfo: "testdeviceinfo",
              sign_in_error: "idp_unavailable",
            },
          })}
          params={{}}
          router={createMockRouter()}
          routes={[]}
        />
      );

      await waitFor(() => expect(requestBody.initiator).toBe(initiator));
      expect(requestBody).not.toHaveProperty("sign_in_error");
      expect(
        await screen.findByText(
          /If this keeps happening, please contact IT support/
        )
      ).toBeInTheDocument();
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
      expect(
        screen.queryByRole("button", { name: "Sign in" })
      ).not.toBeInTheDocument();
    }
  );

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
