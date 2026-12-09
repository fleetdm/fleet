import { waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import React from "react";

import createMockUser from "__mocks__/userMock";
import { notify } from "components/ToastNotification";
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

const renderWithConfirmResponse = (response: HttpResponse) => {
  mockServer.use(http.get(baseUrl(`/email/change/${TOKEN}`), () => response));
  const router = createMockRouter();
  const render = createCustomRenderer({
    context: { app: { currentUser: createMockUser() } },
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
