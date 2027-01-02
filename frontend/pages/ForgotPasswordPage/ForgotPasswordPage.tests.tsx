import { screen, waitFor } from "@testing-library/react";
import React from "react";

import { notify } from "components/ToastNotification";
import usersAPI from "services/entities/users";
import { createMockRouter, renderWithSetup } from "test/test-utils";

import ForgotPasswordPage from "./ForgotPasswordPage";

jest.mock("services/entities/users");

const submitEmail = async (email: string) => {
  const { user } = renderWithSetup(
    <ForgotPasswordPage router={createMockRouter()} />
  );
  await user.type(screen.getByPlaceholderText("Email"), email);
  await user.click(screen.getByRole("button", { name: "Get instructions" }));
};

describe("ForgotPasswordPage", () => {
  afterEach(() => {
    jest.restoreAllMocks();
  });

  it("doesn't claim that an email was sent", async () => {
    (usersAPI.forgotPassword as jest.Mock).mockResolvedValue({});

    await submitEmail("user@example.com");

    const email = await screen.findByText("user@example.com");
    expect(email.parentElement).toHaveTextContent(
      "If user@example.com has a Fleet account with a password, you'll get an email with a link to reset it. If it doesn't arrive, try again or contact your Fleet administrator."
    );
    expect(screen.queryByText(/email was sent/i)).not.toBeInTheDocument();
    expect(usersAPI.forgotPassword).toHaveBeenCalledWith({
      email: "user@example.com",
    });
  });

  it("shows the server's error and keeps the form", async () => {
    const reason =
      "Cannot send password reset. Requires that SMTP or SES (email) is configured.";
    (usersAPI.forgotPassword as jest.Mock).mockRejectedValue({
      status: 500,
      data: { errors: [{ name: "base", reason }] },
    });
    const notifyError = jest.spyOn(notify, "error").mockImplementation();

    await submitEmail("user@example.com");

    await waitFor(() =>
      expect(notifyError).toHaveBeenCalledWith(reason, expect.anything())
    );
    expect(
      screen.getByRole("button", { name: "Get instructions" })
    ).toBeInTheDocument();
    expect(screen.queryByText(/has a Fleet account/)).not.toBeInTheDocument();
  });
});
