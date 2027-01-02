import { getSignInStart, rememberSignInStart } from "./helpers";

describe("sign-in start helpers", () => {
  beforeEach(() => sessionStorage.clear());
  afterEach(() => jest.restoreAllMocks());

  it("remembers the start without the error the screen opened with", () => {
    rememberSignInStart(
      "https://fleet.example.com/mdm/sso?sign_in_token=t&sign_in_error=idp_unavailable"
    );
    expect(getSignInStart()).toBe(
      "https://fleet.example.com/mdm/sso?sign_in_token=t"
    );
  });

  it("lets the sign-in go on when storage refuses to save", () => {
    jest.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new DOMException("full", "QuotaExceededError");
    });
    expect(() =>
      rememberSignInStart("https://fleet.example.com/mdm/sso")
    ).not.toThrow();
  });

  it("returns nothing when storage can't be read", () => {
    jest.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new DOMException("denied", "SecurityError");
    });
    expect(getSignInStart()).toBeNull();
  });
});
