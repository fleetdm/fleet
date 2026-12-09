// The Windows sign-in screen's web view has no back button or address bar, so the callback page needs the start URL to
// offer a fresh sign-in. sessionStorage lasts as long as the view and survives the round trip to the IdP.
const SIGN_IN_SCREEN_START_KEY = "fleet_sign_in_screen_start";

export const rememberSignInScreenStart = (url: string) => {
  sessionStorage.setItem(SIGN_IN_SCREEN_START_KEY, url);
};

export const getSignInScreenStart = (): string | null =>
  sessionStorage.getItem(SIGN_IN_SCREEN_START_KEY);
