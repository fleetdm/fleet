import { act, screen, within } from "@testing-library/react";
import { noop } from "lodash";
import { http, HttpResponse } from "msw";
import React from "react";
import { focusManager } from "react-query";

import createMockHost from "__mocks__/hostMock";
import mockServer from "test/mock-server";
import { baseUrl, createCustomRenderer } from "test/test-utils";

import ManualLabelForm, {
  LABEL_TARGET_HOSTS_INPUT_LABEL,
} from "./ManualLabelForm";

describe("ManualLabelForm", () => {
  it("should render a Select Hosts input", () => {
    const render = createCustomRenderer({ withBackendMock: true });

    render(<ManualLabelForm onSave={noop} onCancel={noop} teamName={null} />);

    expect(
      screen.getByText(LABEL_TARGET_HOSTS_INPUT_LABEL)
    ).toBeInTheDocument();
  });

  it("should pass up the form data when the form is submitted and valid", async () => {
    const render = createCustomRenderer({ withBackendMock: true });
    const onSave = jest.fn();

    const name = "Test Name";
    const description = "Test Description";
    const targetedHosts = [createMockHost()];

    const { user } = render(
      <ManualLabelForm
        onSave={onSave}
        onCancel={noop}
        defaultTargetedHosts={targetedHosts}
        teamName={null}
      />
    );

    await user.type(screen.getByLabelText("Name"), name);
    await user.type(screen.getByLabelText("Description"), description);
    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(onSave).toHaveBeenCalledWith({
      name,
      description,
      targetedHosts,
    });
  });

  it("excludes selected hosts from the search and lists the matching ones with a remove button", async () => {
    const selectedHost = createMockHost({
      id: 1,
      hostname: "selectedHost.local",
      display_name: "selectedHost",
    });
    const otherHost = createMockHost({ id: 2, display_name: "otherHost" });
    let searchBody: unknown;
    mockServer.use(
      http.post(baseUrl("/hosts/search"), async ({ request }) => {
        searchBody = await request.json();
        return HttpResponse.json({ hosts: [otherHost] });
      })
    );
    const render = createCustomRenderer({ withBackendMock: true });

    const { user } = render(
      <ManualLabelForm
        onSave={noop}
        onCancel={noop}
        defaultTargetedHosts={[selectedHost]}
        teamName={null}
      />
    );

    await user.type(
      screen.getByLabelText(LABEL_TARGET_HOSTS_INPUT_LABEL),
      "host"
    );

    const otherHostCell = await screen.findByText(
      "otherHost",
      { selector: ".data-table__tooltip-truncated-text" },
      { timeout: 3000 }
    );
    expect(searchBody).toEqual(
      expect.objectContaining({ query: "host", excluded_host_ids: [1] })
    );
    const selectedHostRow = screen
      .getByText("selectedHost", {
        selector: ".data-table__tooltip-truncated-text",
      })
      .closest("tr") as HTMLElement;
    expect(
      within(selectedHostRow).getByRole("button", { name: "Remove" })
    ).toBeInTheDocument();
    expect(
      within(otherHostCell.closest("tr") as HTMLElement).queryByRole("button", {
        name: "Remove",
      })
    ).not.toBeInTheDocument();
  });

  it("doesn't search again when the window regains focus", async () => {
    // New results would send a paged search list back to its first page.
    let searches = 0;
    mockServer.use(
      http.post(baseUrl("/hosts/search"), () => {
        searches += 1;
        return HttpResponse.json({
          hosts: [createMockHost({ id: 2, display_name: "otherHost" })],
        });
      })
    );
    const render = createCustomRenderer({ withBackendMock: true });
    const { user } = render(
      <ManualLabelForm
        onSave={noop}
        onCancel={noop}
        defaultTargetedHosts={[]}
        teamName={null}
      />
    );
    await user.type(
      screen.getByLabelText(LABEL_TARGET_HOSTS_INPUT_LABEL),
      "host"
    );
    await screen.findByText(
      "otherHost",
      { selector: ".data-table__tooltip-truncated-text" },
      { timeout: 3000 }
    );

    act(() => {
      focusManager.setFocused(false);
      focusManager.setFocused(true);
    });
    await new Promise((resolve) => setTimeout(resolve, 100));
    focusManager.setFocused(undefined);

    expect(searches).toBe(1);
  });

  describe("GitOps mode", () => {
    const gitOpsContext = {
      app: {
        config: {
          gitops: {
            gitops_mode_enabled: true,
            repository_url: "https://github.com/example/fleet-gitops",
          },
        },
      },
    };

    it("should submit host membership when editing a label managed in GitOps", async () => {
      const render = createCustomRenderer({
        withBackendMock: true,
        context: gitOpsContext,
      });
      const onSave = jest.fn();

      const name = "Remediation exclusion";
      const description = "Hosts temporarily excluded";
      const targetedHosts = [
        createMockHost({ id: 1 }),
        createMockHost({ id: 2 }),
      ];

      const { user } = render(
        <ManualLabelForm
          onSave={onSave}
          onCancel={noop}
          defaultName={name}
          defaultDescription={description}
          defaultTargetedHosts={targetedHosts}
          teamName={null}
        />
      );

      await user.click(screen.getByRole("button", { name: "Save" }));

      expect(onSave).toHaveBeenCalledWith({ name, description, targetedHosts });
    });
  });
});
