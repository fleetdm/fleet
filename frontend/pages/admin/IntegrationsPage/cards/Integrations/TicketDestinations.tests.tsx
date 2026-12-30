import { screen, waitFor } from "@testing-library/react";
import type { UserEvent } from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import React from "react";

import { notify } from "components/ToastNotification";
import { createGetConfigHandler } from "test/handlers/config-handlers";
import mockServer from "test/mock-server";
import { baseUrl, createCustomRenderer } from "test/test-utils";

import TicketDestinations from "./TicketDestinations";

jest.mock("components/ToastNotification", () => ({
  notify: {
    success: jest.fn(),
    error: jest.fn(),
    batch: jest.fn(),
  },
}));

const BAD_REQUEST_TOAST =
  "Invalid login credentials or URL. Please correct and try again.";

const failedConnectionResponse = () =>
  HttpResponse.json(
    {
      message: "Bad request",
      errors: [
        {
          name: "base",
          reason:
            "Jira integration at index 0: Jira integration request failed: Unauthorized",
        },
      ],
    },
    { status: 400 }
  );

const renderTicketDestinations = () => {
  mockServer.use(createGetConfigHandler());
  const render = createCustomRenderer({ withBackendMock: true });
  return render(<TicketDestinations />);
};

const openAddModal = async (user: UserEvent) => {
  await user.click(
    await screen.findByRole("button", { name: "Add ticket destination" })
  );
};

const submitJiraDestination = async (user: UserEvent) => {
  await user.type(
    screen.getByLabelText("URL"),
    "https://example.atlassian.net"
  );
  await user.type(screen.getByLabelText("Username"), "name@example.com");
  await user.type(screen.getByLabelText("API token"), "token");
  await user.type(screen.getByLabelText("Project key"), "JRAEXAMPLE");
  await user.click(screen.getByRole("button", { name: "Add" }));
};

describe("TicketDestinations", () => {
  afterEach(() => {
    jest.clearAllMocks();
  });

  it("toasts when the connection test fails while the modal is open", async () => {
    mockServer.use(http.patch(baseUrl("/config"), failedConnectionResponse));
    const { user } = renderTicketDestinations();
    await openAddModal(user);

    await submitJiraDestination(user);

    await waitFor(() =>
      expect(notify.error).toHaveBeenCalledWith(
        BAD_REQUEST_TOAST,
        expect.anything()
      )
    );
  });

  it("drops the toast of a connection test that fails after the modal is closed", async () => {
    let release: () => void = () => undefined;
    const gate = new Promise<void>((resolve) => {
      release = resolve;
    });
    let requested = false;
    mockServer.use(
      http.patch(baseUrl("/config"), async () => {
        requested = true;
        await gate;
        return failedConnectionResponse();
      })
    );
    const { user } = renderTicketDestinations();
    await openAddModal(user);

    await submitJiraDestination(user);
    await waitFor(() => expect(requested).toBe(true));
    await user.keyboard("{Escape}");
    await waitFor(() =>
      expect(screen.queryByText("Testing connection")).not.toBeInTheDocument()
    );
    // A reopened modal only shows the form once the late failure was handled.
    await openAddModal(user);
    release();

    expect(await screen.findByLabelText("URL")).toBeInTheDocument();
    expect(notify.error).not.toHaveBeenCalled();

    // The next attempt still reports its own failure.
    await submitJiraDestination(user);
    await waitFor(() => expect(notify.error).toHaveBeenCalledTimes(1));
  });
});
