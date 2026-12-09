import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import React from "react";

import createMockConfig from "__mocks__/configMock";
import createMockPolicy from "__mocks__/policyMock";
import createMockTeam, { createMockTeamSummary } from "__mocks__/teamMock";
import createMockUser from "__mocks__/userMock";
import { ILabelSummary } from "interfaces/label";
import policiesAPI from "services/entities/policies";
import teamsAPI from "services/entities/teams";
import mockServer from "test/mock-server";
import { createCustomRenderer, createMockRouter } from "test/test-utils";

import PolicyForm from "./PolicyForm";

const baseUrl = (path: string) => {
  return `/api/latest/fleet${path}`;
};

const mockPolicy = createMockPolicy();

const mockLabels: ILabelSummary[] = [
  {
    id: 1,
    name: "Fun",
    description: "Computers that like to have a good time",
    label_type: "regular",
  },
  {
    id: 2,
    name: "Fresh",
    description: "Laptops with dirty mouths",
    label_type: "regular",
  },
];

const labelSummariesHandler = http.get(baseUrl("/labels/summary"), () => {
  return HttpResponse.json({
    labels: mockLabels,
  });
});

const selectAutomation = async (
  user: { click: (element: Element) => Promise<void> },
  label: string
) => {
  await user.click(screen.getByRole("combobox", { name: "Automation" }));
  const option = Array.from(
    document.querySelectorAll(".react-select__option")
  ).find((o) => o.textContent?.startsWith(label));
  if (!option) throw new Error(`No "${label}" automation option`);
  await user.click(option);
};

describe("PolicyForm - component", () => {
  afterEach(() => jest.restoreAllMocks());

  const defaultProps = {
    router: createMockRouter(),
    teamIdForApi: 3,
    policyIdForEdit: mockPolicy.id,
    showOpenSchemaActionText: false,
    storedPolicy: createMockPolicy({ name: "Foo" }),
    isStoredPolicyLoading: false,
    isTeamObserver: false,
    isUpdatingPolicy: false,
    onCreatePolicy: jest.fn(),
    onOsqueryTableSelect: jest.fn(),
    goToSelectTargets: jest.fn(),
    onUpdate: jest.fn(),
    onOpenSchemaSidebar: jest.fn(),
    renderLiveQueryWarning: jest.fn(),
    backendValidators: {},
    onClickAutofillDescription: jest.fn(),
    onClickAutofillResolution: jest.fn(),
    isFetchingAutofillDescription: false,
    isFetchingAutofillResolution: false,
    resetAiAutofillData: jest.fn(),
  };

  it("should not show the target selector in the free tier", async () => {
    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          currentUser: createMockUser(),
          config: createMockConfig(),
          isPremiumTier: false,
        },
      },
    });

    render(<PolicyForm {...defaultProps} />);

    // Wait for any queries (that should not be happening) to finish.
    await new Promise((resolve) => setTimeout(resolve, 500));

    // Check that the target selector is not present.
    expect(screen.queryByText("All hosts")).not.toBeInTheDocument();
  });

  it("caps the policy name input at 255 characters in edit mode", () => {
    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          currentUser: createMockUser(),
          config: createMockConfig(),
          isPremiumTier: false,
        },
      },
    });

    render(<PolicyForm {...defaultProps} />);

    expect(screen.getByLabelText("Name")).toHaveAttribute("maxlength", "255");
  });

  it("hides patch options in the free tier", () => {
    const render = createCustomRenderer({
      withBackendMock: true,
      context: {
        app: {
          currentUser: createMockUser(),
          config: createMockConfig(),
          isPremiumTier: false,
        },
      },
    });

    render(
      <PolicyForm
        {...defaultProps}
        storedPolicy={createMockPolicy({
          type: "patch",
          patch_software: { name: "Firefox", software_title_id: 42 },
        })}
      />
    );

    expect(
      screen.queryByRole("radiogroup", { name: "Patch options" })
    ).not.toBeInTheDocument();
  });

  describe("in premium tier", () => {
    beforeEach(() => {
      mockServer.use(labelSummariesHandler);
    });

    const renderEditForm = (
      storedPolicy: ReturnType<typeof createMockPolicy>,
      lastEditedQueryHidden: boolean,
      extraProps: Partial<React.ComponentProps<typeof PolicyForm>> = {}
    ) => {
      const render = createCustomRenderer({
        withBackendMock: true,
        context: {
          policy: {
            policyTeamId: storedPolicy.fleet_id ?? undefined,
            lastEditedQueryId: storedPolicy.id,
            lastEditedQueryName: storedPolicy.name,
            lastEditedQueryDescription: storedPolicy.description,
            lastEditedQueryBody: storedPolicy.query,
            lastEditedQueryResolution: storedPolicy.resolution,
            lastEditedQueryCritical: storedPolicy.critical,
            lastEditedQueryHidden,
            lastEditedQueryPlatform: storedPolicy.platform,
            lastEditedQueryLabelsIncludeAny: [],
            lastEditedQueryLabelsIncludeAll: [],
            lastEditedQueryLabelsExcludeAny: [],
            defaultPolicy: false,
            setLastEditedQueryName: jest.fn(),
            setLastEditedQueryDescription: jest.fn(),
            setLastEditedQueryBody: jest.fn(),
            setLastEditedQueryResolution: jest.fn(),
            setLastEditedQueryCritical: jest.fn(),
            setLastEditedQueryHidden: jest.fn(),
            setLastEditedQueryPlatform: jest.fn(),
          },
          app: {
            currentUser: createMockUser(),
            isGlobalAdmin: true,
            isOnGlobalTeam: true,
            isPremiumTier: true,
            config: createMockConfig(),
          },
        },
      });
      return render(
        <PolicyForm
          {...defaultProps}
          teamIdForApi={storedPolicy.fleet_id ?? undefined}
          policyIdForEdit={storedPolicy.id}
          storedPolicy={storedPolicy}
          {...extraProps}
        />
      );
    };

    it("shows Hide from end user checked for a hidden fleet policy", async () => {
      renderEditForm(createMockPolicy({ fleet_id: 2, hidden: true }), true);

      const hiddenCheckbox = await screen.findByRole("checkbox", {
        name: "hidden-policy",
      });
      expect(hiddenCheckbox).toBeChecked();
      expect(hiddenCheckbox).toHaveAttribute("aria-disabled", "false");
    });

    it("disables Hide from end user when the policy uses conditional access", async () => {
      renderEditForm(
        createMockPolicy({
          fleet_id: 2,
          automation_type: "conditional_access",
        }),
        false
      );

      const hiddenCheckbox = await screen.findByRole("checkbox", {
        name: "hidden-policy",
      });
      expect(hiddenCheckbox).toHaveAttribute("aria-disabled", "true");
      expect(hiddenCheckbox).not.toBeChecked();
    });

    it("shows the Critical tooltip as plain text so it matches other tooltips", async () => {
      const { user } = renderEditForm(createMockPolicy({ fleet_id: 2 }), false);

      await user.hover(await screen.findByText("Critical"));

      const tooltip = await screen.findByRole("tooltip");
      expect(tooltip).toHaveTextContent(/bypass critical policies/i);
      // A <p> picks up the global 14px paragraph size instead of the 12px tooltip size.
      expect(tooltip.querySelector("p")).toBeNull();
    });

    it("sends the conditional access disable together with hidden in the core update", async () => {
      // The core PATCH runs before the automations PATCH; without carrying the
      // disable along, the backend rejects hidden against the stored value.
      // The team response carries `integrations` at the top level, which the
      // ITeam type doesn't declare, so build the mock as a plain object.
      jest.spyOn(teamsAPI, "load").mockResolvedValue({
        fleet: {
          ...createMockTeam({ id: 2 }),
          integrations: {
            jira: [],
            zendesk: [],
            conditional_access_enabled: true,
          },
        },
      } as never);
      jest.spyOn(policiesAPI, "update").mockResolvedValue({} as never);
      const onUpdate = jest.fn().mockResolvedValue({});

      const { user } = renderEditForm(
        createMockPolicy({
          fleet_id: 2,
          platform: "darwin",
          automation_type: "conditional_access",
        }),
        true,
        { onUpdate }
      );

      await screen.findByText("Conditional access");
      await selectAutomation(user, "None");
      await user.click(screen.getByRole("button", { name: "Save" }));

      await waitFor(() => expect(onUpdate).toHaveBeenCalledTimes(1));
      expect(onUpdate.mock.calls[0][0]).toMatchObject({
        hidden: true,
        automation_type: null,
      });
      expect(policiesAPI.update).not.toHaveBeenCalled();
    });

    it("offers Hide from end user for an All fleets policy", async () => {
      renderEditForm(createMockPolicy({ fleet_id: null, hidden: true }), true);

      const hiddenCheckbox = await screen.findByRole("checkbox", {
        name: "hidden-policy",
      });
      expect(hiddenCheckbox).toBeChecked();
    });

    it("surfaces an inline name error on Save click when the name is blank", async () => {
      const render = createCustomRenderer({
        withBackendMock: true,
        context: {
          policy: {
            policyTeamId: undefined,
            lastEditedQueryId: mockPolicy.id,
            lastEditedQueryName: "", // missing policy name
            lastEditedQueryDescription: mockPolicy.description,
            lastEditedQueryBody: mockPolicy.query,
            lastEditedQueryResolution: mockPolicy.resolution,
            lastEditedQueryCritical: mockPolicy.critical,
            lastEditedQueryPlatform: mockPolicy.platform,
            lastEditedQueryLabelsIncludeAny: [],
            lastEditedQueryLabelsIncludeAll: [],
            lastEditedQueryLabelsExcludeAny: [],
            defaultPolicy: false,
            setLastEditedQueryName: jest.fn(),
            setLastEditedQueryDescription: jest.fn(),
            setLastEditedQueryBody: jest.fn(),
            setLastEditedQueryResolution: jest.fn(),
            setLastEditedQueryCritical: jest.fn(),
            setLastEditedQueryPlatform: jest.fn(),
          },
          app: {
            currentUser: createMockUser(),
            isGlobalObserver: false,
            isGlobalAdmin: true,
            isGlobalMaintainer: false,
            isOnGlobalTeam: true,
            isPremiumTier: true,
            isSandboxMode: false,
            config: createMockConfig(),
          },
        },
      });

      const { user } = render(
        <PolicyForm
          router={createMockRouter()}
          teamIdForApi={3}
          policyIdForEdit={mockPolicy.id}
          showOpenSchemaActionText={false}
          storedPolicy={createMockPolicy({ name: "" })}
          isStoredPolicyLoading={false}
          isTeamObserver={false}
          isUpdatingPolicy={false}
          onCreatePolicy={jest.fn()}
          onOsqueryTableSelect={jest.fn()}
          goToSelectTargets={jest.fn()}
          onUpdate={jest.fn()}
          onOpenSchemaSidebar={jest.fn()}
          renderLiveQueryWarning={jest.fn()}
          backendValidators={{}}
          onClickAutofillDescription={jest.fn()}
          onClickAutofillResolution={jest.fn()}
          isFetchingAutofillDescription={false}
          isFetchingAutofillResolution={false}
          resetAiAutofillData={jest.fn()}
        />
      );

      const saveButton = screen.getByRole("button", { name: "Save" });
      expect(saveButton).toBeEnabled();
      await user.click(saveButton);
      expect(screen.getByText("Enter a policy name")).toBeInTheDocument();
    });

    // Regression test for #38348: clicking Save with an empty query body must
    // not submit, even before the debounced SQL validator has populated
    // errors.query. The synchronous guard in promptSavePolicy enforces this.
    it("does not call onUpdate when Save is clicked with an empty query body", async () => {
      const onUpdate = jest.fn();
      const render = createCustomRenderer({
        withBackendMock: true,
        context: {
          policy: {
            policyTeamId: undefined,
            lastEditedQueryId: mockPolicy.id,
            lastEditedQueryName: mockPolicy.name,
            lastEditedQueryDescription: mockPolicy.description,
            lastEditedQueryBody: "", // empty query body
            lastEditedQueryResolution: mockPolicy.resolution,
            lastEditedQueryCritical: mockPolicy.critical,
            lastEditedQueryPlatform: mockPolicy.platform,
            lastEditedQueryLabelsIncludeAny: [],
            lastEditedQueryLabelsIncludeAll: [],
            lastEditedQueryLabelsExcludeAny: [],
            defaultPolicy: false,
            setLastEditedQueryName: jest.fn(),
            setLastEditedQueryDescription: jest.fn(),
            setLastEditedQueryBody: jest.fn(),
            setLastEditedQueryResolution: jest.fn(),
            setLastEditedQueryCritical: jest.fn(),
            setLastEditedQueryPlatform: jest.fn(),
          },
          app: {
            currentUser: createMockUser(),
            isGlobalObserver: false,
            isGlobalAdmin: true,
            isGlobalMaintainer: false,
            isOnGlobalTeam: true,
            isPremiumTier: true,
            isSandboxMode: false,
            config: createMockConfig(),
          },
        },
      });

      const { user } = render(
        <PolicyForm
          router={createMockRouter()}
          teamIdForApi={3}
          policyIdForEdit={mockPolicy.id}
          showOpenSchemaActionText={false}
          storedPolicy={createMockPolicy({ query: "" })}
          isStoredPolicyLoading={false}
          isTeamObserver={false}
          isUpdatingPolicy={false}
          onCreatePolicy={jest.fn()}
          onOsqueryTableSelect={jest.fn()}
          goToSelectTargets={jest.fn()}
          onUpdate={onUpdate}
          onOpenSchemaSidebar={jest.fn()}
          renderLiveQueryWarning={jest.fn()}
          backendValidators={{}}
          onClickAutofillDescription={jest.fn()}
          onClickAutofillResolution={jest.fn()}
          isFetchingAutofillDescription={false}
          isFetchingAutofillResolution={false}
          resetAiAutofillData={jest.fn()}
        />
      );

      // On initial render `errors.query` is not yet set (the SQL validator is
      // debounced 500ms), so Save is enabled. This reproduces the race the
      // synchronous guard exists to handle: the user can click Save before
      // the debounce fires.
      const saveButton = screen.getByRole("button", { name: "Save" });
      expect(saveButton).toBeEnabled();
      await user.click(saveButton);

      expect(onUpdate).not.toHaveBeenCalled();
      // The synchronous guard sets errors.query = EMPTY_QUERY_ERR, which
      // SQLEditor surfaces as its label text.
      expect(screen.getByText("Enter a query")).toBeInTheDocument();
    });

    // Regression test for #38348: a policy with a non-empty but syntactically
    // invalid query must be savable. Only empty queries block Save.
    it("allows saving a policy whose query has a SQL syntax error", async () => {
      const onUpdate = jest.fn();
      const invalidSQL = "SELEKT * FROM bogus";
      const render = createCustomRenderer({
        withBackendMock: true,
        context: {
          policy: {
            policyTeamId: undefined,
            lastEditedQueryId: mockPolicy.id,
            lastEditedQueryName: mockPolicy.name,
            lastEditedQueryDescription: mockPolicy.description,
            lastEditedQueryBody: invalidSQL,
            lastEditedQueryResolution: mockPolicy.resolution,
            lastEditedQueryCritical: mockPolicy.critical,
            lastEditedQueryPlatform: mockPolicy.platform,
            lastEditedQueryLabelsIncludeAny: [],
            lastEditedQueryLabelsIncludeAll: [],
            lastEditedQueryLabelsExcludeAny: [],
            defaultPolicy: false,
            setLastEditedQueryName: jest.fn(),
            setLastEditedQueryDescription: jest.fn(),
            setLastEditedQueryBody: jest.fn(),
            setLastEditedQueryResolution: jest.fn(),
            setLastEditedQueryCritical: jest.fn(),
            setLastEditedQueryPlatform: jest.fn(),
          },
          app: {
            currentUser: createMockUser(),
            isGlobalObserver: false,
            isGlobalAdmin: true,
            isGlobalMaintainer: false,
            isOnGlobalTeam: true,
            isPremiumTier: true,
            isSandboxMode: false,
            config: createMockConfig(),
          },
        },
      });

      const { user } = render(
        <PolicyForm
          router={createMockRouter()}
          teamIdForApi={3}
          policyIdForEdit={mockPolicy.id}
          showOpenSchemaActionText={false}
          storedPolicy={createMockPolicy({ query: invalidSQL })}
          isStoredPolicyLoading={false}
          isTeamObserver={false}
          isUpdatingPolicy={false}
          onCreatePolicy={jest.fn()}
          onOsqueryTableSelect={jest.fn()}
          goToSelectTargets={jest.fn()}
          onUpdate={onUpdate}
          onOpenSchemaSidebar={jest.fn()}
          renderLiveQueryWarning={jest.fn()}
          backendValidators={{}}
          onClickAutofillDescription={jest.fn()}
          onClickAutofillResolution={jest.fn()}
          isFetchingAutofillDescription={false}
          isFetchingAutofillResolution={false}
          resetAiAutofillData={jest.fn()}
        />
      );

      // The stored policy is validated as soon as it loads.
      expect(
        await screen.findByText(/Please review before saving\./)
      ).toBeInTheDocument();

      // Save stays enabled for syntactically invalid (but non-empty) SQL.
      const saveButton = screen.getByRole("button", { name: "Save" });
      expect(saveButton).toBeEnabled();
      await user.click(saveButton);

      expect(onUpdate).toHaveBeenCalledTimes(1);
      expect(onUpdate.mock.calls[0][0].query).toBe(invalidSQL);
    });

    it("surfaces an inline platform error on Save click when no platforms are selected", async () => {
      const render = createCustomRenderer({
        withBackendMock: true,
        context: {
          policy: {
            policyTeamId: undefined,
            lastEditedQueryId: mockPolicy.id,
            lastEditedQueryName: mockPolicy.name,
            lastEditedQueryDescription: mockPolicy.description,
            lastEditedQueryBody: mockPolicy.query,
            lastEditedQueryResolution: mockPolicy.resolution,
            lastEditedQueryCritical: mockPolicy.critical,
            lastEditedQueryPlatform: undefined, // missing policy platforms
            lastEditedQueryLabelsIncludeAny: [],
            lastEditedQueryLabelsIncludeAll: [],
            lastEditedQueryLabelsExcludeAny: [],
            defaultPolicy: false,
            setLastEditedQueryName: jest.fn(),
            setLastEditedQueryDescription: jest.fn(),
            setLastEditedQueryBody: jest.fn(),
            setLastEditedQueryResolution: jest.fn(),
            setLastEditedQueryCritical: jest.fn(),
            setLastEditedQueryPlatform: jest.fn(),
          },
          app: {
            currentUser: createMockUser(),
            isGlobalObserver: false,
            isGlobalAdmin: true,
            isGlobalMaintainer: false,
            isOnGlobalTeam: true,
            isPremiumTier: true,
            isSandboxMode: false,
            config: createMockConfig(),
          },
        },
      });

      const onUpdate = jest.fn();
      const { user } = render(
        <PolicyForm
          router={createMockRouter()}
          teamIdForApi={3}
          policyIdForEdit={mockPolicy.id}
          showOpenSchemaActionText={false}
          storedPolicy={createMockPolicy({ platform: undefined })}
          isStoredPolicyLoading={false}
          isTeamObserver={false}
          isUpdatingPolicy={false}
          onCreatePolicy={jest.fn()}
          onOsqueryTableSelect={jest.fn()}
          goToSelectTargets={jest.fn()}
          onUpdate={onUpdate}
          onOpenSchemaSidebar={jest.fn()}
          renderLiveQueryWarning={jest.fn()}
          backendValidators={{}}
          onClickAutofillDescription={jest.fn()}
          onClickAutofillResolution={jest.fn()}
          isFetchingAutofillDescription={false}
          isFetchingAutofillResolution={false}
          resetAiAutofillData={jest.fn()}
        />
      );

      const saveButton = screen.getByRole("button", { name: "Save" });
      expect(saveButton).toBeEnabled();
      await user.click(saveButton);

      expect(onUpdate).not.toHaveBeenCalled();
      await waitFor(() => {
        expect(
          screen.getByText("Select at least one platform")
        ).toBeInTheDocument();
      });
    });

    // A new policy has no platform selector on the page, so the save modal has
    // to seed itself from the query's compatible platforms. Without the seed,
    // the modal opens with every platform unchecked and every new policy needs
    // its platforms picked by hand.
    it("opens the new-policy save modal with compatible platforms checked", async () => {
      // os_version is Darwin / Linux / Windows / Chrome, so every platform is
      // compatible — all four checkboxes should be checked in the modal.
      const compatibleQuery = "SELECT * FROM os_version;";
      const render = createCustomRenderer({
        withBackendMock: true,
        context: {
          policy: {
            policyTeamId: undefined,
            lastEditedQueryId: undefined,
            lastEditedQueryName: "",
            lastEditedQueryDescription: "",
            lastEditedQueryBody: compatibleQuery,
            lastEditedQueryResolution: "",
            lastEditedQueryCritical: false,
            // null, not "" — "" triggers the usePlatformSelector "check all
            // four" fallback and would mask the regression (pre-fix, every
            // checkbox would also be checked).
            lastEditedQueryPlatform: null,
            lastEditedQueryLabelsIncludeAny: [],
            lastEditedQueryLabelsIncludeAll: [],
            lastEditedQueryLabelsExcludeAny: [],
            defaultPolicy: false,
            setLastEditedQueryName: jest.fn(),
            setLastEditedQueryDescription: jest.fn(),
            setLastEditedQueryBody: jest.fn(),
            setLastEditedQueryResolution: jest.fn(),
            setLastEditedQueryCritical: jest.fn(),
            setLastEditedQueryPlatform: jest.fn(),
          },
          app: {
            currentUser: createMockUser(),
            isGlobalObserver: false,
            isGlobalAdmin: true,
            isGlobalMaintainer: false,
            isOnGlobalTeam: true,
            isPremiumTier: true,
            isSandboxMode: false,
            config: createMockConfig(),
          },
        },
      });

      const { user } = render(
        <PolicyForm
          {...defaultProps}
          policyIdForEdit={null}
          storedPolicy={undefined}
        />
      );

      await user.click(screen.getByRole("button", { name: "Save" }));

      // Modal has opened; each platform checkbox inside it is checked.
      await waitFor(() => {
        expect(screen.getByRole("checkbox", { name: /^macOS/ })).toBeChecked();
      });
      expect(screen.getByRole("checkbox", { name: /^Windows/ })).toBeChecked();
      expect(screen.getByRole("checkbox", { name: /^Linux/ })).toBeChecked();
      expect(screen.getByRole("checkbox", { name: /^ChromeOS/ })).toBeChecked();
    });

    it("reseeds new-policy save modal platforms after Cancel instead of keeping the previous selection", async () => {
      const setLastEditedQueryPlatform = jest.fn();
      const render = createCustomRenderer({
        withBackendMock: true,
        context: {
          policy: {
            policyTeamId: undefined,
            lastEditedQueryId: undefined,
            lastEditedQueryName: "",
            lastEditedQueryDescription: "",
            lastEditedQueryBody: "SELECT 1 FROM plist;",
            lastEditedQueryResolution: "",
            lastEditedQueryCritical: false,
            lastEditedQueryPlatform: null,
            lastEditedQueryLabelsIncludeAny: [],
            lastEditedQueryLabelsIncludeAll: [],
            lastEditedQueryLabelsExcludeAny: [],
            defaultPolicy: false,
            setLastEditedQueryName: jest.fn(),
            setLastEditedQueryDescription: jest.fn(),
            setLastEditedQueryBody: jest.fn(),
            setLastEditedQueryResolution: jest.fn(),
            setLastEditedQueryCritical: jest.fn(),
            setLastEditedQueryPlatform,
          },
          app: {
            currentUser: createMockUser(),
            isGlobalObserver: false,
            isGlobalAdmin: true,
            isGlobalMaintainer: false,
            isOnGlobalTeam: true,
            isPremiumTier: true,
            isSandboxMode: false,
            config: createMockConfig(),
          },
        },
      });

      const { user } = render(
        <PolicyForm
          {...defaultProps}
          policyIdForEdit={null}
          storedPolicy={undefined}
        />
      );

      await user.click(screen.getByRole("button", { name: "Save" }));
      await user.click(
        await screen.findByRole("checkbox", { name: /^Windows/ })
      );
      await user.click(screen.getByRole("button", { name: "Cancel" }));
      await user.click(screen.getByRole("button", { name: "Save" }));

      // A changed platformContext makes usePlatformSelector overwrite the
      // modal's seed, so it must carry the seed, not the stale selection.
      expect(setLastEditedQueryPlatform).toHaveBeenLastCalledWith("darwin");
      expect(
        await screen.findByRole("checkbox", { name: /^macOS/ })
      ).toBeChecked();
      expect(
        screen.getByRole("checkbox", { name: /^Windows/ })
      ).not.toBeChecked();
    });

    it("disables run button with tooltip when live queries are globally disabled", async () => {
      const render = createCustomRenderer({
        withBackendMock: true,
        context: {
          policy: {
            policyTeamId: undefined,
            lastEditedQueryId: mockPolicy.id,
            lastEditedQueryName: mockPolicy.name,
            lastEditedQueryDescription: mockPolicy.description,
            lastEditedQueryBody: mockPolicy.query,
            lastEditedQueryResolution: mockPolicy.resolution,
            lastEditedQueryCritical: mockPolicy.critical,
            lastEditedQueryPlatform: undefined, // missing policy platforms
            lastEditedQueryLabelsIncludeAny: [],
            lastEditedQueryLabelsIncludeAll: [],
            lastEditedQueryLabelsExcludeAny: [],
            defaultPolicy: false,
            setLastEditedQueryName: jest.fn(),
            setLastEditedQueryDescription: jest.fn(),
            setLastEditedQueryBody: jest.fn(),
            setLastEditedQueryResolution: jest.fn(),
            setLastEditedQueryCritical: jest.fn(),
            setLastEditedQueryPlatform: jest.fn(),
          },
          app: {
            currentUser: createMockUser(),
            isGlobalObserver: false,
            isGlobalAdmin: true,
            isGlobalMaintainer: false,
            isOnGlobalTeam: true,
            isPremiumTier: true,
            isSandboxMode: false,
            config: createMockConfig({
              server_settings: {
                ...createMockConfig().server_settings,
                live_reporting_disabled: true, // Live reports disabled
              },
            }),
          },
        },
      });

      const { user } = render(
        <PolicyForm
          router={createMockRouter()}
          teamIdForApi={3}
          policyIdForEdit={mockPolicy.id}
          showOpenSchemaActionText={false}
          storedPolicy={createMockPolicy()}
          isStoredPolicyLoading={false}
          isTeamObserver={false}
          isUpdatingPolicy={false}
          onCreatePolicy={jest.fn()}
          onOsqueryTableSelect={jest.fn()}
          goToSelectTargets={jest.fn()}
          onUpdate={jest.fn()}
          onOpenSchemaSidebar={jest.fn()}
          renderLiveQueryWarning={jest.fn()}
          backendValidators={{}}
          onClickAutofillDescription={jest.fn()}
          onClickAutofillResolution={jest.fn()}
          isFetchingAutofillDescription={false}
          isFetchingAutofillResolution={false}
          resetAiAutofillData={jest.fn()}
        />
      );

      expect(screen.getByRole("button", { name: "Run policy" })).toBeDisabled();

      await waitFor(() => {
        waitFor(() => {
          user.hover(screen.getByRole("button", { name: "Run policy" }));
        });

        expect(
          screen.getByText(/live reports are disabled/i)
        ).toBeInTheDocument();
      });
    });

    describe("target selector", () => {
      const render = createCustomRenderer({
        withBackendMock: true,
        context: {
          app: {
            currentUser: createMockUser(),
            currentTeam: createMockTeamSummary(),
            isGlobalObserver: false,
            isGlobalAdmin: true,
            isGlobalMaintainer: false,
            isOnGlobalTeam: true,
            isPremiumTier: true,
            isSandboxMode: false,
            config: createMockConfig(),
          },
          policy: {
            policyTeamId: undefined,
            lastEditedQueryId: mockPolicy.id,
            lastEditedQueryName: "sumthin sumthin",
            lastEditedQueryDescription: mockPolicy.description,
            lastEditedQueryBody: mockPolicy.query,
            lastEditedQueryResolution: mockPolicy.resolution,
            lastEditedQueryCritical: mockPolicy.critical,
            lastEditedQueryPlatform: "linux",
            lastEditedQueryLabelsIncludeAny: [],
            lastEditedQueryLabelsIncludeAll: [],
            lastEditedQueryLabelsExcludeAny: [],
            setLastEditedQueryName: jest.fn(),
            setLastEditedQueryDescription: jest.fn(),
            setLastEditedQueryBody: jest.fn(),
            setLastEditedQueryResolution: jest.fn(),
            setLastEditedQueryCritical: jest.fn(),
            setLastEditedQueryPlatform: jest.fn(),
          },
        },
      });

      it("should show the target selector in All hosts target mode when the query has no labels", async () => {
        render(<PolicyForm {...defaultProps} />);
        await waitFor(() => {
          expect(screen.getByLabelText("All hosts")).toBeInTheDocument();
          expect(screen.getByLabelText("Custom")).toBeInTheDocument();
          expect(screen.getByLabelText("All hosts")).toBeChecked();
        });
      });

      it("preloads Custom + the Exclude tab when the policy already excludes labels", async () => {
        const renderWithExcludeLabels = createCustomRenderer({
          withBackendMock: true,
          context: {
            app: {
              currentUser: createMockUser(),
              currentTeam: createMockTeamSummary(),
              isGlobalAdmin: true,
              isOnGlobalTeam: true,
              isPremiumTier: true,
              config: createMockConfig(),
            },
            policy: {
              policyTeamId: undefined,
              lastEditedQueryId: mockPolicy.id,
              lastEditedQueryName: "sumthin sumthin",
              lastEditedQueryDescription: mockPolicy.description,
              lastEditedQueryBody: mockPolicy.query,
              lastEditedQueryResolution: mockPolicy.resolution,
              lastEditedQueryCritical: mockPolicy.critical,
              lastEditedQueryPlatform: "linux",
              lastEditedQueryLabelsIncludeAny: [],
              lastEditedQueryLabelsIncludeAll: [],
              lastEditedQueryLabelsExcludeAny: [{ id: 2, name: "Fresh" }],
              lastEditedQueryLabelsExcludeAll: [],
              setLastEditedQueryName: jest.fn(),
              setLastEditedQueryDescription: jest.fn(),
              setLastEditedQueryBody: jest.fn(),
              setLastEditedQueryResolution: jest.fn(),
              setLastEditedQueryCritical: jest.fn(),
              setLastEditedQueryPlatform: jest.fn(),
            },
          },
        });

        renderWithExcludeLabels(<PolicyForm {...defaultProps} />);

        // Custom target is preselected because the policy has an exclude label.
        await waitFor(() => {
          expect(screen.getByLabelText("Custom")).toBeChecked();
        });

        // The excluded label round-trips into the Exclude tab as checked.
        await userEvent.click(screen.getByText("Exclude"));
        expect(
          await screen.findByRole("checkbox", { name: "Fresh" })
        ).toBeChecked();
      });

      it("surfaces an inline labels error on Save click in Custom target mode when no labels are selected", async () => {
        const onUpdate = jest.fn();
        render(<PolicyForm {...defaultProps} onUpdate={onUpdate} />);
        let allHosts;
        let custom;
        await waitFor(() => {
          allHosts = screen.getByLabelText("All hosts");
          custom = screen.getByLabelText("Custom");
          expect(allHosts).toBeInTheDocument();
          expect(custom).toBeInTheDocument();
        });
        custom && (await userEvent.click(custom));

        const saveButton = screen.getByRole("button", { name: "Save" });
        expect(saveButton).toBeEnabled();
        await userEvent.click(saveButton);

        expect(onUpdate).not.toHaveBeenCalled();
        expect(
          screen.getByText(/Select at least one label/)
        ).toBeInTheDocument();

        const funButton = await screen.findByRole("checkbox", { name: "Fun" });
        await userEvent.click(funButton);
        expect(
          screen.queryByText(/Select at least one label/)
        ).not.toBeInTheDocument();
      });

      it("should send labels when saving a new query in Custom target mode (include any)", async () => {
        const onUpdate = jest.fn();
        const props = { ...defaultProps, onUpdate };
        render(<PolicyForm {...props} />);
        await waitFor(() => {
          expect(screen.getByLabelText("All hosts")).toBeInTheDocument();
        });

        // Set a label.
        await userEvent.click(screen.getByLabelText("Custom"));
        await userEvent.click(
          await screen.findByRole("checkbox", {
            name: "Fun",
          })
        );

        const saveButton = screen.getByRole("button", { name: "Save" });
        expect(saveButton).toBeEnabled();
        await userEvent.click(saveButton);

        expect(onUpdate.mock.calls[0][0].labels_include_any).toEqual(["Fun"]);
        expect(onUpdate.mock.calls[0][0].labels_exclude_any).toEqual([]);
      });

      it("should send labels when saving a new query in Custom target mode (exclude any)", async () => {
        const onUpdate = jest.fn();
        const props = { ...defaultProps, onUpdate };
        render(<PolicyForm {...props} />);
        await waitFor(() => {
          expect(screen.getByLabelText("All hosts")).toBeInTheDocument();
        });

        // Switch to the Exclude tab and select a label there.
        await userEvent.click(screen.getByLabelText("Custom"));
        await userEvent.click(screen.getByText("Exclude"));
        await userEvent.click(
          await screen.findByRole("checkbox", {
            name: "Fun",
          })
        );

        const saveButton = screen.getByRole("button", { name: "Save" });
        expect(saveButton).toBeEnabled();
        await userEvent.click(saveButton);

        expect(onUpdate.mock.calls[0][0].labels_exclude_any).toEqual(["Fun"]);
        expect(onUpdate.mock.calls[0][0].labels_include_any).toEqual([]);
        expect(onUpdate.mock.calls[0][0].labels_include_all).toEqual([]);
      });

      it("should set labels_include_all when the include mode is All", async () => {
        const onUpdate = jest.fn();
        const props = { ...defaultProps, onUpdate };
        render(<PolicyForm {...props} />);
        await waitFor(() => {
          expect(screen.getByLabelText("All hosts")).toBeInTheDocument();
        });

        await userEvent.click(screen.getByLabelText("Custom"));
        // Include tab is the default; switch its mode to "All".
        await userEvent.click(screen.getByLabelText("All"));
        await userEvent.click(
          await screen.findByRole("checkbox", {
            name: "Fun",
          })
        );

        const saveButton = screen.getByRole("button", { name: "Save" });
        expect(saveButton).toBeEnabled();
        await userEvent.click(saveButton);

        expect(onUpdate.mock.calls[0][0].labels_include_all).toEqual(["Fun"]);
        expect(onUpdate.mock.calls[0][0].labels_include_any).toEqual([]);
        expect(onUpdate.mock.calls[0][0].labels_exclude_any).toEqual([]);
      });

      it("should send both include and exclude labels when both tabs have selections", async () => {
        const onUpdate = jest.fn();
        const props = { ...defaultProps, onUpdate };
        render(<PolicyForm {...props} />);
        await waitFor(() => {
          expect(screen.getByLabelText("All hosts")).toBeInTheDocument();
        });

        await userEvent.click(screen.getByLabelText("Custom"));
        // Include tab (default): select "Fun".
        await userEvent.click(
          await screen.findByRole("checkbox", { name: "Fun" })
        );
        // Exclude tab: select "Fresh".
        await userEvent.click(screen.getByText("Exclude"));
        await userEvent.click(
          await screen.findByRole("checkbox", { name: "Fresh" })
        );

        await userEvent.click(screen.getByRole("button", { name: "Save" }));

        const payload = onUpdate.mock.calls[0][0];
        expect(payload.labels_include_any).toEqual(["Fun"]);
        expect(payload.labels_exclude_any).toEqual(["Fresh"]);
      });

      it("should clear labels when saving a new query in All hosts target mode", async () => {
        const onUpdate = jest.fn();
        const props = { ...defaultProps, onUpdate };
        render(<PolicyForm {...props} />);
        await waitFor(() => {
          expect(screen.getByLabelText("All hosts")).toBeInTheDocument();
        });

        // Set a label.
        await userEvent.click(screen.getByLabelText("Custom"));
        await userEvent.click(
          await screen.findByRole("checkbox", {
            name: "Fun",
          })
        );

        await userEvent.click(screen.getByLabelText("All hosts"));

        const saveButton = screen.getByRole("button", { name: "Save" });
        expect(saveButton).toBeEnabled();
        await userEvent.click(saveButton);

        expect(onUpdate.mock.calls[0][0].labels_include_any).toEqual([]);
        expect(onUpdate.mock.calls[0][0].labels_exclude_any).toEqual([]);
        expect(onUpdate.mock.calls[0][0].labels_include_all).toEqual([]);
      });
    });

    describe("patch policy behavior", () => {
      const patchPolicy = createMockPolicy({
        type: "patch",
        platform: "darwin",
        patch_software: { name: "Firefox", software_title_id: 42 },
        install_software: undefined,
      });

      const patchPolicyProps = {
        ...defaultProps,
        storedPolicy: patchPolicy,
      };

      const renderPatchPolicy = createCustomRenderer({
        withBackendMock: true,
        context: {
          app: {
            currentUser: createMockUser(),
            isGlobalObserver: false,
            isGlobalAdmin: true,
            isGlobalMaintainer: false,
            isOnGlobalTeam: true,
            isPremiumTier: true,
            isSandboxMode: false,
            config: createMockConfig(),
          },
          policy: {
            policyTeamId: undefined,
            lastEditedQueryId: patchPolicy.id,
            lastEditedQueryName: patchPolicy.name,
            lastEditedQueryDescription: patchPolicy.description,
            lastEditedQueryBody: patchPolicy.query,
            lastEditedQueryResolution: patchPolicy.resolution,
            lastEditedQueryCritical: patchPolicy.critical,
            lastEditedQueryHidden: true,
            lastEditedQueryPlatform: patchPolicy.platform,
            lastEditedQueryLabelsIncludeAny: [],
            lastEditedQueryLabelsIncludeAll: [],
            lastEditedQueryLabelsExcludeAny: [],
            defaultPolicy: false,
            setLastEditedQueryName: jest.fn(),
            setLastEditedQueryDescription: jest.fn(),
            setLastEditedQueryBody: jest.fn(),
            setLastEditedQueryResolution: jest.fn(),
            setLastEditedQueryCritical: jest.fn(),
            setLastEditedQueryHidden: jest.fn(),
            setLastEditedQueryPlatform: jest.fn(),
          },
        },
      });

      it("hides platform selector", () => {
        renderPatchPolicy(<PolicyForm {...patchPolicyProps} />);
        expect(screen.queryByLabelText("macOS")).not.toBeInTheDocument();
        expect(screen.queryByLabelText("Windows")).not.toBeInTheDocument();
        expect(screen.queryByLabelText("Linux")).not.toBeInTheDocument();
      });

      it("hides target label selector", () => {
        renderPatchPolicy(<PolicyForm {...patchPolicyProps} />);
        expect(screen.queryByLabelText("All hosts")).not.toBeInTheDocument();
        expect(screen.queryByLabelText("Custom")).not.toBeInTheDocument();
      });

      it("selects Patch when app is closed from the stored policy flags", () => {
        renderPatchPolicy(
          <PolicyForm
            {...patchPolicyProps}
            storedPolicy={{
              ...patchPolicy,
              patch_when_closed: true,
              continuous_automations_enabled: true,
            }}
          />
        );

        expect(
          screen.getByRole("radio", { name: "Patch when app is closed" })
        ).toBeChecked();
      });

      it("selects Force patch from the stored policy flags", () => {
        renderPatchPolicy(
          <PolicyForm
            {...patchPolicyProps}
            storedPolicy={{
              ...patchPolicy,
              install_software: {
                name: "Firefox",
                software_title_id: 42,
              },
              patch_when_closed: false,
              continuous_automations_enabled: true,
            }}
          />
        );

        expect(
          screen.getByRole("radio", { name: "Force patch" })
        ).toBeChecked();
      });

      it("selects Force patch for a migrated attached policy without continuous automation", () => {
        renderPatchPolicy(
          <PolicyForm
            {...patchPolicyProps}
            storedPolicy={{
              ...patchPolicy,
              install_software: {
                name: "Firefox",
                software_title_id: 42,
              },
              patch_when_closed: false,
              continuous_automations_enabled: false,
            }}
          />
        );

        expect(
          screen.getByRole("radio", { name: "Force patch" })
        ).toBeChecked();
      });

      it("selects manual when continuous automation is on without install software", () => {
        renderPatchPolicy(
          <PolicyForm
            {...patchPolicyProps}
            storedPolicy={{
              ...patchPolicy,
              install_software: undefined,
              patch_when_closed: false,
              continuous_automations_enabled: true,
            }}
          />
        );

        expect(
          screen.getByRole("radio", { name: "End user initiated (manual)" })
        ).toBeChecked();
      });

      it("saves the selected patch option before automation configuration loads", async () => {
        jest
          .spyOn(teamsAPI, "load")
          .mockReturnValue(new Promise(() => undefined));
        const updatePolicySpy = jest
          .spyOn(policiesAPI, "update")
          .mockResolvedValue({} as never);
        const teamPatchPolicy = {
          ...patchPolicy,
          fleet_id: 1,
          patch_when_closed: false,
          continuous_automations_enabled: false,
        };
        const onUpdate = jest.fn().mockResolvedValue({});
        const { user } = renderPatchPolicy(
          <PolicyForm
            {...patchPolicyProps}
            storedPolicy={teamPatchPolicy}
            onUpdate={onUpdate}
          />
        );

        await user.click(screen.getByRole("radio", { name: "Force patch" }));
        await user.click(screen.getByRole("button", { name: "Save" }));

        // Clicking Force patch (re)defaults the end-user experience to
        // Deadline per the Figma dev note, so a user who flips the radio and
        // hits Save gets patch_deadline: true + continuous automations locked
        // on. This fallback path fires before the automations config loads;
        // the Patch radio click still has to carry the deadline flag through
        // the synthesized automations payload.
        await waitFor(() =>
          expect(updatePolicySpy).toHaveBeenCalledWith(teamPatchPolicy.id, {
            automation_type: "software",
            force_patch: false,
            patch_when_closed: false,
            notify_before_patching: false,
            patch_deadline: true,
            continuous_automations_enabled: true,
          })
        );
        expect(onUpdate).toHaveBeenCalledTimes(1);
      });

      it("keeps a manual patch policy's script before automation configuration loads", async () => {
        jest
          .spyOn(teamsAPI, "load")
          .mockReturnValue(new Promise(() => undefined));
        const updatePolicySpy = jest
          .spyOn(policiesAPI, "update")
          .mockResolvedValue({} as never);
        const teamPatchPolicy = {
          ...patchPolicy,
          fleet_id: 1,
          automation_type: "script" as const,
          run_script: { id: 1, name: "Rotate keys" },
          patch_when_closed: false,
          continuous_automations_enabled: true,
        };
        const onUpdate = jest.fn().mockResolvedValue({});
        const { user } = renderPatchPolicy(
          <PolicyForm
            {...patchPolicyProps}
            storedPolicy={teamPatchPolicy}
            onUpdate={onUpdate}
          />
        );

        await user.click(screen.getByRole("button", { name: "Save" }));

        await waitFor(() =>
          expect(updatePolicySpy).toHaveBeenCalledWith(teamPatchPolicy.id, {
            force_patch: false,
            patch_when_closed: false,
            notify_before_patching: false,
            patch_deadline: false,
          })
        );
      });

      it("saves Force patch with Deadline through the loaded automation configuration", async () => {
        jest.spyOn(teamsAPI, "load").mockResolvedValue({
          fleet: createMockTeam({ id: 1 }),
        } as never);
        const updatePolicySpy = jest
          .spyOn(policiesAPI, "update")
          .mockResolvedValue({} as never);
        const teamPatchPolicy = {
          ...patchPolicy,
          fleet_id: 1,
          patch_when_closed: false,
          continuous_automations_enabled: false,
        };
        const onUpdate = jest.fn().mockResolvedValue({});
        const { user } = renderPatchPolicy(
          <PolicyForm
            {...patchPolicyProps}
            teamIdForApi={1}
            storedPolicy={teamPatchPolicy}
            onUpdate={onUpdate}
          />
        );

        // The Automation dropdown renders once the configuration loads.
        await screen.findByRole("combobox", { name: "Automation" });
        await user.click(screen.getByRole("radio", { name: "Force patch" }));
        await user.click(screen.getByRole("button", { name: "Save" }));

        await waitFor(() =>
          expect(updatePolicySpy).toHaveBeenCalledWith(
            teamPatchPolicy.id,
            expect.objectContaining({
              patch_deadline: true,
              continuous_automations_enabled: true,
            })
          )
        );
      });

      it("shows Patch when app is closed (not Force + Notify) for a legacy policy with both flags set", () => {
        // Invariant violation guard: if a policy somehow stored both
        // patch_when_closed:true AND notify_before_patching:true, the radio
        // must show Patch when app is closed and the dropdown must be
        // hidden. Otherwise the notify state would leak the moment the
        // user picked Force patch.
        renderPatchPolicy(
          <PolicyForm
            {...patchPolicyProps}
            storedPolicy={{
              ...patchPolicy,
              install_software: {
                name: "Firefox",
                software_title_id: 42,
              },
              patch_when_closed: true,
              notify_before_patching: true,
              continuous_automations_enabled: true,
            }}
          />
        );

        expect(
          screen.getByRole("radio", { name: "Patch when app is closed" })
        ).toBeChecked();
        expect(
          screen.queryByRole("combobox", { name: /End user experience/i })
        ).not.toBeInTheDocument();
      });

      it("does not carry notify_before_patching for a Windows patch policy", async () => {
        const updatePolicySpy = jest
          .spyOn(policiesAPI, "update")
          .mockResolvedValue({} as never);
        const windowsPatchPolicy = {
          ...patchPolicy,
          fleet_id: 1,
          platform: "windows" as const,
          patch_when_closed: false,
          notify_before_patching: false,
          continuous_automations_enabled: false,
        };
        const onUpdate = jest.fn().mockResolvedValue({});
        const { user } = renderPatchPolicy(
          <PolicyForm
            {...patchPolicyProps}
            storedPolicy={windowsPatchPolicy}
            onUpdate={onUpdate}
          />
        );

        await user.click(screen.getByRole("radio", { name: "Force patch" }));
        await user.click(screen.getByRole("button", { name: "Save" }));

        await waitFor(() =>
          expect(updatePolicySpy).toHaveBeenCalledWith(
            windowsPatchPolicy.id,
            expect.objectContaining({
              notify_before_patching: false,
              continuous_automations_enabled: false,
            })
          )
        );
        // Dropdown never renders for a Windows patch policy.
        expect(
          screen.queryByRole("combobox", { name: /End user experience/i })
        ).not.toBeInTheDocument();
      });

      it("selects End user initiated when both stored policy flags are false", () => {
        renderPatchPolicy(
          <PolicyForm
            {...patchPolicyProps}
            storedPolicy={{
              ...patchPolicy,
              patch_when_closed: false,
              continuous_automations_enabled: false,
            }}
          />
        );

        expect(
          screen.getByRole("radio", {
            name: "End user initiated (manual)",
          })
        ).toBeChecked();
      });

      it("offers Hide from end user for patch policies", async () => {
        renderPatchPolicy(<PolicyForm {...patchPolicyProps} />);

        const hiddenCheckbox = await screen.findByRole("checkbox", {
          name: "hidden-policy",
        });
        expect(hiddenCheckbox).toBeChecked();
        expect(hiddenCheckbox).toHaveAttribute("aria-disabled", "false");
      });

      it("sends the conditional access disable together with hidden for a patch policy", async () => {
        jest.spyOn(teamsAPI, "load").mockResolvedValue({
          fleet: {
            ...createMockTeam({ id: 2 }),
            integrations: {
              jira: [],
              zendesk: [],
              conditional_access_enabled: true,
            },
          },
        } as never);
        jest.spyOn(policiesAPI, "update").mockResolvedValue({} as never);
        const onUpdate = jest.fn().mockResolvedValue({});

        const { user } = renderPatchPolicy(
          <PolicyForm
            {...patchPolicyProps}
            teamIdForApi={2}
            storedPolicy={{
              ...patchPolicy,
              fleet_id: 2,
              automation_type: "conditional_access",
            }}
            onUpdate={onUpdate}
          />
        );

        await screen.findByText("Conditional access");
        await selectAutomation(user, "None");
        await user.click(screen.getByRole("button", { name: "Save" }));

        await waitFor(() => expect(onUpdate).toHaveBeenCalledTimes(1));
        expect(onUpdate.mock.calls[0][0]).toMatchObject({
          hidden: true,
          automation_type: null,
        });
      });

      it("submits only editable fields on save", async () => {
        const onUpdate = jest.fn();
        renderPatchPolicy(
          <PolicyForm {...patchPolicyProps} onUpdate={onUpdate} />
        );

        const saveButton = await screen.findByRole("button", { name: "Save" });
        await userEvent.click(saveButton);

        expect(onUpdate).toHaveBeenCalledTimes(1);
        const payload = onUpdate.mock.calls[0][0];
        expect(payload).toHaveProperty("name");
        expect(payload).toHaveProperty("description");
        expect(payload).toHaveProperty("resolution");
        expect(payload).toHaveProperty("critical");
        expect(payload).toHaveProperty("hidden", true);
        expect(payload).not.toHaveProperty("query");
        expect(payload).not.toHaveProperty("platform");
        expect(payload).not.toHaveProperty("labels_include_any");
      });

      it("hides the legacy Add automation CTA because the Patch radios own install automation", async () => {
        renderPatchPolicy(<PolicyForm {...patchPolicyProps} />);
        await waitFor(() => {
          expect(
            screen.getByRole("radio", { name: "End user initiated (manual)" })
          ).toBeInTheDocument();
        });
        expect(
          screen.queryByText(/Automatically patch Firefox/)
        ).not.toBeInTheDocument();
        expect(screen.queryByText(/Add automation/)).not.toBeInTheDocument();
      });

      it("hides 'Add automation' CTA when automation already exists", async () => {
        const automatedPatchPolicy = createMockPolicy({
          type: "patch",
          platform: "darwin",
          patch_software: { name: "Firefox", software_title_id: 42 },
          install_software: { name: "Firefox", software_title_id: 42 },
        });
        renderPatchPolicy(
          <PolicyForm
            {...patchPolicyProps}
            storedPolicy={automatedPatchPolicy}
          />
        );

        // Wait for the component to fully render, then assert CTA is absent
        await waitFor(() => {
          expect(
            screen.getByRole("button", { name: "Save" })
          ).toBeInTheDocument();
        });
        expect(screen.queryByText(/Add automation/)).not.toBeInTheDocument();
      });
    });
  });

  describe("renderPolicyFleetName", () => {
    it("does not render anything on free tier", () => {
      const render = createCustomRenderer({
        withBackendMock: true,
        context: {
          app: {
            currentUser: createMockUser(),
            currentTeam: createMockTeamSummary(),
            isGlobalObserver: false,
            isGlobalAdmin: true,
            isGlobalMaintainer: false,
            isOnGlobalTeam: true,
            isPremiumTier: false,
            isSandboxMode: false,
            isFreeTier: true,
            config: createMockConfig(),
          },
          policy: {
            policyTeamId: undefined,
            lastEditedQueryId: mockPolicy.id,
            lastEditedQueryName: mockPolicy.name,
            lastEditedQueryDescription: mockPolicy.description,
            lastEditedQueryBody: mockPolicy.query,
            lastEditedQueryResolution: mockPolicy.resolution,
            lastEditedQueryCritical: mockPolicy.critical,
            lastEditedQueryPlatform: mockPolicy.platform,
            lastEditedQueryLabelsIncludeAny: [],
            lastEditedQueryLabelsIncludeAll: [],
            lastEditedQueryLabelsExcludeAny: [],
            defaultPolicy: false,
            setLastEditedQueryName: jest.fn(),
            setLastEditedQueryDescription: jest.fn(),
            setLastEditedQueryBody: jest.fn(),
            setLastEditedQueryResolution: jest.fn(),
            setLastEditedQueryCritical: jest.fn(),
            setLastEditedQueryPlatform: jest.fn(),
          },
        },
      });

      render(<PolicyForm {...defaultProps} />);

      expect(screen.queryByText(/policy for/i)).not.toBeInTheDocument();
    });

    it("shows 'Editing policy' when existing policy and user has save permissions", () => {
      const render = createCustomRenderer({
        withBackendMock: true,
        context: {
          app: {
            currentUser: createMockUser(),
            currentTeam: createMockTeamSummary(),
            isGlobalObserver: false,
            isGlobalAdmin: true, // has save perms
            isGlobalMaintainer: false,
            isTeamMaintainerOrTeamAdmin: false,
            isOnGlobalTeam: true,
            isPremiumTier: true,
            isSandboxMode: false,
            isFreeTier: false,
            config: createMockConfig(),
          },
          policy: {
            policyTeamId: undefined,
            lastEditedQueryId: mockPolicy.id,
            lastEditedQueryName: mockPolicy.name,
            lastEditedQueryDescription: mockPolicy.description,
            lastEditedQueryBody: mockPolicy.query,
            lastEditedQueryResolution: mockPolicy.resolution,
            lastEditedQueryCritical: mockPolicy.critical,
            lastEditedQueryPlatform: mockPolicy.platform,
            lastEditedQueryLabelsIncludeAny: [],
            lastEditedQueryLabelsIncludeAll: [],
            lastEditedQueryLabelsExcludeAny: [],
            defaultPolicy: false,
            setLastEditedQueryName: jest.fn(),
            setLastEditedQueryDescription: jest.fn(),
            setLastEditedQueryBody: jest.fn(),
            setLastEditedQueryResolution: jest.fn(),
            setLastEditedQueryCritical: jest.fn(),
            setLastEditedQueryPlatform: jest.fn(),
          },
        },
      });

      render(
        <PolicyForm
          {...defaultProps}
          storedPolicy={createMockPolicy({
            name: "Foo",
            fleet_id: createMockTeamSummary().id,
          })}
        />
      );

      expect(screen.getByText(/Editing policy for/i)).toBeInTheDocument();
      expect(
        screen.getByText(createMockTeamSummary().name)
      ).toBeInTheDocument();
    });

    it("shows 'Editing policy for All fleets' when editing an inherited (global) policy from a team's view", () => {
      const render = createCustomRenderer({
        withBackendMock: true,
        context: {
          app: {
            currentUser: createMockUser(),
            // currentTeam reflects the URL (the team whose policy list the
            // user came from), not the policy's true Fleet.
            currentTeam: createMockTeamSummary(),
            isGlobalObserver: false,
            isGlobalAdmin: true,
            isGlobalMaintainer: false,
            isTeamMaintainerOrTeamAdmin: false,
            isOnGlobalTeam: true,
            isPremiumTier: true,
            isSandboxMode: false,
            isFreeTier: false,
            config: createMockConfig(),
          },
          policy: {
            policyTeamId: undefined,
            lastEditedQueryId: mockPolicy.id,
            lastEditedQueryName: mockPolicy.name,
            lastEditedQueryDescription: mockPolicy.description,
            lastEditedQueryBody: mockPolicy.query,
            lastEditedQueryResolution: mockPolicy.resolution,
            lastEditedQueryCritical: mockPolicy.critical,
            lastEditedQueryPlatform: mockPolicy.platform,
            lastEditedQueryLabelsIncludeAny: [],
            lastEditedQueryLabelsIncludeAll: [],
            lastEditedQueryLabelsExcludeAny: [],
            defaultPolicy: false,
            setLastEditedQueryName: jest.fn(),
            setLastEditedQueryDescription: jest.fn(),
            setLastEditedQueryBody: jest.fn(),
            setLastEditedQueryResolution: jest.fn(),
            setLastEditedQueryCritical: jest.fn(),
            setLastEditedQueryPlatform: jest.fn(),
          },
        },
      });

      // The stored policy is global (fleet_id === null) — the form must show
      // "All fleets", not the URL team's name.
      render(
        <PolicyForm
          {...defaultProps}
          storedPolicy={createMockPolicy({ name: "Foo", fleet_id: null })}
        />
      );

      expect(screen.getByText(/Editing policy for/i)).toBeInTheDocument();
      expect(screen.getByText("All fleets")).toBeInTheDocument();
      expect(
        screen.queryByText(createMockTeamSummary().name)
      ).not.toBeInTheDocument();
    });

    it("shows 'Creating a new policy' when there is no existing policy", () => {
      const render = createCustomRenderer({
        withBackendMock: true,
        context: {
          app: {
            currentUser: createMockUser(),
            currentTeam: createMockTeamSummary(),
            isGlobalObserver: false,
            isGlobalAdmin: true,
            isGlobalMaintainer: false,
            isTeamMaintainerOrTeamAdmin: false,
            isOnGlobalTeam: true,
            isPremiumTier: true,
            isSandboxMode: false,
            isFreeTier: false,
            config: createMockConfig(),
          },
          policy: {
            policyTeamId: undefined,
            lastEditedQueryId: null,
            lastEditedQueryName: "",
            lastEditedQueryDescription: "",
            lastEditedQueryBody: "",
            lastEditedQueryResolution: "",
            lastEditedQueryCritical: false,
            lastEditedQueryPlatform: undefined,
            lastEditedQueryLabelsIncludeAny: [],
            lastEditedQueryLabelsIncludeAll: [],
            lastEditedQueryLabelsExcludeAny: [],
            defaultPolicy: false,
            setLastEditedQueryName: jest.fn(),
            setLastEditedQueryDescription: jest.fn(),
            setLastEditedQueryBody: jest.fn(),
            setLastEditedQueryResolution: jest.fn(),
            setLastEditedQueryCritical: jest.fn(),
            setLastEditedQueryPlatform: jest.fn(),
          },
        },
      });

      render(
        <PolicyForm
          {...defaultProps}
          policyIdForEdit={null}
          storedPolicy={undefined}
        />
      );

      expect(
        screen.getByText(/Creating a new policy for/i)
      ).toBeInTheDocument();
      expect(
        screen.getByText(createMockTeamSummary().name)
      ).toBeInTheDocument();
    });
  });
});
