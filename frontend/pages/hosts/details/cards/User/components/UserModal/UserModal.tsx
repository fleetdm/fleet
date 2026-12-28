import React from "react";

import Button from "components/buttons/Button";
import DataSet from "components/DataSet";
import Modal from "components/Modal";
import ModalFooter from "components/ModalFooter";
import { IHostEndUser } from "interfaces/host";
import { DEFAULT_EMPTY_CELL_VALUE } from "utilities/constants";

import {
  generateFullNameValues,
  generateGroupsValues,
  generateUsernameValues,
  sortCustomAttributes,
} from "../../helpers";

const baseClass = "user-modal";

interface IUserModalProps {
  endUser: IHostEndUser;
  onExit: () => void;
}

interface IUserModalRow {
  name: string;
  value: string;
}

const renderSection = (title: string, rows: IUserModalRow[]) => (
  <section className={`${baseClass}__section`}>
    <h3 className={`${baseClass}__section-title`}>{title}</h3>
    <dl className={`${baseClass}__list`}>
      {rows.map(({ name, value }) => (
        <DataSet
          key={name}
          title={name}
          value={value || DEFAULT_EMPTY_CELL_VALUE}
          multiline
        />
      ))}
    </dl>
  </section>
);

const UserModal = ({ endUser, onExit }: IUserModalProps) => {
  const endUsers = [endUser];
  // Listed A–Z by label, like the custom attributes below.
  const builtIn: IUserModalRow[] = [
    { name: "Department", value: endUser.idp_department ?? "" },
    { name: "External ID", value: endUser.idp_id ?? "" },
    { name: "Full name", value: generateFullNameValues(endUsers).join("") },
    { name: "Groups", value: generateGroupsValues(endUsers).join(", ") },
    { name: "Username", value: generateUsernameValues(endUsers).join("") },
  ];
  const custom = sortCustomAttributes(endUser.idp_custom_attributes);

  return (
    <Modal title="User" className={baseClass} onExit={onExit} width="large">
      <>
        <div className={`${baseClass}__sections`}>
          {renderSection("Built-in", builtIn)}
          {custom.length > 0 && renderSection("Custom", custom)}
        </div>
        <ModalFooter
          primaryButtons={
            <Button type="button" onClick={onExit}>
              Done
            </Button>
          }
        />
      </>
    </Modal>
  );
};

export default UserModal;
