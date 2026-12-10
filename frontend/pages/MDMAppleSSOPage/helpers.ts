// The Windows sign-in screen's web view has no back button or address bar, so the callback page needs the start URL to
// offer a fresh sign-in. sessionStorage lasts as long as the view and survives the round trip to the IdP.
const SIGN_IN_SCREEN_START_KEY = "fleet_sign_in_screen_start";

// Storage that's full or turned off throws. The sign-in goes on without it; the callback page then shows its usual error.
export const rememberSignInScreenStart = (url: string) => {
  try {
    sessionStorage.setItem(SIGN_IN_SCREEN_START_KEY, url);
  } catch {
    // ignored, see above
  }
};

export const forgetSignInScreenStart = () => {
  try {
    sessionStorage.removeItem(SIGN_IN_SCREEN_START_KEY);
  } catch {
    // ignored, see above
  }
};

export const getSignInScreenStart = (): string | null => {
  try {
    return sessionStorage.getItem(SIGN_IN_SCREEN_START_KEY);
  } catch {
    return null;
  }
};
