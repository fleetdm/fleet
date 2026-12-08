import React, { useState } from "react";
import { useQuery } from "react-query";

import Button from "components/buttons/Button";
import SearchField from "components/forms/fields/SearchField";
import TooltipWrapper from "components/TooltipWrapper";
import labelsAPI, { getCustomLabels } from "services/entities/labels";

import ConfigProfilesFilterModal, {
  IConfigProfilesLabelFilters,
} from "../ConfigProfilesFilterModal/ConfigProfilesFilterModal";

const baseClass = "config-profiles-filters";

interface IConfigProfilesFiltersProps {
  currentTeamId: number;
  searchQuery: string;
  labelIds: number[];
  excludeLabelIds: number[];
  onSearchQueryChange: (query: string) => void;
  onLabelFiltersChange: (filters: IConfigProfilesLabelFilters) => void;
}

const ConfigProfilesFilters = ({
  currentTeamId,
  searchQuery,
  labelIds,
  excludeLabelIds,
  onSearchQueryChange,
  onLabelFiltersChange,
}: IConfigProfilesFiltersProps) => {
  const [showFilterModal, setShowFilterModal] = useState(false);

  const { data: labels = [] } = useQuery(
    [{ scope: "labelsSummary", team_id: currentTeamId }],
    () =>
      labelsAPI
        .summary(currentTeamId)
        .then((res) => getCustomLabels(res.labels)),
    { refetchOnWindowFocus: false }
  );

  const hasLabelFilters = labelIds.length > 0 || excludeLabelIds.length > 0;

  // Labels from a link may not exist in this fleet; show their IDs instead.
  const labelNames = (ids: number[]) =>
    ids
      .map((id) => labels.find((label) => label.id === id)?.name ?? `#${id}`)
      .join(", ");

  const renderFilterTooltip = () => (
    <>
      {labelIds.length > 0 && <div>Include labels: {labelNames(labelIds)}</div>}
      {excludeLabelIds.length > 0 && (
        <div>Exclude labels: {labelNames(excludeLabelIds)}</div>
      )}
    </>
  );

  return (
    <div className={baseClass}>
      {hasLabelFilters && (
        <TooltipWrapper
          tipContent={renderFilterTooltip()}
          position="top"
          underline={false}
          showArrow
          tipOffset={8}
        >
          <button
            type="button"
            className={`${baseClass}__filter-pill`}
            onClick={() => setShowFilterModal(true)}
          >
            Filtered
          </button>
        </TooltipWrapper>
      )}
      <Button
        type="button"
        variant="secondary"
        icon="settings"
        ariaLabel="Configure profile filters"
        onClick={() => setShowFilterModal(true)}
      />
      <div className={`${baseClass}__search`}>
        <SearchField
          placeholder="Search by name"
          defaultValue={searchQuery}
          onChange={onSearchQueryChange}
        />
      </div>
      {showFilterModal && (
        <ConfigProfilesFilterModal
          labels={labels}
          filters={{ labelIds, excludeLabelIds }}
          onApply={(filters) => {
            onLabelFiltersChange(filters);
            setShowFilterModal(false);
          }}
          onCancel={() => setShowFilterModal(false)}
        />
      )}
    </div>
  );
};

export default ConfigProfilesFilters;
