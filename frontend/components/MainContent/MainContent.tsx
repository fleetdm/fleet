import classnames from "classnames";
import React, { ReactNode, useContext, useEffect, useState } from "react";
import { useQueryClient } from "react-query";

import LicenseExpirationBanner from "components/LicenseExpirationBanner";
import AndroidEnterpriseDeletedMessage from "components/MDM/AndroidEnterpriseDeletedMessage";
import AppleBMRenewalMessage from "components/MDM/AppleBMRenewalMessage";
import AppleBMTermsMessage from "components/MDM/AppleBMTermsMessage";
import AppleBMTokenInvalidMessage from "components/MDM/AppleBMTokenInvalidMessage";
import ApplePNCertRenewalMessage from "components/MDM/ApplePNCertRenewalMessage";
import PageLoadingSpinner from "components/PageLoadingSpinner";
import { AppContext } from "context/app";
import { hasLicenseExpired } from "utilities/helpers";

import EJBCACertRenewalMessage from "./banners/EJBCACertRenewalMessage";
import LicenseHostLimitMessage from "./banners/LicenseHostLimitMessage";
import MicrosoftGraphCredentialInvalidMessage from "./banners/MicrosoftGraphCredentialInvalidMessage";
import VppRenewalMessage from "./banners/VppRenewalMessage";

export interface IMainContentConfig {
  renderedBanner: boolean;
}

// Only warn once hosts are more than 20% over the license count.
const LICENSE_HOST_LIMIT_THRESHOLD = 1.2;

interface IMainContentProps {
  children: ReactNode | ((mainContentConfig: IMainContentConfig) => ReactNode);
  /** Whether the page renders its own banner. Page banners take priority over
   * the license host limit banner, so it's hidden when this is true. */
  pageHasBanner?: boolean;
  /** An optional classname to pass to the main content component.
   * This can be used to apply styles directly onto the main content div
   */
  className?: string;
  /** The page styles its own entrance (see `main-content-enter` in
   * _styles.scss) instead of fading in as a whole. For card layouts like the
   * dashboard. */
  staggeredEntrance?: boolean;
}

const baseClass = "main-content";

// How long a page waits for its first data before playing the entrance anyway.
const ENTER_HOLD_CAP_MS = 3000;
// A short quiet period so a query that starts right after another finishes
// doesn't end the hold early.
const ENTER_SETTLE_MS = 150;

/**
 * A component that controls the layout and styling of the main content region
 * of the application.
 */
const MainContent = ({
  children,
  className,
  pageHasBanner = false,
  staggeredEntrance = false,
}: IMainContentProps): JSX.Element => {
  // Each page holds its content invisible (but mounted, so its queries run)
  // until data settles, then fades it in (see _styles.scss). This replaces
  // the jumps of sections popping in one by one as their requests finish.
  const [enterState, setEnterState] = useState<"hold" | "enter">("hold");
  const queryClient = useQueryClient();
  useEffect(() => {
    if (enterState !== "hold") return undefined;
    const enter = () => setEnterState("enter");
    let sawFetch = false;
    let settle: number | undefined;
    // Reads the cache directly: useIsFetching can miss a fetch that finishes
    // before React commits the render it triggered, leaving the count stuck.
    const check = () => {
      if (queryClient.isFetching() > 0) {
        sawFetch = true;
        window.clearTimeout(settle);
        settle = undefined;
      } else if (settle === undefined) {
        // Pages whose data is already cached never fetch; don't make them wait.
        settle = window.setTimeout(
          enter,
          sawFetch ? ENTER_SETTLE_MS : ENTER_SETTLE_MS * 2
        );
      }
    };
    check();
    const unsubscribe = queryClient.getQueryCache().subscribe(check);
    const cap = setTimeout(enter, ENTER_HOLD_CAP_MS);
    return () => {
      unsubscribe();
      window.clearTimeout(settle);
      clearTimeout(cap);
    };
  }, [queryClient, enterState]);

  const classes = classnames(baseClass, className, {
    [`${baseClass}--holding`]: enterState === "hold",
    [`${baseClass}--enter`]: enterState === "enter",
    [`${baseClass}--staggered`]: staggeredEntrance,
  });
  const {
    config,
    hostCount,
    isPremiumTier,
    isAndroidEnterpriseDeleted,
    isApplePnsExpired,
    isAppleBmExpired,
    isVppExpired,
    expiredVppTokenOrgNames,
    isEJBCACertExpired,
    needsAbmTermsRenewal,
    hasInvalidABMToken,
    invalidAbmTokenOrgNames,
    willAppleBmExpire,
    willApplePnsExpire,
    willVppExpire,
    willEJBCACertExpire,
  } = useContext(AppContext);

  const renderAppWideBanner = () => {
    const isFleetLicenseExpired = hasLicenseExpired(
      config?.license.expiration || ""
    );

    const licensedHostCount = config?.license.device_count;

    let banner: JSX.Element | null = null;

    // the order of these checks is important. This is the priority order
    // for showing banners and only one banner is shown at a time.
    if (isApplePnsExpired || willApplePnsExpire) {
      // APNs expiration banner will show for either premium or free tiers
      // but all other banners are only for premium tiers
      banner = <ApplePNCertRenewalMessage expired={isApplePnsExpired} />;
    } else if (isPremiumTier) {
      if (isAndroidEnterpriseDeleted) {
        banner = <AndroidEnterpriseDeletedMessage />;
      } else if (isAppleBmExpired || willAppleBmExpire) {
        banner = <AppleBMRenewalMessage expired={isAppleBmExpired} />;
      } else if (needsAbmTermsRenewal) {
        banner = <AppleBMTermsMessage />;
      } else if (hasInvalidABMToken) {
        banner = (
          <AppleBMTokenInvalidMessage orgNames={invalidAbmTokenOrgNames} />
        );
      } else if (isVppExpired || willVppExpire) {
        banner = (
          <VppRenewalMessage
            expired={isVppExpired}
            expiredOrgNames={expiredVppTokenOrgNames}
          />
        );
      } else if (isEJBCACertExpired || willEJBCACertExpire) {
        banner = <EJBCACertRenewalMessage expired={isEJBCACertExpired} />;
      } else if (config?.mdm.microsoft_graph_credential_invalid) {
        banner = <MicrosoftGraphCredentialInvalidMessage />;
      } else if (isFleetLicenseExpired) {
        banner = <LicenseExpirationBanner />;
      } else if (
        !pageHasBanner &&
        licensedHostCount &&
        hostCount !== undefined &&
        hostCount > licensedHostCount * LICENSE_HOST_LIMIT_THRESHOLD
      ) {
        banner = (
          <LicenseHostLimitMessage
            hostCount={hostCount}
            licensedHostCount={licensedHostCount}
          />
        );
      }
    }

    if (banner) {
      return (
        <div className={`${baseClass}--animation-disabled`}>
          <div className={`${baseClass}__warning-banner`}>{banner}</div>
        </div>
      );
    }

    return null;
  };

  const appWideBanner = renderAppWideBanner();
  const mainContentConfig: IMainContentConfig = {
    renderedBanner: !!appWideBanner,
  };

  return (
    <div className={classes}>
      {enterState === "hold" && <PageLoadingSpinner />}
      {appWideBanner}
      {typeof children === "function" ? children(mainContentConfig) : children}
    </div>
  );
};

export default MainContent;
