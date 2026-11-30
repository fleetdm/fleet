import React from "react";

import CustomLink from "components/CustomLink";
import { WindowsZeroTouchStatus } from "interfaces/host";
import { isMacOS, isIPadOrIPhone } from "interfaces/platform";
import { LEARN_MORE_ABOUT_BASE_LINK } from "utilities/constants";

import { HostMdmDeviceStatusUIState } from "../../helpers";

interface IDeviceStatusTag {
  title: string;
  tagType: "warning" | "error";
  generateTooltip: (platform: string) => React.ReactNode;
}

type HostMdmDeviceStatusUIStateNoUnlock = Exclude<
  HostMdmDeviceStatusUIState,
  "unlocked"
>;

// We exclude "unlocked" as we dont display any device status tag for it.
type DeviceStatusTagConfig = Record<
  HostMdmDeviceStatusUIStateNoUnlock,
  IDeviceStatusTag
>;

const RESET_TAG: IDeviceStatusTag = {
  title: "Reset",
  tagType: "error",
  generateTooltip: () => "Host is resetting.",
};

export const DEVICE_STATUS_TAGS: DeviceStatusTagConfig = {
  locked: {
    title: "Locked",
    tagType: "warning",
    generateTooltip: (platform) => {
      if (isIPadOrIPhone(platform)) {
        return (
          <>
            Host is locked. The end user can&apos;t use the host until
            <br />
            unlocked. To unlock select <b>Actions &gt; Unlock</b>.
          </>
        );
      } else if (isMacOS(platform)) {
        return (
          <>
            Host is locked. The end user can&apos;t use the host until
            <br />
            the six-digit PIN has been entered. To view pin select
            <br />
            <b>Actions &gt; Unlock</b>.
          </>
        );
      }
      return (
        <>
          Host is locked. The end user can&apos;t use the host until
          <br />
          unlocked. To unlock select <b>Actions &gt; Unlock</b>.
        </>
      );
    },
  },
  /** When device_status is "locked" and pending_action is "location", still show "Locked" tag */
  locating: {
    title: "Locked",
    tagType: "warning",
    generateTooltip: (platform) => {
      if (isIPadOrIPhone(platform)) {
        return (
          <>
            Host is locked. The end user can&apos;t use the host until
            <br />
            unlocked. To unlock select <b>Actions &gt; Unlock</b>.
          </>
        );
      } else if (isMacOS(platform)) {
        return (
          <>
            Host is locked. The end user can&apos;t use the host until
            <br />
            the six-digit PIN has been entered. To view pin select
            <br />
            <b>Actions &gt; Unlock</b>.
          </>
        );
      }
      return (
        <>
          Host is locked. The end user can&apos;t use the host until
          <br />
          unlocked. To unlock select <b>Actions &gt; Unlock</b>.
        </>
      );
    },
  },
  unlocking: {
    title: "Unlock pending",
    tagType: "warning",
    generateTooltip: () =>
      "Host will unlock when it comes online.  If the host is online, it will unlock the next time it checks in to Fleet.",
  },
  /** "locking" also includes device_status is "unlocked" and pending_action is "location" as
   * that combination is a part of the locking process */
  locking: {
    title: "Lock pending",
    tagType: "warning",
    generateTooltip: () => (
      <>Host will lock the next time it checks in to Fleet.</>
    ),
  },
  wiped: {
    title: "Wiped",
    tagType: "error",
    generateTooltip: () =>
      "Host is wiped. If you re-enrolled the host, delete it to clear the wiped badge. The host will automatically re-appear in Fleet.",
  },
  wiping: {
    title: "Wipe pending",
    tagType: "error",
    generateTooltip: () =>
      "Host will wipe when it comes online. If the host is online, it will wipe the next time it checks in to Fleet.",
  },
  reset: RESET_TAG,
  reset_wipe_pending: {
    ...RESET_TAG,
    generateTooltip: () =>
      "Host is resetting. If the reset doesn't complete, the host will wipe.",
  },
  resetting: {
    title: "Reset pending",
    tagType: "error",
    generateTooltip: () =>
      "Host will reset when it comes online. If the host is online, it will reset the next time it checks in to Fleet.",
  },
  clearing_passcode: {
    title: "Clear passcode pending",
    tagType: "warning",
    generateTooltip: () =>
      "Passcode will clear when the host comes online. If the host is online, it will clear the next time it checks in to Fleet.",
  },
  /** Android BYOD only: Unenroll and Wipe both remove the work profile. */
  unenrolling: {
    title: "Unenroll pending",
    tagType: "warning",
    generateTooltip: () =>
      "Host will unenroll when it comes online. If the host is online, it will unenroll the next time it checks in to Fleet.",
  },
};

// We exclude "unlocked" as we dont display a tooltip for it.
export const REFETCH_TOOLTIP_MESSAGES: Record<
  HostMdmDeviceStatusUIStateNoUnlock | "offline",
  JSX.Element
> = {
  offline: (
    <>
      You can&apos;t fetch data from <br /> an offline host.
    </>
  ),
  unlocking: (
    <>
      You can&apos;t fetch data from <br /> an unlocking host.
    </>
  ),
  locking: (
    <>
      You can&apos;t fetch data from <br /> a locking host.
    </>
  ),
  locked: (
    <>
      You can&apos;t fetch data from <br /> a locked host.
    </>
  ),
  // Same as locked
  locating: (
    <>
      You can&apos;t fetch data from <br /> a locked host.
    </>
  ),
  wiping: (
    <>
      You can&apos;t fetch data from <br /> a wiping host.
    </>
  ),
  wiped: (
    <>
      You can&apos;t fetch data from <br /> a wiped host.
    </>
  ),
  resetting: (
    <>
      You can&apos;t fetch data from <br /> a resetting host.
    </>
  ),
  reset: (
    <>
      You can&apos;t fetch data from <br /> a reset host.
    </>
  ),
  // Same as reset
  reset_wipe_pending: (
    <>
      You can&apos;t fetch data from <br /> a reset host.
    </>
  ),
  clearing_passcode: (
    <>
      You can&apos;t fetch data from <br /> a host that is clearing passcode.
    </>
  ),
  unenrolling: (
    <>
      You can&apos;t fetch data from <br /> an unenrolling host.
    </>
  ),
} as const;

export const ANDROID_NO_REFETCH_TOOLTIP_MESSAGE = (
  <>
    Refetch is disabled because Android hosts sync data automatically when they
    change. If changes aren&apos;t appearing,{" "}
    <CustomLink
      url={`${LEARN_MORE_ABOUT_BASE_LINK}/android-manual-sync`}
      text="learn how to sync manually."
      newTab
      variant="tooltip-link"
    />
  </>
);

/** Shown in the host header while a Windows host is being set up at the Windows sign-in screen (zero-touch). */
export const WINDOWS_ZERO_TOUCH_TAGS: Partial<
  Record<WindowsZeroTouchStatus, IDeviceStatusTag>
> = {
  awaiting_sign_in: {
    title: "Waiting for sign-in",
    tagType: "warning",
    generateTooltip: () => (
      <>
        Host is waiting at the Windows sign-in screen for the end user to sign
        <br />
        in with your IdP. Fleet holds its profiles, scripts, and software until
        then.
        <br />
        To let it go without the IdP, select{" "}
        <b>Actions &gt; Cancel sign-in screen setup</b>.
      </>
    ),
  },
  released: {
    title: "Setting up",
    tagType: "warning",
    generateTooltip: () => (
      <>
        The end user signed in with your IdP. The host is installing software at
        <br />
        the Windows sign-in screen, then the end user chooses a password.
      </>
    ),
  },
};
