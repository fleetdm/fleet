import { noop, omit, pick } from "lodash";
import React, {
  useContext,
  useState,
  useCallback,
  useMemo,
  useEffect,
  useRef,
} from "react";
import { useErrorHandler } from "react-error-boundary";
import { useQuery, useQueryClient } from "react-query";
import { Params, InjectedRouter } from "react-router/lib/Router";
import { Tab, Tabs, TabList, TabPanel } from "react-tabs";

import CertificateInstallDetailsModal, {
  ICertificateInstallDetails,
} from "components/ActivityDetails/InstallDetails/CertificateInstallDetailsModal";
import {
  SoftwareInstallDetailsModal,
  IPackageInstallDetails,
} from "components/ActivityDetails/InstallDetails/SoftwareInstallDetailsModal/SoftwareInstallDetailsModal";
import {
  SoftwareIpaInstallDetailsModal,
  ISoftwareIpaInstallDetails,
} from "components/ActivityDetails/InstallDetails/SoftwareIpaInstallDetailsModal/SoftwareIpaInstallDetailsModal";
import { SoftwareScriptDetailsModal } from "components/ActivityDetails/InstallDetails/SoftwareScriptDetailsModal/SoftwareScriptDetailsModal";
import SoftwareUninstallDetailsModal, {
  ISWUninstallDetailsParentState,
} from "components/ActivityDetails/InstallDetails/SoftwareUninstallDetailsModal/SoftwareUninstallDetailsModal";
import {
  VppInstallDetailsModal,
  IVppInstallDetails,
} from "components/ActivityDetails/InstallDetails/VppInstallDetailsModal/VppInstallDetailsModal";
import NotifyBeforePatchingDetailsModal from "components/ActivityDetails/NotifyBeforePatchingDetailsModal";
import RotationFailedDetailsModal, {
  RotationFailedSubject,
} from "components/ActivityDetails/RotationFailedDetailsModal";
import { IShowActivityDetailsData } from "components/ActivityItem/ActivityItem";
import BackButton from "components/BackButton";
import CustomLink from "components/CustomLink/CustomLink";
import EmptyState from "components/EmptyState";
import IconStatusMessage from "components/IconStatusMessage";
import MainContent, { IMainContentConfig } from "components/MainContent";
import EnrollmentAttemptDetailsModal, {
  IEnrollmentAttemptDetailsModalProps,
} from "components/modals/EnrollmentAttemptDetailsModal";
import FailedEnrollmentProfileModal, {
  IFailedEnrollmentProfileModalProps,
} from "components/modals/FailedEnrollmentProfileModal";
import Spinner from "components/Spinner";
import TabNav from "components/TabNav";
import TabText from "components/TabText";
import { notify } from "components/ToastNotification";
import { AppContext } from "context/app";
import {
  ActivityType,
  IActivityDetails,
  IHostUpcomingActivity,
} from "interfaces/activity";
import {
  AI_SESSIONS_DEFAULT_SORT,
  IHostAISession,
} from "interfaces/ai_sessions";
import {
  IHostCertificate,
  CERTIFICATES_DEFAULT_SORT,
} from "interfaces/certificates";
import { ICommand } from "interfaces/command";
import { IHostCustomVital } from "interfaces/custom_host_vitals";
import { IHost, IMacadminsResponse, IHostResponse } from "interfaces/host";
import { ILabel } from "interfaces/label";
import { IListSort } from "interfaces/list_options";
import {
  canTriggerAPNSPing,
  FLEET_FILEVAULT_PROFILE_DISPLAY_NAME,
  isPersonalEnrollment,
} from "interfaces/mdm";
import {
  HostPlatform,
  isAppleDevice,
  isMacOS,
  isAndroid,
  isIPadOrIPhone,
  isLinuxLike,
  isWindows,
} from "interfaces/platform";
import { IHostPolicy } from "interfaces/policy";
import {
  IHostSoftware,
  resolveUninstallStatus,
  SCRIPT_PACKAGE_SOURCES,
  SoftwareInstallUninstallStatus,
} from "interfaces/software";
import { ITeam } from "interfaces/team";
import RunScriptDetailsModal from "pages/DashboardPage/cards/ActivityFeed/components/RunScriptDetailsModal";
import CommandResultsModal, {
  getIconName,
  getVerbForCommandStatus,
} from "pages/hosts/components/CommandDetailsModal";
import {
  getDiskEncryptionSettings,
  isMacOSDiskEncryptionEnforceOnly,
} from "pages/ManageControlsPage/OSSettings/cards/DiskEncryption/helpers";
import { getDisplayedSoftwareName } from "pages/SoftwarePage/helpers";
import PATHS from "router/paths";
import activitiesAPI, {
  IHostPastActivitiesResponse,
  IHostUpcomingActivitiesResponse,
} from "services/entities/activities";
import commandAPI from "services/entities/command";
import hostAPI, {
  IGetHostAISessionsApiParams,
  IGetHostAISessionsResponse,
  IGetHostCertificatesResponse,
  IGetHostCertsApiParams,
} from "services/entities/hosts";
import teamAPI, { ILoadTeamsResponse } from "services/entities/teams";
import {
  formatMdmCommandNameForActivityItem,
  getMdmCommandDisplayName,
} from "utilities/activityHelpers";
import {
  DOCUMENT_TITLE_SUFFIX,
  HOST_SUMMARY_DATA,
  HOST_VITALS_DATA,
  HOST_OSQUERY_DATA,
  DEFAULT_USE_QUERY_OPTIONS,
} from "utilities/constants";
import { timeAgo } from "utilities/date_format";
import {
  getHostOSDisplayName,
  normalizeEmptyValues,
  wrapFleetHelper,
} from "utilities/helpers";
import local from "utilities/local";
import permissions from "utilities/permissions";
import { getPathWithQueryParams } from "utilities/url";

import DeleteHostModal from "../../components/DeleteHostModal";
import TransferHostModal from "../../components/TransferHostModal";
import ActivityCard from "../cards/Activity";
import AgentOptionsCard from "../cards/AgentOptions";
import AISessionsCard from "../cards/AISessions";
import CertificatesCard from "../cards/Certificates";
import ControlsCard from "../cards/Controls";
import { shouldShowControlsTab } from "../cards/Controls/helpers";
import {
  countFailedControls,
  generateTableData,
} from "../cards/Controls/OSSettingsTableConfig";
import HostHeader from "../cards/HostHeader";
import SoftwareLibraryCard from "../cards/HostSoftwareLibrary";
import HostSummaryCard from "../cards/HostSummary";
import LabelsCard from "../cards/Labels";
import LocalUserAccountsCard from "../cards/LocalUserAccounts";
import MunkiIssuesCard from "../cards/MunkiIssues";
import PoliciesCard from "../cards/Policies";
import SoftwareInventoryCard from "../cards/Software";
import { parseHostSoftwareQueryParams } from "../cards/Software/HostSoftware";
import UserCard from "../cards/User";
import UpdateEndUserModal from "../cards/User/components/UpdateEndUserModal";
import VitalsCard from "../cards/Vitals";
import {
  HostMdmDeviceStatusUIState,
  getHostDeviceStatusUIState,
  getWipeRequestedUIState,
} from "../helpers";
import HostReportsTab from "../HostReportsTab";
import AISessionModal from "../modals/AISessionModal";
import CertificateDetailsModal from "../modals/CertificateDetailsModal";
import EditHostVitalModal from "../modals/EditHostVitalModal";
import HostOnlineHistoryModal from "../modals/HostOnlineHistoryModal";
import InventoryVersionsModal from "../modals/InventoryVersionsModal";
import LocationModal from "../modals/LocationModal";
import MDMStatusModal from "../modals/MDMStatusModal";
import VitalsModal from "../modals/VitalsModal";

import { useHostDetailsBanner } from "./components/HostDetailsBanners";
import ReleaseFromABModal from "./components/ReleaseFromABModal";
import {
  canShowMyDeviceButton,
  canViewHostAISessions,
  getErrorMessage,
  hasEverEnrolled,
  getCanManageSelfServiceProfiles,
  hasReportedVitals,
} from "./helpers";
import HostActionsDropdown from "./HostActionsDropdown/HostActionsDropdown";
import BootstrapPackageModal from "./modals/BootstrapPackageModal";
import CancelActivityModal from "./modals/CancelActivityModal";
import CancelCommandModal from "./modals/CancelCommandModal";
import CancelWindowsZeroTouchModal from "./modals/CancelWindowsZeroTouchModal";
import ClearPasscodeModal from "./modals/ClearPasscodeModal";
import DiskEncryptionKeyModal from "./modals/DiskEncryptionKeyModal";
import LockModal from "./modals/LockModal";
import ManagedAccountModal from "./modals/ManagedAccountModal";
import RecoveryLockPasswordModal from "./modals/RecoveryLockPasswordModal";
import ResetModal from "./modals/ResetModal";
import ScriptModalGroup from "./modals/ScriptModalGroup";
import SelectReportModal from "./modals/SelectReportModal";
import UnenrollMdmModal from "./modals/UnenrollMdmModal";
import UnlockModal from "./modals/UnlockModal";
import ViewUnlockPinModal from "./modals/ViewUnlockPinModal";
import WipeModal from "./modals/WipeModal";

const baseClass = "host-details";

const defaultCardClass = `${baseClass}__card`;
const fullWidthCardClass = `${baseClass}__card--full-width`;
const tripleHeightCardClass = `${baseClass}__card--triple-height`;

export const REFETCH_HOST_DETAILS_POLLING_INTERVAL = 2000; // 2 seconds
const ANDROID_SW_INSTALL_LEARN_MORE_LINK =
  "https://fleetdm.com/learn-more-about/install-google-play-apps";
const NIXOS_PACKAGE_MANAGEMENT_LINK =
  "https://fleetdm.com/learn-more-about/nixos-package-management";
const SOFTWARE_LIBRARY_UNSUPPORTED_HEADER =
  "Software library is currently not supported on this host";

/** Returns the empty state explaining why the software library is unsupported
 * on the host's platform, or undefined if it's supported. Android hosts don't
 * support software installs yet. iOS/iPadOS user-enrolled (BYOD
 * account-driven) hosts now do. */
const getSoftwareLibraryUnsupportedState = (platform: HostPlatform) => {
  if (isAndroid(platform)) {
    return {
      header: SOFTWARE_LIBRARY_UNSUPPORTED_HEADER,
      info: (
        <>
          Software install is coming soon.{" "}
          <CustomLink
            text="Learn more"
            url={ANDROID_SW_INSTALL_LEARN_MORE_LINK}
            newTab
          />
        </>
      ),
    };
  }
  if (platform === "nixos") {
    return {
      header: SOFTWARE_LIBRARY_UNSUPPORTED_HEADER,
      info: (
        <>
          Installing software on NixOS hosts happens outside of Fleet.{" "}
          <CustomLink
            text="Learn more"
            url={NIXOS_PACKAGE_MANAGEMENT_LINK}
            newTab
          />
        </>
      ),
    };
  }
  return undefined;
};

const ACTIVITY_CARD_DATA_STALE_TIME = 5000; // 5 seconds

const SHOW_MDM_COMMANDS_STORAGE_KEY = "hostDetailsShowMDMCommands";

export const getMDMCommandsToggleLocalState = (): boolean =>
  local.getItem(SHOW_MDM_COMMANDS_STORAGE_KEY) === "true";

export const setMDMCommandsToggleLocalState = (show: boolean): void => {
  local.setItem(SHOW_MDM_COMMANDS_STORAGE_KEY, show ? "true" : "false");
};

interface IHostDetailsProps {
  router: InjectedRouter; // v3
  location: {
    pathname: string;
    query: {
      page?: string;
      query?: string;
      order_key?: string;
      order_direction?: "asc" | "desc";
      fleet_id?: string;
      show_mdm_status?: string;
    };
    search?: string;
  };
  params: Params;
}

interface ISearchQueryData {
  searchQuery: string;
  sortHeader: string;
  sortDirection: string;
  pageSize: number;
  pageIndex: number;
}

interface IHostDetailsSubNavItem {
  name: React.ReactNode;
  title: string;
  pathname: string;
  count?: number;
}

const DEFAULT_ACTIVITY_PAGE_SIZE = 8;
const DEFAULT_CERTIFICATES_PAGE_SIZE = 10;
const DEFAULT_CERTIFICATES_PAGE = 0;
const DEFAULT_AI_SESSIONS_PAGE_SIZE = 10;

const HostDetailsPage = ({
  router,
  location,
  params: { host_id },
}: IHostDetailsProps): JSX.Element => {
  const hostIdFromURL = /^\d+$/.test(host_id) ? Number(host_id) : NaN;

  const {
    config,
    currentUser,
    isGlobalAdmin = false,
    isGlobalMaintainer,
    isGlobalTechnician,
    isTeamMaintainerOrTeamAdmin,
    isPremiumTier = false,
    isOnlyObserver,
    filteredHostsPath,
    currentTeam,
    isMacMdmEnabledAndConfigured,
  } = useContext(AppContext);

  // The host list the user came from, so leaving this page keeps their fleet and filters
  const hostsListPath =
    filteredHostsPath ||
    getPathWithQueryParams(PATHS.MANAGE_HOSTS, {
      fleet_id: location.query.fleet_id,
    });

  const handlePageError = useErrorHandler();

  if (!hostIdFromURL) {
    handlePageError({ status: 404 });
  }

  const [showDeleteHostModal, setShowDeleteHostModal] = useState(false);
  const [showTransferHostModal, setShowTransferHostModal] = useState(false);
  const [showSelectReportModal, setShowSelectReportModal] = useState(false);
  const [showScriptModalGroup, setShowScriptModalGroup] = useState(false);
  const [showUnenrollMdmModal, setShowUnenrollMdmModal] = useState(false);
  const [showDiskEncryptionModal, setShowDiskEncryptionModal] = useState(false);
  const [
    showRecoveryLockPasswordModal,
    setShowRecoveryLockPasswordModal,
  ] = useState(false);
  const [showManagedAccountModal, setShowManagedAccountModal] = useState(false);
  const [showBootstrapPackageModal, setShowBootstrapPackageModal] = useState(
    false
  );
  const [showLockHostModal, setShowLockHostModal] = useState(false);
  const [showUnlockHostModal, setShowUnlockHostModal] = useState(false);
  // The PIN belongs to one host: remember which host opened the modal so it
  // can't mount (and request a PIN) for a different host after navigation.
  const [viewUnlockPinHostId, setViewUnlockPinHostId] = useState<number | null>(
    null
  );
  useEffect(() => {
    setViewUnlockPinHostId(null);
  }, [hostIdFromURL]);
  const [showWipeModal, setShowWipeModal] = useState(false);
  const [showResetModal, setShowResetModal] = useState(false);
  const [showUpdateEndUserModal, setShowUpdateEndUserModal] = useState(false);
  // Undefined used to return to true after closing the lock modal
  const [showLocationModal, setShowLocationModal] = useState<
    boolean | undefined
  >(false);
  const [showMDMStatusModal, setShowMDMStatusModal] = useState(
    location.query.show_mdm_status === "true"
  );
  const [showVitalsModal, setShowVitalsModal] = useState(false);
  const [showOnlineHistoryModal, setShowOnlineHistoryModal] = useState(false);
  // Sync MDM status modal state when the query param changes while mounted
  // (e.g., browser back/forward navigation).
  useEffect(() => {
    setShowMDMStatusModal(location.query.show_mdm_status === "true");
  }, [location.query.show_mdm_status]);

  const [showClearPasscodeModal, setShowClearPasscodeModal] = useState(false);
  const [
    showCancelWindowsZeroTouchModal,
    setShowCancelWindowsZeroTouchModal,
  ] = useState(false);
  // Set from a successful cancel, which says what the status is now; the host's next fetch agrees. Keyed by host ID so a
  // cancel that finishes after navigating to another host (e.g. with browser history) doesn't mark that host canceled.
  const [
    windowsZeroTouchCanceledHostId,
    setWindowsZeroTouchCanceledHostId,
  ] = useState<number | null>(null);
  useEffect(() => {
    setShowCancelWindowsZeroTouchModal(false);
  }, [host_id]);
  const [showReleaseFromABModal, setShowReleaseFromABModal] = useState(false);

  const [
    editingCustomHostVital,
    setEditingCustomHostVital,
  ] = useState<IHostCustomVital | null>(null);

  // General-use updating state
  const [isUpdating, setIsUpdating] = useState(false);

  // Used in activities to show run script details modal
  const [scriptExecutionId, setScriptExecutiontId] = useState("");
  const [
    packageInstallDetails,
    setPackageInstallDetails,
  ] = useState<IPackageInstallDetails | null>(null);
  const [
    scriptPackageDetails,
    setScriptPackageDetails,
  ] = useState<IPackageInstallDetails | null>(null);
  const [
    ipaPackageInstallDetails,
    setIpaPackageInstallDetails,
  ] = useState<ISoftwareIpaInstallDetails | null>(null);
  const [
    packageUninstallDetails,
    setPackageUninstallDetails,
  ] = useState<ISWUninstallDetailsParentState | null>(null);
  const [
    activityVPPInstallDetails,
    setActivityVPPInstallDetails,
  ] = useState<IVppInstallDetails | null>(null);
  const [
    certificateInstallDetails,
    setCertificateInstallDetails,
  ] = useState<ICertificateInstallDetails | null>(null);
  const [mdmCommandDetails, setMdmCommandDetails] = useState<ICommand | null>(
    null
  );
  const [activityCommandDetails, setActivityCommandDetails] = useState<{
    host_uuid: string;
    command_uuid: string;
    actor_full_name?: string;
  } | null>(null);
  const [
    enrollmentProfileFailedDetails,
    setEnrollmentProfileFailedDetails,
  ] = useState<Omit<IFailedEnrollmentProfileModalProps, "onDone"> | null>(null);
  const [
    notifyBeforePatchingDetails,
    setNotifyBeforePatchingDetails,
  ] = useState<IActivityDetails | null>(null);
  const [
    enrollmentRejectedDetails,
    setEnrollmentRejectedDetails,
  ] = useState<Omit<IEnrollmentAttemptDetailsModalProps, "onDone"> | null>(
    null
  );
  const [rotationFailedDetails, setRotationFailedDetails] = useState<{
    detail: string;
    hostDisplayName: string;
    subject?: RotationFailedSubject;
    createdAt?: string;
  } | null>(null);

  // React Router reuses this component when only host_id changes.
  const [refetchStart, setRefetchStart] = useState<{
    hostId: number;
    at: number;
    byUser: boolean;
  } | null>(null);
  const refetchStartTime =
    refetchStart?.hostId === hostIdFromURL ? refetchStart.at : null;
  const isUserRequestedRefetch =
    refetchStart?.hostId === hostIdFromURL && refetchStart.byUser;
  // Holds the pending next-poll timer so a focus-triggered re-entry into
  // `onSuccess` can replace it instead of stacking a second loop.
  const pollingTimerRef = useRef<NodeJS.Timeout | null>(null);
  // Last hostId whose refetch cycle timed out. Blocks the focus-triggered
  // "timer just started" branch from restarting a cycle on a stale server
  // `refetch_requested: true` after give-up.
  const timedOutHostIdRef = useRef<number | null>(null);
  const [showRefetchSpinner, setShowRefetchSpinner] = useState(false);
  const [usersState, setUsersState] = useState<{ username: string }[]>([]);
  const [usersSearchString, setUsersSearchString] = useState("");
  const [refetchTimeout, setRefetchTimeout] = useState<NodeJS.Timeout | null>(
    null
  );
  const queryClient = useQueryClient();

  const [
    hostMdmDeviceStatus,
    setHostMdmDeviceState,
  ] = useState<HostMdmDeviceStatusUIState>("unlocked");
  const [
    selectedHostSWForInventoryVersions,
    setSelectedHostSWForInventoryVersions,
  ] = useState<IHostSoftware | null>(null);
  const [
    selectedCancelActivity,
    setSelectedCancelActivity,
  ] = useState<IHostUpcomingActivity | null>(null);
  const [
    selectedCancelCommand,
    setSelectedCancelCommand,
  ] = useState<ICommand | null>(null);

  // activity states
  const [activeActivityTab, setActiveActivityTab] = useState<
    "past" | "upcoming"
  >("past");
  const [activityPage, setActivityPage] = useState(0);
  // Per-browser rather than per-user: whether this becomes a shared default is
  // still open, so keep the fix clear of where the preference ends up living.
  const [showMDMCommands, setShowMDMCommands] = useState(
    getMDMCommandsToggleLocalState
  );

  const updateShowMDMCommands = useCallback((show: boolean) => {
    setActivityPage(0);
    setShowMDMCommands(show);
    setMDMCommandsToggleLocalState(show);
  }, []);

  // certificates states
  const [
    selectedCertificate,
    setSelectedCertificate,
  ] = useState<IHostCertificate | null>(null);
  const [certificatePage, setCertificatePage] = useState(
    DEFAULT_CERTIFICATES_PAGE
  );
  const [sortCerts, setSortCerts] = useState<IListSort>({
    ...CERTIFICATES_DEFAULT_SORT,
  });

  // AI sessions states
  const [
    selectedAISession,
    setSelectedAISession,
  ] = useState<IHostAISession | null>(null);
  const [aiSessionsPage, setAISessionsPage] = useState(0);
  const [sortAISessions, setSortAISessions] = useState<IListSort>({
    ...AI_SESSIONS_DEFAULT_SORT,
  });

  // The route keeps this page mounted when moving to another host.
  useEffect(() => {
    setSelectedAISession(null);
    setAISessionsPage(0);
    setSortAISessions({ ...AI_SESSIONS_DEFAULT_SORT });
  }, [hostIdFromURL]);

  const { data: teams, isError: isTeamsError } = useQuery<
    ILoadTeamsResponse,
    Error,
    ITeam[]
  >("teams", () => teamAPI.loadAll(), {
    enabled: !!hostIdFromURL && !!isPremiumTier,
    retry: false,
    select: (data: ILoadTeamsResponse) => data.fleets,
  });

  const { data: macadmins, refetch: refetchMacadmins } = useQuery(
    ["macadmins", hostIdFromURL],
    () => hostAPI.loadHostDetailsExtension(hostIdFromURL, "macadmins"),
    {
      enabled: !!hostIdFromURL, // TODO(android): disable for unsupported platforms?
      retry: false,
      select: (data: IMacadminsResponse) => data.macadmins,
    }
  );

  const {
    data: hostCertificates,
    isError: isErrorHostCertificates,
    refetch: refetchHostCertificates,
  } = useQuery<
    IGetHostCertificatesResponse,
    Error,
    IGetHostCertificatesResponse,
    Array<IGetHostCertsApiParams & { scope: "host-certificates" }>
  >(
    [
      {
        scope: "host-certificates",
        host_id: hostIdFromURL,
        page: certificatePage,
        per_page: DEFAULT_CERTIFICATES_PAGE_SIZE,
        order_key: sortCerts.order_key,
        order_direction: sortCerts.order_direction,
      },
    ],
    ({ queryKey }) => hostAPI.getHostCertificates(queryKey[0]),
    {
      ...DEFAULT_USE_QUERY_OPTIONS,
      // FIXME: is it worth disabling for unsupported platforms? we'd have to workaround the a
      // catch-22 where we need to know the platform to know if it's supported but we also need to
      // be able to include the cert refetch in the hosts query hook.
      enabled: !!hostIdFromURL,
      keepPreviousData: true,
      staleTime: 15000,
    }
  );

  const refetchExtensions = () => {
    macadmins !== null && refetchMacadmins();
    hostCertificates && refetchHostCertificates();
    // Not on cached data: keepPreviousData holds the last host's sessions
    // after moving to one whose card is hidden, and refetch ignores enabled.
    // eslint-disable-next-line @typescript-eslint/no-use-before-define
    showAISessionsCard && refetchHostAISessions();
  };

  // Clears any pending next-poll timer so re-entries into onSuccess (e.g. react-query's
  // refetchOnWindowFocus) replace the existing timer instead of stacking.
  const clearPollingTimer = () => {
    if (pollingTimerRef.current) {
      clearTimeout(pollingTimerRef.current);
      pollingTimerRef.current = null;
    }
  };

  /**
   * Hides refetch spinner and resets refetch timer,
   * ensuring no stale timeout triggers on new requests.
   */
  const resetHostRefetchStates = () => {
    setShowRefetchSpinner(false);
    setRefetchStart(null);
    clearPollingTimer();
  };

  // Replaces any pending timer, then schedules the next poll. refetchHostDetails /
  // refetchExtensions are bound at call time (always after mount), so the forward
  // references are safe.
  const scheduleNextPoll = () => {
    clearPollingTimer();
    pollingTimerRef.current = setTimeout(() => {
      pollingTimerRef.current = null;
      // eslint-disable-next-line @typescript-eslint/no-use-before-define
      refetchHostDetails();
      refetchExtensions();
    }, REFETCH_HOST_DETAILS_POLLING_INTERVAL);
  };

  const {
    isLoading: isLoadingHost,
    data: host,
    refetch: refetchHostDetails,
  } = useQuery<IHostResponse, Error, IHost>(
    ["host", hostIdFromURL],
    () => hostAPI.loadHostDetails(hostIdFromURL),
    {
      enabled: !!hostIdFromURL,
      retry: false,
      select: (data: IHostResponse) => data.host,
      onSuccess: (returnedHost) => {
        // Server flipped THIS host's refetch_requested back to false, so a prior
        // timeout for this host is no longer "sticky". Scope the clear to the
        // current host so navigating A (timed out) -> B -> A doesn't forget A's
        // timeout and restart its cycle.
        if (
          !returnedHost.refetch_requested &&
          timedOutHostIdRef.current === hostIdFromURL
        ) {
          timedOutHostIdRef.current = null;
        }
        // If this host's previous refetch cycle gave up and the server still reports
        // refetch_requested: true (common with slow hosts), skip the restart path so a
        // focus-triggered re-entry doesn't open a fresh 60s window + repeat toast.
        const alreadyTimedOut =
          timedOutHostIdRef.current === hostIdFromURL &&
          refetchStartTime === null;
        // If API returns refetch_requested: true,
        // only set timer if *not* already set!
        // Pending hosts carry the flag from the moment they're created, so ignore it unless the host has enrolled and
        // can actually return vitals. On a never-enrolled host only a click (within first 60s) sets refetchStartTime,
        // so an explicit request still gets its spinner and its feedback.
        if (
          returnedHost.refetch_requested &&
          (hasEverEnrolled(returnedHost) || refetchStartTime !== null) &&
          !alreadyTimedOut
        ) {
          if (!refetchStartTime) {
            setRefetchStart({
              hostId: hostIdFromURL,
              at: Date.now(),
              byUser: false,
            });
          }
          setShowRefetchSpinner(true);

          // If Android, don't run timers/polling logic
          if (!isAndroid(returnedHost.platform)) {
            // A host without vitals is still on its enrollment refetch, which nobody asked for, so only a Refetch click gets toasts.
            const shouldNotify =
              hasReportedVitals(returnedHost) || isUserRequestedRefetch;
            // Compute how long since timer started (if set)
            const totalElapsedTime = refetchStartTime
              ? Date.now() - refetchStartTime
              : 0;
            if (!refetchStartTime) {
              // Timer just started - poll again after interval!
              if (
                returnedHost.status === "online" ||
                isIPadOrIPhone(returnedHost.platform)
              ) {
                scheduleNextPoll();
              } else {
                resetHostRefetchStates();
              }
            } else if (totalElapsedTime < 60000) {
              // Timer running, still inside poll window
              if (
                returnedHost.status === "online" ||
                isIPadOrIPhone(returnedHost.platform)
              ) {
                scheduleNextPoll();
              } else {
                if (shouldNotify) {
                  notify.error(
                    `This host is offline. Please try refetching host vitals later.`
                  );
                }
                resetHostRefetchStates();
              }
            } else {
              // Total elapsed poll window exceeded (60s), stop and alert
              if (shouldNotify) {
                notify.error(
                  `Refetch sent but vitals are taking longer than expected to load. You’ll see an update when the host responds.`
                );
              }
              timedOutHostIdRef.current = hostIdFromURL;
              resetHostRefetchStates();
            }
          }
        } else {
          // Not refetching: reset spinner and timer
          resetHostRefetchStates();
        }

        setHostMdmDeviceState(
          getHostDeviceStatusUIState(
            returnedHost.mdm.device_status,
            returnedHost.mdm.pending_action
          )
        );
        setUsersState(returnedHost.users || []);
      },
      onError: (error) => handlePageError(error),
    }
  );

  const showAISessionsCard = canViewHostAISessions({
    isPremiumTier,
    currentUser,
    host,
  });

  const {
    data: hostAISessions,
    isLoading: isLoadingHostAISessions,
    isPreviousData: isPreviousDataHostAISessions,
    isError: isErrorHostAISessions,
    refetch: refetchHostAISessions,
  } = useQuery<
    IGetHostAISessionsResponse,
    Error,
    IGetHostAISessionsResponse,
    Array<IGetHostAISessionsApiParams & { scope: "host-ai-sessions" }>
  >(
    [
      {
        scope: "host-ai-sessions",
        host_id: hostIdFromURL,
        page: aiSessionsPage,
        per_page: DEFAULT_AI_SESSIONS_PAGE_SIZE,
        order_key: sortAISessions.order_key,
        order_direction: sortAISessions.order_direction,
      },
    ],
    ({ queryKey }) => hostAPI.getHostAISessions(queryKey[0]),
    {
      ...DEFAULT_USE_QUERY_OPTIONS,
      enabled: showAISessionsCard,
      keepPreviousData: true,
      staleTime: 15000,
    }
  );

  // get activities data. This is at the host details level because we want to
  // wait to show the host details page until we have the activities data.
  const {
    data: pastActivities,
    isLoading: pastActivitiesIsLoading,
    isPreviousData: pastActivitiesIsPreviousData,
    isError: pastActivitiesIsError,
    refetch: refetchPastActivities,
  } = useQuery<
    IHostPastActivitiesResponse,
    Error,
    IHostPastActivitiesResponse,
    Array<{
      scope: string;
      hostId: number;
      pageIndex: number;
      perPage: number;
    }>
  >(
    [
      {
        scope: "past-activities",
        hostId: hostIdFromURL,
        pageIndex: activityPage,
        perPage: DEFAULT_ACTIVITY_PAGE_SIZE,
      },
    ],
    ({ queryKey: [{ hostId, pageIndex, perPage }] }) => {
      return activitiesAPI.getHostPastActivities(hostId, pageIndex, perPage);
    },
    {
      ...DEFAULT_USE_QUERY_OPTIONS,
      keepPreviousData: true,
      staleTime: ACTIVITY_CARD_DATA_STALE_TIME,
    }
  );

  const {
    data: upcomingActivities,
    isLoading: upcomingActivitiesIsLoading,
    isPreviousData: upcomingActivitiesIsPreviousData,
    isError: upcomingActivitiesIsError,
    refetch: refetchUpcomingActivities,
  } = useQuery<
    IHostUpcomingActivitiesResponse,
    Error,
    IHostUpcomingActivitiesResponse,
    Array<{
      scope: string;
      hostId: number;
      pageIndex: number;
      perPage: number;
    }>
  >(
    [
      {
        scope: "upcoming-activities",
        hostId: hostIdFromURL,
        pageIndex: activityPage,
        perPage: DEFAULT_ACTIVITY_PAGE_SIZE,
      },
    ],
    ({ queryKey: [{ hostId, pageIndex, perPage }] }) => {
      return activitiesAPI.getHostUpcomingActivities(
        hostId,
        pageIndex,
        perPage
      );
    },
    {
      ...DEFAULT_USE_QUERY_OPTIONS,
      keepPreviousData: true,
      staleTime: ACTIVITY_CARD_DATA_STALE_TIME,
    }
  );

  const mdmConfig = host?.fleet_id
    ? teams?.find((t) => t.id === host.fleet_id)?.mdm
    : config?.mdm;

  // We must check if the host has a UUID. Not-yet-enrolled hosts synced over from ABM will have
  // a pending MDM status but no UUID, so there are no commands and no way to fetch them
  const canGetMDMCommands =
    !!isMacMdmEnabledAndConfigured &&
    isAppleDevice(host?.platform) &&
    !!host?.uuid;

  const {
    data: pastMDMCommands,
    isError: pastMDMCommandsIsError,
    isLoading: pastMDMCommandsIsLoading,
    isPreviousData: pastMDMCommandsIsPreviousData,
  } = useQuery(
    [
      {
        scope: "host-past-mdm-commands",
        pageIndex: activityPage,
        perPage: DEFAULT_ACTIVITY_PAGE_SIZE,
        hostUUID: host?.uuid,
        commandStatus: "ran,failed",
      },
    ],
    ({ queryKey: [{ pageIndex, perPage, hostUUID, commandStatus }] }) => {
      return commandAPI.getCommands({
        page: pageIndex,
        per_page: perPage,
        host_identifier: hostUUID ?? "",
        command_status: commandStatus,
      });
    },
    {
      ...DEFAULT_USE_QUERY_OPTIONS,
      enabled: canGetMDMCommands,
      keepPreviousData: true,
      staleTime: ACTIVITY_CARD_DATA_STALE_TIME,
    }
  );

  const {
    data: upcomingMDMCommands,
    isError: upcomingMDMCommandsIsError,
    isLoading: upcomingMDMCommandsIsLoading,
    isPreviousData: upcomingMDMCommandsIsPreviousData,
  } = useQuery(
    [
      {
        scope: "host-upcoming-mdm-commands",
        pageIndex: activityPage,
        perPage: DEFAULT_ACTIVITY_PAGE_SIZE,
        hostUUID: host?.uuid,
        commandStatus: "pending",
      },
    ],
    ({ queryKey: [{ pageIndex, perPage, hostUUID, commandStatus }] }) => {
      return commandAPI.getCommands({
        page: pageIndex,
        per_page: perPage,
        host_identifier: hostUUID ?? "",
        command_status: commandStatus,
      });
    },
    {
      ...DEFAULT_USE_QUERY_OPTIONS,
      enabled: canGetMDMCommands,
      keepPreviousData: true,
      staleTime: ACTIVITY_CARD_DATA_STALE_TIME,
    }
  );

  // Nil the MDM commands data when the host can't take MDM commands
  // (non-Apple). The queries are disabled in that state, but keepPreviousData
  // keeps the previous (Apple) host's results alive, which would otherwise
  // leak into the command feed, the Upcoming badge count, and anywhere else
  // downstream reads these.
  const availablePastMDMCommands = canGetMDMCommands
    ? pastMDMCommands
    : undefined;
  const availableUpcomingMDMCommands = canGetMDMCommands
    ? upcomingMDMCommands
    : undefined;

  const featuresConfig = host?.fleet_id
    ? teams?.find((t) => t.id === host.fleet_id)?.features
    : config?.features;

  // undefined = still resolving. Global config must be loaded, and for a
  // teamed host the teams query must have either succeeded or errored. A
  // teams-load failure falls back to the global setting rather than spinning
  // forever; a missing team-level override is treated as "not disabled".
  const teamFeaturesResolved =
    !host?.fleet_id || teams !== undefined || isTeamsError;
  const uptimeGloballyEnabled =
    config?.features?.historical_data?.uptime ?? true;
  const uptimeCollectionEnabled: boolean | undefined =
    config?.features === undefined || !teamFeaturesResolved
      ? undefined
      : uptimeGloballyEnabled &&
        (featuresConfig?.historical_data?.uptime ?? true);

  useEffect(() => {
    setUsersState(() => {
      return (
        host?.users?.filter((user) => {
          return user.username
            .toLowerCase()
            .includes(usersSearchString.toLowerCase());
        }) || []
      );
    });
  }, [usersSearchString, host?.users]);

  // Updates title that shows up on browser tabs
  useEffect(() => {
    if (host?.display_name) {
      // e.g., Rachel's Macbook Pro | Hosts | Fleet
      document.title = `${host?.display_name} | Hosts | ${DOCUMENT_TITLE_SUFFIX}`;
    } else {
      document.title = `Hosts | ${DOCUMENT_TITLE_SUFFIX}`;
    }
  }, [location.pathname, host]);

  useEffect(() => {
    return () => {
      if (refetchTimeout) {
        clearTimeout(refetchTimeout);
      }
    };
  }, [refetchTimeout]);

  const summaryData = normalizeEmptyValues(pick(host, HOST_SUMMARY_DATA));

  const vitalsData = normalizeEmptyValues(pick(host, HOST_VITALS_DATA));

  const osqueryData = normalizeEmptyValues(pick(host, HOST_OSQUERY_DATA));

  // The policy page filters its automation runs to this host when the policy
  // has an automation, which it only knows once the policy loads.
  const onClickPolicy = useCallback(
    (policy: IHostPolicy) => {
      router.push({
        pathname: PATHS.POLICY_DETAILS(policy.id),
        // Inherited policies have no fleet, so keep the host's fleet, or No
        // fleet (0) for an unassigned host. Free tier has no fleets.
        query: {
          fleet_id: isPremiumTier
            ? policy.fleet_id ?? host?.fleet_id ?? 0
            : undefined,
        },
        state: { hostSearch: host?.display_name },
      });
    },
    [router, isPremiumTier, host?.fleet_id, host?.display_name]
  );

  const toggleBootstrapPackageModal = useCallback(() => {
    setShowBootstrapPackageModal(!showBootstrapPackageModal);
  }, [showBootstrapPackageModal, setShowBootstrapPackageModal]);

  const toggleLocationModal = useCallback(() => {
    setShowLocationModal(!showLocationModal);
  }, [showLocationModal, setShowLocationModal]);

  const toggleVitalsModal = useCallback(() => {
    setShowVitalsModal(!showVitalsModal);
  }, [showVitalsModal, setShowVitalsModal]);

  const toggleOnlineHistoryModal = useCallback(() => {
    setShowOnlineHistoryModal((prev) => !prev);
  }, []);

  const toggleMDMStatusModal = useCallback(() => {
    setShowMDMStatusModal((prev) => {
      const closing = prev;
      // When closing, strip ?show_mdm_status=true so that refreshing or
      // sharing the URL won't reopen the modal. Opening never adds the param
      // — it's only set by external deep-links.
      if (closing && location.query.show_mdm_status === "true") {
        const rest = { ...location.query };
        delete rest.show_mdm_status;
        router.replace({ pathname: location.pathname, query: rest });
      }
      return !prev;
    });
  }, [location, router]);

  const toggleClearPasscodeModal = useCallback(() => {
    setShowClearPasscodeModal(!showClearPasscodeModal);
  }, [showClearPasscodeModal, setShowClearPasscodeModal]);

  const toggleUnenrollMdmModal = useCallback(() => {
    setShowUnenrollMdmModal(!showUnenrollMdmModal);
  }, [showUnenrollMdmModal, setShowUnenrollMdmModal]);

  const onWipeSuccess = () =>
    setHostMdmDeviceState(getWipeRequestedUIState(hostMdmDeviceStatus));

  const onDestroyHost = async () => {
    if (host) {
      setIsUpdating(true);
      try {
        await hostAPI.destroy(host);
        queryClient.invalidateQueries(["hosts_count_for_license"]);
        // Removed rather than invalidated so the Hosts page doesn't render the
        // cached list, which still includes the deleted host.
        queryClient.removeQueries([{ scope: "hosts" }]);
        queryClient.removeQueries([{ scope: "hosts_count" }]);
        notify.success(`Host "${host.display_name}" was successfully deleted.`);
        router.push(hostsListPath);
      } catch (error) {
        console.log(error);
        notify.error(`Host "${host.display_name}" could not be deleted.`, {
          response: error,
        });
      } finally {
        setShowDeleteHostModal(false);
        setIsUpdating(false);
      }
    }
  };

  const onRefetchHost = async () => {
    if (host) {
      // Once the user clicks to refetch, the refetch loading spinner should continue spinning
      // unless there is an error. The spinner state is also controlled in the fullyReloadHost
      // method.
      setShowRefetchSpinner(true);

      // Trigger APNS ping independently
      if (
        canTriggerAPNSPing(host) &&
        permissions.isGlobalOrTeamObserverOrAbove(currentUser, host.fleet_id)
      ) {
        hostAPI.apnsPing(host.id).catch((error) => {
          notify.error("Failed to send APNS ping", { response: error });
        });
      }

      try {
        await hostAPI.refetch(host).then(() => {
          timedOutHostIdRef.current = null;
          setRefetchStart({
            hostId: hostIdFromURL,
            at: Date.now(),
            byUser: true,
          });
          scheduleNextPoll();
        });
      } catch (error) {
        notify.error(getErrorMessage(error, host.display_name), {
          response: error,
        });
        resetHostRefetchStates();
      }
    }
  };

  const resendProfile = useCallback(
    (profileUUID: string): Promise<void> => {
      if (!host?.id) {
        return Promise.resolve();
      }
      return hostAPI.resendProfile(host.id, profileUUID);
    },
    [host?.id]
  );

  const installProfile = useCallback(
    (profileUUID: string): Promise<void> => {
      if (!host?.id) {
        return Promise.resolve();
      }
      return hostAPI.installProfile(host.id, profileUUID);
    },
    [host?.id]
  );

  const uninstallProfile = useCallback(
    (profileUUID: string): Promise<void> => {
      if (!host?.id) {
        return Promise.resolve();
      }
      return hostAPI.uninstallProfile(host.id, profileUUID);
    },
    [host?.id]
  );

  const resendCertificate = useCallback(
    (certificateTemplateId: number): Promise<void> => {
      if (!host?.id) {
        return Promise.resolve();
      }
      return hostAPI.resendCertificate(host.id, certificateTemplateId);
    },
    [host?.id]
  );

  const rotateRecoveryLockPassword = useCallback((): Promise<void> => {
    if (!host?.id) {
      return new Promise(() => undefined);
    }
    return hostAPI.rotateRecoveryLockPassword(host.id);
  }, [host?.id]);

  const resendHostNameTemplate = useCallback((): Promise<void> => {
    if (!host?.id) {
      return Promise.resolve();
    }
    return hostAPI.resendNameTemplate(host.id);
  }, [host?.id]);

  const onChangeActivityTab = (tabIndex: number) => {
    const newTab = tabIndex === 0 ? "past" : "upcoming";
    setActiveActivityTab(newTab);
    setActivityPage(0);
    // Invalidate the destination tab's queries across all page keys so the
    // re-render at page 0 refetches even within staleTime; manual refetch()
    // would close over the pre-reset pageIndex. Upcoming is always
    // invalidated (its counts power the badge visible from either tab). MDM
    // command scopes are skipped when canGetMDMCommands is false: those
    // queries are disabled, and an unguarded fetch with the command_status
    // filter returns 400 on non-Apple hosts (server/datastore/mysql/mdm.go).
    const scopes = new Set<string>(["upcoming-activities"]);
    if (canGetMDMCommands) scopes.add("host-upcoming-mdm-commands");
    if (newTab === "past") {
      scopes.add("past-activities");
      if (canGetMDMCommands) scopes.add("host-past-mdm-commands");
    }
    queryClient.invalidateQueries({
      predicate: (query) =>
        scopes.has(
          (query.queryKey[0] as { scope?: string } | undefined)?.scope ?? ""
        ),
    });
  };

  const onShowActivityDetails = useCallback(
    ({
      type,
      details,
      created_at,
      actor_full_name,
      fleet_initiated,
    }: IShowActivityDetailsData) => {
      switch (type) {
        case "ran_script":
          setScriptExecutiontId(details?.script_execution_id || "");
          break;
        case "installed_software":
          if (details?.command_uuid) {
            setIpaPackageInstallDetails({
              fleetInstallStatus: details?.status as SoftwareInstallUninstallStatus,
              hostDisplayName:
                host?.display_name || details?.host_display_name || "",
              appName: getDisplayedSoftwareName(
                details.software_title,
                details.software_display_name
              ),
              commandUuid: details?.command_uuid,
              failureReason: details?.failure_reason,
              actorFullName: actor_full_name,
              fleetInitiated: fleet_initiated,
              selfService: details?.self_service,
              activityCreatedAt: created_at,
            });
          } else if (SCRIPT_PACKAGE_SOURCES.includes(details?.source || "")) {
            setScriptPackageDetails({
              ...details,
              // FIXME: It seems like the backend is not using the correct display name when it returns
              // upcoming install activities. As a workaround, we'll prefer the display name from
              // the host object if it's available.
              host_display_name:
                host?.display_name || details?.host_display_name || "",
              activity_created_at: created_at,
            });
          } else {
            setPackageInstallDetails({
              ...details,
              // FIXME: It seems like the backend is not using the correct display name when it returns
              // upcoming install activities. As a workaround, we'll prefer the display name from
              // the host object if it's available.
              host_display_name:
                host?.display_name || details?.host_display_name || "",
              activity_created_at: created_at,
            });
          }
          break;
        case "uninstalled_software":
          setPackageUninstallDetails({
            ...details,
            softwareName: getDisplayedSoftwareName(
              details?.software_title,
              details?.software_display_name
            ),
            uninstallStatus: resolveUninstallStatus(details?.status),
            scriptExecutionId: details?.script_execution_id || "",
            hostDisplayName: host?.display_name || details?.host_display_name,
          });
          break;
        case "installed_app_store_app":
          setActivityVPPInstallDetails({
            appName: getDisplayedSoftwareName(
              details?.software_title,
              details?.software_display_name
            ),
            fleetInstallStatus: (details?.status ||
              "pending_install") as SoftwareInstallUninstallStatus,
            commandUuid: details?.command_uuid || "",
            // FIXME: It seems like the backend is not using the correct display name when it returns
            // upcoming install activities. As a workaround, we'll prefer the display name from
            // the host object if it's available.
            hostDisplayName:
              host?.display_name || details?.host_display_name || "",
            platform: details?.host_platform || host?.platform,
            failureReason: details?.failure_reason,
            actorFullName: actor_full_name,
            fleetInitiated: fleet_initiated,
            selfService: details?.self_service,
            vppTokenLocation: details?.vpp_token?.location,
            activityCreatedAt: created_at,
          });
          break;
        case "installed_certificate":
          setCertificateInstallDetails({
            certificateName: details?.certificate_name || "",
            hostDisplayName:
              host?.display_name || details?.host_display_name || "",
            status: details?.status || "",
            detail: details?.detail || "",
          });
          break;
        case ActivityType.FailedToRotateManagedLocalAccountPassword:
          // The activity item only offers details when the host reported a reason, so detail is never empty.
          setRotationFailedDetails({
            detail: details?.detail || "",
            hostDisplayName:
              host?.display_name || details?.host_display_name || "",
          });
          break;
        case ActivityType.FailedToRotateDiskEncryptionKey:
          setRotationFailedDetails({
            detail: details?.detail || "",
            hostDisplayName:
              host?.display_name || details?.host_display_name || "",
            subject: "disk encryption key",
            createdAt: created_at,
          });
          break;
        case ActivityType.FailedEnrollmentProfileRenewal:
          setEnrollmentProfileFailedDetails({
            command: {
              command_uuid: details?.command_uuid || "",
            },
          });
          break;
        case ActivityType.HostEnrollmentRejected:
          setEnrollmentRejectedDetails({
            hostDisplayName: host?.display_name || details?.host_display_name,
            hostSerial: details?.host_serial,
            reason: details?.reason,
            platform: details?.platform,
            createdAt: created_at,
          });
          break;
        case ActivityType.RanCustomMdmCommand: {
          const resolvedHostUuid = details?.host_uuid ?? host?.uuid;
          if (!details?.command_uuid || !resolvedHostUuid) {
            break;
          }
          setActivityCommandDetails({
            command_uuid: details.command_uuid,
            host_uuid: resolvedHostUuid,
            actor_full_name,
          });
          break;
        }
        case ActivityType.NotifiedEndUserBeforePatching:
          setNotifyBeforePatchingDetails({
            ...details,
            host_display_name: host?.display_name || details?.host_display_name,
          });
          break;
        default: // do nothing
      }
    },
    [host?.display_name]
  );

  const onCancelActivity = (activity: IHostUpcomingActivity) => {
    setSelectedCancelActivity(activity);
  };

  const onLabelClick = (label: ILabel) => {
    return label.name === "All Hosts"
      ? router.push(PATHS.MANAGE_HOSTS)
      : router.push(PATHS.MANAGE_HOSTS_LABEL(label.id));
  };

  const onSetSelectedHostSWForInventoryVersions = useCallback(
    (hostSW?: IHostSoftware) => {
      if (hostSW) {
        setSelectedHostSWForInventoryVersions(hostSW);
      }
    },
    [setSelectedHostSWForInventoryVersions]
  );

  const onCancelRunScriptDetailsModal = useCallback(() => {
    setScriptExecutiontId("");
    // refetch activities to make sure they up-to-date with what was displayed in the modal
    refetchPastActivities();
    refetchUpcomingActivities();
  }, [refetchPastActivities, refetchUpcomingActivities]);

  const onCancelSoftwareInstallDetailsModal = useCallback(() => {
    setPackageInstallDetails(null);
  }, []);

  const onCancelIpaSoftwareInstallDetailsModal = useCallback(() => {
    setIpaPackageInstallDetails(null);
  }, []);

  const onCancelVppInstallDetailsModal = useCallback(() => {
    setActivityVPPInstallDetails(null);
  }, []);

  const onCancelMdmCommandDetailsModal = useCallback(() => {
    setMdmCommandDetails(null);
  }, []);

  const onTransferHostSubmit = async (team: ITeam) => {
    setIsUpdating(true);

    const teamId = typeof team.id === "number" ? team.id : null;

    try {
      await hostAPI.transferToTeam(teamId, [hostIdFromURL]);

      const successMessage =
        teamId === null
          ? `Host successfully removed from fleets.`
          : `Host successfully transferred to  ${team.name}.`;

      notify.success(successMessage);
      refetchHostDetails(); // Note: it is not necessary to `refetchExtensions` here because only team has changed
      setShowTransferHostModal(false);
    } catch (error) {
      notify.error("Could not transfer host. Please try again.", {
        response: error,
      });
    } finally {
      setIsUpdating(false);
    }
  };

  const onUsersTableSearchChange = useCallback(
    (queryData: ISearchQueryData) => {
      const { searchQuery } = queryData;
      setUsersSearchString(searchQuery);
    },
    []
  );

  const onCloseScriptModalGroup = useCallback(() => {
    setShowScriptModalGroup(false);
    refetchPastActivities();
    refetchUpcomingActivities();
  }, [refetchPastActivities, refetchUpcomingActivities]);

  // Memoized so the table keeps a stable `data` reference across renders.
  const controls = useMemo(
    () => (host ? generateTableData(host.mdm, host.platform) ?? [] : []),
    [host]
  );

  // enforce-only (macOS disk encryption on, escrow off) fleets never receive
  // keys, so the disk encryption control drops its key phrasing
  const hostFleetMdm = host?.fleet_id
    ? teams?.find((team) => team.id === host.fleet_id)?.mdm
    : config?.mdm;
  const fleetDiskEncryptionSettings = getDiskEncryptionSettings(hostFleetMdm);

  const windowsZeroTouchStatus =
    host && windowsZeroTouchCanceledHostId === host.id
      ? "canceled"
      : host?.mdm?.windows_zero_touch?.status;

  const onSelectHostAction = (action: string) => {
    switch (action) {
      case "transfer":
        setShowTransferHostModal(true);
        break;
      case "query":
        setShowSelectReportModal(true);
        break;
      case "diskEncryption":
        setShowDiskEncryptionModal(true);
        break;
      case "recoveryLockPassword":
        setShowRecoveryLockPasswordModal(true);
        break;
      case "managedAccount":
        setShowManagedAccountModal(true);
        break;
      case "releaseFromAB":
        setShowReleaseFromABModal(true);
        break;
      case "mdmOff":
        toggleUnenrollMdmModal();
        break;
      case "delete":
        setShowDeleteHostModal(true);
        break;
      case "runScript":
        setShowScriptModalGroup(true);
        break;
      case "lock":
        setShowLockHostModal(true);
        break;
      case "unlock":
        setShowUnlockHostModal(true);
        break;
      case "viewUnlockPin":
        setViewUnlockPinHostId(hostIdFromURL);
        break;
      case "wipe":
        setShowWipeModal(true);
        break;
      case "reset":
        setShowResetModal(true);
        break;
      case "clearPasscode":
        setShowClearPasscodeModal(true);
        break;
      case "cancelWindowsZeroTouch":
        setShowCancelWindowsZeroTouchModal(true);
        break;
      default: // do nothing
    }
  };

  const onSelectCertificate = (certificate: IHostCertificate) => {
    setSelectedCertificate(certificate);
  };

  const renderActionsDropdown = () => {
    if (!host) {
      return null;
    }

    const diskEncryptionProfile = host.mdm.profiles?.find(
      (p) => p.name === FLEET_FILEVAULT_PROFILE_DISPLAY_NAME
    );

    return (
      <HostActionsDropdown
        hostTeamId={host.fleet_id}
        onSelect={onSelectHostAction}
        hostPlatform={host.platform}
        hostCpuType={host.cpu_type}
        hostStatus={host.status}
        hostMdmDeviceStatus={hostMdmDeviceStatus}
        hostMdmEnrollmentStatus={host.mdm.enrollment_status}
        isEncryptionKeyAvailable={host.mdm.encryption_key_available}
        isEncryptionKeyArchived={!!host.mdm.encryption_key_archived}
        isConnectedToFleetMdm={host.mdm?.connected_to_fleet}
        isDEPAssignedToFleet={host.dep_assigned_to_fleet}
        hostScriptsEnabled={host.scripts_enabled}
        isRecoveryLockPasswordEnabled={
          mdmConfig?.macos_recovery_lock_password_enabled ?? false
        }
        diskEncryptionProfileStatus={diskEncryptionProfile?.status}
        recoveryLockPasswordAvailable={
          host.mdm.os_settings?.recovery_lock_password?.password_available ??
          false
        }
        recoveryLockPasswordStatus={
          host.mdm.os_settings?.recovery_lock_password?.status
        }
        isManagedLocalAccountEnabled={
          host.platform === "windows"
            ? mdmConfig?.setup_experience
                ?.windows_managed_local_account_enabled ?? false
            : mdmConfig?.setup_experience
                ?.macos_managed_local_account_enabled ?? false
        }
        managedAccountStatus={
          host.mdm.os_settings?.managed_local_account?.status
        }
        managedAccountDetail={
          host.mdm.os_settings?.managed_local_account?.detail
        }
        managedAccountPasswordAvailable={
          host.mdm.os_settings?.managed_local_account?.password_available ??
          false
        }
        wipeAllowed={host.mdm.wipe_allowed}
        lockAllowed={host.mdm.lock_allowed}
        clearPasscodeAllowed={host.mdm.clear_passcode_allowed}
        unlockPinAvailable={host.mdm.unlock_pin_available}
        windowsZeroTouchStatus={windowsZeroTouchStatus}
      />
    );
  };

  const onSuccessCancelCommand = () => {
    // back to the first page: canceling the last command on a later page
    // would otherwise strand the feed on an empty page
    setActivityPage(0);
    // invalidate by scope rather than the queries' bound refetch(): the
    // refetch handles are tied to the page the user was on, while the page-0
    // key that renders after the reset could still serve cached
    // pre-cancellation data within the staleTime window. Invalidation covers
    // every page of the scope, including the Upcoming tab badge and toggle
    // label counts.
    queryClient.invalidateQueries([{ scope: "host-upcoming-mdm-commands" }]);
    queryClient.invalidateQueries([{ scope: "host-past-mdm-commands" }]);
    // the canceled_mdm_command activity renders from the past-activities
    // feed, not the command queries
    queryClient.invalidateQueries([{ scope: "past-activities" }]);
    // the device status chip ("Lock pending") is derived from host.mdm on the
    // host details query
    refetchHostDetails();
  };

  const onSuccessCancelActivity = (activity: IHostUpcomingActivity) => {
    if (!host) return;

    // only for windows and linux hosts we want to refetch host details
    // after cancelling ran script activity. This is because lock and wipe
    // activites are run as scripts on windows and linux hosts.
    if (
      activity.type === ActivityType.RanScript &&
      (host.platform === "windows" || isLinuxLike(host.platform))
    ) {
      refetchHostDetails();
    }
  };

  const onClickMyDevice = async () => {
    if (!host) return;
    // Open synchronously inside the click handler so popup blockers see a
    // user-initiated open, and so we get a real WindowProxy back (passing
    // `noopener` to window.open forces a null return per spec, which made
    // the previous check a false positive).
    const newWindow = window.open("about:blank", "_blank");
    if (!newWindow) {
      notify.error(
        "Couldn't open My device page. Please allow pop-ups and try again."
      );
      return;
    }
    try {
      const { device_url } = await hostAPI.getDeviceURL(host.id);
      newWindow.location.replace(device_url);
      newWindow.opener = null;
    } catch (e) {
      newWindow.close();
      notify.error("Couldn't open My device page. Please try again.", {
        response: e,
      });
    }
  };

  const onUpdateEndUser = async (username: string) => {
    setIsUpdating(true);
    try {
      if (username === "") {
        await hostAPI.deleteHostIdp(hostIdFromURL);
        notify.success("Removed end user.");
      } else {
        await hostAPI.updateHostIdp(hostIdFromURL, username);
        notify.success("Updated end user.");
      }
      setShowUpdateEndUserModal(false);
      refetchHostDetails();
    } catch (e) {
      notify.error("Could not update end user. Please try again.", {
        response: e,
      });
    } finally {
      setIsUpdating(false);
    }
  };

  // Computed before the loading return so MainContent knows whether this page
  // has its own banner, which outranks the license host limit banner.
  const hostDetailsBanner = useHostDetailsBanner({
    mdmEnrollmentStatus: host?.mdm.enrollment_status ?? null,
    hostPlatform: host?.platform,
    macDiskEncryptionStatus: host?.mdm.apple_settings?.disk_encryption,
    diskEncryptionActionRequired: host?.mdm.apple_settings?.action_required,
    connectedToFleetMdm: host?.mdm.connected_to_fleet,
    diskEncryptionOSSetting: host?.mdm.os_settings?.disk_encryption,
    diskIsEncrypted: host?.disk_encryption_enabled,
    diskEncryptionKeyAvailable: host?.mdm.encryption_key_available,
    lastMdmEnrolledAt: host?.last_mdm_enrolled_at,
    detailUpdatedAt: host?.detail_updated_at,
    depAssignedToFleet: host?.dep_assigned_to_fleet || false,
    onlyAllowAppleBusinessEnrollment:
      config?.mdm.only_allow_apple_business_enrollment || false,
  });

  if (
    !host ||
    isLoadingHost ||
    pastActivitiesIsLoading ||
    upcomingActivitiesIsLoading ||
    pastMDMCommandsIsLoading ||
    upcomingMDMCommandsIsLoading
  ) {
    return <Spinner />;
  }
  const failingPoliciesCount = host?.issues.failing_policies_count || 0;

  const isMacOSHost = isMacOS(host.platform);
  const isIosOrIpadosHost = isIPadOrIPhone(host.platform);
  const isAndroidHost = isAndroid(host.platform);
  const isWindowsHost = isWindows(host.platform);
  const isLinuxHost = isLinuxLike(host.platform);
  const isAppleDeviceHost = isAppleDevice(host.platform);
  const isChromeOsHost = host?.platform === "chrome";

  const showReportsTab =
    !isIosOrIpadosHost && !isAndroidHost && !isChromeOsHost;
  const showPoliciesTab = !isIosOrIpadosHost && !isAndroidHost;

  const failedControlsCount = countFailedControls(controls);

  const showControlsTab = shouldShowControlsTab({
    platform: host.platform,
    osVersion: getHostOSDisplayName(host.os_name, host.os_version),
    enrollmentStatus: host.mdm?.enrollment_status ?? null,
    hasControls: controls.length > 0,
    isPlatformMdmEnabled:
      (isAppleDeviceHost && !!config?.mdm.enabled_and_configured) ||
      (isWindowsHost && !!config?.mdm.windows_mdm_enabled) ||
      (isAndroidHost && !!config?.mdm.android_enabled_and_configured),
  });

  const hostDetailsSubNav: IHostDetailsSubNavItem[] = [
    {
      name: "Details",
      title: "details",
      pathname: PATHS.HOST_DETAILS(hostIdFromURL),
    },
    ...(showControlsTab
      ? [
          {
            name: "Controls",
            title: "controls",
            pathname: PATHS.HOST_CONTROLS(hostIdFromURL),
            count: failedControlsCount,
          },
        ]
      : []),
    {
      name: "Software",
      title: "software",
      pathname: PATHS.HOST_SOFTWARE(hostIdFromURL),
    },
    // Only include Reports for supported platforms
    ...(showReportsTab
      ? [
          {
            name: "Reports",
            title: "reports",
            pathname: PATHS.HOST_REPORTS(hostIdFromURL),
          },
        ]
      : []),
    ...(showPoliciesTab
      ? [
          {
            name: "Policies",
            title: "policies",
            pathname: PATHS.HOST_POLICIES(hostIdFromURL),
            count: failingPoliciesCount,
          },
        ]
      : []),
  ];

  const hostSoftwareSubNav: IHostDetailsSubNavItem[] = [
    {
      name: "Inventory",
      title: "inventory",
      pathname: PATHS.HOST_INVENTORY(hostIdFromURL),
    },
    {
      name: "Library",
      title: "library",
      pathname: PATHS.HOST_LIBRARY(hostIdFromURL),
    },
  ];

  const getTabIndex = (path: string): number => {
    const selected = hostDetailsSubNav.findIndex((navItem) => {
      // tab stays highlighted for paths that ends with same pathname
      return path.startsWith(navItem.pathname);
    });
    // If our URL doesn't match anything, return the first (Details) tab by default
    return selected === -1 ? 0 : selected;
  };

  const getSoftwareTabIndex = (path: string): number => {
    return hostSoftwareSubNav.findIndex((navItem) => {
      // tab stays highlighted for paths that ends with same pathname
      return path.endsWith(navItem.pathname);
    });
  };

  const navigateToNav = (i: number): void => {
    const navPath = hostDetailsSubNav[i].pathname;
    router.push(
      getPathWithQueryParams(navPath, {
        fleet_id: currentTeam?.id || location.query.fleet_id,
      })
    );
  };
  const navigateToSoftwareTab = (i: number): void => {
    const navPath = hostSoftwareSubNav[i].pathname;
    router.push(
      getPathWithQueryParams(navPath, {
        fleet_id: currentTeam?.id || location.query.fleet_id,
      })
    );
  };

  const isHostTeamAdmin = permissions.isTeamAdmin(currentUser, host?.fleet_id);
  const isHostTeamMaintainer = permissions.isTeamMaintainer(
    currentUser,
    host?.fleet_id
  );
  const isHostTeamTechnician = permissions.isTeamTechnician(
    currentUser,
    host?.fleet_id
  );

  const isHostTeamObserverPlus =
    !!currentUser &&
    permissions.isObserverPlus(currentUser, host?.fleet_id ?? null);

  // CTA permissions are checked against the host's specific team, not the
  // currently selected team in the nav. Must align with the /reports/new
  // route guard (AuthAnyMaintainerAdminObserverPlusRoutes).
  const canScheduleReport =
    isGlobalAdmin ||
    isGlobalMaintainer ||
    isHostTeamAdmin ||
    isHostTeamMaintainer ||
    isHostTeamObserverPlus;

  // Careful adding boolean logic to this component: eslint's rules-of-hooks
  // counts code paths and each &&/||/ternary doubles them; this component is
  // large enough that a handful more overflows the counter and every hook
  // gets flagged as "called conditionally". Reuse this const where the
  // admin-or-maintainer check is needed.
  const isAdminOrMaintainer =
    isGlobalAdmin ||
    isGlobalMaintainer ||
    isHostTeamAdmin ||
    isHostTeamMaintainer;

  const canManagePolicies = isAdminOrMaintainer;

  // Deliberately not reusing cancel-activity permissions: canceling MDM
  // commands is authorized like sending them (mdm_command write), which
  // differs from the unified queue's cancel_host_activity and is free to
  // diverge.
  const canCancelMDMCommands = isPremiumTier && isAdminOrMaintainer;

  // Technicians can open /controls but can't add anything once there — both
  // configuration profiles and the script library hide their add actions for
  // them — so the empty state's CTA would land them on a read-only page.
  const canAddControls = isAdminOrMaintainer;

  const bootstrapPackageData = {
    status: host?.mdm.setup_experience?.bootstrap_package_status,
    details: host?.mdm.setup_experience?.details,
    name: host?.mdm.setup_experience?.bootstrap_package_name,
  };

  const canResendProfiles =
    (isAppleDeviceHost || isWindowsHost || isAndroidHost) &&
    (isGlobalAdmin ||
      isGlobalMaintainer ||
      isGlobalTechnician ||
      isHostTeamAdmin ||
      isHostTeamMaintainer ||
      isHostTeamTechnician);

  const canManageSelfServiceProfiles = getCanManageSelfServiceProfiles(
    isPremiumTier,
    isMacOSHost,
    canResendProfiles
  );

  // "My device" link points to that host's end-user My device page. The URL
  // embeds the device auth token so it acts as a credential, hence global
  // admin only. Also hide it on hosts that have no live end-user surface —
  // no Fleet Desktop (so no token, and no page to load) or wiped.
  const canViewMyDeviceLink =
    isGlobalAdmin &&
    canShowMyDeviceButton(
      host,
      config?.fleet_desktop.sso_enabled ?? false,
      isPremiumTier
    );

  const canEditCustomHostVitals =
    isGlobalAdmin ||
    isGlobalMaintainer ||
    isHostTeamAdmin ||
    isHostTeamMaintainer;

  const showSoftwareLibraryTab = isPremiumTier;
  const softwareLibraryUnsupportedState = getSoftwareLibraryUnsupportedState(
    host.platform
  );
  const showReportsEmptyState = host.mdm?.enrollment_status === "Pending";
  const showAgentOptionsCard = !isIosOrIpadosHost && !isAndroidHost;
  const showLocalUserAccountsCard = !isIosOrIpadosHost && !isAndroidHost;
  const showCertificatesCard =
    (isAppleDeviceHost || isWindowsHost) &&
    (isErrorHostCertificates || !!hostCertificates?.certificates.length);

  const renderSoftwareCard = () => {
    return (
      <div className={`${baseClass}__software-card`}>
        {showSoftwareLibraryTab ? (
          <>
            <TabList>
              <Tab>
                <TabText>Inventory</TabText>
              </Tab>
              <Tab>
                <TabText>Library</TabText>
              </Tab>
            </TabList>
            <TabPanel className={`${baseClass}__software-inventory-tab-panel`}>
              <SoftwareInventoryCard
                id={host.id}
                platform={host.platform}
                softwareUpdatedAt={host.software_updated_at}
                isSoftwareEnabled={featuresConfig?.enable_software_inventory}
                router={router}
                queryParams={{
                  ...parseHostSoftwareQueryParams(location.query),
                  include_available_for_install: false,
                }}
                pathname={location.pathname}
                onShowInventoryVersions={
                  onSetSelectedHostSWForInventoryVersions
                }
                hostTeamId={host.fleet_id || 0}
                hostMdmEnrollmentStatus={host.mdm.enrollment_status}
              />
              {isMacOSHost && macadmins?.munki?.version && (
                <MunkiIssuesCard
                  isLoading={isLoadingHost}
                  munkiIssues={macadmins.munki_issues}
                  deviceType={host?.platform === "darwin" ? "macos" : ""}
                />
              )}
            </TabPanel>
            <TabPanel>
              {softwareLibraryUnsupportedState ? (
                <EmptyState {...softwareLibraryUnsupportedState} />
              ) : (
                <SoftwareLibraryCard
                  id={host.id}
                  platform={host.platform}
                  hostDisplayName={host?.display_name || ""}
                  softwareUpdatedAt={host.software_updated_at}
                  hostScriptsEnabled={host.scripts_enabled || false}
                  isSoftwareEnabled={featuresConfig?.enable_software_inventory}
                  router={router}
                  queryParams={{
                    // Types and AI tools filter the Inventory tab only.
                    ...omit(parseHostSoftwareQueryParams(location.query), [
                      "types",
                      "ai_tool",
                    ]),
                    available_for_install: true,
                  }}
                  pathname={location.pathname}
                  onShowInventoryVersions={
                    onSetSelectedHostSWForInventoryVersions
                  }
                  hostTeamId={host.fleet_id || 0}
                  hostName={host.display_name}
                  hostMDMEnrolled={host.mdm.connected_to_fleet}
                  isHostOnline={host.status === "online"}
                  refetchHostDetails={refetchHostDetails}
                  isHostDetailsPolling={showRefetchSpinner}
                />
              )}
            </TabPanel>
          </>
        ) : (
          <div className={`${baseClass}__software-inventory-tab-panel`}>
            <SoftwareInventoryCard
              id={host.id}
              platform={host.platform}
              softwareUpdatedAt={host.software_updated_at}
              isSoftwareEnabled={featuresConfig?.enable_software_inventory}
              router={router}
              queryParams={{
                ...parseHostSoftwareQueryParams(location.query),
                include_available_for_install: false,
              }}
              pathname={location.pathname}
              onShowInventoryVersions={onSetSelectedHostSWForInventoryVersions}
              hostTeamId={host.fleet_id || 0}
            />
            {isMacOSHost && macadmins?.munki?.version && (
              <MunkiIssuesCard
                isLoading={isLoadingHost}
                munkiIssues={macadmins.munki_issues}
                deviceType={host?.platform === "darwin" ? "macos" : ""}
              />
            )}
          </div>
        )}
      </div>
    );
  };

  const renderContent = (mainContentConfig: IMainContentConfig) => {
    const getActiveMDMCommands = () =>
      activeActivityTab === "past"
        ? availablePastMDMCommands
        : availableUpcomingMDMCommands;
    return (
      <>
        <>
          {!mainContentConfig.renderedBanner && hostDetailsBanner}
          <div className={`${baseClass}__header-links`}>
            <BackButton text="Back to all hosts" path={hostsListPath} />
          </div>
          <div className={`${baseClass}__header-summary`}>
            <HostHeader
              summaryData={summaryData}
              showRefetchSpinner={showRefetchSpinner}
              onRefetchHost={onRefetchHost}
              renderActionsDropdown={renderActionsDropdown}
              hostMdmDeviceStatus={hostMdmDeviceStatus}
              hostMdmEnrollmentStatus={host.mdm?.enrollment_status ?? null}
              windowsZeroTouchStatus={windowsZeroTouchStatus}
            />
          </div>
          <TabNav className={`${baseClass}__tab-nav`}>
            <Tabs
              selectedIndex={getTabIndex(location.pathname)}
              onSelect={(i) => navigateToNav(i)}
            >
              <TabList>
                {hostDetailsSubNav.map((navItem) => {
                  // Bolding text when the tab is active causes a layout shift
                  // so we add a hidden pseudo element with the same text string
                  return (
                    <Tab key={navItem.title}>
                      <TabText count={navItem.count} countVariant="alert">
                        {navItem.name}
                      </TabText>
                    </Tab>
                  );
                })}
              </TabList>
              <TabPanel className={`${baseClass}__details-panel`}>
                <HostSummaryCard
                  summaryData={summaryData}
                  bootstrapPackageData={bootstrapPackageData}
                  isPremiumTier={isPremiumTier}
                  showPatchDeadline
                  toggleBootstrapPackageModal={toggleBootstrapPackageModal}
                  toggleOnlineHistoryModal={toggleOnlineHistoryModal}
                  className={fullWidthCardClass}
                />
                <VitalsCard
                  className={fullWidthCardClass}
                  vitalsData={vitalsData}
                  munki={macadmins?.munki}
                  mdm={host?.mdm}
                  osUpdateMinimumVersion={host.os_update_minimum_version}
                  osUpdateDeadline={host.os_update_deadline}
                  toggleLocationModal={toggleLocationModal}
                  toggleMDMStatusModal={toggleMDMStatusModal}
                  toggleVitalsModal={toggleVitalsModal}
                  customHostVitals={host.custom_host_vitals}
                  onEditCustomHostVital={
                    canEditCustomHostVitals
                      ? setEditingCustomHostVital
                      : undefined
                  }
                />
                <ActivityCard
                  className={
                    showAgentOptionsCard
                      ? tripleHeightCardClass
                      : defaultCardClass
                  }
                  activeTab={activeActivityTab}
                  activities={
                    activeActivityTab === "past"
                      ? pastActivities
                      : upcomingActivities
                  }
                  commands={getActiveMDMCommands()}
                  isLoading={
                    activeActivityTab === "past"
                      ? pastActivitiesIsLoading ||
                        pastActivitiesIsPreviousData ||
                        (canGetMDMCommands &&
                          (pastMDMCommandsIsLoading ||
                            pastMDMCommandsIsPreviousData))
                      : upcomingActivitiesIsLoading ||
                        upcomingActivitiesIsPreviousData ||
                        (canGetMDMCommands &&
                          (upcomingMDMCommandsIsLoading ||
                            upcomingMDMCommandsIsPreviousData))
                  }
                  isError={
                    activeActivityTab === "past"
                      ? pastActivitiesIsError || pastMDMCommandsIsError
                      : upcomingActivitiesIsError || upcomingMDMCommandsIsError
                  }
                  canCancelActivities={isAdminOrMaintainer}
                  isUpcomingDisabled={isAndroidHost}
                  showMDMCommandsToggle={canGetMDMCommands}
                  showMDMCommands={showMDMCommands}
                  onShowMDMCommands={() => updateShowMDMCommands(true)}
                  onHideMDMCommands={() => updateShowMDMCommands(false)}
                  upcomingCount={
                    (upcomingActivities?.count ?? 0) +
                    (availableUpcomingMDMCommands?.count ?? 0)
                  }
                  onChangeTab={onChangeActivityTab}
                  onNextPage={() => setActivityPage(activityPage + 1)}
                  onPreviousPage={() => setActivityPage(activityPage - 1)}
                  onShowDetails={onShowActivityDetails}
                  onShowCommandDetails={setMdmCommandDetails}
                  onCancel={onCancelActivity}
                  onCancelCommand={
                    canCancelMDMCommands ? setSelectedCancelCommand : undefined
                  }
                />
                <UserCard
                  className={defaultCardClass}
                  endUsers={host.end_users ?? []}
                  canWriteEndUser={
                    isTeamMaintainerOrTeamAdmin ||
                    isGlobalAdmin ||
                    isGlobalMaintainer
                  }
                  canViewMyDeviceLink={canViewMyDeviceLink}
                  onClickUpdateUser={(
                    e:
                      | React.MouseEvent<HTMLButtonElement>
                      | React.KeyboardEvent<HTMLButtonElement>
                  ) => {
                    e.preventDefault();
                    setShowUpdateEndUserModal(true);
                  }}
                  onClickMyDevice={(
                    e:
                      | React.MouseEvent<HTMLButtonElement>
                      | React.KeyboardEvent<HTMLButtonElement>
                  ) => {
                    e.preventDefault();
                    onClickMyDevice();
                  }}
                />
                <LabelsCard
                  className={defaultCardClass}
                  labels={host?.labels || []}
                  onLabelClick={onLabelClick}
                />
                {showAgentOptionsCard && (
                  <AgentOptionsCard
                    className={defaultCardClass}
                    osqueryData={osqueryData}
                    wrapFleetHelper={wrapFleetHelper}
                    isChromeOS={host?.platform === "chrome"}
                  />
                )}
                {showAISessionsCard && (
                  <AISessionsCard
                    className={fullWidthCardClass}
                    data={hostAISessions}
                    isLoading={isLoadingHostAISessions}
                    isPreviousData={isPreviousDataHostAISessions}
                    isError={isErrorHostAISessions}
                    page={aiSessionsPage}
                    pageSize={DEFAULT_AI_SESSIONS_PAGE_SIZE}
                    onSelectSession={setSelectedAISession}
                    onNextPage={() => setAISessionsPage(aiSessionsPage + 1)}
                    onPreviousPage={() => setAISessionsPage(aiSessionsPage - 1)}
                    sortDirection={sortAISessions.order_direction}
                    sortHeader={sortAISessions.order_key}
                    onSortChange={(sort) => {
                      setAISessionsPage(0);
                      setSortAISessions(sort);
                    }}
                  />
                )}
                {showLocalUserAccountsCard && (
                  <LocalUserAccountsCard
                    className={fullWidthCardClass}
                    users={host?.users || []}
                    usersState={usersState}
                    isLoading={isLoadingHost}
                    onUsersTableSearchChange={onUsersTableSearchChange}
                    hostUsersEnabled={featuresConfig?.enable_host_users}
                  />
                )}
                {showCertificatesCard && (
                  <CertificatesCard
                    className={fullWidthCardClass}
                    data={hostCertificates}
                    hostPlatform={host.platform}
                    onSelectCertificate={onSelectCertificate}
                    isError={isErrorHostCertificates}
                    page={certificatePage}
                    pageSize={DEFAULT_CERTIFICATES_PAGE_SIZE}
                    onNextPage={() => setCertificatePage(certificatePage + 1)}
                    onPreviousPage={() =>
                      setCertificatePage(certificatePage - 1)
                    }
                    sortDirection={sortCerts.order_direction}
                    sortHeader={sortCerts.order_key}
                    onSortChange={setSortCerts}
                  />
                )}
              </TabPanel>
              {showControlsTab && (
                <TabPanel>
                  <ControlsCard
                    controls={controls}
                    hostDisplayName={host.display_name}
                    canResendProfiles={canResendProfiles}
                    canRotateRecoveryLockPassword={
                      isGlobalAdmin ||
                      isGlobalMaintainer ||
                      isHostTeamAdmin ||
                      isHostTeamMaintainer
                    }
                    canResendHostNameTemplate={canResendProfiles}
                    canAddControls={canAddControls}
                    isConnectedToFleetMdm={!!host.mdm?.connected_to_fleet}
                    teamId={host.fleet_id}
                    resendRequest={resendProfile}
                    resendCertificateRequest={resendCertificate}
                    rotateRecoveryLockPassword={rotateRecoveryLockPassword}
                    resendHostNameTemplate={resendHostNameTemplate}
                    onProfileResent={refetchHostDetails}
                    isMacOSHost={isMacOSHost}
                    canManageSelfServiceProfiles={canManageSelfServiceProfiles}
                    installRequest={installProfile}
                    uninstallRequest={uninstallProfile}
                    isMacOSDiskEncryptionEnforceOnly={isMacOSDiskEncryptionEnforceOnly(
                      fleetDiskEncryptionSettings
                    )}
                    router={router}
                  />
                </TabPanel>
              )}
              <TabPanel>
                <TabNav className={`${baseClass}__software-tab-nav`} secondary>
                  <Tabs
                    selectedIndex={getSoftwareTabIndex(location.pathname)}
                    onSelect={(i) => navigateToSoftwareTab(i)}
                  >
                    {renderSoftwareCard()}
                  </Tabs>
                </TabNav>
              </TabPanel>
              {showReportsTab && (
                <TabPanel>
                  <HostReportsTab
                    hostId={host.id}
                    hostName={host.display_name}
                    router={router}
                    location={location}
                    saveReportsDisabledInConfig={
                      config?.server_settings?.discard_reports_data
                    }
                    showReportsEmptyState={showReportsEmptyState}
                    canScheduleReport={canScheduleReport}
                    onScheduleReport={() =>
                      router.push(
                        getPathWithQueryParams(PATHS.NEW_REPORT, {
                          host_id: host.id,
                          fleet_id: host.fleet_id,
                        })
                      )
                    }
                  />
                </TabPanel>
              )}
              {showPoliciesTab && (
                <TabPanel>
                  <PoliciesCard
                    policies={host?.policies || []}
                    isLoading={isLoadingHost}
                    togglePolicyDetailsModal={onClickPolicy}
                    closePolicyDetailsModal={noop}
                    hostPlatform={host.platform}
                    currentTeamId={currentTeam?.id}
                    canManagePolicies={canManagePolicies}
                    onManagePolicies={() =>
                      router.push(
                        getPathWithQueryParams(PATHS.MANAGE_POLICIES, {
                          fleet_id: host.fleet_id,
                        })
                      )
                    }
                  />
                </TabPanel>
              )}
            </Tabs>
          </TabNav>
          {showDeleteHostModal && (
            <DeleteHostModal
              onCancel={() => setShowDeleteHostModal(false)}
              onSubmit={onDestroyHost}
              hostName={host?.display_name}
              platform={host?.platform}
              isMdmEnrolledInFleet={!!host?.mdm?.connected_to_fleet}
              mdmEnrollmentStatus={host?.mdm?.enrollment_status}
              isUpdating={isUpdating}
            />
          )}
          {showSelectReportModal && host && (
            <SelectReportModal
              onCancel={() => setShowSelectReportModal(false)}
              isOnlyObserver={isOnlyObserver}
              hostId={hostIdFromURL}
              hostTeamId={host?.fleet_id}
              router={router}
              currentTeamId={currentTeam?.id}
            />
          )}
          {showScriptModalGroup && (
            <ScriptModalGroup
              host={host}
              currentUser={currentUser}
              onCloseScriptModalGroup={onCloseScriptModalGroup}
              teamIdForApi={currentTeam?.id}
            />
          )}
          {!!host && showTransferHostModal && (
            <TransferHostModal
              onCancel={() => setShowTransferHostModal(false)}
              onSubmit={onTransferHostSubmit}
              teams={teams || []}
              isGlobalAdmin={isGlobalAdmin as boolean}
              isUpdating={isUpdating}
              hostsTeamId={host.fleet_id}
            />
          )}
          {!!host && showReleaseFromABModal && (
            <ReleaseFromABModal
              host={{
                display_name: host.display_name,
                id: host.id,
                enrollment_status: host.mdm.enrollment_status,
              }}
              onExit={() => setShowReleaseFromABModal(false)}
              onRelease={() => {
                if (host.mdm.enrollment_status === "Pending") {
                  router.push(hostsListPath);
                  return;
                }
                refetchHostDetails();
                refetchPastActivities();
              }}
            />
          )}
          {showUnenrollMdmModal && !!host && host.mdm.enrollment_status && (
            <UnenrollMdmModal
              hostId={host.id}
              hostPlatform={host.platform}
              hostName={host.display_name}
              enrollmentStatus={host.mdm.enrollment_status}
              onlyAllowAppleBusinessEnrollment={
                config?.mdm.only_allow_apple_business_enrollment || false
              }
              depAssignedToFleet={host.dep_assigned_to_fleet}
              onClose={toggleUnenrollMdmModal}
              onSuccess={() => {
                // The server marks the host unenrolled immediately, so refresh
                // to drop the action from the dropdown. Otherwise it stays
                // offered until the window regains focus, and each extra
                // confirmation queues another unenroll.
                refetchHostDetails();
                refetchPastActivities();
              }}
            />
          )}
          {showDiskEncryptionModal && host && (
            <DiskEncryptionKeyModal
              platform={host.platform}
              hostId={host.id}
              canRotateKey={
                isPremiumTier &&
                isAdminOrMaintainer &&
                host.mdm.encryption_key_available &&
                !isPersonalEnrollment(host.mdm.enrollment_status)
              }
              isEscrowEnabled={fleetDiskEncryptionSettings.macOSEscrowEnabled}
              onCancel={() => setShowDiskEncryptionModal(false)}
            />
          )}
          {showRecoveryLockPasswordModal && host && (
            <RecoveryLockPasswordModal
              hostId={host.id}
              canRotatePassword={
                isGlobalAdmin ||
                isGlobalMaintainer ||
                isHostTeamAdmin ||
                isHostTeamMaintainer
              }
              onCancel={() => setShowRecoveryLockPasswordModal(false)}
            />
          )}
          {!!rotationFailedDetails && (
            <RotationFailedDetailsModal
              detail={rotationFailedDetails.detail}
              hostDisplayName={rotationFailedDetails.hostDisplayName}
              subject={rotationFailedDetails.subject}
              createdAt={rotationFailedDetails.createdAt}
              onCancel={() => setRotationFailedDetails(null)}
            />
          )}
          {showManagedAccountModal && host && (
            <ManagedAccountModal
              hostId={host.id}
              canRotatePassword={
                isGlobalAdmin ||
                isGlobalMaintainer ||
                isHostTeamAdmin ||
                isHostTeamMaintainer
              }
              rotationFailed={
                host.mdm.os_settings?.managed_local_account?.status === "failed"
              }
              onCancel={() => {
                setShowManagedAccountModal(false);
                // Opening the modal triggers a "viewed managed account"
                // activity server-side and may set auto_rotate_at; refetch
                // host details + activities so they reflect the new state.
                refetchHostDetails();
                refetchPastActivities();
              }}
              onRotate={() => {
                // The rotation activity and cleared auto_rotate_at land on
                // host details / activities — refresh both so the banner and
                // feed are in sync with the newly-rotated state.
                refetchHostDetails();
                refetchPastActivities();
              }}
            />
          )}
          {showBootstrapPackageModal &&
            bootstrapPackageData.details &&
            bootstrapPackageData.name && (
              <BootstrapPackageModal
                packageName={bootstrapPackageData.name}
                details={bootstrapPackageData.details}
                onClose={() => setShowBootstrapPackageModal(false)}
              />
            )}
          {scriptExecutionId && (
            <RunScriptDetailsModal
              scriptExecutionId={scriptExecutionId}
              onCancel={onCancelRunScriptDetailsModal}
            />
          )}
          {!!packageInstallDetails && (
            <SoftwareInstallDetailsModal
              details={packageInstallDetails}
              onCancel={onCancelSoftwareInstallDetailsModal}
            />
          )}
          {notifyBeforePatchingDetails && (
            <NotifyBeforePatchingDetailsModal
              details={notifyBeforePatchingDetails}
              onCancel={() => setNotifyBeforePatchingDetails(null)}
            />
          )}
          {scriptPackageDetails && (
            <SoftwareScriptDetailsModal
              details={scriptPackageDetails}
              onCancel={() => setScriptPackageDetails(null)}
            />
          )}
          {ipaPackageInstallDetails && (
            <SoftwareIpaInstallDetailsModal
              details={{
                appName: ipaPackageInstallDetails.appName || "",
                fleetInstallStatus: (ipaPackageInstallDetails.fleetInstallStatus ||
                  "pending_install") as SoftwareInstallUninstallStatus,
                hostDisplayName: ipaPackageInstallDetails.hostDisplayName || "",
                commandUuid: ipaPackageInstallDetails.commandUuid || "",
                activityCreatedAt: ipaPackageInstallDetails.activityCreatedAt,
              }}
              onCancel={onCancelIpaSoftwareInstallDetailsModal}
            />
          )}
          {packageUninstallDetails && (
            <SoftwareUninstallDetailsModal
              {...packageUninstallDetails}
              hostDisplayName={packageUninstallDetails.hostDisplayName || ""}
              onCancel={() => setPackageUninstallDetails(null)}
            />
          )}
          {!!activityVPPInstallDetails && (
            <VppInstallDetailsModal
              details={activityVPPInstallDetails}
              onCancel={onCancelVppInstallDetailsModal}
            />
          )}
          {!!certificateInstallDetails && (
            <CertificateInstallDetailsModal
              details={certificateInstallDetails}
              onCancel={() => setCertificateInstallDetails(null)}
            />
          )}
          {!!mdmCommandDetails && (
            <CommandResultsModal
              command={mdmCommandDetails}
              onDone={onCancelMdmCommandDetailsModal}
            />
          )}
          {!!activityCommandDetails && (
            <CommandResultsModal
              command={activityCommandDetails}
              contentBody={(cls, result) => {
                const isPending = getIconName(result.status) === "pending";
                const cmdDisplayName = getMdmCommandDisplayName(
                  result.request_type
                );
                const timeAgoText = result.updated_at
                  ? ` (${timeAgo(new Date(result.updated_at), {
                      addSuffix: true,
                    })})`
                  : "";
                return (
                  <IconStatusMessage
                    className={`${cls}__status-message`}
                    iconName={getIconName(result.status)}
                    message={
                      isPending ? (
                        <span>
                          {cmdDisplayName ? (
                            <>
                              {"The "}
                              <b>{cmdDisplayName}</b>
                              {" custom MDM command"}
                            </>
                          ) : (
                            "A custom MDM command"
                          )}
                          {" is pending on "}
                          <b>{result.hostname}</b>
                          {`${timeAgoText}.`}
                        </span>
                      ) : (
                        <span>
                          {activityCommandDetails.actor_full_name && (
                            <b>{activityCommandDetails.actor_full_name}</b>
                          )}
                          {` ${getVerbForCommandStatus(result.status)} `}
                          {formatMdmCommandNameForActivityItem(
                            result.request_type
                          )}
                          {" on this host."}
                        </span>
                      )
                    }
                  />
                );
              }}
              onDone={() => setActivityCommandDetails(null)}
            />
          )}
          {enrollmentProfileFailedDetails && (
            <FailedEnrollmentProfileModal
              command={enrollmentProfileFailedDetails.command}
              onDone={() => setEnrollmentProfileFailedDetails(null)}
            />
          )}
          {enrollmentRejectedDetails && (
            <EnrollmentAttemptDetailsModal
              hostDisplayName={enrollmentRejectedDetails.hostDisplayName}
              reason={enrollmentRejectedDetails.reason}
              platform={enrollmentRejectedDetails.platform}
              createdAt={enrollmentRejectedDetails.createdAt}
              onDone={() => setEnrollmentRejectedDetails(null)}
            />
          )}
          {showLockHostModal && (
            <LockModal
              id={host.id}
              platform={host.platform}
              hostName={host.display_name}
              hostMdmEnrollmentStatus={host.mdm.enrollment_status}
              onSuccess={() => {
                setHostMdmDeviceState("locking");
                setShowLocationModal(false);
                setShowLockHostModal(false);
              }}
              onClose={() => {
                setShowLockHostModal(false);
                showLocationModal === undefined && setShowLocationModal(true);
              }}
            />
          )}
          {showUnlockHostModal && (
            <UnlockModal
              id={host.id}
              platform={host.platform}
              hostName={host.display_name}
              onSuccess={() => {
                host.platform !== "darwin" &&
                  setHostMdmDeviceState("unlocking");
              }}
              onClose={() => setShowUnlockHostModal(false)}
            />
          )}
          {viewUnlockPinHostId === hostIdFromURL && (
            <ViewUnlockPinModal
              id={host.id}
              onClose={() => setViewUnlockPinHostId(null)}
              // viewing the PIN logs a viewed_host_unlock_pin activity
              onViewed={refetchPastActivities}
            />
          )}
          {showWipeModal && (
            <WipeModal
              id={host.id}
              hostName={host.display_name}
              hostPlatform={host.platform}
              isWindowsHost={isWindowsHost}
              isLinuxHost={isLinuxHost}
              onSuccess={onWipeSuccess}
              onClose={() => setShowWipeModal(false)}
            />
          )}
          {showResetModal && (
            <ResetModal
              key={host.id}
              id={host.id}
              hostName={host.display_name}
              onSuccess={() => {
                // Not refetching the host: its lock/wipe status is read from a
                // replica, which can still lack the reset and clear the badge.
                setHostMdmDeviceState("resetting");
                setActivityPage(0);
                queryClient.invalidateQueries([
                  { scope: "past-activities", hostId: host.id },
                ]);
              }}
              onClose={() => setShowResetModal(false)}
            />
          )}
          {selectedHostSWForInventoryVersions && (
            <InventoryVersionsModal
              hostSoftware={selectedHostSWForInventoryVersions}
              onExit={() => setSelectedHostSWForInventoryVersions(null)}
            />
          )}
          {selectedCancelActivity && (
            <CancelActivityModal
              hostId={host.id}
              activity={selectedCancelActivity}
              onCancelActivity={() => refetchUpcomingActivities()}
              onSuccessCancel={onSuccessCancelActivity}
              onExit={() => setSelectedCancelActivity(null)}
            />
          )}
          {selectedCancelCommand && (
            <CancelCommandModal
              hostId={host.id}
              command={selectedCancelCommand}
              onSuccessCancel={onSuccessCancelCommand}
              onExit={() => setSelectedCancelCommand(null)}
            />
          )}
          {selectedCertificate && (
            <CertificateDetailsModal
              certificate={selectedCertificate}
              onExit={() => setSelectedCertificate(null)}
            />
          )}
          {showAISessionsCard && selectedAISession && (
            <AISessionModal
              hostId={host.id}
              session={selectedAISession}
              onExit={() => setSelectedAISession(null)}
            />
          )}
        </>
        {showUpdateEndUserModal && (
          <UpdateEndUserModal
            isPremiumTier={isPremiumTier}
            endUsers={host.end_users ?? []}
            onUpdate={onUpdateEndUser}
            isUpdating={isUpdating}
            onExit={() => setShowUpdateEndUserModal(false)}
          />
        )}
        {showLocationModal && (
          <LocationModal
            hostGeolocation={host.geolocation}
            onExit={toggleLocationModal}
            iosOrIpadosDetails={{
              isIosOrIpadosHost,
              hostMdmDeviceStatus,
            }}
            detailsUpdatedAt={host.detail_updated_at}
          />
        )}
        {showVitalsModal && (
          <VitalsModal
            host={host}
            vitalsData={vitalsData}
            munki={macadmins?.munki}
            mdm={host?.mdm}
            osUpdateMinimumVersion={host.os_update_minimum_version}
            osUpdateDeadline={host.os_update_deadline}
            toggleLocationModal={toggleLocationModal}
            toggleMDMStatusModal={toggleMDMStatusModal}
            customHostVitals={host.custom_host_vitals}
            onEditCustomHostVital={
              canEditCustomHostVitals ? setEditingCustomHostVital : undefined
            }
            onExit={toggleVitalsModal}
          />
        )}
        {showOnlineHistoryModal && (
          <HostOnlineHistoryModal
            hostId={host.id}
            fleetId={host.fleet_id ?? undefined}
            uptimeCollectionEnabled={uptimeCollectionEnabled}
            uptimeGloballyEnabled={uptimeGloballyEnabled}
            onExit={toggleOnlineHistoryModal}
          />
        )}
        {editingCustomHostVital && (
          <EditHostVitalModal
            hostId={host.id}
            vital={editingCustomHostVital}
            onCancel={() => setEditingCustomHostVital(null)}
            onSave={() => {
              refetchHostDetails();
              refetchPastActivities();
              setEditingCustomHostVital(null);
            }}
          />
        )}
        {showMDMStatusModal && host.mdm.enrollment_status && (
          <MDMStatusModal
            fleetId={host.fleet_id}
            hostId={host.id}
            depProfileError={host.mdm.dep_profile_error}
            enrollmentStatus={host.mdm.enrollment_status}
            isPremiumTier={isPremiumTier}
            platform={host.platform}
            lastMDMCheckIn={host.last_mdm_checked_in_at}
            connectedToFleet={host.mdm.connected_to_fleet}
            onSuccessfulCheckIn={() => {
              // Delay the refetch of the host details
              // so the device has time to check in.
              const timeout = setTimeout(() => {
                refetchHostDetails();
              }, 5000);
              setRefetchTimeout(timeout);
            }}
            user={currentUser}
            router={router}
            onExit={toggleMDMStatusModal}
          />
        )}
        {!!host && showCancelWindowsZeroTouchModal && (
          <CancelWindowsZeroTouchModal
            hostId={host.id}
            hostName={host.display_name}
            onExit={() => setShowCancelWindowsZeroTouchModal(false)}
            onSuccess={() => {
              setWindowsZeroTouchCanceledHostId(host.id);
              refetchPastActivities();
            }}
          />
        )}
        {showClearPasscodeModal && (
          <ClearPasscodeModal
            id={host.id}
            hostName={host.display_name}
            hostPlatform={host.platform}
            hostMdmEnrollmentStatus={host.mdm.enrollment_status}
            onExit={toggleClearPasscodeModal}
            onSuccess={() => {
              // Android: flip device_status to "clearing_passcode" so the badge appears.
              // Apple follow up: #46286
              if (isAndroid(host.platform)) {
                setHostMdmDeviceState("clearing_passcode");
              }
            }}
          />
        )}
      </>
    );
  };

  return (
    <MainContent className={baseClass} pageHasBanner={!!hostDetailsBanner}>
      {renderContent}
    </MainContent>
  );
};

export default HostDetailsPage;
