import fs from "fs";
import path from "path";

import { JSDOM, VirtualConsole } from "jsdom";

/**
 * enroll-ota.html is a Go template served straight to the device, so there is
 * no bundler entry point to import. These tests substitute the template
 * variables the server fills in, load the page into its own JSDOM window, and
 * run its inline script by hand. Each test gets a fresh window so the script's
 * top-level declarations and listeners don't leak between them.
 */

const ANDROID_USER_AGENT =
  "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Mobile Safari/537.36";
const IOS_USER_AGENT =
  "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1";
const MACOS_USER_AGENT =
  "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36";
const ENROLL_URL = "https://enterprise.google.com/android/enroll?et=test-token";
const TOKEN_ENDPOINT = "/api/v1/fleet/android_enterprise/enrollment_token";

// What jsdom reports instead of reloading. location's own properties are
// unforgeable, so a reload can only be observed this way; the page's other two
// navigations go through the navigateTo seam and are asserted by destination.
const NAVIGATION_ERROR = "Not implemented: navigation (except hash changes)";

const templateSource = fs.readFileSync(
  path.join(__dirname, "enroll-ota.html"),
  "utf8"
);

// Substitutes what the Go handler fills in. This is not Go's escaping, which
// also backslash-escapes the value for the JS context, so these tests cannot
// catch an escaping regression -- only that the right value reaches the page.
const renderTemplate = (values: Record<string, string>) =>
  templateSource.replace(/{{\.(\w+)}}/g, (_match, name: string) => {
    if (!(name in values)) {
      throw new Error(`template variable {{.${name}}} has no test value`);
    }
    return values[name];
  });

let dom: JSDOM;
let doc: Document;
let jsdomErrors: string[];
// Where the page tried to send the browser, via the navigateTo seam. jsdom's
// location is unforgeable and its navigation error names no URL, so without
// this the tests could only see that *some* navigation happened.
let navigations: string[];

/**
 * Loads the page and waits for its DOMContentLoaded handler to finish. `path`
 * and `search` decide which of the two pages is being simulated, matching what
 * the server mounts at /enroll and /enroll/next-steps.
 */
const loadPage = async ({
  userAgent = ANDROID_USER_AGENT,
  nextSteps = false,
  search = "?enroll_secret=test-secret",
  urlPrefix = "",
  androidMDMEnabled = "true",
  macMDMEnabled = "true",
  androidManualEnrollmentBlocked = "false",
  enrollmentUrl = ENROLL_URL as string | null,
} = {}) => {
  const html = renderTemplate({
    AndroidMDMEnabled: androidMDMEnabled,
    MacMDMEnabled: macMDMEnabled,
    AppleManualEnrollmentBlocked: "false",
    AndroidManualEnrollmentBlocked: androidManualEnrollmentBlocked,
    NextSteps: String(nextSteps),
    CSPNonce: "test-nonce",
    ErrorMessage: "",
    URLPrefix: urlPrefix,
    EnrollURL: "https://fleet.example.com/enroll",
  });

  navigations = [];
  jsdomErrors = [];
  const virtualConsole = new VirtualConsole();
  virtualConsole.on("jsdomError", (error: Error) => {
    jsdomErrors.push(error.message);
  });

  // outside-only leaves the page's own <script> tags inert (including the
  // qrcode CDN tag), so the stubs below are in place before the page script
  // runs via window.eval.
  const pagePath = nextSteps ? "/enroll/next-steps" : "/enroll";
  dom = new JSDOM(html, {
    url: `https://fleet.example.com${urlPrefix}${pagePath}${search}`,
    runScripts: "outside-only",
    virtualConsole,
  });
  doc = dom.window.document;
  Object.defineProperty(dom.window.navigator, "userAgent", {
    configurable: true,
    get: () => userAgent,
  });

  const fetchMock = jest.fn().mockResolvedValue({
    ok: true,
    json: async () => ({ android_enrollment_url: enrollmentUrl }),
  });
  dom.window.fetch = (fetchMock as unknown) as typeof fetch;
  // Stands in for the qrcode library the page loads from a CDN.
  const qrCodeMock = jest.fn();
  ((dom.window as unknown) as {
    QRCode: { toCanvas: jest.Mock };
  }).QRCode = { toCanvas: qrCodeMock };

  const inlineScript = Array.from(doc.querySelectorAll("script")).find(
    (script) => !script.src
  );
  // A top-level `const` inside eval is scoped to that eval and doesn't become a
  // global, so the page's helpers are handed out explicitly. This appends to
  // the evaluated copy only; the template is untouched.
  dom.window.eval(
    `${inlineScript?.textContent ?? ""}
     window.__buildEnrollPath = buildEnrollPath;
     window.__navigateTo = navigateTo;`
  );

  // Replaced before DOMContentLoaded runs, so the next-steps redirect is
  // captured too rather than escaping into jsdom's unimplemented navigation.
  const seam = ((dom.window as unknown) as {
    __navigateTo: {
      assign: (url: string) => void;
      replace: (url: string) => void;
    };
  }).__navigateTo;
  seam.assign = (url: string) => navigations.push(`assign ${url}`);
  seam.replace = (url: string) => navigations.push(`replace ${url}`);

  // jsdom queues its own DOMContentLoaded, so the page's handler is left to run
  // on that. Dispatching one here as well would run the handler twice and
  // double up its listeners. Two turns: one for the event, one for the token
  // fetch the handler awaits.
  await new Promise((resolve) => setTimeout(resolve, 0));
  await new Promise((resolve) => setTimeout(resolve, 0));

  return { fetchMock, qrCodeMock };
};

const clickEnroll = async () => {
  const enrollLink = doc.querySelector<HTMLAnchorElement>(".enroll-link");
  expect(enrollLink).not.toBeNull();
  const event = new dom.window.MouseEvent("click", {
    bubbles: true,
    cancelable: true,
  });
  enrollLink?.dispatchEvent(event);
  // The page must not cancel the click: the link's own target="_blank" default
  // is what starts enrollment, and cancelling it would leave the user on the
  // next-steps page having never enrolled, with every other assertion green.
  expect(event.defaultPrevented).toBe(false);
  // Nothing may navigate within the click itself -- doing so gets the
  // enrollment tab blocked as a pop-up on Chrome for Android.
  expect(navigations).toEqual([]);
  await new Promise((resolve) => setTimeout(resolve, 0));
  return enrollLink;
};

const mainContentText = () =>
  doc.querySelector("#main-content")?.textContent ?? "";

const heading = () => doc.querySelector("#main-content h1")?.textContent;

// The page builds both of its own URLs through this helper.
const buildEnrollPath = (page: string): string =>
  ((dom.window as unknown) as {
    __buildEnrollPath: (page: string) => string;
  }).__buildEnrollPath(page);

afterEach(() => {
  dom?.window.close();
});

describe("enroll-ota.html — /enroll, Android", () => {
  it("renders the enroll screen with the enrollment URL from the API", async () => {
    const { fetchMock } = await loadPage();

    expect(fetchMock).toHaveBeenCalledWith(
      `${TOKEN_ENDPOINT}?enroll_secret=test-secret`,
      expect.anything()
    );
    expect(heading()).toBe("How to enroll your Android device to Fleet");
    expect(doc.querySelector<HTMLAnchorElement>(".enroll-link")?.href).toBe(
      ENROLL_URL
    );
    // The close-the-tab guidance now lives on the next-steps page.
    expect(mainContentText()).not.toContain("close this");
  });

  it("sends this tab to the next-steps page when Enroll is selected", async () => {
    await loadPage();
    expect(navigations).toEqual([]);

    const enrollLink = await clickEnroll();

    expect(navigations).toEqual([
      "assign /enroll/next-steps?enroll_secret=test-secret",
    ]);
    // The hand-off the click also relies on is left intact.
    expect(enrollLink?.getAttribute("target")).toBe("_blank");
    expect(enrollLink?.href).toBe(ENROLL_URL);
  });

  it("carries the enroll secret through, escaped, and honours a URL prefix", async () => {
    await loadPage({ search: "?enroll_secret=a%2Bb%20c", urlPrefix: "/fleet" });

    await clickEnroll();

    expect(navigations).toEqual([
      "assign /fleet/enroll/next-steps?enroll_secret=a%2Bb%20c",
    ]);
    expect(buildEnrollPath("/enroll/next-steps")).toBe(
      "/fleet/enroll/next-steps?enroll_secret=a%2Bb%20c"
    );
  });

  it("reloads rather than reusing a spent token when restored from bfcache", async () => {
    await loadPage();

    dom.window.dispatchEvent(
      new dom.window.PageTransitionEvent("pageshow", { persisted: true })
    );
    expect(jsdomErrors).toEqual([NAVIGATION_ERROR]);

    // A normal load is not a restore and must not loop.
    jsdomErrors = [];
    dom.window.dispatchEvent(
      new dom.window.PageTransitionEvent("pageshow", { persisted: false })
    );
    expect(jsdomErrors).toEqual([]);
  });

  it("doesn't wire the navigation when the token request fails", async () => {
    await loadPage({ enrollmentUrl: null });

    expect(doc.querySelector(".error-title")?.textContent).toBe(
      "Couldn't get Android enrollment token."
    );
    await clickEnroll();
    expect(navigations).toEqual([]);
  });
});

describe("enroll-ota.html — /enroll/next-steps", () => {
  it("renders the next steps for Android and fetches nothing", async () => {
    const { fetchMock } = await loadPage({ nextSteps: true });

    expect(heading()).toBe("After setup...");
    const lines = Array.from(
      doc.querySelectorAll("#main-content p")
    ).map((paragraph) => paragraph.textContent?.replace(/\s+/g, " ").trim());
    expect(lines).toEqual([
      "You're done! \u{1F389}",
      "Close this page after you set up your work profile.",
      "Having issues? Try again.",
    ]);
    // A plain link, so it loads in this tab without any scripted navigation.
    const tryAgain = doc.querySelector<HTMLAnchorElement>(".try-again-link");
    expect(tryAgain?.getAttribute("href")).toBe(
      "/enroll?enroll_secret=test-secret"
    );
    expect(tryAgain?.getAttribute("target")).toBeNull();
    // Informational page: no token, and nothing left to select.
    expect(fetchMock).not.toHaveBeenCalled();
    expect(doc.querySelector(".enroll-link")).toBeNull();
    expect(navigations).toEqual([]);
  });

  it("redirects iOS back to the enroll page", async () => {
    await loadPage({ nextSteps: true, userAgent: IOS_USER_AGENT });

    expect(navigations).toEqual(["replace /enroll?enroll_secret=test-secret"]);
    expect(heading()).toBeUndefined();
  });

  it("redirects macOS back to the enroll page", async () => {
    await loadPage({ nextSteps: true, userAgent: MACOS_USER_AGENT });

    expect(navigations).toEqual(["replace /enroll?enroll_secret=test-secret"]);
    expect(heading()).toBeUndefined();
  });

  it("redirects back without a query when there is no enroll secret", async () => {
    await loadPage({
      nextSteps: true,
      userAgent: MACOS_USER_AGENT,
      search: "",
    });

    expect(navigations).toEqual(["replace /enroll"]);
  });

  it("shows the next steps rather than an error when the secret is absent", async () => {
    await loadPage({ nextSteps: true, search: "" });

    expect(heading()).toBe("After setup...");
    expect(doc.querySelector(".error-title")).toBeNull();
    expect(doc.querySelector(".try-again-link")?.getAttribute("href")).toBe(
      "/enroll"
    );
  });

  it("points Try again at the enroll page under a URL prefix", async () => {
    await loadPage({ nextSteps: true, urlPrefix: "/fleet" });

    expect(doc.querySelector(".try-again-link")?.getAttribute("href")).toBe(
      "/fleet/enroll?enroll_secret=test-secret"
    );
  });
});

describe("enroll-ota.html — /enroll, only Android zero-touch allowed", () => {
  const ZERO_TOUCH_ONLY_TITLE =
    "Android devices can only enroll via Android zero-touch.";
  const ZERO_TOUCH_ONLY_DESCRIPTION =
    "To enroll your device to Fleet, reach out to your IT admin.";
  const FULLY_MANAGED_SEARCH = "?enroll_secret=test-secret&fully_managed=true";

  const expectZeroTouchOnlyError = () => {
    expect(doc.querySelector(".error-title")?.textContent).toBe(
      ZERO_TOUCH_ONLY_TITLE
    );
    expect(doc.querySelector(".error-description")?.textContent).toBe(
      ZERO_TOUCH_ONLY_DESCRIPTION
    );
  };

  it.each([
    ["Android", ANDROID_USER_AGENT],
    ["macOS", MACOS_USER_AGENT],
    ["iOS", IOS_USER_AGENT],
  ])(
    "shows the error for the fully managed link on %s without requesting a token",
    async (_platform, userAgent) => {
      const { fetchMock, qrCodeMock } = await loadPage({
        userAgent,
        search: FULLY_MANAGED_SEARCH,
        androidManualEnrollmentBlocked: "true",
      });

      expectZeroTouchOnlyError();
      expect(fetchMock).not.toHaveBeenCalled();
      expect(qrCodeMock).not.toHaveBeenCalled();
    }
  );

  it("shows the zero-touch error for the fully managed link on macOS with Android MDM off", async () => {
    const { fetchMock } = await loadPage({
      userAgent: MACOS_USER_AGENT,
      search: FULLY_MANAGED_SEARCH,
      androidMDMEnabled: "false",
      androidManualEnrollmentBlocked: "true",
    });

    expectZeroTouchOnlyError();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("keeps the Android MDM off error for the fully managed link on Android", async () => {
    const { fetchMock } = await loadPage({
      search: FULLY_MANAGED_SEARCH,
      androidMDMEnabled: "false",
      androidManualEnrollmentBlocked: "true",
    });

    expect(doc.querySelector(".error-title")?.textContent).toBe(
      "Android MDM is turned off."
    );
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("shows the error for the work profile link on Android without requesting a token", async () => {
    const { fetchMock } = await loadPage({
      androidManualEnrollmentBlocked: "true",
    });

    expectZeroTouchOnlyError();
    expect(fetchMock).not.toHaveBeenCalled();
    expect(doc.querySelector(".enroll-link")).toBeNull();
  });

  it("keeps the Android MDM off error for the work profile link on Android", async () => {
    const { fetchMock } = await loadPage({
      androidMDMEnabled: "false",
      androidManualEnrollmentBlocked: "true",
    });

    expect(doc.querySelector(".error-title")?.textContent).toBe(
      "Android MDM is turned off."
    );
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it.each([
    ["macOS", MACOS_USER_AGENT],
    ["iOS", IOS_USER_AGENT],
  ])(
    "shows Apple MDM is turned off on %s instead of the Android redirect",
    async (_platform, userAgent) => {
      const { fetchMock, qrCodeMock } = await loadPage({
        userAgent,
        macMDMEnabled: "false",
        androidManualEnrollmentBlocked: "true",
      });

      expect(doc.querySelector(".error-title")?.textContent).toBe(
        "Apple MDM is turned off."
      );
      expect(fetchMock).not.toHaveBeenCalled();
      expect(qrCodeMock).not.toHaveBeenCalled();
    }
  );

  it.each([
    ["macOS", MACOS_USER_AGENT],
    ["iOS", IOS_USER_AGENT],
  ])(
    "still sends %s to Android enrollment when the setting is off",
    async (_platform, userAgent) => {
      const { qrCodeMock } = await loadPage({
        userAgent,
        macMDMEnabled: "false",
      });

      expect(doc.querySelector(".error-title")).toBeNull();
      expect(doc.querySelector("h1")?.textContent).toBe(
        "How to enroll your Android device to Fleet"
      );
      expect(qrCodeMock).toHaveBeenCalledTimes(1);
    }
  );

  it.each([
    ["Android", ANDROID_USER_AGENT],
    ["macOS", MACOS_USER_AGENT],
  ])(
    "renders the fully managed QR code on %s when the setting is off",
    async (_platform, userAgent) => {
      const { fetchMock } = await loadPage({
        userAgent,
        search: FULLY_MANAGED_SEARCH,
      });

      expect(fetchMock).toHaveBeenCalledTimes(1);
      expect(fetchMock.mock.calls[0][0]).toContain("fully_managed=true");
    }
  );
});

describe("enroll-ota.html — /enroll, mobile=false", () => {
  const WINDOWS_USER_AGENT =
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36";

  it.each([
    ["macOS", MACOS_USER_AGENT],
    ["an unsupported platform", WINDOWS_USER_AGENT],
  ])(
    "shows the mobile QR code on %s by default",
    async (_platform, userAgent) => {
      const { qrCodeMock } = await loadPage({ userAgent });

      expect(doc.querySelector(".mobile-enroll-sidebar")).not.toBeNull();
      expect(mainContentText()).toContain(
        "Trying to enroll your mobile device?"
      );
      expect(qrCodeMock).toHaveBeenCalled();
    }
  );

  it.each([
    ["macOS", MACOS_USER_AGENT],
    ["an unsupported platform", WINDOWS_USER_AGENT],
  ])(
    "hides the mobile QR code on %s when mobile=false",
    async (_platform, userAgent) => {
      const { qrCodeMock } = await loadPage({
        userAgent,
        search: "?enroll_secret=test-secret&mobile=false",
      });

      expect(doc.querySelector(".mobile-enroll-sidebar")).toBeNull();
      const wrapper = doc.querySelector<HTMLElement>(
        "#main-content .device-instructions-content"
      )?.parentElement;
      expect(wrapper).toBeTruthy();
      expect(
        dom.window.getComputedStyle(wrapper as HTMLElement).justifyContent
      ).toBe("center");
      expect(mainContentText()).not.toContain(
        "Trying to enroll your mobile device?"
      );
      expect(qrCodeMock).not.toHaveBeenCalled();
    }
  );

  it("still renders the macOS instructions and BYOD tabs when mobile=false", async () => {
    await loadPage({
      userAgent: MACOS_USER_AGENT,
      search: "?enroll_secret=test-secret&mobile=false",
    });

    expect(doc.querySelector(".download-link")).not.toBeNull();
    expect(doc.querySelectorAll(".byod-tab").length).toBeGreaterThan(0);
  });

  it("keeps the Android redirect QR code when mobile=false", async () => {
    const { qrCodeMock } = await loadPage({
      userAgent: MACOS_USER_AGENT,
      macMDMEnabled: "false",
      search: "?enroll_secret=test-secret&mobile=false",
    });

    expect(heading()).toBe("How to enroll your Android device to Fleet");
    expect(qrCodeMock).toHaveBeenCalledTimes(1);
  });
});
