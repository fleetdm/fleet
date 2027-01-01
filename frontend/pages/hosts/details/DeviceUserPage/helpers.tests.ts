import { ISetupStep } from "interfaces/setup";

import {
  canAutoInitiateDeviceSSO,
  clearDeviceSSOAttempt,
  getEntraSignInSecret,
  isSoftwareScriptSetup,
  isSSORequiredError,
  recordDeviceSSOAttempt,
  shouldPollSetupStatus,
  storeEntraSignInSecret,
  toEndUserIssues,
} from "./helpers";

const setupStep = (source?: ISetupStep["source"]): ISetupStep => ({
  name: "test",
  status: "success",
  type: "software_script_run",
  source,
});

describe("Entra sign-in secret", () => {
  afterEach(() => {
    sessionStorage.clear();
    jest.restoreAllMocks();
  });

  it("remembers the secret in the link for the host", () => {
    expect(
      storeEntraSignInSecret("uuid", "#entra_sign_in_secret=s3-cr_et")
    ).toBe(true);

    expect(getEntraSignInSecret("uuid", "")).toBe("s3-cr_et");
    expect(getEntraSignInSecret("other-uuid", "")).toBe("");
  });

  it("prefers the secret in the link over the remembered one", () => {
    storeEntraSignInSecret("uuid", "#entra_sign_in_secret=old");

    expect(getEntraSignInSecret("uuid", "#entra_sign_in_secret=new")).toBe(
      "new"
    );
  });

  it.each(["", "#policies", "#entra_sign_in_secret="])(
    "ignores a link without a secret (%p)",
    (hash) => {
      storeEntraSignInSecret("uuid", "#entra_sign_in_secret=s3cret");

      expect(storeEntraSignInSecret("uuid", hash)).toBe(false);
      expect(getEntraSignInSecret("uuid", hash)).toBe("s3cret");
    }
  );

  it("reports that the browser can't store the secret", () => {
    jest.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("blocked");
    });

    expect(storeEntraSignInSecret("uuid", "#entra_sign_in_secret=s3cret")).toBe(
      false
    );
  });
});

describe("isSoftwareScriptSetup", () => {
  it("returns true for script package sources (sh, ps1, py)", () => {
    expect(isSoftwareScriptSetup(setupStep("sh_packages"))).toBe(true);
    expect(isSoftwareScriptSetup(setupStep("ps1_packages"))).toBe(true);
    expect(isSoftwareScriptSetup(setupStep("py_packages"))).toBe(true);
  });

  it("returns false for non-script sources", () => {
    expect(isSoftwareScriptSetup(setupStep("apps"))).toBe(false);
  });

  it("returns false when source is missing", () => {
    expect(isSoftwareScriptSetup(setupStep(undefined))).toBe(false);
  });
});

describe("shouldPollSetupStatus", () => {
  const done = { steps: [setupStep()] };

  it.each([
    {
      when: "a step is pending",
      status: { steps: [{ ...setupStep(), status: "pending" as const }] },
      onSignInScreen: false,
      polls: true,
    },
    {
      when: "zero-touch is setting up on the sign-in screen",
      status: { ...done, zeroTouchStatus: "setting_up" as const },
      onSignInScreen: true,
      polls: true,
    },
    {
      when: "zero-touch is setting up outside the sign-in screen",
      status: { ...done, zeroTouchStatus: "setting_up" as const },
      onSignInScreen: false,
      polls: false,
    },
    {
      when: "zero-touch failed",
      status: { ...done, zeroTouchStatus: "failed" as const },
      onSignInScreen: true,
      polls: false,
    },
    {
      when: "nothing is left",
      status: done,
      onSignInScreen: true,
      polls: false,
    },
    {
      when: "the status isn't known yet",
      status: undefined,
      onSignInScreen: true,
      polls: false,
    },
  ])("returns $polls when $when", ({ status, onSignInScreen, polls }) => {
    expect(shouldPollSetupStatus(status, onSignInScreen)).toBe(polls);
  });
});

describe("isSSORequiredError", () => {
  it("recognizes a 401 carrying the sso_required marker", () => {
    expect(
      isSSORequiredError({ status: 401, data: { sso_required: true } })
    ).toBe(true);
  });

  it("rejects a 401 without the marker, which means a stale device token", () => {
    expect(isSSORequiredError({ status: 401, data: {} })).toBe(false);
    expect(isSSORequiredError({ status: 401 })).toBe(false);
    expect(
      isSSORequiredError({ status: 401, data: { sso_required: false } })
    ).toBe(false);
  });

  it("rejects the marker on any status other than 401", () => {
    expect(
      isSSORequiredError({ status: 500, data: { sso_required: true } })
    ).toBe(false);
  });

  it("tolerates the shapes a failed request can reject with", () => {
    expect(isSSORequiredError(undefined)).toBe(false);
    expect(isSSORequiredError(null)).toBe(false);
    expect(isSSORequiredError(new Error("Network Error"))).toBe(false);
    expect(isSSORequiredError("send request: parse server error")).toBe(false);
  });
});

describe("device SSO attempt flag", () => {
  beforeEach(() => {
    window.sessionStorage.clear();
  });

  afterEach(() => {
    jest.restoreAllMocks();
  });

  it("records and clears an attempt for one token at a time", () => {
    expect(canAutoInitiateDeviceSSO("token-a")).toBe(true);

    expect(recordDeviceSSOAttempt("token-a")).toBe(true);
    expect(canAutoInitiateDeviceSSO("token-a")).toBe(false);
    expect(canAutoInitiateDeviceSSO("token-b")).toBe(true);

    expect(clearDeviceSSOAttempt("token-a")).toBe(true);
    expect(canAutoInitiateDeviceSSO("token-a")).toBe(true);
  });

  it("suppresses automatic attempts, rather than granting fresh ones, when storage throws", () => {
    (["getItem", "setItem", "removeItem"] as const).forEach((method) => {
      jest.spyOn(Storage.prototype, method).mockImplementation(() => {
        throw new Error("blocked");
      });
    });

    expect(recordDeviceSSOAttempt("token-a")).toBe(false);
    expect(clearDeviceSSOAttempt("token-a")).toBe(false);
    expect(canAutoInitiateDeviceSSO("token-a")).toBe(false);
  });

  it("reports a write that doesn't stick as not recorded", () => {
    jest
      .spyOn(Storage.prototype, "setItem")
      .mockImplementation(() => undefined);

    expect(recordDeviceSSOAttempt("token-a")).toBe(false);
  });
});

describe("toEndUserIssues", () => {
  it("drops hidden failing policies from both counts", () => {
    expect(
      toEndUserIssues({
        total_issues_count: 5,
        critical_vulnerabilities_count: 2,
        failing_policies_count: 3,
        failing_unhidden_policies_count: 1,
      })
    ).toEqual({
      total_issues_count: 3,
      critical_vulnerabilities_count: 2,
      failing_policies_count: 1,
      failing_unhidden_policies_count: 1,
    });
  });

  it("passes issues through when the server does not report the unhidden count", () => {
    const issues = {
      total_issues_count: 3,
      failing_policies_count: 3,
    };
    expect(toEndUserIssues(issues)).toBe(issues);
  });
});
