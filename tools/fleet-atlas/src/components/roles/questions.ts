// Quiz questions on Fleet's RBAC. Covers the quirks + the common
// patterns a backend engineer, support agent, or CS rep needs reflexively.
// Answers are grounded in server/authz/policy.rego.

export type RolePermission = "yes" | "no" | "limited" | "blocked";

export type RoleQuestion = {
  id: string;
  prompt: string;
  // Reveal copy shown after the user answers. Explains the "why" and the
  // code anchor.
  explanation: string;
  answer: RolePermission;
};

export const ROLE_QUESTIONS: RoleQuestion[] = [
  {
    id: "gitops-mdm-command",
    prompt: "Can GitOps execute an MDM command (e.g. Lock, Erase)?",
    answer: "blocked",
    explanation:
      "GitOps is explicitly blocked — not just denied — with a custom error pointing at the Fleet 5 migration guide (server/authz/gitops_mdm_errors.go). This was a deliberate product decision: config-as-code shouldn't push device commands.",
  },
  {
    id: "observer-live-query",
    prompt: "Can Observer run live queries?",
    answer: "limited",
    explanation:
      "Observer can run only queries whose observer_can_run flag is true. That flag is set per-query by the query's author (not per-role), so it's a query attribute, not a role attribute.",
  },
  {
    id: "technician-ad-hoc-script",
    prompt: "Can Technician execute an ad-hoc script on a host?",
    answer: "no",
    explanation:
      "Technician can only execute saved scripts, never ad-hoc. Enforced by an explicit script_id != null check in policy.rego. The intent: Tier-1 support runs vetted scripts, doesn't invent new ones.",
  },
  {
    id: "technician-saved-script",
    prompt: "Can Technician execute a saved script on a host?",
    answer: "yes",
    explanation:
      "Yes. Saved scripts are pre-vetted by someone with write access (admin, maintainer, or GitOps), and Technician's role is to run the runbook without authoring it.",
  },
  {
    id: "maintainer-create-team",
    prompt: "Can Maintainer create a team?",
    answer: "no",
    explanation:
      "Only Admin and GitOps can write teams. Maintainer is scoped to day-to-day operations within existing teams; creating teams is treated as a structural/admin act.",
  },
  {
    id: "gitops-live-query",
    prompt: "Can GitOps run a live query?",
    answer: "no",
    explanation:
      "GitOps writes config via fleetctl; it never performs interactive reads or runs. No live queries, no host details — just selective_list on hosts for the GitOps flow itself.",
  },
  {
    id: "observer-plus-vs-observer-live-query",
    prompt: "Can Observer+ run any live query, regardless of observer_can_run?",
    answer: "yes",
    explanation:
      "The 'plus' in Observer+ is exactly 'plus unrestricted live queries.' Still read-only everywhere else — no writes to policies, queries, scripts, MDM, or config.",
  },
  {
    id: "admin-write-role",
    prompt: "Can a Team admin modify a user's role?",
    answer: "limited",
    explanation:
      "A team admin who wants to write a user's membership must be admin of every team that user already belongs to. Prevents cross-team privilege escalation (team A admin can't yank a user who is also in team B).",
  },
  {
    id: "observer-plus-installer-library",
    prompt: "Can Observer+ see the uploaded software installer library?",
    answer: "no",
    explanation:
      "Observer+ sees the host software inventory (what's installed) but not the installer library (what Fleet can install). Two separate permission bits: software_inventory vs installable_entity.",
  },
  {
    id: "maintainer-app-config",
    prompt: "Can Maintainer modify global app config?",
    answer: "no",
    explanation:
      "Only Admin and GitOps can write app_config. Maintainer can read app_config but not change it. The split keeps global/structural changes to the two roles that are explicitly responsible for them.",
  },
  {
    id: "technician-clear-passcode",
    prompt: "Can Technician clear an iOS/iPadOS passcode?",
    answer: "yes",
    explanation:
      "Clear-passcode is the one MDM command Technician can execute. The pattern: a Tier-1 agent should be able to unblock a user whose device passcode they forgot without filing a ticket upstream.",
  },
  {
    id: "observer-delete-host",
    prompt: "Can Observer delete a host?",
    answer: "no",
    explanation:
      "Observer is strictly read-only. Deleting a host is a write action — reserved for Admin, Maintainer, Technician, and GitOps.",
  },
];
