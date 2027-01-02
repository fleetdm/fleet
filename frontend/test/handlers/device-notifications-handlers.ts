import { http, HttpResponse } from "msw";

import {
  INotificationAction,
  INotificationItem,
  INotificationView,
} from "interfaces/device_notification";
import { baseUrl } from "test/test-utils";

const notificationUrl = baseUrl("/device/:token/notifications/:uuid");
const notificationActionsUrl = baseUrl(
  "/device/:token/notifications/:uuid/actions"
);

const HOUR_ACTIONS: INotificationAction[] = [
  { id: "remind", label: "Remind me in 1 hour" },
  { id: "update_now", label: "Update now" },
];

const INSTALLING_ACTIONS: INotificationAction[] = [
  { id: "dismiss", label: "Hide" },
];

const createMockNotificationItem = (
  overrides?: Partial<INotificationItem>
): INotificationItem => ({
  software_title_id: 1,
  name: "1Password 8",
  display_name: "1Password",
  icon_url: null,
  ...overrides,
});

export const createMockNotificationView = (
  overrides?: Partial<INotificationView>
): INotificationView => ({
  uuid: "notif-uuid-1",
  type: "patch_deadline",
  org_logo_url_light_mode: "https://example.com/fleet-logo-light.png",
  org_logo_url_dark_mode: "https://example.com/fleet-logo-dark.png",
  title: "These apps will close and update in **1 hour**",
  description: "Save your work",
  items: [
    createMockNotificationItem({
      software_title_id: 1,
      name: "1Password 8",
      display_name: "1Password",
    }),
    createMockNotificationItem({
      software_title_id: 2,
      name: "Slack",
      display_name: "Slack",
    }),
    createMockNotificationItem({
      software_title_id: 3,
      name: "Docker Desktop",
      display_name: "Docker Desktop",
    }),
  ],
  actions: HOUR_ACTIONS,
  install_at: null,
  ...overrides,
});

/** 20 items — exercises the four-and-a-half-row scroll case. */
export const createMockScrollingNotificationView = (): INotificationView =>
  createMockNotificationView({
    items: Array.from({ length: 20 }, (_, i) =>
      createMockNotificationItem({
        software_title_id: i + 1,
        name: `App ${i + 1}`,
        display_name: `App ${i + 1}`,
      })
    ),
  });

/** Post-update_now state: items show "Updating...", one Hide action. */
export const createMockInstallingNotificationView = (): INotificationView =>
  createMockNotificationView({
    items: createMockNotificationView().items.map((item) => ({
      ...item,
      status: "Updating...",
      install_status: "pending_install",
    })),
    actions: INSTALLING_ACTIONS,
  });

/** Every install has reached a terminal state, so the toast stops polling. */
export const createMockSettledNotificationView = (): INotificationView =>
  createMockNotificationView({
    items: createMockNotificationView().items.map((item, i) =>
      i === 0
        ? { ...item, status: "Failed", install_status: "failed_install" }
        : { ...item, status: "Updated", install_status: "installed" }
    ),
    actions: INSTALLING_ACTIONS,
  });

export const defaultDeviceNotificationHandler = http.get(notificationUrl, () =>
  HttpResponse.json(createMockNotificationView())
);

export const customDeviceNotificationHandler = (
  overrides?: Partial<INotificationView>
) =>
  http.get(notificationUrl, () =>
    HttpResponse.json(createMockNotificationView(overrides))
  );

export const scrollingDeviceNotificationHandler = http.get(
  notificationUrl,
  () => HttpResponse.json(createMockScrollingNotificationView())
);

export const installingDeviceNotificationHandler = http.get(
  notificationUrl,
  () => HttpResponse.json(createMockInstallingNotificationView())
);

export const settledDeviceNotificationHandler = http.get(notificationUrl, () =>
  HttpResponse.json(createMockSettledNotificationView())
);

/** Answers "Updating..." first, then terminal statuses, so a test can watch the
 * toast poll its way to a settled view. Also counts the requests it served. */
export const installingThenSettledDeviceNotificationHandler = () => {
  const state = { requestCount: 0 };
  const handler = http.get(notificationUrl, () => {
    state.requestCount += 1;
    return HttpResponse.json(
      state.requestCount === 1
        ? createMockInstallingNotificationView()
        : createMockSettledNotificationView()
    );
  });
  return { handler, state };
};

/** Answers "Updating..." first, then fails once, then answers terminal statuses. Also counts the requests it served. */
export const installingThenFailedPollDeviceNotificationHandler = () => {
  const state = { requestCount: 0 };
  const handler = http.get(notificationUrl, () => {
    state.requestCount += 1;
    if (state.requestCount === 2) {
      return HttpResponse.error();
    }
    return HttpResponse.json(
      state.requestCount === 1
        ? createMockInstallingNotificationView()
        : createMockSettledNotificationView()
    );
  });
  return { handler, state };
};

/** Answers the 5 minute reminder with an install_at 65 seconds away for the first two requests, then "Updating..." for every app as Fleet does once it queues the installs at that deadline. Also counts the requests it served. */
export const reminderThenInstallingDeviceNotificationHandler = () => {
  const state = { requestCount: 0 };
  const installAt = new Date(Date.now() + 65000).toISOString();
  const handler = http.get(notificationUrl, () => {
    state.requestCount += 1;
    return HttpResponse.json(
      state.requestCount <= 2
        ? createMockNotificationView({
            title: "These apps will close and update in **5 minutes**",
            actions: [
              { id: "dismiss", label: "Hide" },
              { id: "update_now", label: "Update now" },
            ],
            install_at: installAt,
          })
        : {
            ...createMockInstallingNotificationView(),
            install_at: installAt,
          }
    );
  });
  return { handler, state };
};

export const notFoundDeviceNotificationHandler = http.get(notificationUrl, () =>
  HttpResponse.json(
    { errors: [{ name: "base", reason: "Not found" }] },
    { status: 404 }
  )
);

export const errorDeviceNotificationHandler = http.get(notificationUrl, () =>
  HttpResponse.json(
    { errors: [{ name: "base", reason: "Internal Server Error" }] },
    { status: 500 }
  )
);

/** The request never gets a response, so there's no HTTP status. */
export const networkErrorDeviceNotificationHandler = http.get(
  notificationUrl,
  () => HttpResponse.error()
);

/** POST /actions — echoes the update_now → Updating... transition. */
export const defaultDeviceNotificationActionHandler = http.post(
  notificationActionsUrl,
  async ({ request }) => {
    const body = (await request.json()) as { action: string };
    if (body.action === "update_now") {
      return HttpResponse.json(createMockInstallingNotificationView());
    }
    return HttpResponse.json(createMockNotificationView());
  }
);

export const errorDeviceNotificationActionHandler = http.post(
  notificationActionsUrl,
  () =>
    HttpResponse.json(
      { errors: [{ name: "base", reason: "Internal Server Error" }] },
      { status: 500 }
    )
);

/** Fails the POST like `errorDeviceNotificationActionHandler`, and reports the action it was sent. */
export const failedDeviceNotificationActionHandler = (
  onAction: (action: string) => void
) =>
  http.post(notificationActionsUrl, async ({ request }) => {
    const body = (await request.json()) as { action: string };
    onAction(body.action);
    return HttpResponse.json(
      { errors: [{ name: "base", reason: "Internal Server Error" }] },
      { status: 500 }
    );
  });

/** Holds an uploaded icon's download until `released`, then fails it so the page falls back to the matched icon. */
export const heldSoftwareIconHandler = (released: Promise<void>) =>
  http.get(baseUrl("/device/:token/software/titles/:id/icon"), async () => {
    await released;
    return new HttpResponse(null, { status: 404 });
  });
