import { useContext } from "react";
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
  const { currentUser } = useContext(AppContext);

  useDeepEffect(() => {
    const confirmEmailChange = async () => {
      if (currentUser && token) {
        try {
          await usersAPI.confirmEmailChange(currentUser, token);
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
