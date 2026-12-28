import { SoftwareInstallStatus } from "interfaces/software";

export interface INotificationItem {
  software_title_id: number;
  /** Icon URL if present; <SoftwareIcon> falls back to `name` when null. */
  icon_url: string | null;
  /** Raw name — passed to <SoftwareIcon> unchanged for icon fallback matching. */
  name: string;
  display_name?: string;
  /** Optional right-aligned status label, e.g. "Updating…". */
  status?: string;
  install_status?: SoftwareInstallStatus;
}

/** An item Fleet is still waiting on, and so a reason to keep polling. */
export const isNotificationItemInstalling = (item: INotificationItem) =>
  item.install_status === "pending_install";

/** Server-declared actions rendered bottom-right. The last action is primary. */
export interface INotificationAction {
  /** Sent verbatim in the POST body, e.g. "update_now", "remind", "dismiss". */
  id: string;
  label: string;
}

export interface INotificationView {
  type: "patch" | "patch_deadline" | "patch_deadline_early";
  uuid: string;
  org_logo_url_light_mode: string;
  org_logo_url_dark_mode: string;
  /** May contain **bold** markup. */
  title: string;
  /** May contain **bold** markup. */
  description: string;
  items: INotificationItem[];
  actions: INotificationAction[];
  install_at: string | null;
}

export interface INotificationActionResponse
  extends Omit<INotificationView, "items" | "actions"> {
  items: INotificationItem[] | null;
  actions: INotificationAction[] | null;
}

/** JS → Swift bridge message ids. Distinct from server-side action ids. */
export type BridgeAction = "ready" | "resize" | "dismiss" | "error";

/** Bump when the bridge envelope shape changes; Swift keys off `v` to route. */
export const BRIDGE_VERSION = 1 as const;

export interface IBridgeMessage {
  v: typeof BRIDGE_VERSION;
  action: BridgeAction;
  payload: Record<string, unknown>;
}
