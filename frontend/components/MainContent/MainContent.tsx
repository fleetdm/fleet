import classnames from "classnames";
import React, {
  ReactNode,
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { useIsFetching } from "react-query";

import LicenseExpirationBanner from "components/LicenseExpirationBanner";
import AndroidEnterpriseDeletedMessage from "components/MDM/AndroidEnterpriseDeletedMessage";
import AppleBMRenewalMessage from "components/MDM/AppleBMRenewalMessage";
import AppleBMTermsMessage from "components/MDM/AppleBMTermsMessage";
import AppleBMTokenInvalidMessage from "components/MDM/AppleBMTokenInvalidMessage";
import ApplePNCertRenewalMessage from "components/MDM/ApplePNCertRenewalMessage";
import PageLoadingSpinner from "components/PageLoadingSpinner";
import { AppContext } from "context/app";
import { hasLicenseExpired } from "utilities/helpers";

import animatePageEntrance from "./animatePageEntrance";
import EJBCACertRenewalMessage from "./banners/EJBCACertRenewalMessage";
import LicenseHostLimitMessage from "./banners/LicenseHostLimitMessage";
import MicrosoftGraphCredentialInvalidMessage from "./banners/MicrosoftGraphCredentialInvalidMessage";
import VppRenewalMessage from "./banners/VppRenewalMessage";
import useTabContentFade from "./useTabContentFade";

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
  /** On page load, blocks fade and rise in one after another instead of the
   * page fading in as a whole. For card layouts like the dashboard. */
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
  // until data settles, then fades it in top to bottom. This replaces the
  // jumps of sections popping in one by one as their requests finish.
  const [enterState, setEnterState] = useState<"hold" | "enter">("hold");
  const fetchingCount = useIsFetching();
  const sawFetch = useRef(false);
  const rootRef = useRef<HTMLDivElement>(null);
  // Pages that render their own top-level loading spinner get the shared one
  // instead (theirs is hidden by CSS), so the spinner never jumps position.
  const [pageShowsSpinner, setPageShowsSpinner] = useState(false);

  useEffect(() => {
    const root = rootRef.current;
    if (!root) return undefined;
    const check = () =>
      setPageShowsSpinner(!!root.querySelector(":scope > .loading-spinner"));
    check();
    const observer = new MutationObserver(check);
    observer.observe(root, { childList: true });
    return () => observer.disconnect();
  }, []);

  useEffect(() => {
    if (enterState !== "hold") return undefined;
    if (fetchingCount > 0) {
      sawFetch.current = true;
      return undefined;
    }
    // Pages whose data is already cached never fetch; don't make them wait.
    const settle = setTimeout(
      () => setEnterState("enter"),
      sawFetch.current ? ENTER_SETTLE_MS : ENTER_SETTLE_MS * 2
    );
    return () => clearTimeout(settle);
  }, [fetchingCount, enterState]);

  useEffect(() => {
    const cap = setTimeout(() => setEnterState("enter"), ENTER_HOLD_CAP_MS);
    return () => clearTimeout(cap);
  }, []);

  // Before paint, in the same frame the hold lifts, so no block shows early.
  useLayoutEffect(() => {
    if (enterState === "enter" && rootRef.current) {
      animatePageEntrance(rootRef.current, staggeredEntrance);
    }
  }, [enterState, staggeredEntrance]);

  const tabHolding = useTabContentFade(
    rootRef,
    enterState === "enter",
    fetchingCount
  );

  const classes = classnames(baseClass, className, {
    [`${baseClass}--holding`]: enterState === "hold",
    [`${baseClass}--enter`]: enterState === "enter",
  });
  const {
    config,
    hostCount,
    isPremiumTier,
    isAndroidEnterpriseDeleted,
    isApplePnsExpired,
    isAppleBmExpired,
    isVppExpired,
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
        banner = <VppRenewalMessage expired={isVppExpired} />;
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
    <div className={classes} ref={rootRef}>
      {(enterState === "hold" || pageShowsSpinner || tabHolding) && (
        <PageLoadingSpinner />
      )}
      {appWideBanner}
      {typeof children === "function" ? children(mainContentConfig) : children}
    </div>
  );
};

export default MainContent;
