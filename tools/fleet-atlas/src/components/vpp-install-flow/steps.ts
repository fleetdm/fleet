import type { SortStep } from "@/components/flow-sorts/SortQuiz";

// VPP install flow: Fleet never touches the app bytes. During activity
// activation Fleet queues an InstallApplication MDM command (which carries
// the VPP license assignment) and the APNs cron wakes the device to pull it.
// The apple_software worker runs LATER to verify the install, not to dispatch
// it — a common point of confusion.

export const VPP_INSTALL_STEPS: SortStep[] = [
  {
    key: "admin-click-install",
    actor: "Admin",
    text: "Admin opens Host details → Software, picks the VPP app, clicks Install.",
  },
  {
    key: "service-recognizes-vpp",
    actor: "Fleet",
    text: "Service recognizes the title is VPP-backed; writes upcoming_activities + vpp_app_upcoming_activities with status=pending.",
  },
  {
    key: "activation-queues-command",
    actor: "Fleet",
    text: "During activity activation, nanoEnqueueVPPInstall builds the InstallApplication MDM command (with the VPP license assignment) and inserts it into nano_commands. host_vpp_software_installs row is written at the same time.",
  },
  {
    key: "apns-wake",
    actor: "Fleet",
    text: "apple_mdm_apns_pusher cron sends an APNs push to wake the device; APNs is a doorbell, not a channel for the command itself.",
  },
  {
    key: "device-pulls-command",
    actor: "Device",
    text: "Device wakes, checks in to Fleet's Apple MDM endpoint, receives the queued InstallApplication, downloads the app from Apple's App Store CDN using the assigned license, installs, and ACKs via MDM.",
  },
  {
    key: "fleet-updates-status",
    actor: "Fleet",
    text: "On MDM ACK, Fleet updates host_vpp_software_installs to installed or failed.",
  },
  {
    key: "worker-verifies",
    actor: "Fleet",
    text: "Separately, the apple_software worker job (server/worker/vpp_verification.go) calls InstalledApplicationList to VERIFY the install really landed — a second, independent confirmation on top of the MDM ACK. The worker does NOT dispatch or license-assign.",
  },
];
