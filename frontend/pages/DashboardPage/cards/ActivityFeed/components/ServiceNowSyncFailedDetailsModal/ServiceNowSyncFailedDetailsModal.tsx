import React, { useState } from "react";

import Button from "components/buttons/Button";
import RevealButton from "components/buttons/RevealButton";
import IconStatusMessage from "components/IconStatusMessage";
import Modal from "components/Modal";
import ModalFooter from "components/ModalFooter";
import Textarea from "components/Textarea";
import { dateAgo } from "utilities/date_format";

const baseClass = "servicenow-sync-failed-details-modal";

interface IServiceNowSyncFailedDetailsModalProps {
  error: string;
  createdAt?: string;
  onCancel: () => void;
}

const ServiceNowSyncFailedDetailsModal = ({
  error,
  createdAt,
  onCancel,
}: IServiceNowSyncFailedDetailsModalProps) => {
  const [showDetails, setShowDetails] = useState(false);

  return (
    <Modal
      title="Sync details"
      onExit={onCancel}
      onEnter={onCancel}
      className={baseClass}
    >
      <div className={`${baseClass}__modal-content`}>
        <IconStatusMessage
          iconName="error"
          message={
            <span>
              Fleet failed to sync hosts to ServiceNow
              {createdAt && ` (${dateAgo(createdAt)})`}.
            </span>
          }
        />
        {error && (
          <>
            <RevealButton
              isShowing={showDetails}
              showText="Details"
              hideText="Details"
              caretPosition="after"
              onClick={() => setShowDetails((prev) => !prev)}
            />
            {showDetails && (
              <Textarea label="Error details:" variant="code">
                {error}
              </Textarea>
            )}
          </>
        )}
      </div>
      <ModalFooter primaryButtons={<Button onClick={onCancel}>Close</Button>} />
    </Modal>
  );
};

export default ServiceNowSyncFailedDetailsModal;
