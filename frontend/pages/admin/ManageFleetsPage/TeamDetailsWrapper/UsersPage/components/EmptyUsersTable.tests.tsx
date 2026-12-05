import { screen } from "@testing-library/react";
import React from "react";

import { createCustomRenderer } from "test/test-utils";

import EmptyUsersTable from "./EmptyUsersTable";

describe("EmptyUsersTable", () => {
  it("keeps Add user enabled when GitOps mode is on", async () => {
    const render = createCustomRenderer({
      context: {
        app: {
          config: {
            gitops: {
              gitops_mode_enabled: true,
              repository_url: "a.b.cc",
            },
          },
        },
      },
    });
    const toggleAddUserModal = jest.fn();

    const { user } = render(
      <EmptyUsersTable
        className="no-users"
        searchString=""
        isGlobalAdmin
        isTeamAdmin={false}
        toggleAddUserModal={toggleAddUserModal}
        toggleCreateMemberModal={jest.fn()}
      />
    );

    const button = screen.getByRole("button", { name: "Add user" });
    expect(button).toBeEnabled();

    await user.click(button);
    expect(toggleAddUserModal).toHaveBeenCalled();
  });
});
