import { screen } from "@testing-library/react";
import React from "react";

import { createCustomRenderer } from "test/test-utils";

import EmptyUsersTable from "./EmptyUsersTable";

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

describe("EmptyUsersTable", () => {
  it("keeps Add user enabled for a global admin when GitOps mode is on", async () => {
    const toggleAddUserModal = jest.fn();
    const toggleCreateMemberModal = jest.fn();

    const { user } = render(
      <EmptyUsersTable
        className="no-users"
        searchString=""
        isGlobalAdmin
        isTeamAdmin={false}
        toggleAddUserModal={toggleAddUserModal}
        toggleCreateMemberModal={toggleCreateMemberModal}
      />
    );

    const button = screen.getByRole("button", { name: "Add user" });
    expect(button).toBeEnabled();

    await user.click(button);
    expect(toggleAddUserModal).toHaveBeenCalled();
    expect(toggleCreateMemberModal).not.toHaveBeenCalled();
  });

  it("keeps Add user enabled for a fleet admin when GitOps mode is on", async () => {
    const toggleAddUserModal = jest.fn();
    const toggleCreateMemberModal = jest.fn();

    const { user } = render(
      <EmptyUsersTable
        className="no-users"
        searchString=""
        isGlobalAdmin={false}
        isTeamAdmin
        toggleAddUserModal={toggleAddUserModal}
        toggleCreateMemberModal={toggleCreateMemberModal}
      />
    );

    const button = screen.getByRole("button", { name: "Add user" });
    expect(button).toBeEnabled();

    await user.click(button);
    expect(toggleCreateMemberModal).toHaveBeenCalled();
    expect(toggleAddUserModal).not.toHaveBeenCalled();
  });
});
