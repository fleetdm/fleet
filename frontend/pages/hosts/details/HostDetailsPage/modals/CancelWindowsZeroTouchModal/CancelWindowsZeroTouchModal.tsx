import React, { useState } from "react";

import Button from "components/buttons/Button";
import Modal from "components/Modal";
import { notify } from "components/ToastNotification";
import hostAPI from "services/entities/hosts";

const baseClass = "cancel-windows-zero-touch-modal";

interface ICancelWindowsZeroTouchModalProps {
  hostId: number;
  hostName: string;
  onExit: () => void;
  /** Called after Fleet canceled setup, so the page can show the host as canceled. */
  onSuccess: () => void;
}

/** Lets a Windows host waiting at the sign-in screen go without its end user's IdP sign-in (a break-glass action). */
const CancelWindowsZeroTouchModal = ({
  hostId,
  hostName,
  onExit,
  onSuccess,
}: ICancelWindowsZeroTouchModalProps) => {
  const [isCanceling, setIsCanceling] = useState(false);
  // The dialog stays open until the request settles, so its result is never reported to a dialog opened after it.
  const onExitUnlessCanceling = () => {
    if (!isCanceling) {
      onExit();
    }
  };

  const onCancelSetup = async () => {
    if (isCanceling) {
      return;
    }
    setIsCanceling(true);
    try {
      await hostAPI.cancelWindowsZeroTouch(hostId);
      notify.success(
        "Canceled setup at the sign-in screen. The host shows the regular Windows sign-in screen the next time it checks in."
      );
      onSuccess();
    } catch (e) {
      notify.error(
        "Couldn't cancel setup at the sign-in screen. Please try again.",
        { response: e }
      );
    } finally {
      setIsCanceling(false);
      onExit();
    }
  };

  return (
    <Modal
      className={baseClass}
      title="Cancel sign-in screen setup"
      onExit={onExitUnlessCanceling}
    >
      <div className={`${baseClass}__modal-content`}>
        <p>
          <b>{hostName}</b> is being set up at the Windows sign-in screen.
          Canceling lets anyone with an account on the host sign in, without the
          end user signing in with your identity provider (IdP).
        </p>
        <p>
          Configuration profiles, scripts, and software that Fleet held for this
          host are sent when it checks in. Software that hasn&apos;t installed
          yet keeps installing after someone signs in.
        </p>
      </div>
      <div className="modal-cta-wrap">
        <Button
          type="button"
          onClick={onCancelSetup}
          variant="alert"
          isLoading={isCanceling}
          disabled={isCanceling}
        >
          Cancel setup
        </Button>
        <Button
          onClick={onExitUnlessCanceling}
          variant="secondary"
          disabled={isCanceling}
        >
          Back
        </Button>
      </div>
    </Modal>
  );
};

export default CancelWindowsZeroTouchModal;
