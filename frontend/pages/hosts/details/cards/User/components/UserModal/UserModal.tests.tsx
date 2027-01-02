import { screen, within } from "@testing-library/react";
import { noop } from "lodash";
import React from "react";

import { createMockHostEndUser } from "__mocks__/hostMock";
import { createCustomRenderer } from "test/test-utils";

import UserModal from "./UserModal";

const rows = (section: HTMLElement) =>
  within(section)
    .getAllByRole("term")
    .map((term) => [term.textContent, term.nextElementSibling?.textContent]);

describe("UserModal", () => {
  const render = createCustomRenderer();

  it("lists the built-in and custom attributes, each section sorted A–Z", () => {
    render(
      <UserModal
        endUser={createMockHostEndUser({
          idp_id: "00u1a2b3c4d5e6f7",
          idp_custom_attributes: [
            { name: "location", value: "Austin, TX" },
            { name: "costCenter", value: "4410" },
            { name: "department", value: "R&D" },
            { name: "EmployeeNumber", value: "10342" },
          ],
        })}
        onExit={noop}
      />
    );

    const builtIn = screen.getByRole("heading", { name: "Built-in" })
      .parentElement as HTMLElement;
    expect(rows(builtIn)).toEqual([
      ["Department", "Engineering"],
      ["External ID", "00u1a2b3c4d5e6f7"],
      ["Full name", "John Doe"],
      ["Groups", "GroupA, GroupB"],
      ["Username", "jdoe"],
    ]);

    const custom = screen.getByRole("heading", { name: "Custom" })
      .parentElement as HTMLElement;
    expect(rows(custom)).toEqual([
      ["costCenter", "4410"],
      ["department", "R&D"],
      ["EmployeeNumber", "10342"],
      ["location", "Austin, TX"],
    ]);
  });

  it("shows the empty value for built-in attributes the IdP didn't send", () => {
    render(
      <UserModal
        endUser={createMockHostEndUser({
          idp_department: undefined,
          idp_groups: [],
          idp_custom_attributes: [{ name: "costCenter", value: "4410" }],
        })}
        onExit={noop}
      />
    );

    const builtIn = screen.getByRole("heading", { name: "Built-in" })
      .parentElement as HTMLElement;
    expect(rows(builtIn)).toEqual([
      ["Department", "---"],
      ["External ID", "---"],
      ["Full name", "John Doe"],
      ["Groups", "---"],
      ["Username", "jdoe"],
    ]);
  });

  it("calls onExit from Done", async () => {
    const onExit = jest.fn();
    const { user } = render(
      <UserModal endUser={createMockHostEndUser()} onExit={onExit} />
    );

    await user.click(screen.getByRole("button", { name: "Done" }));
    expect(onExit).toHaveBeenCalledTimes(1);
  });
});
