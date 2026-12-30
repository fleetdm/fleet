import React from "react";

import Button from "components/buttons/Button";
import CustomLink from "components/CustomLink";
import Modal from "components/Modal";
import ModalFooter from "components/ModalFooter";
import { IActivityDetailsWithActor } from "interfaces/activity";
import { LEARN_MORE_ABOUT_BASE_LINK } from "utilities/constants";

const baseClass = "entra-conditional-access-details-modal";

interface IEntraConditionalAccessDetailsModalProps {
  details: IActivityDetailsWithActor;
  onCancel: () => void;
}

const EntraConditionalAccessDetailsModal = ({
  details,
  onCancel,
}: IEntraConditionalAccessDetailsModalProps) => {
  const {
    enable_ios_ipados: enabled,
    require_additional_checks: additionalChecks,
    actor_full_name,
    fleet_initiated,
  } = details;

  const checksText = additionalChecks
    ? ", with additional checks"
    : ", without additional checks";

  return (
    <Modal
      title="Details"
      onExit={onCancel}
      onEnter={onCancel}
      className={baseClass}
    >
      <div className={`${baseClass}__modal-content`}>
        <p>
          <b>{fleet_initiated ? "Fleet" : actor_full_name}</b> turned{" "}
          {enabled ? "on" : "off"} Microsoft Entra conditional access for
          iOS/iPadOS hosts{enabled && checksText}.{" "}
          <CustomLink
            url={`${LEARN_MORE_ABOUT_BASE_LINK}/entra-additional-checks`}
            text="Learn more"
            newTab
          />
        </p>
      </div>
      <ModalFooter primaryButtons={<Button onClick={onCancel}>Done</Button>} />
    </Modal>
  );
};

export default EntraConditionalAccessDetailsModal;
