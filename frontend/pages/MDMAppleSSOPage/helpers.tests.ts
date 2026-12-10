import { getSignInScreenStart, rememberSignInScreenStart } from "./helpers";

describe("sign-in screen start helpers", () => {
  afterEach(() => jest.restoreAllMocks());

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
