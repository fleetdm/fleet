import { useContext, useRef } from "react";
import { InjectedRouter } from "react-router";
import { Params } from "react-router/lib/Router";

import { notify } from "components/ToastNotification";
import { AppContext } from "context/app";
import useDeepEffect from "hooks/useDeepEffect";
import { hasStatusKey } from "interfaces/errors";
import PATHS from "router/paths";
import usersAPI from "services/entities/users";

interface IEmailTokenRedirectProps {
  router: InjectedRouter; // v3
  params: Params;
}

const EmailTokenRedirect = ({
  router,
  params: { token },
}: IEmailTokenRedirectProps) => {
  const { currentUser, setCurrentUser } = useContext(AppContext);
  // The token works once. Updating currentUser below reruns this effect, so
  // make sure each token is only confirmed once.
  const confirmedToken = useRef<string>();

  useDeepEffect(() => {
    const confirmEmailChange = async () => {
      if (currentUser && token && confirmedToken.current !== token) {
        confirmedToken.current = token;
        try {
          const updatedUser = await usersAPI.confirmEmailChange(
            currentUser,
            token
          );
          setCurrentUser(updatedUser);
          notify.success("Email updated successfully.");
          router.push(PATHS.ACCOUNT);
        } catch (error) {
          if (hasStatusKey(error) && error.status === 404) {
            notify.error(
              "Couldn't update email. This link expired or is no longer valid. Request a new email change."
            );
          } else {
            notify.error("Couldn't update email. Please try again.", {
              response: error,
            });
          }
          router.push(PATHS.ACCOUNT);
        }
      }
    };

    confirmEmailChange();
  }, [currentUser, token]);

  return null;
};

export default EmailTokenRedirect;
