import React, { useContext, useRef, useState } from "react";
import { useQuery } from "react-query";

import Button from "components/buttons/Button";
import CustomLink from "components/CustomLink";
import DataError from "components/DataError";
import EmptyState from "components/EmptyState";
import GitOpsModeTooltipWrapper from "components/GitOpsModeTooltipWrapper";
import PageDescription from "components/PageDescription";
import Pagination from "components/Pagination";
import SectionHeader from "components/SectionHeader";
import Spinner from "components/Spinner";
import { notify } from "components/ToastNotification";
import { AppContext } from "context/app";
import { getErrorReason } from "interfaces/errors";
import { IMdmAsset, IMdmProfile, isAnyMDMConfigured } from "interfaces/mdm";
import PATHS from "router/paths";
import mdmAPI, {
  IListAssetsResponse,
  IMdmProfilesResponse,
} from "services/entities/mdm";
import { getPathWithQueryParams } from "utilities/url";

import UploadList from "../../../../../components/UploadList";
import { IOSSettingsCommonProps } from "../../OSSettingsNavItems";

import AddAssetModal from "./components/AddAssetModal";
import AssetListItem from "./components/AssetListItem";
import ConfigProfilesFilters, {
  ConfigProfilesTypeFilter,
} from "./components/ConfigProfilesFilters";
import ConfigProfileStatusModal from "./components/ConfigProfileStatusModal";
import DeleteAssetModal from "./components/DeleteAssetModal";
import DeleteProfileModal from "./components/DeleteProfileModal/DeleteProfileModal";
import ProfileListItem from "./components/ProfileListItem";
import ResendConfigProfileModal from "./components/ResendConfigProfileModal";

const PROFILES_PER_PAGE = 10;

const baseClass = "configuration-profiles";

const TYPE_FILTERS: ConfigProfilesTypeFilter[] = ["all", "profile", "asset"];

const parseIdList = (value?: string) =>
  (value ?? "")
    .split(",")
    .map(Number)
    .filter((id) => Number.isInteger(id) && id > 0);

type IConfigProfilesListItem =
  | { key: string; kind: "profile"; profile: IMdmProfile }
  | { key: string; kind: "asset"; asset: IMdmAsset };

export type IConfigurationProfilesProps = IOSSettingsCommonProps & {
  currentPage?: number;
};

const ConfigurationProfiles = ({
  currentTeamId,
  router,
  currentPage = 0,
  onMutation,
  locationQuery = {},
}: IConfigurationProfilesProps) => {
  const {
    config,
    isPremiumTier,
    isGlobalAdmin,
    isGlobalTechnician,
    isTeamTechnician,
  } = useContext(AppContext);

  const isTechnician = isGlobalTechnician || isTeamTechnician;
  const canAddConfigurationProfile = !isTechnician;
  // The "Turn on" button links to /settings/integrations/mdm, which is
  // gated to global admins only (AuthGlobalAdminRoutes).
  const canTurnOnMdm = !!isGlobalAdmin;

  const mdmEnabled = isAnyMDMConfigured(config?.mdm);
  // Assets are only referenced by Apple declaration (DDM) profiles.
  const assetsEnabled = !!isPremiumTier && !!config?.mdm.enabled_and_configured;

  const [showDeleteProfileModal, setShowDeleteProfileModal] = useState(false);
  const [
    showConfigProfileStatusModal,
    setShowConfigProfileStatusModal,
  ] = useState(false);
  const [
    showResendConfigProfileModal,
    setShowResendConfigProfileModal,
  ] = useState(false);
  const [isDeleting, setIsDeleting] = useState(false);
  const [showAddAssetModal, setShowAddAssetModal] = useState(false);
  const [showDeleteAssetModal, setShowDeleteAssetModal] = useState(false);
  const [isDeletingAsset, setIsDeletingAsset] = useState(false);

  // Filters live in the URL so other pages can link to a filtered list.
  const searchQuery = locationQuery.query ?? "";
  const labelIds = parseIdList(locationQuery.label_ids);
  const excludeLabelIds = parseIdList(locationQuery.exclude_label_ids);
  const typeFilter =
    TYPE_FILTERS.find((t) => t === locationQuery.type) ?? "all";
  const hasLabelFilter = labelIds.length > 0 || excludeLabelIds.length > 0;
  const hasActiveFilters =
    searchQuery !== "" || hasLabelFilter || typeFilter !== "all";
  // Assets have no label targets, so a label filter excludes them.
  const showAssets =
    assetsEnabled && typeFilter !== "profile" && !hasLabelFilter;
  const showProfiles = typeFilter !== "asset";

  const selectedProfile = useRef<IMdmProfile | null>(null);
  const selectedAsset = useRef<IMdmAsset | null>(null);
  const selectedStatusHostCount = useRef<number | null>(null);

  const {
    data: profilesData,
    isLoading: isLoadingProfiles,
    isError: isErrorProfiles,
    isPreviousData,
    refetch: refetchProfiles,
  } = useQuery<IMdmProfilesResponse, unknown>(
    [
      {
        scope: "profiles",
        team_id: currentTeamId,
        page: currentPage,
        per_page: PROFILES_PER_PAGE,
        query: searchQuery,
        label_ids: labelIds.join(","),
        exclude_label_ids: excludeLabelIds.join(","),
      },
    ],
    () =>
      mdmAPI.getProfiles({
        fleet_id: currentTeamId,
        page: currentPage,
        per_page: PROFILES_PER_PAGE,
        query: searchQuery,
        label_ids: labelIds.join(","),
        exclude_label_ids: excludeLabelIds.join(","),
      }),
    {
      enabled: mdmEnabled && showProfiles,
      keepPreviousData: true,
      refetchOnWindowFocus: false,
    }
  );
  const profiles = profilesData?.profiles;
  const meta = profilesData?.meta;

  const {
    data: assets,
    isLoading: isLoadingAssets,
    refetch: refetchAssets,
  } = useQuery<IListAssetsResponse, unknown, IMdmAsset[]>(
    [{ scope: "assets", team_id: currentTeamId }],
    () => mdmAPI.getAssets({ fleet_id: currentTeamId }),
    {
      enabled: assetsEnabled,
      refetchOnWindowFocus: false,
      select: (res) => res.assets ?? [],
      // Assets are secondary here; don't hide the profiles if they fail.
      onError: (e) =>
        notify.error("Couldn't load assets. Please try again.", {
          response: e,
        }),
    }
  );

  const onCancelInfo = () => {
    selectedProfile.current = null;
    setShowConfigProfileStatusModal(false);
  };

  // Add and edit are full pages; keep the fleet so they come back here.
  const fleetQuery = { fleet_id: isPremiumTier ? currentTeamId : undefined };
  const onClickAdd = () => {
    router.push(
      getPathWithQueryParams(PATHS.CONTROLS_CUSTOM_SETTINGS_NEW, fleetQuery)
    );
  };

  const onCancelDelete = () => {
    selectedProfile.current = null;
    setShowDeleteProfileModal(false);
  };

  const onDeleteProfile = async (profileId: string) => {
    setIsDeleting(true);
    try {
      await mdmAPI.deleteProfile(profileId);
      refetchProfiles();
      onMutation();
      notify.success("Successfully deleted.");
    } catch (e) {
      const reason = getErrorReason(e, {
        reasonIncludes: "Policy automations",
      });
      if (reason === "") {
        notify.error("Couldn't delete. Please try again.", { response: e });
      } else {
        notify.error(reason, { response: e });
      }
    } finally {
      selectedProfile.current = null;
      setShowDeleteProfileModal(false);
    }
    setIsDeleting(false);
  };

  const onClickDeleteAsset = (asset: IMdmAsset) => {
    selectedAsset.current = asset;
    setShowDeleteAssetModal(true);
  };

  const onCancelDeleteAsset = () => {
    selectedAsset.current = null;
    setShowDeleteAssetModal(false);
  };

  const onDeleteAsset = async (assetUuid: string) => {
    setIsDeletingAsset(true);
    try {
      await mdmAPI.deleteAsset(assetUuid);
      refetchAssets();
      notify.success("Successfully deleted.");
    } catch (e) {
      notify.error(getErrorReason(e) || "Couldn't delete. Please try again.", {
        response: e,
      });
    } finally {
      selectedAsset.current = null;
      setShowDeleteAssetModal(false);
      setIsDeletingAsset(false);
    }
  };

  const listQueryParams = {
    ...fleetQuery,
    query: searchQuery || undefined,
    label_ids: labelIds.join(",") || undefined,
    exclude_label_ids: excludeLabelIds.join(",") || undefined,
    type: typeFilter === "all" ? undefined : typeFilter,
  };
  const getListPath = (params: Partial<typeof listQueryParams>, page: number) =>
    getPathWithQueryParams(PATHS.CONTROLS_CUSTOM_SETTINGS, {
      ...params,
      page: page || undefined,
    });

  const onPrevPage = () => {
    router.push(getListPath(listQueryParams, currentPage - 1));
  };

  const onNextPage = () => {
    router.push(getListPath(listQueryParams, currentPage + 1));
  };

  // A filter change gives a new result set, so it goes back to the first
  // page. Replace, not push, so typing a search doesn't flood history.
  const updateFilters = (changes: Partial<typeof listQueryParams>) => {
    router.replace(getListPath({ ...listQueryParams, ...changes }, 0));
  };

  const onSearchQueryChange = (value: string) => {
    updateFilters({ query: value.trim() || undefined });
  };

  const onTypeFilterChange = (type: ConfigProfilesTypeFilter) => {
    updateFilters({ type: type === "all" ? undefined : type });
  };

  // The dropdown picks one included label and clears any other label filters.
  const onLabelIdChange = (labelId: number | undefined) => {
    updateFilters({
      label_ids: labelId === undefined ? undefined : String(labelId),
      exclude_label_ids: undefined,
    });
  };

  const onClickInfo = (profile: IMdmProfile) => {
    selectedProfile.current = profile;
    setShowConfigProfileStatusModal(true);
  };

  const onClickEdit = (profile: IMdmProfile) => {
    router.push(
      getPathWithQueryParams(
        PATHS.CONTROLS_CUSTOM_SETTINGS_EDIT(profile.profile_uuid),
        fleetQuery
      )
    );
  };

  const onClickDelete = (profile: IMdmProfile) => {
    selectedProfile.current = profile;
    setShowDeleteProfileModal(true);
  };

  const renderProfileList = () => {
    if (
      (showProfiles && isLoadingProfiles) ||
      (assetsEnabled && isLoadingAssets)
    ) {
      return <Spinner />;
    }

    if (showProfiles && isErrorProfiles) {
      return <DataError />;
    }

    // Profiles are paginated and filtered server-side and assets aren't, so
    // assets are filtered here and listed once, on the first page.
    const filteredAssets =
      currentPage === 0 && showAssets
        ? (assets ?? []).filter((asset) =>
            asset.name.toLowerCase().includes(searchQuery.toLowerCase())
          )
        : [];
    const listItems: IConfigProfilesListItem[] = [
      ...filteredAssets.map(
        (asset): IConfigProfilesListItem => ({
          key: asset.asset_uuid,
          kind: "asset",
          asset,
        })
      ),
      ...(showProfiles ? profiles ?? [] : []).map(
        (profile): IConfigProfilesListItem => ({
          key: profile.profile_uuid,
          kind: "profile",
          profile,
        })
      ),
    ];

    if (!listItems.length && hasActiveFilters) {
      return (
        <EmptyState
          variant="list"
          header="No items match the current search criteria"
          info="Try a different search or filter."
        />
      );
    }

    if (!listItems.length) {
      return (
        <EmptyState
          variant="list"
          header="No configuration profiles"
          info={
            canAddConfigurationProfile
              ? "Add a configuration profile to enforce custom settings on your hosts."
              : "No configuration profiles have been added."
          }
          primaryButton={
            canAddConfigurationProfile ? (
              <GitOpsModeTooltipWrapper
                renderChildren={(disableChildren) => (
                  <Button disabled={disableChildren} onClick={onClickAdd}>
                    Add profile
                  </Button>
                )}
              />
            ) : undefined
          }
        />
      );
    }

    return (
      <>
        <UploadList
          keyAttribute="key"
          listItems={listItems}
          ListItemComponent={({ listItem }) =>
            listItem.kind === "asset" ? (
              <AssetListItem
                asset={listItem.asset}
                onClickDelete={onClickDeleteAsset}
                isTechnician={isTechnician}
              />
            ) : (
              <ProfileListItem
                isPremium={!!isPremiumTier}
                profile={listItem.profile}
                onClickInfo={onClickInfo}
                onClickEdit={onClickEdit}
                onClickDelete={onClickDelete}
                isTechnician={isTechnician}
              />
            )
          }
        />
        <Pagination
          disableNext={
            !showProfiles || isPreviousData || !meta?.has_next_results
          }
          disablePrev={isPreviousData || !meta?.has_previous_results}
          hidePagination={
            !showProfiles ||
            (!meta?.has_next_results && !meta?.has_previous_results)
          }
          onNextPage={onNextPage}
          onPrevPage={onPrevPage}
        />
      </>
    );
  };

  const profilesDescription = (
    <>
      {isTechnician
        ? "View configuration profiles."
        : "Create and upload configuration profiles to apply custom settings."}{" "}
      <CustomLink
        newTab
        text="Learn more"
        url="https://fleetdm.com/guides/custom-os-settings"
      />
    </>
  );

  // Hide the filters on an empty first page, where they'd filter nothing.
  const isEmptyUnfiltered =
    !hasActiveFilters &&
    currentPage === 0 &&
    !profiles?.length &&
    !(assetsEnabled && assets?.length);

  const showAddProfileButton = mdmEnabled && canAddConfigurationProfile;
  const showAdvancedButton = assetsEnabled && canAddConfigurationProfile;

  return (
    <div className={baseClass}>
      <SectionHeader title="Configuration profiles" alignLeftHeaderVertically />
      <div className={`${baseClass}__header`}>
        <PageDescription variant="right-panel" content={profilesDescription} />
        {(showAdvancedButton || showAddProfileButton) && (
          <GitOpsModeTooltipWrapper
            position="left"
            renderChildren={(disableChildren) => (
              <div className={`${baseClass}__header-actions`}>
                {showAdvancedButton && (
                  <Button
                    variant="secondary"
                    size="small"
                    onClick={() => setShowAddAssetModal(true)}
                    disabled={disableChildren}
                  >
                    Advanced
                  </Button>
                )}
                {showAddProfileButton && (
                  <Button
                    size="small"
                    onClick={onClickAdd}
                    disabled={disableChildren}
                    icon="plus"
                  >
                    Add profile
                  </Button>
                )}
              </div>
            )}
          />
        )}
      </div>
      {!mdmEnabled ? (
        <EmptyState
          variant="header-list"
          header="Additional configuration required"
          info="MDM must be turned on to add configuration profiles."
          primaryButton={
            canTurnOnMdm ? (
              <Button onClick={() => router.push(PATHS.ADMIN_INTEGRATIONS_MDM)}>
                Turn on
              </Button>
            ) : undefined
          }
        />
      ) : (
        <>
          {!isEmptyUnfiltered && (
            <ConfigProfilesFilters
              currentTeamId={currentTeamId}
              showTypeFilter={assetsEnabled}
              searchQuery={searchQuery}
              typeFilter={typeFilter}
              labelIds={labelIds}
              excludeLabelIds={excludeLabelIds}
              onSearchQueryChange={onSearchQueryChange}
              onTypeFilterChange={onTypeFilterChange}
              onLabelIdChange={onLabelIdChange}
            />
          )}
          {renderProfileList()}
        </>
      )}
      {showAddAssetModal && (
        <AddAssetModal
          currentTeamId={currentTeamId}
          onUpload={refetchAssets}
          closeModal={() => setShowAddAssetModal(false)}
        />
      )}
      {showDeleteAssetModal && selectedAsset.current && (
        <DeleteAssetModal
          assetUuid={selectedAsset.current.asset_uuid}
          onCancel={onCancelDeleteAsset}
          onDelete={onDeleteAsset}
          isDeleting={isDeletingAsset}
        />
      )}
      {showDeleteProfileModal && selectedProfile.current && (
        <DeleteProfileModal
          profileName={selectedProfile.current.name}
          profileId={selectedProfile.current.profile_uuid}
          platform={selectedProfile.current.platform}
          onCancel={onCancelDelete}
          onDelete={onDeleteProfile}
          isDeleting={isDeleting}
        />
      )}
      {showConfigProfileStatusModal && selectedProfile.current && (
        <ConfigProfileStatusModal
          teamId={currentTeamId}
          name={selectedProfile.current.name}
          uuid={selectedProfile.current.profile_uuid}
          payloadDisplayName={selectedProfile.current.payload_display_name}
          platform={selectedProfile.current.platform}
          onClickResend={(hostCount) => {
            selectedStatusHostCount.current = hostCount;
            setShowConfigProfileStatusModal(false);
            setShowResendConfigProfileModal(true);
          }}
          onExit={onCancelInfo}
        />
      )}
      {showResendConfigProfileModal &&
        selectedProfile.current &&
        selectedStatusHostCount.current && (
          <ResendConfigProfileModal
            name={selectedProfile.current.name}
            uuid={selectedProfile.current.profile_uuid}
            count={selectedStatusHostCount.current}
            onExit={() => {
              selectedStatusHostCount.current = null;
              setShowResendConfigProfileModal(false);
              setShowConfigProfileStatusModal(true);
            }}
          />
        )}
    </div>
  );
};

export default ConfigurationProfiles;
