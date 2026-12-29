import { AxiosError, AxiosResponse } from "axios";
import { isBefore } from "date-fns";
import React, {
  useContext,
  useEffect,
  useRef,
  useState,
  useCallback,
} from "react";
import { ErrorBoundary } from "react-error-boundary";
import { useQuery } from "react-query";
import { InjectedRouter } from "react-router";

import PageLoadingSpinner from "components/PageLoadingSpinner";
import ToastNotification from "components/ToastNotification";
import { AppContext } from "context/app";
import PolicyProvider from "context/policy";
import QueryProvider from "context/query";
import TableProvider from "context/table";
import useDeepEffect from "hooks/useDeepEffect";
import { ICertificateAuthorityPartial } from "interfaces/certificates";
import { IMdmVppToken } from "interfaces/mdm";
import ErrorPageLayout from "layouts/ErrorPageLayout";
// @ts-ignore
import Fleet403 from "pages/errors/Fleet403";
// @ts-ignore
import Fleet404 from "pages/errors/Fleet404";
// @ts-ignore
import Fleet500 from "pages/errors/Fleet500";
import page_titles from "router/page_titles";
import PATHS from "router/paths";
import certificatesAPI from "services/entities/certificates";
import configAPI from "services/entities/config";
import hostCountAPI from "services/entities/host_count";
import mdmAndroidAPI from "services/entities/mdm_android";
import mdmAppleAPI, {
  IGetVppTokensResponse,
} from "services/entities/mdm_apple";
import mdmAppleBMAPI, {
  IGetAbTokensResponse,
} from "services/entities/mdm_apple_bm";
import usersAPI from "services/entities/users";
import authToken from "utilities/auth_token";
import { DEFAULT_USE_QUERY_OPTIONS } from "utilities/constants";
import { hasLicenseExpired } from "utilities/helpers";
import { QueryParams } from "utilities/url";

interface IAppProps {
  children: JSX.Element;
  router: InjectedRouter;
  location?: {
    pathname: string;
    search: string;
    hash?: string;
    query: QueryParams;
  };
}

interface RecordWithRenewDate {
  renew_date: string;
}

const GUARANTEED_PAST_DATE = "2000-01-01T01:00:00Z";

// TODO: add tests for this function
export const getEarliestExpiry = (records: RecordWithRenewDate[]): string => {
  const earliest = records.reduce((acc, record) => {
    const renewDate = new Date(record.renew_date);
    return isBefore(acc, renewDate) ? acc : renewDate;
  }, new Date(NaN));

  if (isNaN(earliest.valueOf())) {
    // this should never happen assuming the API always returns valid dates, but just in case we'll
    // return a guaranteed past date and log a warning to aid debugging
    console.warn("No valid renew dates found, returning guaranteed past date.");
    return GUARANTEED_PAST_DATE;
  }

  return earliest.toISOString();
};

/** The earliest client certificate expiry of the EJBCA certificate authorities, or "" when there is none. */
export const getEarliestEJBCACertExpiry = (
  certAuthorities: ICertificateAuthorityPartial[]
): string => {
  const records = certAuthorities
    .filter((ca) => ca.type === "ejbca" && ca.mtls_cert_expires_at)
    .map((ca) => ({ renew_date: ca.mtls_cert_expires_at as string }));
  return records.length ? getEarliestExpiry(records) : "";
};

/** Organization units of the expired VPP tokens. Organization names aren't unique across tokens, so they can't tell tokens apart. */
export const getExpiredVppTokenOrgUnits = (
  vppTokens: Pick<IMdmVppToken, "location" | "renew_date">[]
): string[] =>
  vppTokens
    .filter((token) => hasLicenseExpired(token.renew_date))
    .map((token) => token.location);

const baseClass = "app";

const App = ({ children, location, router }: IAppProps): JSX.Element => {
  const {
    config,
    currentUser,
    isGlobalAdmin,
    isGlobalMaintainer,
    isGlobalObserver,
    isGlobalTechnician,
    setAvailableTeams,
    setUserSettings,
    setCurrentUser,
    setConfig,
    setEnrollSecret,
    setAndroidEnterpriseDeleted,
    setABMExpiry,
    setAPNsExpiry,
    setVppExpiry,
    setEJBCAExpiry,
    setSandboxExpiry,
    setNoSandboxHosts,
    setHostCount,
    isPremiumTier,
  } = useContext(AppContext);

  const [isLoading, setIsLoading] = useState(false);
  // A server error from /me, shown in place of the page until /me succeeds
  const [currentUserError, setCurrentUserError] = useState<{
    status: number;
  }>();
  const latestMeRequest = useRef(0);

  // We will do a series of API calls to get the data that we need to display
  // warnings to the user about various token expirations.

  useQuery(["android_enterprise"], () => mdmAndroidAPI.getAndroidEnterprise(), {
    ...DEFAULT_USE_QUERY_OPTIONS,
    retry: false,
    enabled: !!isGlobalAdmin && !!config?.mdm.android_enabled_and_configured,
    onSuccess: () => {
      setAndroidEnterpriseDeleted(false);
    },
    onError: (error: AxiosError) => {
      // Only set androidEnterpriseDeleted for 404 errors (actual deletion)
      // Don't set it for 403 errors (credential/permission issues)
      // Check both error.response?.status and error.status for different error formats
      const statusCode = error.response?.status || error.status;
      if (statusCode === 404) {
        setAndroidEnterpriseDeleted(true);
      } else {
        setAndroidEnterpriseDeleted(false);
      }
    },
  });

  // Get the Apple Business (AB) tokens
  useQuery<IGetAbTokensResponse, AxiosError>(
    ["ab_tokens"],
    () => mdmAppleBMAPI.getTokens(),
    {
      ...DEFAULT_USE_QUERY_OPTIONS,
      enabled:
        !!isGlobalAdmin &&
        !!config?.mdm.enabled_and_configured &&
        !!isPremiumTier,
      onSuccess: ({ ab_tokens }) => {
        // Always update the context, even when the list is empty (e.g., the
        // last token was deleted) -- otherwise stale expiry/banner state from
        // a previous non-empty response would linger indefinitely.
        if (ab_tokens.length === 0) {
          setABMExpiry({
            earliestExpiry: "",
            needsAbmTermsRenewal: false,
            hasInvalidABMToken: false,
            invalidAbmTokenOrgNames: [],
          });
          return;
        }

        setABMExpiry({
          earliestExpiry: getEarliestExpiry(ab_tokens),
          needsAbmTermsRenewal: ab_tokens.some((token) => token.terms_expired),
          hasInvalidABMToken: ab_tokens.some((token) => token.token_invalid),
          invalidAbmTokenOrgNames: ab_tokens
            .filter((token) => token.token_invalid)
            .map((token) => token.org_name),
        });
      },
      // TODO: Do we need to catch and check for a 400 status code? The old
      // API behaved this way when the token is already expired or invalid.
      onError: (err) => {
        if (err.status === 400) {
          setABMExpiry({
            earliestExpiry: GUARANTEED_PAST_DATE,
            needsAbmTermsRenewal: true, // TODO: if order of precedence for banners changes, we may need to upate this
            hasInvalidABMToken: false,
            invalidAbmTokenOrgNames: [],
          });
        }
      },
    }
  );

  // Get the Apple Push Notification token expiration date
  useQuery(["apns"], () => mdmAppleAPI.getAppleAPNInfo(), {
    ...DEFAULT_USE_QUERY_OPTIONS,
    enabled: !!isGlobalAdmin && !!config?.mdm.enabled_and_configured,
    onSuccess: (data) => {
      setAPNsExpiry(data.renew_date);
    },
  });

  // Get the Apple VPP token expiration date
  useQuery<IGetVppTokensResponse>(
    ["vpp_tokens"],
    () => mdmAppleAPI.getVppTokens(),
    {
      ...DEFAULT_USE_QUERY_OPTIONS,
      enabled:
        !!isGlobalAdmin &&
        !!config?.mdm.enabled_and_configured &&
        !!isPremiumTier,
      onSuccess: ({ vpp_tokens }) => {
        if (!vpp_tokens.length) {
          // Clears the banner after the last token is deleted
          setVppExpiry("", []);
          return;
        }
        setVppExpiry(
          getEarliestExpiry(vpp_tokens),
          getExpiredVppTokenOrgUnits(vpp_tokens)
        );
      },
    }
  );

  // Get the client certificate expiry of the EJBCA certificate authorities. This shares its cache with the
  // certificate authorities page, so adding, editing, or deleting one updates the banner.
  useQuery(
    ["certAuthorities"],
    () => certificatesAPI.getCertificateAuthoritiesList(),
    {
      ...DEFAULT_USE_QUERY_OPTIONS,
      enabled: !!isGlobalAdmin && !!isPremiumTier,
      onSuccess: ({ certificate_authorities }) => {
        // react-query runs onSuccess on disabled queries too when another observer shares the key
        if (!isGlobalAdmin || !isPremiumTier) {
          return;
        }
        setEJBCAExpiry(getEarliestEJBCACertExpiry(certificate_authorities));
      },
    }
  );

  // Fleet-level users only see their own fleets' hosts, so only global users
  // get a total that can be compared against the license.
  const canCompareHostCountToLicense =
    !!isPremiumTier &&
    !!config?.license.device_count &&
    (!!isGlobalAdmin ||
      !!isGlobalMaintainer ||
      !!isGlobalObserver ||
      !!isGlobalTechnician);

  useQuery(
    ["hosts_count_for_license"],
    () => hostCountAPI.load({ status: "enrolled" }),
    {
      ...DEFAULT_USE_QUERY_OPTIONS,
      enabled: canCompareHostCountToLicense,
      onSuccess: ({ count }) => setHostCount(count),
    }
  );

  useEffect(() => {
    if (!canCompareHostCountToLicense) {
      setHostCount(undefined);
    }
  }, [canCompareHostCountToLicense, setHostCount]);

  const fetchConfig = useCallback(async () => {
    try {
      const configResponse = await configAPI.loadAll();
      if (configResponse.sandbox_enabled) {
        const timestamp = await configAPI.loadSandboxExpiry();
        setSandboxExpiry(timestamp as string);
        const hostCount = await hostCountAPI.load({});
        const noSandboxHosts = hostCount.count === 0;
        setNoSandboxHosts(noSandboxHosts);
      }
      setConfig(configResponse);
    } catch (error) {
      console.error(error);
      return false;
    } finally {
      setIsLoading(false);
    }
    return true;
  }, [setConfig, setSandboxExpiry, setNoSandboxHosts]);

  const fetchCurrentUser = useCallback(async () => {
    // Each navigation starts a request; only the latest one may update the
    // page, or a late error could replace a newer success with the error page.
    latestMeRequest.current += 1;
    const request = latestMeRequest.current;
    try {
      const { user, available_fleets, settings } = await usersAPI.me();
      if (request !== latestMeRequest.current) {
        return true;
      }
      setCurrentUser(user);
      setAvailableTeams(user, available_fleets);
      setUserSettings(settings);
      setCurrentUserError(undefined);
      fetchConfig();
    } catch (error) {
      if (request !== latestMeRequest.current) {
        return true;
      }
      const status = (error as { status?: number })?.status;
      // A server error, like the database being briefly unreachable, says
      // nothing about the session: keep the token so the user stays signed
      // in once the server recovers, and show the error page meanwhile.
      if (status !== undefined && status >= 500) {
        setCurrentUserError({ status });
        return true;
      }
      if (
        // reseting a user's password requires the current token
        location?.pathname.includes("/login/reset") ||
        // a no-access user who also needs a password reset gets a 401 from
        // /me; don't redirect them away from the access denied page
        location?.pathname.includes("/login/denied") ||
        // these errors can occur when user refreshes their page at certain intervals,
        // in which case we don't want to log them out
        (typeof error === "string" &&
          // in Firefox and Chrome, this error is "Request aborted"
          // in Safari, it's "Network Error"
          error.match(/request aborted|network error/i))
      ) {
        return true;
      }
      // Signed out now, so an earlier server error no longer applies
      setCurrentUserError(undefined);
      authToken.remove();
      // AuthenticatedRoutes handles 401s with an SPA redirect; a reload here
      // would lose the session-expired notice and the page to return to.
      if (status === 401) {
        return true;
      }
      // if this is not the device user page,
      // redirect to login
      if (!location?.pathname.includes("/device/")) {
        window.location.href = PATHS.LOGIN;
      }
    }
    return true;
  }, [
    location?.pathname,
    setCurrentUser,
    setAvailableTeams,
    setUserSettings,
    fetchConfig,
  ]);

  useEffect(() => {
    // Skip on `/logout`: this request races the session-destroy call.
    if (
      authToken.get() &&
      !location?.pathname.includes("/device/") &&
      !location?.pathname.includes("/logout")
    ) {
      fetchCurrentUser();
    } else {
      // No /me here would clear a server error, so drop it, and supersede any
      // /me still in flight so its late error can't cover this page either
      // (e.g. signing out from the error page).
      latestMeRequest.current += 1;
      setCurrentUserError(undefined);
    }
  }, [location?.pathname, fetchCurrentUser]);

  // Updates title that shows up on browser tabs
  useEffect(() => {
    // Also applies title to subpaths such as settings/organization/webaddress
    // TODO - handle different kinds of paths from PATHS - string, function w/params
    const curTitle = page_titles.find((item) =>
      location?.pathname.startsWith(item.path)
    );

    if (curTitle && curTitle.title) {
      document.title = curTitle.title;
    }
  }, [location?.pathname, config]);

  useDeepEffect(() => {
    const canGetEnrollSecret =
      (!!isGlobalAdmin || !!isGlobalMaintainer) &&
      !location?.pathname.includes("/device/");

    const getEnrollSecret = async () => {
      try {
        const { spec } = await configAPI.loadEnrollSecret();
        setEnrollSecret(spec.secrets);
      } catch (error) {
        console.error(error);
      }
    };

    if (canGetEnrollSecret) {
      getEnrollSecret();
    }
  }, [currentUser, isGlobalAdmin, isGlobalMaintainer]);

  // "any" is used on purpose. We are using Axios but this
  // function expects a native React Error type, which is incompatible.
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  const renderErrorOverlay = ({ error }: any) => {
    // @ts-ignore
    console.error(error);

    const overlayError = error as AxiosResponse;

    let errorPage = <Fleet500 />;
    if (overlayError.status === 403 || overlayError.status === 402) {
      errorPage = <Fleet403 />;
    } else if (overlayError.status === 404) {
      errorPage = <Fleet404 />;
    }

    return (
      <ErrorPageLayout router={router} location={location}>
        {errorPage}
      </ErrorPageLayout>
    );
  };

  return isLoading ? (
    <PageLoadingSpinner />
  ) : (
    <TableProvider>
      <QueryProvider>
        <PolicyProvider>
          {/* Sonner toaster — single global mount; renders toasts
          dispatched from `notify.*` anywhere in the app. Outside the
          ErrorBoundary so toasts survive page-level error overlays. */}
          <ToastNotification />
          <ErrorBoundary
            fallbackRender={renderErrorOverlay}
            resetKeys={[location?.pathname]}
          >
            {currentUserError ? (
              renderErrorOverlay({ error: currentUserError })
            ) : (
              <div className={baseClass}>{children}</div>
            )}
          </ErrorBoundary>
        </PolicyProvider>
      </QueryProvider>
    </TableProvider>
  );
};

export default App;
