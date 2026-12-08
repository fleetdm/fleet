import { screen, waitFor, within } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import React from "react";

import createMockHost from "__mocks__/hostMock";
import { validateQuery } from "components/forms/validators/validate_query";
import mockServer from "test/mock-server";
import { baseUrl, createCustomRenderer } from "test/test-utils";

import { LABEL_TARGET_HOSTS_INPUT_LABEL } from "../components/ManualLabelForm/ManualLabelForm";

import NewLabelPage from "./NewLabelPage";

// Ace can't be typed into under jsdom; a textarea exposes the same
// value/onChange/error contract.
jest.mock("components/SQLEditor", () => ({
  __esModule: true,
  default: ({
    name,
    value,
    error,
    onChange,
    onBlur,
  }: {
    name?: string;
    value: string;
    error?: string;
    onChange?: (value: string) => void;
    onBlur?: () => void;
  }) => (
    <>
      {error && <span>{error}</span>}
      <textarea
        data-testid={`sql-editor-${name}`}
        value={value}
        onChange={(e) => onChange?.(e.target.value)}
        onBlur={() => onBlur?.()}
      />
    </>
  ),
}));

const routerProps = {
  location: { pathname: "/labels/new/dynamic", query: {} },
  params: {},
  route: {},
  router: { push: jest.fn(), replace: jest.fn() },
  routeParams: {},
  routes: [],
} as any; // eslint-disable-line @typescript-eslint/no-explicit-any

const syntaxErrorFor = (sql: string) => validateQuery(sql).error as string;

const renderPage = (pathname = "/labels/new/dynamic") => {
  mockServer.use(
    http.get(baseUrl("/custom_host_vitals"), () =>
      HttpResponse.json({ custom_host_vitals: [], count: 0 })
    ),
    http.get(baseUrl("/scim/details"), () =>
      HttpResponse.json({ last_request: null })
    )
  );
  const render = createCustomRenderer({ withBackendMock: true });
  return render(
    <NewLabelPage
      {...routerProps}
      location={{ ...routerProps.location, pathname }}
    />
  );
};

describe("NewLabelPage dynamic label query", () => {
  it("shows a syntax error for an invalid query on blur without disabling Save", async () => {
    const { user } = renderPage();

    const editor = screen.getByTestId("sql-editor-query");
    await user.clear(editor);
    await user.type(editor, "SELEC * FRM users");

    // Validation runs on blur, not on keystroke.
    expect(
      screen.queryByText(syntaxErrorFor("SELEC * FRM users"))
    ).not.toBeInTheDocument();

    await user.tab();

    expect(
      await screen.findByText(syntaxErrorFor("SELEC * FRM users"))
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
  });

  it("clears the syntax error once the query is fixed", async () => {
    const { user } = renderPage();

    const editor = screen.getByTestId("sql-editor-query");
    await user.clear(editor);
    await user.type(editor, "SELEC 1");
    await user.tab();
    await screen.findByText(syntaxErrorFor("SELEC 1"));

    await user.click(editor);
    await user.clear(editor);
    await user.type(editor, "SELECT 1");
    await user.tab();
    await waitFor(() => {
      expect(
        screen.queryByText(syntaxErrorFor("SELEC 1"))
      ).not.toBeInTheDocument();
    });
  });

  it("still shows the required-query error, not a syntax error, when cleared", async () => {
    const { user } = renderPage();

    const editor = screen.getByTestId("sql-editor-query");
    await user.clear(editor);
    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(await screen.findByText("Enter a query")).toBeInTheDocument();
  });
});

describe("NewLabelPage manual label hosts", () => {
  const getHostCell = (name: string) =>
    screen.findByText(
      name,
      { selector: ".data-table__tooltip-truncated-text" },
      { timeout: 3000 }
    );

  it("keeps selected hosts in later searches, with a remove button", async () => {
    const hostA = createMockHost({
      id: 1,
      hostname: "hostA.local",
      display_name: "hostA",
    });
    const hostB = createMockHost({ id: 2, display_name: "hostB" });
    const searchBodies: { excluded_host_ids: number[] }[] = [];
    mockServer.use(
      http.post(baseUrl("/hosts/search"), async ({ request }) => {
        const body = (await request.json()) as { excluded_host_ids: number[] };
        searchBodies.push(body);
        return HttpResponse.json({
          hosts: [hostA, hostB].filter(
            (h) => !body.excluded_host_ids.includes(h.id)
          ),
        });
      })
    );
    const { user } = renderPage("/labels/new/manual");
    const searchBox = screen.getByLabelText(LABEL_TARGET_HOSTS_INPUT_LABEL);

    await user.type(searchBox, "host");
    await user.click(await getHostCell("hostA"));

    await user.type(searchBox, "hostA");
    await waitFor(
      () => {
        expect(searchBodies).toContainEqual(
          expect.objectContaining({ query: "hostA", excluded_host_ids: [1] })
        );
      },
      { timeout: 3000 }
    );
    const rowA = (await getHostCell("hostA")).closest("tr") as HTMLElement;
    const rowB = (await getHostCell("hostB")).closest("tr") as HTMLElement;
    expect(
      within(rowB).queryByRole("button", { name: "Remove" })
    ).not.toBeInTheDocument();

    // Removed, it can be added again from the search results.
    await user.click(within(rowA).getByRole("button", { name: "Remove" }));
    await waitFor(
      () => {
        const row = screen
          .getByText("hostA", {
            selector: ".data-table__tooltip-truncated-text",
          })
          .closest("tr") as HTMLElement;
        expect(
          within(row).queryByRole("button", { name: "Remove" })
        ).not.toBeInTheDocument();
      },
      { timeout: 3000 }
    );
    expect(searchBodies).toContainEqual(
      expect.objectContaining({ query: "hostA", excluded_host_ids: [] })
    );
  });
});
