import { render as renderPlain, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import React, { useState } from "react";

import createMockUser from "__mocks__/userMock";
import { notify } from "components/ToastNotification";
import { AppContext, initialState } from "context/app";
import { IUser } from "interfaces/user";
import paths from "router/paths";
import mockServer from "test/mock-server";
import {
  baseUrl,
  createCustomRenderer,
  createMockRouter,
} from "test/test-utils";

import EmailTokenRedirect from "./EmailTokenRedirect";

jest.mock("components/ToastNotification", () => ({
  notify: {
    success: jest.fn(),
    error: jest.fn(),
  },
}));

const TOKEN = "email-change-token";

const renderWithConfirmResponse = (
  response: HttpResponse,
  setCurrentUser = jest.fn()
) => {
  mockServer.use(http.get(baseUrl(`/email/change/${TOKEN}`), () => response));
  const router = createMockRouter();
  const render = createCustomRenderer({
    context: { app: { currentUser: createMockUser(), setCurrentUser } },
  });
  render(<EmailTokenRedirect router={router} params={{ token: TOKEN }} />);
  return router;
};

describe("EmailTokenRedirect", () => {
  afterEach(() => {
    jest.clearAllMocks();
  });

  it("confirms the change and goes to the account page", async () => {
    const router = renderWithConfirmResponse(
      HttpResponse.json({ new_email: "new@example.com" })
    );

    await waitFor(() => {
      expect(router.push).toHaveBeenCalledWith(paths.ACCOUNT);
    });
    expect(notify.success).toHaveBeenCalledWith("Email updated successfully.");
    expect(notify.error).not.toHaveBeenCalled();
  });

  it("shows the new email on the account page without a reload", async () => {
    const setCurrentUser = jest.fn();
    const router = renderWithConfirmResponse(
      HttpResponse.json({ new_email: "new@example.com" }),
      setCurrentUser
    );

    await waitFor(() => {
      expect(router.push).toHaveBeenCalledWith(paths.ACCOUNT);
    });
    expect(setCurrentUser).toHaveBeenCalledTimes(1);
    expect(setCurrentUser).toHaveBeenCalledWith(
      expect.objectContaining({ email: "new@example.com" })
    );
  });

  it("confirms the change only once when the current user updates", async () => {
    let requests = 0;
    mockServer.use(
      http.get(baseUrl(`/email/change/${TOKEN}`), () => {
        requests += 1;
        return requests === 1
          ? HttpResponse.json({ new_email: "new@example.com" })
          : HttpResponse.json({ message: "Not Found" }, { status: 404 });
      })
    );
    const router = createMockRouter();
    let shownEmail = "";
    const Wrapper = () => {
      const [currentUser, setCurrentUser] = useState<IUser>(createMockUser());
      shownEmail = currentUser.email;
      return (
        <AppContext.Provider
          value={{ ...initialState, currentUser, setCurrentUser }}
        >
          <EmailTokenRedirect router={router} params={{ token: TOKEN }} />
        </AppContext.Provider>
      );
    };
    renderPlain(<Wrapper />);

    await waitFor(() => {
      expect(shownEmail).toBe("new@example.com");
    });
    await waitFor(() => {
      expect(router.push).toHaveBeenCalledWith(paths.ACCOUNT);
    });
    expect(requests).toBe(1);
    expect(notify.error).not.toHaveBeenCalled();
  });

  it("explains an expired or replaced link on the account page", async () => {
    const router = renderWithConfirmResponse(
      HttpResponse.json(
        {
          message: "Resource Not Found",
          errors: [
            { name: "base", reason: "email change with token was not found" },
          ],
        },
        { status: 404 }
      )
    );

    await waitFor(() => {
      expect(router.push).toHaveBeenCalledWith(paths.ACCOUNT);
    });
    expect(notify.error).toHaveBeenCalledWith(
      "Couldn't update email. This link expired or is no longer valid. Request a new email change."
    );
    expect(router.push).not.toHaveBeenCalledWith(paths.LOGIN);
  });

  it("shows a generic error on the account page for other failures", async () => {
    const router = renderWithConfirmResponse(
      HttpResponse.json(
        { message: "Internal Server Error", errors: [] },
        { status: 500 }
      )
    );

    await waitFor(() => {
      expect(router.push).toHaveBeenCalledWith(paths.ACCOUNT);
    });
    expect(notify.error).toHaveBeenCalledWith(
      "Couldn't update email. Please try again.",
      expect.objectContaining({ response: expect.anything() })
    );
  });
});
