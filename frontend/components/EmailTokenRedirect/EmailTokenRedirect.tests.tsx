import { act, render as renderPlain, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import React, { useState } from "react";
import { InjectedRouter } from "react-router";

import createMockUser from "__mocks__/userMock";
import { notify } from "components/ToastNotification";
import { AppContext, initialState } from "context/app";
import { IUser } from "interfaces/user";
import paths from "router/paths";
import usersAPI from "services/entities/users";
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

  describe("with a stateful current user", () => {
    let currentUserState: IUser;
    let updateUser: (user: IUser) => void;
    const Wrapper = ({ router }: { router: InjectedRouter }) => {
      const [currentUser, setCurrentUser] = useState<IUser>(createMockUser());
      currentUserState = currentUser;
      updateUser = setCurrentUser;
      return (
        <AppContext.Provider
          value={{ ...initialState, currentUser, setCurrentUser }}
        >
          <EmailTokenRedirect router={router} params={{ token: TOKEN }} />
        </AppContext.Provider>
      );
    };

    afterEach(() => {
      jest.restoreAllMocks();
    });

    it("confirms the change only once when the current user updates", async () => {
      const confirm = jest
        .spyOn(usersAPI, "confirmEmailChange")
        .mockImplementation(async (user) => ({
          ...user,
          email: "new@example.com",
        }));
      const router = createMockRouter();
      renderPlain(<Wrapper router={router} />);

      // The effect calls confirmEmailChange synchronously, so once the
      // re-render with the new email has committed, a second call would
      // already have been made.
      await waitFor(() => {
        expect(currentUserState.email).toBe("new@example.com");
      });
      await waitFor(() => {
        expect(router.push).toHaveBeenCalledWith(paths.ACCOUNT);
      });
      expect(confirm).toHaveBeenCalledTimes(1);
      expect(notify.error).not.toHaveBeenCalled();
    });

    it("keeps user changes made while the confirmation is pending", async () => {
      let finish: (user: IUser) => void = () => undefined;
      jest.spyOn(usersAPI, "confirmEmailChange").mockImplementation(
        (user) =>
          new Promise<IUser>((resolve) => {
            finish = () => resolve({ ...user, email: "new@example.com" });
          })
      );
      const router = createMockRouter();
      renderPlain(<Wrapper router={router} />);

      act(() => {
        updateUser({ ...currentUserState, name: "Renamed" });
      });
      await act(async () => {
        finish(currentUserState);
      });

      await waitFor(() => {
        expect(currentUserState.email).toBe("new@example.com");
      });
      expect(currentUserState.name).toBe("Renamed");
    });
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
