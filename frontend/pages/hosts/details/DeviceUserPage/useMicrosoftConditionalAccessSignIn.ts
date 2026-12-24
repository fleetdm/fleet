import { useCallback, useEffect, useState } from "react";
import { useMutation } from "react-query";

import deviceUserAPI, {
  IStartDeviceMicrosoftConditionalAccessSignInResponse,
} from "services/entities/device_user";

import { assignLocation } from "./helpers";

interface IUseMicrosoftConditionalAccessSignInOptions {
  deviceAuthToken: string;
  /** Called when the end user comes back to the page after the sign-in. */
  onReturn: () => void;
}

interface IUseMicrosoftConditionalAccessSignInResult {
  startSignIn: () => void;
  isStarting: boolean;
  isError: boolean;
}

const useMicrosoftConditionalAccessSignIn = ({
  deviceAuthToken,
  onReturn,
}: IUseMicrosoftConditionalAccessSignInOptions): IUseMicrosoftConditionalAccessSignInResult => {
  const [hasNoSignInURL, setHasNoSignInURL] = useState(false);
  const [hasLeft, setHasLeft] = useState(false);

  const { mutate, isLoading, isError } = useMutation<
    IStartDeviceMicrosoftConditionalAccessSignInResponse,
    Error,
    string
  >(deviceUserAPI.startMicrosoftConditionalAccessSignIn, {
    onSuccess: ({ sign_in_url: signInURL }) => {
      // No URL when the host signed in meanwhile or started too many sign-ins.
      if (!signInURL) {
        setHasNoSignInURL(true);
        return;
      }
      setHasLeft(true);
      assignLocation(signInURL);
    },
  });

  // Each call mints a single-use token and counts toward the server's retry
  // cap, so it only runs when the end user selects the button.
  const startSignIn = useCallback(() => {
    setHasNoSignInURL(false);
    mutate(deviceAuthToken);
  }, [mutate, deviceAuthToken]);

  // The web clip can come back from its back/forward cache, or from behind the
  // sign-in sheet, without reloading, so the device details are read again
  // to drop the prompt once the sign-in is done.
  useEffect(() => {
    if (!hasLeft) {
      return undefined;
    }
    const onBack = () => {
      setHasLeft(false);
      onReturn();
    };
    const onPageShow = (e: PageTransitionEvent) => {
      if (e.persisted) {
        onBack();
      }
    };
    const onVisibilityChange = () => {
      if (document.visibilityState === "visible") {
        onBack();
      }
    };
    window.addEventListener("pageshow", onPageShow);
    document.addEventListener("visibilitychange", onVisibilityChange);
    return () => {
      window.removeEventListener("pageshow", onPageShow);
      document.removeEventListener("visibilitychange", onVisibilityChange);
    };
  }, [hasLeft, onReturn]);

  return {
    startSignIn,
    isStarting: isLoading,
    isError: isError || hasNoSignInURL,
  };
};

export default useMicrosoftConditionalAccessSignIn;
