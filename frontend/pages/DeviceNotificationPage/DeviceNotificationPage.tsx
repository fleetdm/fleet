import { AxiosResponse } from "axios";
import React, { useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";

import {
  INotificationAction,
  INotificationActionResponse,
  INotificationView,
  isNotificationItemInstalling,
} from "interfaces/device_notification";
import deviceNotificationsAPI from "services/entities/device_notifications";
import { isDarkMode } from "utilities/theme";

import DeviceNotificationCard from "./DeviceNotificationCard";
import { postBridgeMessage } from "./fleetDesktopBridge";

const MAX_ASSET_WAIT_MS = 3000;

/** Resolves once no app icon is still a placeholder. Icons uploaded to Fleet have no
 * `img` until they download. */
const waitForUploadedIcons = (node: HTMLElement) =>
  new Promise<void>((resolve) => {
    const isDownloading = () =>
      node.querySelector(".software-icon.loading-placeholder") !== null;
    if (!isDownloading()) {
      resolve();
      return;
    }
    const observer = new MutationObserver(() => {
      if (!isDownloading()) {
        observer.disconnect();
        resolve();
      }
    });
    observer.observe(node, {
      childList: true,
      subtree: true,
      attributeFilter: ["class"],
    });
  });

const waitForImages = (node: HTMLElement) =>
  Promise.all(
    Array.from(node.querySelectorAll("img"))
      .filter((img) => !img.complete)
      .map(
        (img) =>
          new Promise((resolve) => {
            img.addEventListener("load", resolve, { once: true });
            img.addEventListener("error", resolve, { once: true });
          })
      )
  );

/** Resolves once the card's fonts and images are in, or after a short cap. */
const waitForAssets = (node: HTMLElement) =>
  Promise.race([
    Promise.all([
      document.fonts?.ready,
      waitForUploadedIcons(node).then(() => waitForImages(node)),
    ]),
    new Promise((resolve) => {
      setTimeout(resolve, MAX_ASSET_WAIT_MS);
    }),
  ]);

interface IDeviceNotificationPageParams {
  device_auth_token: string;
  notification_uuid: string;
}

interface IDeviceNotificationPageProps {
  params: IDeviceNotificationPageParams;
}

const DeviceNotificationPage = ({
  params: { device_auth_token, notification_uuid },
}: IDeviceNotificationPageProps): JSX.Element | null => {
  const readyPostedRef = useRef(false);
  const cardRef = useRef<HTMLDivElement>(null);
  const queryClient = useQueryClient();
  const [darkMode, setDarkMode] = useState(() => isDarkMode());

  useEffect(() => {
    const onThemeChange = (e: Event) => {
      setDarkMode((e as CustomEvent).detail.dark);
    };
    window.addEventListener("fleet-theme-change", onThemeChange);
    return () =>
      window.removeEventListener("fleet-theme-change", onThemeChange);
  }, []);

  const queryKey = [
    "device-notification",
    device_auth_token,
    notification_uuid,
  ];

  const { data, isSuccess, isError, error } = useQuery<
    INotificationView,
    AxiosResponse | string
  >(
    queryKey,
    () =>
      deviceNotificationsAPI.getNotification(
        device_auth_token,
        notification_uuid
      ),
    {
      // Keep refetchOnMount at its default: the toast reopens with a fresh
      // 30-min auth token, and a cached view from a previous open would be stale.
      retry: false,
      refetchOnReconnect: false,
      refetchOnWindowFocus: false,
      // Poll every 5 seconds while an install is pending.
      // Refetch the 5 minute reminder at install_at and then every 30 seconds, so the installs the cron queues within a minute of it show as pending before they finish.
      // Keep polling in the background because the toast window is rarely the focused one.
      refetchInterval: (view) => {
        if (view?.items.some(isNotificationItemInstalling)) {
          return 5000;
        }
        // Stop polling once the notification is acted on, Fleet removes Update now then.
        if (!view?.actions.some((action) => action.id === "update_now")) {
          return false;
        }
        // Skip polling on the 1 hour notice, Fleet shows the reminder in a new toast.
        if (view.actions.some((action) => action.id === "remind")) {
          return false;
        }
        if (!view.install_at) {
          return false;
        }
        const msUntilInstallAt =
          new Date(view.install_at).getTime() - Date.now();
        if (msUntilInstallAt <= 0) {
          return 30000;
        }
        return msUntilInstallAt;
      },
      refetchIntervalInBackground: true,
    }
  );

  const {
    mutate: postAction,
    isError: isPostError,
    isLoading: isPosting,
  } = useMutation<
    INotificationActionResponse,
    Error,
    { action: INotificationAction }
  >(
    ({ action }) =>
      deviceNotificationsAPI.postNotificationAction({
        deviceToken: device_auth_token,
        notificationUuid: notification_uuid,
        action: action.id,
      }),
    {
      onSuccess: (updatedView) => {
        // Closing actions can return null items and actions.
        if (updatedView.items && updatedView.actions) {
          queryClient.setQueryData(queryKey, updatedView);
        }
      },
    }
  );

  const onPostAction = (action: INotificationAction, isPrimary: boolean) => {
    // Swift's `case "primary"` fades the toast out, so ANY close-intent
    // action posts `dismiss`. `update_now` (primary, non-dismiss id) stays
    // open — ResizeObserver posts `resize` when the Installing view lands.
    const shouldClose = action.id === "dismiss" || !isPrimary;
    if (!shouldClose) {
      postAction({ action });
      return;
    }
    // Close without waiting: Fleet changes nothing for these actions, and
    // sends the reminder either way. Skip the mutation so the card doesn't
    // change while the window fades out.
    postBridgeMessage("dismiss");
    deviceNotificationsAPI
      .postNotificationAction({
        deviceToken: device_auth_token,
        notificationUuid: notification_uuid,
        action: action.id,
      })
      .catch(() => undefined);
  };

  useEffect(() => {
    const node = cardRef.current;
    if (isSuccess && node && !readyPostedRef.current) {
      readyPostedRef.current = true;
      // Send the height too: ResizeObserver doesn't fire until the window is
      // on screen, and the app needs the size before it shows the window.
      waitForAssets(node).then(() =>
        postBridgeMessage("ready", { height: node.offsetHeight })
      );
    }
  }, [isSuccess]);

  // Fleet Desktop closes the window on `error`, so only report a failed first
  // load. After a failed poll, keep the last view and let the next poll retry.
  const isLoadError = isError && !data;

  useEffect(() => {
    if (isLoadError) {
      // Fleet Desktop records this message as the notification script's output,
      // so name the status or a failure there can't be told apart from another.
      const status = typeof error === "object" ? error?.status : undefined;
      postBridgeMessage("error", {
        message: status
          ? `Fleet couldn't load the notification (HTTP ${status}).`
          : "Fleet couldn't load the notification.",
      });
    }
  }, [isLoadError, error]);

  useEffect(() => {
    const node = cardRef.current;
    if (!node || !data) return undefined;
    // Use `offsetHeight` (border box) so the reported height includes the
    // card's padding; `contentRect.height` reports content box and clips buttons.
    const observer = new ResizeObserver(() => {
      postBridgeMessage("resize", { height: node.offsetHeight });
    });
    observer.observe(node);
    return () => observer.disconnect();
  }, [data]);

  if (!data) {
    return null;
  }

  const view = data;
  const orgLogoURL = darkMode
    ? view.org_logo_url_dark_mode
    : view.org_logo_url_light_mode;

  return (
    <DeviceNotificationCard
      view={view}
      orgLogoURL={orgLogoURL}
      onPostAction={onPostAction}
      isPosting={isPosting}
      isPostError={isPostError}
      cardRef={cardRef}
    />
  );
};

export default DeviceNotificationPage;
