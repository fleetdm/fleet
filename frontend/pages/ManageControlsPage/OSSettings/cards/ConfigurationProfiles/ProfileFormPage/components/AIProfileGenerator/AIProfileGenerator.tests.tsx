import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import React from "react";

import createMockConfig from "__mocks__/configMock";
import { createMockLabel } from "__mocks__/labelsMock";
import createMockUser from "__mocks__/userMock";
import autofillAPI, {
  IAutofillConfigProfileContentResponse,
  IAutofillConfigProfileNameDescriptionResponse,
} from "services/entities/autofill";
import labelsAPI from "services/entities/labels";
import mdmAPI from "services/entities/mdm";
import { createCustomRenderer, createMockRouter } from "test/test-utils";

import AIProfileGenerator from "./AIProfileGenerator";
import { GENERATION_TIMEOUT_MS, READING_STEP_MS } from "./useProfileGeneration";

// Ace doesn't render under jsdom; a textarea with the same name and help
// text stands in, as in ProfileFormPage.tests.
jest.mock("components/Editor", () => ({
  __esModule: true,
  default: ({
    label,
    ariaLabel,
    helpText,
    value,
    onChange,
  }: {
    label?: string;
    ariaLabel?: string;
    helpText?: React.ReactNode;
    value?: string;
    onChange?: (value: string) => void;
  }) => (
    <div>
      {label && <div>{label}</div>}
      <textarea
        aria-label={ariaLabel ?? label}
        value={value}
        onChange={(e) => onChange?.(e.target.value)}
      />
      {helpText && <div>{helpText}</div>}
    </div>
  ),
}));

const MOBILECONFIG = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>PayloadDisplayName</key><string>AirDrop Disabled</string></dict></plist>`;

const MOBILECONFIG_RESPONSE: IAutofillConfigProfileContentResponse = {
  type: "mobileconfig",
  name: "AirDrop Disabled",
  content: MOBILECONFIG,
  delivery_notes: "",
};

const DECLARATION_RESPONSE: IAutofillConfigProfileContentResponse = {
  type: "declaration",
  name: null,
  content: `{"Type":"com.apple.configuration.passcode.settings"}`,
  delivery_notes: "",
};

const NAME_DESCRIPTION: IAutofillConfigProfileNameDescriptionResponse = {
  name: "Disable AirDrop on Macs",
  description: "Sets `allowAirDrop` to `false`.",
};

interface IDeferred<T> {
  promise: Promise<T>;
  resolve: (value: T) => void;
  reject: (reason: unknown) => void;
}

function deferred<T>(): IDeferred<T> {
  let resolve!: (value: T) => void;
  let reject!: (reason: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

const apiError = (name: string, reason: string) => ({
  status: 422,
  data: { message: "Couldn't generate", errors: [{ name, reason }] },
});

const limitError = (retryAfter?: string, limit = 15) => ({
  status: 429,
  headers: retryAfter ? { "retry-after": retryAfter } : {},
  data: {
    message: "Too many requests",
    errors: [{ name: "base", reason: "Profile generation limit reached." }],
    limit,
  },
});

const appleOnly = {
  ...createMockConfig().mdm,
  enabled_and_configured: true,
  windows_mdm_enabled: false,
};

const APPLE_OPTION = "Apple (macOS, iOS, iPadOS, tvOS)";

const MANUAL_LOCATION = {
  pathname: "/controls/os-settings/configuration-profiles/new/manual",
  query: { fleet_id: 2 },
};

const renderGenerator = ({
  isPremiumTier = true,
  teamId = 2,
  mdm = appleOnly,
  defaultPlatform,
}: {
  isPremiumTier?: boolean;
  teamId?: number;
  mdm?: typeof appleOnly;
  defaultPlatform?: string;
} = {}) => {
  const router = createMockRouter();
  const render = createCustomRenderer({
    withBackendMock: true,
    context: {
      app: {
        isPremiumTier,
        isGlobalAdmin: true,
        currentUser: createMockUser(),
        config: createMockConfig({ mdm }),
      },
    },
  });
  const results = render(
    <AIProfileGenerator
      router={router}
      teamId={teamId}
      teamName="Workstations"
      isPremiumTier={isPremiumTier}
      gitOpsModeEnabled={false}
      listPath="/controls/os-settings/configuration-profiles?fleet_id=2"
      manualLocation={MANUAL_LOCATION}
      defaultPlatform={defaultPlatform}
    />
  );
  return { ...results, router };
};

const typeInstructions = (value: string) =>
  fireEvent.change(screen.getByRole("textbox", { name: "Instructions" }), {
    target: { value },
  });

const clickGenerate = () =>
  fireEvent.click(screen.getByRole("button", { name: "Generate profile" }));

describe("AIProfileGenerator", () => {
  let nameDescription: IDeferred<IAutofillConfigProfileNameDescriptionResponse>;
  let content: IDeferred<IAutofillConfigProfileContentResponse>;

  beforeEach(() => {
    nameDescription = deferred();
    content = deferred();
    jest
      .spyOn(autofillAPI, "getConfigProfileNameDescription")
      .mockImplementation(() => nameDescription.promise);
    jest
      .spyOn(autofillAPI, "getConfigProfileContent")
      .mockImplementation(() => content.promise);
    jest.spyOn(labelsAPI, "summary").mockResolvedValue({ labels: [] });
    jest
      .spyOn(mdmAPI, "uploadProfile")
      .mockResolvedValue({ profile_uuid: "a-new" });
  });

  afterEach(() => {
    jest.useRealTimers();
    jest.restoreAllMocks();
  });

  it("moves the button left of the instructions' scroll bar when one shows", () => {
    // jsdom has no layout: give the instructions a 15px scroll bar.
    jest
      .spyOn(HTMLElement.prototype, "offsetWidth", "get")
      .mockImplementation(function width(this: HTMLElement) {
        return this.tagName === "TEXTAREA" ? 515 : 32;
      });
    jest
      .spyOn(HTMLElement.prototype, "clientWidth", "get")
      .mockImplementation(function width(this: HTMLElement) {
        return this.tagName === "TEXTAREA" ? 500 : 32;
      });
    renderGenerator();
    const box = screen.getByRole("textbox", { name: "Instructions" })
      .parentElement as HTMLElement;
    expect(box.style.getPropertyValue("--prompt-scrollbar-width")).toBe("15px");
    expect(box.style.getPropertyValue("--prompt-action-width")).toBe("32px");
  });

  it("offers only the platforms whose MDM is on", async () => {
    const { user } = renderGenerator();
    expect(screen.getByText(APPLE_OPTION)).toBeInTheDocument();
    await user.click(screen.getByRole("combobox"));
    expect(screen.queryByText("Windows")).not.toBeInTheDocument();
  });

  it("offers Windows when Windows MDM is on", async () => {
    const { user } = renderGenerator({
      mdm: { ...appleOnly, windows_mdm_enabled: true },
    });
    await user.click(screen.getByRole("combobox"));
    expect(screen.getByText("Windows")).toBeInTheDocument();
  });

  it("preselects the platform from the default when its MDM is on", () => {
    renderGenerator({
      mdm: { ...appleOnly, windows_mdm_enabled: true },
      defaultPlatform: "windows",
    });
    expect(screen.getByText("Windows")).toBeInTheDocument();
    expect(screen.queryByText(APPLE_OPTION)).not.toBeInTheDocument();
  });

  it("falls back to the first platform when the default's MDM is off", () => {
    renderGenerator({ defaultPlatform: "windows" });
    expect(screen.getByText(APPLE_OPTION)).toBeInTheDocument();
  });

  it("names the fleet the profile is added to", () => {
    renderGenerator();
    expect(screen.getByText("Workstations")).toBeInTheDocument();
  });

  it("keeps Generate disabled until there are instructions, and past 2,000 characters", async () => {
    const { user } = renderGenerator();
    const generate = screen.getByRole("button", { name: "Generate profile" });
    expect(generate).toBeDisabled();
    await user.hover(generate);
    expect(
      await screen.findByText("Write instructions to generate a profile")
    ).toBeInTheDocument();

    typeInstructions("Turn off AirDrop");
    expect(generate).toBeEnabled();

    // counted in characters, as the API counts them
    typeInstructions("😀".repeat(2000));
    expect(generate).toBeEnabled();
    typeInstructions("😀".repeat(2001));
    expect(generate).toBeDisabled();
    await user.hover(generate);
    expect(
      await screen.findByText("You have exceeded the 2000 character limit.")
    ).toBeInTheDocument();
    expect(autofillAPI.getConfigProfileContent).not.toHaveBeenCalled();
  });

  it("sends both requests with the fleet, trimmed, and shows the progress", async () => {
    jest.useFakeTimers();
    renderGenerator();
    typeInstructions("  Turn off AirDrop  ");
    clickGenerate();

    expect(autofillAPI.getConfigProfileNameDescription).toHaveBeenCalledWith(
      expect.objectContaining({
        instructions: "Turn off AirDrop",
        platform: "apple",
      })
    );
    expect(autofillAPI.getConfigProfileContent).toHaveBeenCalledWith(
      expect.objectContaining({
        instructions: "Turn off AirDrop",
        platform: "apple",
        fleetId: 2,
      })
    );
    expect(screen.getByText("Reading request")).toBeInTheDocument();
    expect(screen.getByTestId("name-placeholder")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Stop" })).toBeInTheDocument();

    act(() => jest.advanceTimersByTime(READING_STEP_MS));
    expect(screen.getByText("Drafting name and summary")).toBeInTheDocument();

    await act(async () => nameDescription.resolve(NAME_DESCRIPTION));
    expect(
      screen.getByText("Writing and validating profile")
    ).toBeInTheDocument();
    expect(
      screen.getByRole("heading", { name: "Disable AirDrop on Macs" })
    ).toBeInTheDocument();
    expect(screen.getByTestId("editor-placeholder")).toBeInTheDocument();
  });

  it.each([
    ["Unassigned", { teamId: 0 }],
    ["Free", { isPremiumTier: false }],
  ])("leaves the fleet out on %s", (_, options) => {
    renderGenerator(options);
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    expect(
      jest.mocked(autofillAPI.getConfigProfileContent).mock.calls[0][0].fleetId
    ).toBeUndefined();
  });

  it("shows a .mobileconfig that arrives first with its own name, and fills only the summary later", async () => {
    renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();

    await act(async () => content.resolve(MOBILECONFIG_RESPONSE));
    expect(
      screen.getByRole("heading", { name: "AirDrop Disabled" })
    ).toBeInTheDocument();
    expect(screen.getByLabelText("Profile contents")).toHaveValue(MOBILECONFIG);
    expect(screen.getByTestId("description-placeholder")).toBeInTheDocument();
    expect(
      screen.getByText(
        "AI can make mistakes. Please double-check before you proceed."
      )
    ).toBeInTheDocument();

    await act(async () => nameDescription.resolve(NAME_DESCRIPTION));
    expect(
      screen.getByRole("heading", { name: "AirDrop Disabled" })
    ).toBeInTheDocument();
    expect(screen.getByText("allowAirDrop")).toBeInTheDocument();
  });

  it("replaces the generated title with the .mobileconfig's name unless it was edited", async () => {
    renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await act(async () => nameDescription.resolve(NAME_DESCRIPTION));

    fireEvent.click(screen.getByRole("button", { name: "Edit name" }));
    const field = screen.getByRole("textbox", { name: "Name" });
    fireEvent.change(field, { target: { value: "My AirDrop profile" } });
    fireEvent.keyDown(field, { key: "Enter" });

    await act(async () => content.resolve(MOBILECONFIG_RESPONSE));
    expect(
      screen.getByRole("heading", { name: "My AirDrop profile" })
    ).toBeInTheDocument();
  });

  it("uses the generated title for a declaration, which has no name", async () => {
    renderGenerator();
    typeInstructions("Require a passcode");
    clickGenerate();
    await act(async () => nameDescription.resolve(NAME_DESCRIPTION));
    await act(async () => content.resolve(DECLARATION_RESPONSE));
    expect(
      screen.getByRole("heading", { name: "Disable AirDrop on Macs" })
    ).toBeInTheDocument();
    expect(screen.getByText("Declaration (DDM)")).toBeInTheDocument();
  });

  it("leaves a declaration's fields empty when the name request fails", async () => {
    renderGenerator();
    typeInstructions("Require a passcode");
    clickGenerate();
    await act(async () => nameDescription.reject(apiError("base", "x")));
    await act(async () => content.resolve(DECLARATION_RESPONSE));
    expect(screen.getByRole("textbox", { name: "Name" })).toHaveValue("");
    expect(screen.getByRole("textbox", { name: "Description" })).toHaveValue(
      ""
    );
  });

  it("keeps a .mobileconfig's own name when the name request fails", async () => {
    renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await act(async () => nameDescription.reject(apiError("base", "x")));
    await act(async () => content.resolve(MOBILECONFIG_RESPONSE));
    expect(
      screen.getByRole("heading", { name: "AirDrop Disabled" })
    ).toBeInTheDocument();
    expect(screen.getByRole("textbox", { name: "Description" })).toHaveValue(
      ""
    );
  });

  it("adds the reviewed profile with the generated name, description and type", async () => {
    const { user } = renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await act(async () => nameDescription.resolve(NAME_DESCRIPTION));
    await act(async () => content.resolve(MOBILECONFIG_RESPONSE));

    await user.click(screen.getByRole("button", { name: "Add profile" }));
    await waitFor(() => expect(mdmAPI.uploadProfile).toHaveBeenCalledTimes(1));
    const args = jest.mocked(mdmAPI.uploadProfile).mock.calls[0][0];
    expect(args.name).toBe("AirDrop Disabled");
    expect(args.description).toBe("Sets `allowAirDrop` to `false`.");
    expect(args.teamId).toBe(2);
    expect(args.file.name).toMatch(/\.mobileconfig$/);
  });

  it("adds a generated profile the contents alone wouldn't type, going by the API's type", async () => {
    const { user } = renderGenerator();
    typeInstructions("Require a passcode");
    clickGenerate();
    await act(async () => nameDescription.resolve(NAME_DESCRIPTION));
    await act(async () =>
      content.resolve({
        ...DECLARATION_RESPONSE,
        // a secret placeholder makes it unparseable JSON
        content: `{"Type": "com.apple.configuration.passcode.settings", $FLEET_VAR_X}`,
      })
    );
    await user.click(screen.getByRole("button", { name: "Add profile" }));
    await waitFor(() => expect(mdmAPI.uploadProfile).toHaveBeenCalledTimes(1));
    expect(
      jest.mocked(mdmAPI.uploadProfile).mock.calls[0][0].file.name
    ).toMatch(/\.json$/);
  });

  it("keeps a title still being edited when the profile arrives", async () => {
    renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await act(async () => nameDescription.resolve(NAME_DESCRIPTION));

    fireEvent.click(screen.getByRole("button", { name: "Edit name" }));
    fireEvent.change(screen.getByRole("textbox", { name: "Name" }), {
      target: { value: "My AirDrop profile" },
    });
    // no blur or Enter before the profile replaces the view
    await act(async () => content.resolve(MOBILECONFIG_RESPONSE));
    expect(
      screen.getByRole("heading", { name: "My AirDrop profile" })
    ).toBeInTheDocument();
  });

  it("leaves Create manually out of the result, and disables Retry while saving", async () => {
    const { user, router } = renderGenerator();
    const upload = deferred<{ profile_uuid: string }>();
    jest.mocked(mdmAPI.uploadProfile).mockImplementation(() => upload.promise);
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await act(async () => nameDescription.resolve(NAME_DESCRIPTION));
    await act(async () => content.resolve(MOBILECONFIG_RESPONSE));

    expect(screen.getByRole("button", { name: "Retry" })).toBeEnabled();
    // per the design, only the instructions offer it
    expect(
      screen.queryByRole("link", { name: "Create manually" })
    ).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Add profile" }));
    expect(screen.getByRole("button", { name: "Retry" })).toBeDisabled();
    expect(router.push).not.toHaveBeenCalled();
    await act(async () => upload.resolve({ profile_uuid: "a-new" }));
  });

  it("keeps Add profile disabled until a declaration's name and summary arrive", async () => {
    renderGenerator();
    typeInstructions("Require a passcode");
    clickGenerate();
    await act(async () => content.resolve(DECLARATION_RESPONSE));
    expect(screen.getByRole("button", { name: "Add profile" })).toBeDisabled();

    await act(async () => nameDescription.resolve(NAME_DESCRIPTION));
    expect(screen.getByRole("button", { name: "Add profile" })).toBeEnabled();
  });

  it("enables Add profile when the name request fails", async () => {
    renderGenerator();
    typeInstructions("Require a passcode");
    clickGenerate();
    await act(async () => content.resolve(DECLARATION_RESPONSE));
    await act(async () => nameDescription.reject(apiError("base", "x")));
    expect(screen.getByRole("button", { name: "Add profile" })).toBeEnabled();
  });

  it("shows the profile's delivery notes in a banner above the profile", async () => {
    const notes =
      "Replace CodeRequirement with the output of codesign -dr - /opt/homebrew/bin/restic.";
    renderGenerator();
    typeInstructions("Give restic Full Disk Access");
    clickGenerate();
    await act(async () => nameDescription.resolve(NAME_DESCRIPTION));
    await act(async () =>
      content.resolve({ ...MOBILECONFIG_RESPONSE, delivery_notes: notes })
    );

    const banner = screen.getByRole("note");
    expect(banner).toHaveTextContent(notes);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(
      banner.compareDocumentPosition(screen.getByLabelText("Profile contents"))
    ).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
  });

  it("shows no delivery notes banner when the notes are blank", async () => {
    renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await act(async () => nameDescription.resolve(NAME_DESCRIPTION));
    await act(async () =>
      content.resolve({ ...MOBILECONFIG_RESPONSE, delivery_notes: " \n" })
    );
    expect(screen.getByLabelText("Profile contents")).toHaveValue(MOBILECONFIG);
    expect(screen.queryByRole("note")).not.toBeInTheDocument();
  });

  it.each([
    "Disk encryption is already enforced. Turn off disk encryption enforcement first.",
    "Disk encryption key escrow is already turned on. Turn off disk encryption key escrow first.",
    // Fleet Free, for a FileVault or BitLocker profile
    "Requires Fleet Premium license",
  ])("shows the server's disk encryption decline: %s", async (reason) => {
    renderGenerator();
    typeInstructions("Require FileVault");
    clickGenerate();
    await act(async () =>
      content.reject(apiError("natural_language_instructions", reason))
    );
    expect(screen.getByRole("alert")).toHaveTextContent(
      `Your request could not be processed. ${reason} Learn more about OS settings`
    );
  });

  it("shows a decline with its reason and a link, and keeps the instructions", async () => {
    renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await act(async () => nameDescription.resolve(NAME_DESCRIPTION));
    await act(async () =>
      content.reject(
        apiError("natural_language_instructions", "AirDrop is a macOS feature.")
      )
    );
    expect(
      screen.getByText(
        /Your request could not be processed. AirDrop is a macOS feature./
      )
    ).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: /Learn more about OS settings/ })
    ).toHaveAttribute("href", "https://fleetdm.com/os-settings");
    expect(screen.getByRole("textbox", { name: "Instructions" })).toHaveValue(
      "Turn off AirDrop"
    );
    // the name shown while generating is discarded
    expect(
      screen.queryByText("Disable AirDrop on Macs")
    ).not.toBeInTheDocument();
  });

  it("shows any other failure in the generic banner", async () => {
    renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await act(async () =>
      content.reject(apiError("base", "The AI service is unavailable."))
    );
    expect(
      screen.getByText(
        "Couldn't generate configuration profile. The AI service is unavailable. Please try again, or create your profile manually."
      )
    ).toBeInTheDocument();
  });

  it.each([
    [
      "Your AI provider's API key isn't valid.",
      "Couldn't generate profile. Your AI provider's API key isn't valid. Check your AI provider settings in Organization settings > AI and MCP.",
    ],
    [
      "Your AI provider account has no available credits.",
      "Couldn't generate profile. Your AI provider account has no available credits. Add credits in your provider's console.",
    ],
    [
      "Couldn't connect to your AI provider.",
      "Couldn't generate profile. Couldn't connect to your AI provider. Please try again later.",
    ],
    [
      "Your AI provider is rate limiting requests.",
      "Couldn't generate profile. Your AI provider is rate limiting requests. Please try again later.",
    ],
    [
      "The model wasn't found.",
      "Couldn't generate profile. The model wasn't found. Check your AI provider settings in Organization settings > AI and MCP.",
    ],
  ])("shows the provider banner for %p", async (reason, want) => {
    renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await act(async () => content.reject(apiError("ai_provider", reason)));
    expect(screen.getByRole("alert")).toHaveTextContent(want);
  });

  it("shows the provider banner when only the name request fails at the provider, and clears the name", async () => {
    renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await act(async () =>
      nameDescription.reject(apiError("ai_provider", "The model wasn't found."))
    );
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    expect(screen.getByRole("alert")).toHaveTextContent(
      "Couldn't generate profile. The model wasn't found."
    );
  });

  it("shows an unknown provider reason as the server sent it", async () => {
    renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await act(async () =>
      content.reject(apiError("ai_provider", "Something new happened."))
    );
    expect(screen.getByRole("alert")).toHaveTextContent(
      "Couldn't generate profile. Something new happened."
    );
  });

  it("shows the limit banner with the days until it resets and disables Generate", async () => {
    const { user } = renderGenerator({ isPremiumTier: false });
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await act(async () => content.reject(limitError("2505600")));
    expect(screen.getByRole("alert")).toHaveTextContent(
      "You have reached the monthly 15 prompt limit. Try again in 29 days, or use your own AI. Learn how"
    );
    const learnHow = screen.getByRole("link", { name: /Learn how/ });
    expect(learnHow).toHaveAttribute(
      "href",
      "https://fleetdm.com/learn-more-about/build-configuration-profiles-with-ai"
    );
    expect(learnHow).toHaveAttribute("target", "_blank");
    expect(
      screen.queryByRole("link", { name: /Fleet Premium/ })
    ).not.toBeInTheDocument();
    // editing doesn't lift the limit
    typeInstructions("Turn off the camera");
    const generate = screen.getByRole("button", { name: "Generate profile" });
    expect(generate).toBeDisabled();
    await user.hover(generate);
    expect(
      await screen.findByText("You have reached the prompt limit.")
    ).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Create manually" })
    ).not.toHaveAttribute("aria-disabled");
  });

  it("shows the limit fleetdm.com reported, such as Fleet Premium's", async () => {
    renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await act(async () => content.reject(limitError("2505600", 300)));
    expect(screen.getByRole("alert")).toHaveTextContent(
      "You have reached the monthly 300 prompt limit. Try again in 29 days, or use your own AI. Learn how"
    );
  });

  it("keeps the link when Fleet doesn't say when the limit resets", async () => {
    renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await act(async () => content.reject(limitError(undefined, 300)));
    expect(screen.getByRole("alert")).toHaveTextContent(
      "You have reached the monthly 300 prompt limit. Try again next month, or use your own AI. Learn how"
    );
    expect(screen.getByRole("link", { name: /Learn how/ })).toBeInTheDocument();
  });

  it("rounds less than a day up to 1 day", async () => {
    renderGenerator({ isPremiumTier: false });
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await act(async () => content.reject(limitError("60")));
    expect(screen.getByRole("alert")).toHaveTextContent("Try again in 1 day,");
  });

  it("shows one limit banner when both requests reach it, and clears the name", async () => {
    renderGenerator({ isPremiumTier: false });
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await act(async () => {
      nameDescription.reject(limitError("86400"));
      content.reject(limitError("86400"));
    });
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    expect(screen.getByRole("alert")).toHaveTextContent("Try again in 1 day,");
  });

  it("enables Generate again after leaving and returning to the page", async () => {
    const { unmount } = renderGenerator({ isPremiumTier: false });
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await act(async () => content.reject(limitError("86400")));
    unmount();
    renderGenerator({ isPremiumTier: false });
    typeInstructions("Turn off AirDrop");
    expect(
      screen.getByRole("button", { name: "Generate profile" })
    ).toBeEnabled();
  });

  it("goes to the manual view with the timeout banner when Fleet's AI call times out", async () => {
    const { router } = renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await act(async () =>
      content.reject(apiError("base", "The AI service timed out."))
    );
    expect(router.push).toHaveBeenCalledWith({
      ...MANUAL_LOCATION,
      state: { aiTimedOut: true },
    });
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("stops both requests and returns to the instructions", () => {
    renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    const { signal } = jest.mocked(
      autofillAPI.getConfigProfileContent
    ).mock.calls[0][0];
    fireEvent.click(screen.getByRole("button", { name: "Stop" }));
    expect(signal?.aborted).toBe(true);
    expect(
      screen.getByRole("button", { name: "Generate profile" })
    ).toBeEnabled();
  });

  it("goes to the manual view with the timeout banner at the cap", () => {
    jest.useFakeTimers();
    const { router } = renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    act(() => jest.advanceTimersByTime(GENERATION_TIMEOUT_MS));
    expect(router.push).toHaveBeenCalledWith({
      ...MANUAL_LOCATION,
      state: { aiTimedOut: true },
    });
  });

  it("links to the manual view on Create manually, which isn't offered while generating", () => {
    const { router } = renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    // per the design, only the instructions offer it
    expect(
      screen.queryByRole("link", { name: "Create manually" })
    ).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Stop" }));
    const link = screen.getByRole("link", { name: "Create manually" });
    expect(link).toHaveAttribute(
      "href",
      `${MANUAL_LOCATION.pathname}?fleet_id=2`
    );
    fireEvent.click(link);
    expect(router.push).toHaveBeenCalledWith(
      `${MANUAL_LOCATION.pathname}?fleet_id=2`
    );
  });

  it("leaves a modified click on Create manually to the browser, for a new tab", () => {
    const { router } = renderGenerator();
    fireEvent.click(screen.getByRole("link", { name: "Create manually" }), {
      metaKey: true,
    });
    expect(router.push).not.toHaveBeenCalled();
  });

  it("lets the targets be edited while generating and keeps them for the result", async () => {
    jest.mocked(labelsAPI.summary).mockResolvedValue({
      labels: [createMockLabel({ id: 1, name: "Engineering" })],
    });
    const { user } = renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    const appliesTo = () =>
      screen.getByText(/Applies to/).textContent?.replace(/\s+/g, " ");
    expect(appliesTo()).toBe("Applies to all hosts for Workstations.");
    expect(screen.getByRole("button", { name: "Add profile" })).toBeDisabled();

    await user.click(screen.getByRole("button", { name: "Edit targets" }));
    await user.click(screen.getByLabelText("Custom"));
    await user.click(
      await screen.findByRole("checkbox", { name: "Engineering" })
    );
    await user.click(screen.getByRole("button", { name: "Done" }));
    expect(appliesTo()).toBe(
      "Applies to hosts in custom targets for Workstations."
    );

    await act(async () => nameDescription.resolve(NAME_DESCRIPTION));
    await act(async () => content.resolve(MOBILECONFIG_RESPONSE));
    expect(appliesTo()).toBe(
      "Applies to hosts in custom targets for Workstations."
    );
    await user.click(screen.getByRole("button", { name: "Add profile" }));
    await waitFor(() => expect(mdmAPI.uploadProfile).toHaveBeenCalledTimes(1));
    expect(
      jest.mocked(mdmAPI.uploadProfile).mock.calls[0][0].labelsIncludeAny
    ).toEqual(["Engineering"]);
  });

  it("keeps Edit targets open when the profile arrives, and applies it to the result", async () => {
    jest.mocked(labelsAPI.summary).mockResolvedValue({
      labels: [createMockLabel({ id: 1, name: "Engineering" })],
    });
    const { user } = renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await user.click(screen.getByRole("button", { name: "Edit targets" }));
    await user.click(screen.getByLabelText("Custom"));
    await user.click(
      await screen.findByRole("checkbox", { name: "Engineering" })
    );

    await act(async () => nameDescription.resolve(NAME_DESCRIPTION));
    await act(async () => content.resolve(MOBILECONFIG_RESPONSE));
    expect(screen.getByRole("checkbox", { name: "Engineering" })).toBeChecked();
    await user.click(screen.getByRole("button", { name: "Done" }));

    expect(
      screen.getByText(/Applies to/).textContent?.replace(/\s+/g, " ")
    ).toBe("Applies to hosts in custom targets for Workstations.");
    await user.click(screen.getByRole("button", { name: "Add profile" }));
    await waitFor(() => expect(mdmAPI.uploadProfile).toHaveBeenCalledTimes(1));
    expect(
      jest.mocked(mdmAPI.uploadProfile).mock.calls[0][0].labelsIncludeAny
    ).toEqual(["Engineering"]);
  });

  it("keeps the targets chosen with the result across a retry", async () => {
    jest.mocked(labelsAPI.summary).mockResolvedValue({
      labels: [createMockLabel({ id: 1, name: "Engineering" })],
    });
    const { user } = renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await act(async () => nameDescription.resolve(NAME_DESCRIPTION));
    await act(async () => content.resolve(MOBILECONFIG_RESPONSE));
    await user.click(screen.getByRole("button", { name: "Edit targets" }));
    await user.click(screen.getByLabelText("Custom"));
    await user.click(
      await screen.findByRole("checkbox", { name: "Engineering" })
    );
    await user.click(screen.getByRole("button", { name: "Done" }));

    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(
      screen.getByText(/Applies to/).textContent?.replace(/\s+/g, " ")
    ).toBe("Applies to hosts in custom targets for Workstations.");
  });

  it("leaves Edit targets out while generating on Fleet Free", () => {
    renderGenerator({ isPremiumTier: false, teamId: 0 });
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    expect(screen.getByRole("button", { name: "Add profile" })).toBeDisabled();
    expect(
      screen.queryByRole("button", { name: "Edit targets" })
    ).not.toBeInTheDocument();
  });

  it("reruns both requests on Retry with the edited instructions", async () => {
    renderGenerator();
    typeInstructions("Turn off AirDrop");
    clickGenerate();
    await act(async () => content.resolve(MOBILECONFIG_RESPONSE));

    const retryContent = deferred<IAutofillConfigProfileContentResponse>();
    jest
      .mocked(autofillAPI.getConfigProfileContent)
      .mockImplementation(() => retryContent.promise);
    typeInstructions("Turn off AirDrop and Handoff");
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));

    expect(autofillAPI.getConfigProfileNameDescription).toHaveBeenCalledTimes(
      2
    );
    expect(
      jest.mocked(autofillAPI.getConfigProfileContent).mock.calls[1][0]
        .instructions
    ).toBe("Turn off AirDrop and Handoff");
    expect(screen.getByText("Reading request")).toBeInTheDocument();
  });
});
