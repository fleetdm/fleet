import { SoftwareSource } from "./software";

export const SETUP_STEP_STATUSES = [
  "pending",
  "running",
  "success",
  "failure",
  "cancelled", // server should be aggregating cancelled installs with failed, check here just in case
] as const;

export type SetupStepStatus = typeof SETUP_STEP_STATUSES[number];

/** These type extends onto API returned software steps */
export const SETUP_STEP_TYPES = [
  "software_install", // API key: software
  "software_script_run", // API key: software, detected via a script package source (see SCRIPT_PACKAGE_SOURCES)
  "script_run", // API key: scripts
];

export type SetupStepType = typeof SETUP_STEP_TYPES[number];

/**
 * Windows zero-touch status. "failed" can come with no
 * failed step, e.g. a profile pending at the time limit.
 */
export type WindowsZeroTouchStatus =
  | "awaiting_sign_in"
  | "setting_up"
  | "completed"
  | "canceled"
  | "failed";

export interface ISetupStep {
  name: string | null;
  status: SetupStepStatus;
  type: SetupStepType;
  error?: string | null;
  source?: SoftwareSource; // Software source (e.g., "sh_packages", "ps1_packages", "py_packages", "apps")
  display_name?: string | null;
  icon_url?: string | null;
}

/** The device page's view of the setup status. */
export interface IDeviceSetupStatus {
  steps: ISetupStep[];
  zeroTouchStatus?: WindowsZeroTouchStatus;
}
