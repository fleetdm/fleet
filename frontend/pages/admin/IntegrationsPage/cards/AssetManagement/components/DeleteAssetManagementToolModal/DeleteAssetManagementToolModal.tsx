import React, { useEffect, useRef, useState } from "react";

import Button from "components/buttons/Button";
import Modal from "components/Modal";
import { notify } from "components/ToastNotification";
import { IConfig } from "interfaces/config";
import configAPI from "services/entities/config";

const baseClass = "delete-asset-management-tool-modal";

interface IDeleteAssetManagementToolModalProps {
  onCancel: () => void;
  onSuccess: (updatedConfig: IConfig) => void;
}

const DeleteAssetManagementToolModal = ({
  onCancel,
  onSuccess,
}: IDeleteAssetManagementToolModalProps) => {
  const [isDeleting, setIsDeleting] = useState(false);

  // Cancel doesn't abort the request, so a late result must not toast.
  const isMountedRef = useRef(true);
  useEffect(() => {
    isMountedRef.current = true;
    return () => {
      isMountedRef.current = false;
    };
  }, []);

  const onDelete = async () => {
    // Enter reaches this handler too, past the disabled button.
    if (isDeleting) {
      return;
    }
    setIsDeleting(true);
    try {
      const updatedConfig: IConfig = await configAPI.update({
        integrations: { servicenow: null },
      });
      if (isMountedRef.current) {
        notify.success("Successfully deleted ServiceNow.");
      }
      onSuccess(updatedConfig);
    } catch (e) {
      if (isMountedRef.current) {
        notify.error("Could not delete ServiceNow. Please try again.", {
          response: e,
        });
        setIsDeleting(false);
      }
    }
  };

  return (
    <Modal
      title="Delete asset management tool"
      onExit={onCancel}
      onEnter={onDelete}
      className={baseClass}
    >
      <p>
        This action will delete the <b>ServiceNow</b> integration.
      </p>
      <p>Fleet will stop syncing host vitals with ServiceNow.</p>
      <div className="modal-cta-wrap">
        <Button
          variant="alert"
          onClick={onDelete}
          isLoading={isDeleting}
          disabled={isDeleting}
        >
          Delete
        </Button>
        <Button onClick={onCancel} variant="secondary">
          Cancel
        </Button>
      </div>
    </Modal>
  );
};

export default DeleteAssetManagementToolModal;
