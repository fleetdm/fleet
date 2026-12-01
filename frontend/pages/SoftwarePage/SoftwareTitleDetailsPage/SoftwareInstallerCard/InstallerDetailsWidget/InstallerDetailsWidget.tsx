/** TODO: This component is similar to other UI elements that can
 * be abstracted to use a shared base component (e.g. DetailsWidget) */

import classnames from "classnames";
import React from "react";

import CustomLink from "components/CustomLink";
import Graphic from "components/Graphic";
import AndroidLatestVersionWithTooltip from "components/MDM/AndroidLatestVersionWithTooltip";
import MsStoreLatestVersionWithTooltip from "components/MDM/MsStoreLatestVersionWithTooltip";
import TooltipWrapper from "components/TooltipWrapper";
import { useCheckTruncatedElement } from "hooks/useCheckTruncatedElement";
import { InstallerType, SoftwareSource } from "interfaces/software";
import SoftwareIcon from "pages/SoftwarePage/components/icons/SoftwareIcon";
import { isAndroidWebApp } from "pages/SoftwarePage/helpers";
import { LEARN_MORE_ABOUT_BASE_LINK } from "utilities/constants";
import { addedFromNow } from "utilities/date_format";
import { internationalTimeFormat } from "utilities/helpers";

const baseClass = "installer-details-widget";

interface IInstallerNameProps {
  name: string;
  /** When true, suppress the truncation tooltip — used in contexts (e.g.
   * inactive LibraryItemAccordion rows) where every tooltip on the row is
   * suppressed. */
  disableTooltip?: boolean;
}

const InstallerName = ({ name, disableTooltip }: IInstallerNameProps) => {
  const titleRef = React.useRef<HTMLDivElement>(null);
  const isTruncated = useCheckTruncatedElement(titleRef);

  return (
    <TooltipWrapper
      tipContent={name}
      position="top"
      underline={false}
      disableTooltip={disableTooltip || !isTruncated}
      showArrow
    >
      <div ref={titleRef} className={`${baseClass}__title`}>
        {name}
      </div>
    </TooltipWrapper>
  );
};

/** Discriminator for every installer the widget knows how to render. Each
 * branch of the widget (display-text, icon, version chip) reads this instead
 * of re-deriving from individual flags, so a new platform is a one-line add
 * instead of a four-place fall-through. Apple VPP is still the default when
 * `installerType === "app-store"` and no other platform flag is set — no
 * `appleAppStoreId` prop exists yet. */
type InstallerKind =
  | "custom-package"
  | "fma-package"
  | "apple-vpp"
  | "google-play-store"
  | "google-play-web-app"
  | "ms-store";

const getInstallerKind = ({
  installerType,
  isFma,
  androidPlayStoreId,
  msStoreId,
}: {
  installerType: InstallerType;
  isFma: boolean;
  androidPlayStoreId?: string;
  msStoreId?: string;
}): InstallerKind => {
  if (installerType === "package") {
    return isFma ? "fma-package" : "custom-package";
  }
  if (androidPlayStoreId) {
    return isAndroidWebApp(androidPlayStoreId)
      ? "google-play-web-app"
      : "google-play-store";
  }
  if (msStoreId) {
    return "ms-store";
  }
  return "apple-vpp";
};

const INSTALLER_KIND_LABEL: Record<InstallerKind, string> = {
  "custom-package": "Custom package",
  "fma-package": "Fleet-maintained",
  "apple-vpp": "App Store (VPP)",
  "google-play-store": "Google Play Store",
  "google-play-web-app": "Web app",
  "ms-store": "Microsoft Store",
};

interface IInstallerDetailsWidgetProps {
  className?: string;
  softwareName: string;
  installerType: InstallerType;
  addedTimestamp?: string;
  version?: string | null;
  isFma: boolean;
  isLatestFmaVersion?: boolean;
  isScriptPackage: boolean;
  /** Software source, used to pick the file icon (e.g. `file-py` for `py_packages`). */
  source?: SoftwareSource;
  androidPlayStoreId?: string;
  msStoreId?: string;
  customDetails?: string;
  /** Suppress the leading installer-type label ("Custom package", "App Store (VPP)",
   * etc.). Used when the widget is embedded somewhere that already conveys the type
   * (e.g. LibraryItemAccordion, where the icon + container do the same work). */
  hideInstallerType?: boolean;
  /** Override the auto-picked icon. Used for App Store app version rows
   * where the row represents a configuration (not an app), so the icon
   * reads as a configuration profile instead of the store badge. */
  graphicOverride?: import("components/graphics").GraphicNames;
  /** Render this node as the icon, taking precedence over `graphicOverride`. */
  iconOverride?: React.ReactNode;
  /** Suppress the version-chip tooltip (e.g. "Updated every hour." for App
   * Store, Play Store link for Android). Used on App Store app version rows
   * where the parent screen already surfaces that tooltip in the app
   * metadata header above the list. */
  hideVersion?: boolean;
  /** Suppress every hover tooltip the widget would normally render (title
   * truncation, FMA "change in Actions > Edit" hint, App Store "Updated every
   * hour", Android Play Store link, "Fleet couldn't read the version", and the
   * `addedAt` formatted-time tooltip). Used by inactive LibraryItemAccordion
   * rows, whose outer wrapper already shows the rollback hover tooltip — Fleet
   * UI avoids stacking two tooltips on the same hover target across the app,
   * so the widget's tooltips have to defer to the row-level one. */
  disableTooltips?: boolean;
}

const InstallerDetailsWidget = ({
  className,
  softwareName,
  installerType,
  addedTimestamp,
  version,
  isFma,
  isLatestFmaVersion = false,
  isScriptPackage,
  source,
  androidPlayStoreId,
  msStoreId,
  customDetails,
  hideInstallerType = false,
  disableTooltips = false,
  graphicOverride,
  iconOverride,
  hideVersion = false,
}: IInstallerDetailsWidgetProps) => {
  const classNames = classnames(baseClass, className);

  const renderAppStoreIcon = () => {
    const kind = getInstallerKind({
      installerType,
      isFma,
      androidPlayStoreId,
      msStoreId,
    });
    switch (kind) {
      case "google-play-store":
      case "google-play-web-app":
        return <SoftwareIcon name="androidPlayStore" size="medium" />;
      case "ms-store":
        // Fall back to the default Windows app icon when the Store resolves
        // no logo; the real icon flows through SoftwareIcon's `icon_url`
        // path when BE finds one.
        return <SoftwareIcon name="windows" size="medium" />;
      case "apple-vpp":
        return <SoftwareIcon name="appleAppStore" size="medium" />;
      default:
        // `app-store` installerType rules out the package kinds, so the
        // switch above is exhaustive in practice.
        return <SoftwareIcon name="appleAppStore" size="medium" />;
    }
  };

  const renderIcon = () => {
    if (iconOverride) return iconOverride;
    if (graphicOverride) return <Graphic name={graphicOverride} />;
    if (installerType === "app-store") return renderAppStoreIcon();
    if (source === "py_packages") return <Graphic name="file-py" />;
    return <Graphic name="file-pkg" />;
  };

  const renderDetails = () => {
    if (customDetails) {
      return <>{customDetails}</>;
    }

    // Renders just the version chip (or null when hidden). The leading " · "
    // separator is added by the caller so that callers who suppress the
    // preceding type label don't get a stray middot.
    const renderVersionChip = (): React.ReactNode => {
      // Hide version info entirely — script packages, Android Play Store web
      // apps, and callers that explicitly suppress it (e.g. App Store app
      // version rows, which show the version in the title header above).
      // Returning null here also drops the leading " • " separator in the
      // joined `parts` array below.
      if (
        hideVersion ||
        isScriptPackage ||
        isAndroidWebApp(androidPlayStoreId)
      ) {
        return null;
      }

      if (androidPlayStoreId) {
        // AndroidLatestVersionWithTooltip has no disable-tooltip prop, so for
        // inactive rows we render the plain "Latest" text instead — keeps the
        // chip readable without bringing in the Play Store hover tooltip.
        if (disableTooltips) return <span>Latest</span>;
        return (
          <AndroidLatestVersionWithTooltip
            androidPlayStoreId={androidPlayStoreId}
          />
        );
      }

      if (msStoreId) {
        if (disableTooltips) return <span>Latest</span>;
        return <MsStoreLatestVersionWithTooltip msStoreId={msStoreId} />;
      }

      if (!version) {
        return (
          <TooltipWrapper
            disableTooltip={disableTooltips}
            tipContent={
              <span>
                Fleet couldn&apos;t read the version from {softwareName}.
                {installerType === "package" && (
                  <>
                    {" "}
                    <CustomLink
                      newTab
                      url={`${LEARN_MORE_ABOUT_BASE_LINK}/read-package-version`}
                      text="Learn more"
                      variant="tooltip-link"
                    />
                  </>
                )}
              </span>
            }
          >
            <span>Version (unknown)</span>
          </TooltipWrapper>
        );
      }

      if (isFma) {
        return (
          <TooltipWrapper
            disableTooltip={disableTooltips}
            tipContent={
              <span>
                You can change the version in <strong>Actions &gt; Edit</strong>{" "}
                software.
              </span>
            }
          >
            <span>
              {version} {isLatestFmaVersion ? "(latest)" : ""}
            </span>
          </TooltipWrapper>
        );
      }

      if (installerType === "app-store") {
        return (
          <TooltipWrapper
            disableTooltip={disableTooltips}
            tipContent={<span>Updated every hour.</span>}
          >
            <span>{version}</span>
          </TooltipWrapper>
        );
      }

      return <span>{version}</span>;
    };

    const renderTimeStampChip = (): React.ReactNode =>
      addedTimestamp ? (
        <TooltipWrapper
          disableTooltip={disableTooltips}
          tipContent={internationalTimeFormat(new Date(addedTimestamp))}
          underline={false}
        >
          {addedFromNow(addedTimestamp)}
        </TooltipWrapper>
      ) : null;

    const parts: React.ReactNode[] = [];
    if (!hideInstallerType) {
      parts.push(
        INSTALLER_KIND_LABEL[
          getInstallerKind({
            installerType,
            isFma,
            androidPlayStoreId,
            msStoreId,
          })
        ]
      );
    }
    const versionChip = renderVersionChip();
    if (versionChip) parts.push(versionChip);
    const timeStampChip = renderTimeStampChip();
    if (timeStampChip) parts.push(timeStampChip);

    return parts.map((part, i) => (
      // eslint-disable-next-line react/no-array-index-key
      <React.Fragment key={i}>
        {i > 0 && <> &bull; </>}
        {part}
      </React.Fragment>
    ));
  };

  return (
    <div className={classNames}>
      {renderIcon()}
      <div className={`${baseClass}__info`}>
        <InstallerName name={softwareName} disableTooltip={disableTooltips} />
        <div className={`${baseClass}__details`}>{renderDetails()}</div>
      </div>
    </div>
  );
};

export default InstallerDetailsWidget;
