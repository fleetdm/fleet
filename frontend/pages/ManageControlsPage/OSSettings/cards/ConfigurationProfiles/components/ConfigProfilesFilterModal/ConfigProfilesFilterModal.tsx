import React, { useState } from "react";

import Button from "components/buttons/Button";
// @ts-ignore
import Dropdown from "components/forms/fields/Dropdown";
import Modal from "components/Modal";
import { ILabelSummary } from "interfaces/label";

const baseClass = "config-profiles-filter-modal";

export interface IConfigProfilesLabelFilters {
  labelIds: number[];
  excludeLabelIds: number[];
}

interface IConfigProfilesFilterModalProps {
  labels: ILabelSummary[];
  filters: IConfigProfilesLabelFilters;
  onApply: (filters: IConfigProfilesLabelFilters) => void;
  onCancel: () => void;
}

const parseDropdownIds = (value: string | null) =>
  value ? value.split(",").map(Number) : [];

const ConfigProfilesFilterModal = ({
  labels,
  filters,
  onApply,
  onCancel,
}: IConfigProfilesFilterModalProps) => {
  const [labelIds, setLabelIds] = useState(filters.labelIds);
  const [excludeLabelIds, setExcludeLabelIds] = useState(
    filters.excludeLabelIds
  );

  // A label picked in one field is left out of the other, since a profile
  // can't both include and exclude it.
  const getOptions = (pickedElsewhere: number[]) =>
    labels
      .filter((label) => !pickedElsewhere.includes(label.id))
      .map((label) => ({ label: label.name, value: label.id }));

  const hasFilters = labelIds.length > 0 || excludeLabelIds.length > 0;

  const onSubmit = (evt: React.FormEvent<HTMLFormElement>) => {
    evt.preventDefault();
    onApply({ labelIds, excludeLabelIds });
  };

  const onClearAll = () => {
    setLabelIds([]);
    setExcludeLabelIds([]);
  };

  return (
    <Modal title="Settings" onExit={onCancel} className={baseClass}>
      <form onSubmit={onSubmit}>
        <div className={`${baseClass}__form`}>
          <Dropdown
            label="Include labels"
            name="include-labels"
            options={getOptions(excludeLabelIds)}
            value={labelIds.join(",")}
            onChange={(value: string | null) =>
              setLabelIds(parseDropdownIds(value))
            }
            helpText="Show profiles that include any of these labels."
            placeholder="All labels"
            multi
            searchable
            clearable
          />
          <Dropdown
            label="Exclude labels"
            name="exclude-labels"
            options={getOptions(labelIds)}
            value={excludeLabelIds.join(",")}
            onChange={(value: string | null) =>
              setExcludeLabelIds(parseDropdownIds(value))
            }
            helpText="Show profiles that exclude any of these labels."
            placeholder="All labels"
            multi
            searchable
            clearable
          />
        </div>
        <div className={`${baseClass}__btn-wrap`}>
          {hasFilters && (
            <Button variant="secondary" onClick={onClearAll}>
              Clear all
            </Button>
          )}
          <div className="modal-cta-wrap">
            <Button type="submit">Apply</Button>
            <Button variant="secondary" onClick={onCancel}>
              Cancel
            </Button>
          </div>
        </div>
      </form>
    </Modal>
  );
};

export default ConfigProfilesFilterModal;
