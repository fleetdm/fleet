import { screen, waitFor } from "@testing-library/react";
import { noop } from "lodash";
import React from "react";

import { createMockHostEndUser } from "__mocks__/hostMock";
import { createCustomRenderer } from "test/test-utils";

import User from ".";

describe("User card", () => {
  const render = createCustomRenderer();

  describe("IdP data", () => {
    it("renders the username, full name, groups, department, and external ID fields", () => {
      const endUsers = [
        createMockHostEndUser({ idp_id: "00u1abcd2EFGH3ijk4x7" }),
      ];
      render(<User endUsers={endUsers} onClickUpdateUser={noop} />);

      expect(screen.getByText("Username (IdP)")).toBeInTheDocument();
      expect(screen.getByText("jdoe")).toBeInTheDocument();

      expect(screen.getByText("Full name (IdP)")).toBeInTheDocument();
      expect(screen.getByText("John Doe")).toBeInTheDocument();

      expect(screen.getByText("Groups (IdP)")).toBeInTheDocument();
      expect(screen.getByText("GroupA")).toBeInTheDocument();
      expect(screen.getByText("+ 1 more")).toBeInTheDocument();

      expect(screen.getByText("Department (IdP)")).toBeInTheDocument();
      expect(screen.getByText("Engineering")).toBeInTheDocument();

      expect(screen.getByText("External ID (IdP)")).toBeInTheDocument();
      expect(screen.getByText("00u1abcd2EFGH3ijk4x7")).toBeInTheDocument();
    });

    it("renders an empty external ID when the end user has none", () => {
      const endUsers = [createMockHostEndUser({ idp_id: undefined })];
      render(<User endUsers={endUsers} onClickUpdateUser={noop} />);

      expect(screen.getByText("External ID (IdP)")).toBeInTheDocument();
      expect(screen.getByText("---")).toBeInTheDocument();
    });

    it("does not render the 'Add user' button without write permission even when there is an existing IdP username", () => {
      const endUsers = [createMockHostEndUser()];
      render(<User endUsers={endUsers} onClickUpdateUser={noop} />);
      expect(screen.queryByText("Add user")).toBeNull();
      expect(screen.queryByText("Edit user")).toBeNull();
    });
    it("With write permission, renders the 'Add user' button when there is not an existing IdP username", () => {
      render(<User endUsers={[]} canWriteEndUser onClickUpdateUser={noop} />);
      expect(screen.getByText("Add user")).toBeInTheDocument();
      expect(screen.queryByText("Edit user")).toBeNull();
    });
    it("With write permission, renders the 'Edit user' button when there is an existing IdP username", () => {
      const endUsers = [createMockHostEndUser()];
      render(
        <User endUsers={endUsers} canWriteEndUser onClickUpdateUser={noop} />
      );
      expect(screen.queryByText("Add user")).toBeNull();
      expect(screen.getByText("Edit user")).toBeInTheDocument();
    });

    describe("Tooltips", () => {
      it.each([
        [
          "Full name (IdP)",
          'This is the "givenName + familyName" from your IdP.',
        ],
        [
          "Department (IdP)",
          'This is the "department" collected from your IdP.',
        ],
      ])("always renders the tooltip for %s", async (field, tooltipContent) => {
        const { user } = render(
          <User endUsers={[]} onClickUpdateUser={noop} />
        );

        await user.hover(screen.getByText(field));
        await waitFor(() => {
          const tooltip = screen.getByRole("tooltip");
          expect(tooltip).toBeInTheDocument();
          expect(tooltip.textContent).toBe(tooltipContent);
        });
      });
    });
  });

  describe("View all button", () => {
    const customAttributes = [{ name: "costCenter", value: "4410" }];

    it("renders when the end user has custom IdP attributes", async () => {
      const onClickViewAll = jest.fn();
      const { user } = render(
        <User
          endUsers={[
            createMockHostEndUser({ idp_custom_attributes: customAttributes }),
          ]}
          onClickViewAll={onClickViewAll}
        />
      );

      await user.click(
        screen.getByRole("button", { name: "View all user attributes" })
      );
      expect(onClickViewAll).toHaveBeenCalledTimes(1);
    });

    it("does not render when the end user has no custom IdP attributes", () => {
      render(
        <User
          endUsers={[createMockHostEndUser({ idp_custom_attributes: [] })]}
          onClickViewAll={noop}
        />
      );
      expect(screen.queryByText("View all")).toBeNull();
    });

    it("does not render without a handler, as on the My device page", () => {
      render(
        <User
          endUsers={[
            createMockHostEndUser({ idp_custom_attributes: customAttributes }),
          ]}
        />
      );
      expect(screen.queryByText("View all")).toBeNull();
    });
  });

  describe("My device button", () => {
    it("does not render the 'My device' button by default", () => {
      render(<User endUsers={[]} onClickUpdateUser={noop} />);
      expect(screen.queryByText("My device")).toBeNull();
    });

    it("renders the 'My device' button when canViewMyDeviceLink is true", () => {
      render(
        <User
          endUsers={[]}
          canViewMyDeviceLink
          onClickMyDevice={noop}
          onClickUpdateUser={noop}
        />
      );
      expect(screen.getByText("My device")).toBeInTheDocument();
    });
  });

  it("renders the chrome profiles field when has chrome profile values", () => {
    const endUsers = [
      createMockHostEndUser({
        other_emails: [
          { email: "Profile1", source: "google_chrome_profiles" },
          { email: "Profile2", source: "google_chrome_profiles" },
        ],
      }),
    ];
    render(<User endUsers={endUsers} onClickUpdateUser={noop} />);

    expect(screen.getByText("Google Chrome profiles")).toBeInTheDocument();
    expect(screen.getByText("Profile1")).toBeInTheDocument();
    expect(screen.getAllByText("+ 1 more")).toHaveLength(2); // one for groups, one for Chrome profiles
  });

  it("shows every chrome profile in the tooltip when hovering the first profile", async () => {
    const endUsers = [
      createMockHostEndUser({
        other_emails: [
          { email: "Profile1", source: "google_chrome_profiles" },
          { email: "Profile2", source: "google_chrome_profiles" },
        ],
      }),
    ];
    const { user } = render(
      <User endUsers={endUsers} onClickUpdateUser={noop} />
    );

    await user.hover(screen.getByText("Profile1"));
    await waitFor(() => {
      expect(screen.getByRole("tooltip").textContent).toBe("Profile1Profile2");
    });
  });

  it("renders other emails field when has other email values", () => {
    const endUsers = [
      createMockHostEndUser({
        other_emails: [
          { email: "other1@example.com", source: "custom" },
          { email: "other2@example.com", source: "custom" },
        ],
      }),
    ];
    render(<User endUsers={endUsers} onClickUpdateUser={noop} />);

    expect(screen.getByText("Other emails")).toBeInTheDocument();
    expect(screen.getByText("other1@example.com")).toBeInTheDocument();
    expect(screen.getAllByText("+ 1 more")).toHaveLength(2); // one for groups, one for other emails
  });
});
