import {
  getErrorMessage,
  isErrorWithMessage,
  validateJson,
  getPlatformLabel,
} from "./helpers";

describe("isErrorWithMessage", () => {
  it("returns true for an object with a message property", () => {
    expect(isErrorWithMessage({ message: "boom" })).toBe(true);
  });

  it("returns true for a native Error", () => {
    expect(isErrorWithMessage(new Error("native"))).toBe(true);
  });

  it("returns false for a plain string", () => {
    expect(isErrorWithMessage("oops")).toBe(false);
  });

  it("returns false for null", () => {
    expect(isErrorWithMessage(null)).toBe(false);
  });

  it("returns false for undefined", () => {
    expect(isErrorWithMessage(undefined)).toBe(false);
  });

  it("returns false for an object without message", () => {
    expect(isErrorWithMessage({ code: 42 })).toBe(false);
  });
});

describe("getErrorMessage", () => {
  const managedConfigErr = {
    response: {
      data: {
        errors: [{ name: "base", reason: "invalid managedConfiguration key" }],
      },
    },
  };

  const workProfileErr = {
    response: {
      data: {
        errors: [
          { name: "base", reason: "workProfileWidgets is not supported" },
        ],
      },
    },
  };

  it("passes through an error that merely mentions managedConfiguration", () => {
    expect(getErrorMessage(managedConfigErr, false)).toBe(
      "invalid managedConfiguration key"
    );
  });

  it("passes through an error that merely mentions workProfileWidgets", () => {
    expect(getErrorMessage(workProfileErr, false)).toBe(
      "workProfileWidgets is not supported"
    );
  });

  it("passes through the denied top-level key rejection verbatim", () => {
    // The backend owns this sentence, so the denied keys users see are asserted in
    // TestValidateAndroidAppConfiguration. This guards that nothing here
    // rewrites or truncates it on the way to the UI.
    const reason =
      'Couldn\'t update configuration. "packageName" and "installType" are not supported as top-level keys.';
    const unsupportedKeyErr = {
      response: {
        data: {
          errors: [{ name: "base", reason }],
        },
      },
    };
    expect(getErrorMessage(unsupportedKeyErr, false)).toBe(reason);
  });

  it.each([
    [
      "credentialProviderPolicy",
      'Couldn\'t update configuration. "CREDENTIAL_PROVIDER_DISALLOWED" is not a supported value for "credentialProviderPolicy".',
    ],
    [
      "workProfileWidgets",
      'Couldn\'t update configuration. "WORK_PROFILE_WIDGETS_MAYBE" is not a supported value for "workProfileWidget".',
    ],
  ])("passes through the %s value validation error", (_key, reason) => {
    const badValueErr = {
      response: {
        data: {
          errors: [{ name: "base", reason }],
        },
      },
    };
    expect(getErrorMessage(badValueErr, false)).toBe(reason);
  });

  it("returns the reason string for a generic API error", () => {
    const err = {
      response: {
        data: {
          errors: [{ name: "base", reason: "something went wrong" }],
        },
      },
    };
    expect(getErrorMessage(err, false)).toBe("something went wrong");
  });

  it("returns default message when no reason can be extracted", () => {
    expect(getErrorMessage({}, false)).toBe(
      "Couldn't update configuration. Please try again."
    );
    expect(getErrorMessage({}, true)).toBe(
      "Couldn't update. Please try again."
    );
  });

  it("returns default message for null input", () => {
    expect(getErrorMessage(null, false)).toBe(
      "Couldn't update configuration. Please try again."
    );
  });

  it("returns only the generic message on a server failure", () => {
    const err = {
      status: 502,
      data: { errors: [{ name: "base", reason: "bad gateway" }] },
    };
    expect(getErrorMessage(err, true)).toBe(
      "Couldn't update. Please try again."
    );
    expect(getErrorMessage(err, false)).toBe(
      "Couldn't update configuration. Please try again."
    );
  });
});

describe("validateJson", () => {
  it("returns null for valid JSON object", () => {
    expect(validateJson('{"key":"value"}')).toBeNull();
  });

  it("returns null for valid JSON array", () => {
    expect(validateJson("[1,2,3]")).toBeNull();
  });

  it("returns null for valid JSON string literal", () => {
    expect(validateJson('"hello"')).toBeNull();
  });

  it("returns null for empty string", () => {
    expect(validateJson("")).toBeNull();
  });

  it("returns error message for malformed JSON", () => {
    const error = validateJson("{{ invalid");
    expect(error).toBeTruthy();
    expect(typeof error).toBe("string");
  });

  it("returns error message for trailing comma", () => {
    const error = validateJson('{"key":"value",}');
    expect(error).toBeTruthy();
  });

  it("returns error message for unquoted keys", () => {
    const error = validateJson("{key: true}");
    expect(error).toBeTruthy();
  });
});

describe("getPlatformLabel", () => {
  it("returns iOS for ios", () => {
    expect(getPlatformLabel("ios")).toBe("iOS");
  });

  it("returns iPadOS for ipados", () => {
    expect(getPlatformLabel("ipados")).toBe("iPadOS");
  });

  it("returns Android for android", () => {
    expect(getPlatformLabel("android")).toBe("Android");
  });

  it("returns the raw string for unknown platforms", () => {
    expect(getPlatformLabel("darwin")).toBe("darwin");
  });

  it("returns the raw string for empty string", () => {
    expect(getPlatformLabel("")).toBe("");
  });
});
