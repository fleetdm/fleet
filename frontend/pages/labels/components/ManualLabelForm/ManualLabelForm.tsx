import React, { useEffect, useState } from "react";
import { useQuery } from "react-query";
import { Row } from "react-table";
import { useDebouncedCallback } from "use-debounce";

import CustomLink from "components/CustomLink";
import CustomLinkSizeContext from "components/CustomLink/CustomLinkSizeContext";
import TargetsInput from "components/TargetsInput";
import useGitOpsMode from "hooks/useGitOpsMode";
import { IHost } from "interfaces/host";
import targetsAPI, { ITargetsSearchResponse } from "services/entities/targets";
import { DEFAULT_USE_QUERY_OPTIONS } from "utilities/constants";

import LabelForm from "../LabelForm";
import { ILabelFormData } from "../LabelForm/LabelForm";

import { generateTableHeaders } from "./LabelHostTargetTableConfig";

const baseClass = "ManualLabelForm";

export const LABEL_TARGET_HOSTS_INPUT_LABEL = "Select hosts";
const LABEL_TARGET_HOSTS_INPUT_PLACEHOLDER =
  "Search name, hostname, or serial number";
const DEBOUNCE_DELAY = 500;
const LABEL_YAML_DOCS_URL =
  "https://fleetdm.com/docs/configuration/yaml-files#labels";

export interface IManualLabelFormData {
  name: string;
  description: string;
  targetedHosts: IHost[];
}

interface ITargetsQueryKey {
  scope: string;
  query?: string | null;
  excludedHostIds?: number[];
}

interface IManualLabelFormProps {
  defaultName?: string;
  defaultDescription?: string;
  defaultTargetedHosts?: IHost[];
  teamName: string | null;
  onSave: (formData: IManualLabelFormData) => void;
  onCancel: () => void;
}

const ManualLabelForm = ({
  defaultName = "",
  defaultDescription = "",
  defaultTargetedHosts = [],
  teamName,
  onSave,
  onCancel,
}: IManualLabelFormProps) => {
  const { gitOpsModeEnabled: labelsGitOpsManaged } = useGitOpsMode("labels");
  const [searchQuery, setSearchQuery] = useState("");
  const [debouncedSearchQuery, setDebouncedSearchQuery] = useState("");
  const [isDebouncing, setIsDebouncing] = useState(false);
  const [targetedHosts, setTargetedHosts] = useState<IHost[]>(
    defaultTargetedHosts
  );

  const debounceSearch = useDebouncedCallback(
    (search: string) => {
      setDebouncedSearchQuery(search);
      setIsDebouncing(false);
    },
    DEBOUNCE_DELAY,
    { trailing: true }
  );

  // TODO: find a better way to debounce search requests
  useEffect(() => {
    setIsDebouncing(true);
    debounceSearch(searchQuery);
  }, [debounceSearch, searchQuery]);

  const {
    data: searchResults,
    isLoading: isLoadingSearchResults,
    isPreviousData: isPreviousSearchResults,
    isError: isErrorSearchResults,
  } = useQuery<
    ITargetsSearchResponse,
    Error,
    ITargetsSearchResponse,
    ITargetsQueryKey[]
  >(
    [
      {
        scope: "labels-targets-search",
        query: debouncedSearchQuery,
        excludedHostIds: targetedHosts.map((host) => host.id),
      },
    ],
    ({ queryKey }) => {
      const { query, excludedHostIds } = queryKey[0];
      return targetsAPI.search({
        query: query ?? "",
        excluded_host_ids: excludedHostIds ?? null,
      });
    },
    {
      ...DEFAULT_USE_QUERY_OPTIONS,
      select: (data) => data,
      enabled: searchQuery !== "",
      // Keeps the last results under the loading overlay while typing.
      keepPreviousData: true,
    }
  );

  const onHostSelect = (row: Row<IHost>) => {
    setTargetedHosts((prevHosts) => prevHosts.concat(row.original));
    setSearchQuery("");
  };

  const onHostRemove = (row: Row<IHost>) => {
    setTargetedHosts((prevHosts) =>
      prevHosts.filter((h) => h.id !== row.original.id)
    );
  };

  const onSaveNewLabel = (
    labelFormData: ILabelFormData,
    labelFormDataValid: boolean
  ) => {
    if (labelFormDataValid) {
      // values from LabelForm component must be valid too
      onSave({ ...labelFormData, targetedHosts });
    }
  };

  const onChangeSearchQuery = (value: string) => {
    setSearchQuery(value);
  };

  const tableConfig = generateTableHeaders();

  return (
    <div className={baseClass}>
      <LabelForm
        defaultName={defaultName}
        defaultDescription={defaultDescription}
        teamName={teamName}
        onCancel={onCancel}
        onSave={onSaveNewLabel}
        immutableFields={teamName ? ["fleets"] : []}
        gitOpsLocksDefinitionOnly
        additionalFields={
          <>
            <TargetsInput
              label={LABEL_TARGET_HOSTS_INPUT_LABEL}
              placeholder={LABEL_TARGET_HOSTS_INPUT_PLACEHOLDER}
              searchText={searchQuery}
              tableConfig={tableConfig}
              isTargetsLoading={
                isLoadingSearchResults ||
                isPreviousSearchResults ||
                isDebouncing
              }
              hasFetchError={isErrorSearchResults}
              searchResults={searchResults?.hosts ?? []}
              searchResultsTotal={searchResults?.total_hosts}
              targetedHosts={targetedHosts}
              setSearchText={onChangeSearchQuery}
              handleRowSelect={onHostSelect}
              handleRowRemove={onHostRemove}
            />
            {labelsGitOpsManaged && (
              <span className="form-field__help-text">
                <CustomLinkSizeContext.Provider value="small">
                  Omitting <b>hosts</b> in YAML preserves these hosts. Setting{" "}
                  <b>hosts</b> in YAML replaces them on the next GitOps run.{" "}
                  <CustomLink
                    newTab
                    text="Learn more"
                    url={LABEL_YAML_DOCS_URL}
                  />
                </CustomLinkSizeContext.Provider>
              </span>
            )}
          </>
        }
      />
    </div>
  );
};

export default ManualLabelForm;
