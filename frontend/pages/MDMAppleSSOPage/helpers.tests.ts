import { getSignInScreenStart, rememberSignInScreenStart } from "./helpers";

describe("sign-in screen start helpers", () => {
  beforeEach(() => sessionStorage.clear());
  afterEach(() => jest.restoreAllMocks());

  it("remembers the start without the error the screen opened with", () => {
    rememberSignInScreenStart(
      "https://fleet.example.com/mdm/sso?sign_in_token=t&sign_in_error=idp_unavailable"
    );
    expect(getSignInScreenStart()).toBe(
      "https://fleet.example.com/mdm/sso?sign_in_token=t"
    );
  });

  it("lets the sign-in go on when storage refuses to save", () => {
    jest.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new DOMException("full", "QuotaExceededError");
    });
    expect(() =>
      rememberSignInScreenStart("https://fleet.example.com/mdm/sso")
    ).not.toThrow();
  });

  it("returns nothing when storage can't be read", () => {
    jest.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new DOMException("denied", "SecurityError");
    });
    expect(getSignInScreenStart()).toBeNull();
  });
});
