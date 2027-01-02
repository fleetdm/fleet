// Content source: server/authz/policy.rego + server/fleet/teams.go in fleetdm/fleet.
// Verified by scripts/audit-fleet-claims.py (role audit section).

export type RoleSlug =
  | "admin"
  | "maintainer"
  | "technician"
  | "observer-plus"
  | "observer"
  | "gitops";

export type Role = {
  slug: RoleSlug;
  label: string;
  // The Go string constant and the role name as it appears on API payloads.
  constant: string;
  apiName: string;
  // Tier: premium roles require a Fleet Premium license to assign.
  premium: boolean;
  oneLine: string;
  // Long-form description used on /roles/[slug].
  description: string;
  // Headline quirks a reader needs to know.
  quirks: string[];
  // "In practice" — who actually gets this role at Fleet customers, in plain
  // language. Same shape as glossary terms' technicalHelp, so content renders
  // through the shared <TechnicalHelp> popover component.
  inPractice: {
    technical: string;
    analogies: string[];
  };
};

export const ROLES: Role[] = [
  {
    slug: "admin",
    label: "Admin",
    constant: "fleet.RoleAdmin",
    apiName: "admin",
    premium: false,
    oneLine: "Full platform access.",
    description:
      "Everything. Creates teams, modifies global config, manages users and their roles, executes MDM commands, runs any live query, uploads software, writes policies and queries. The only role that can create teams or change another user's role. Can exist as global admin (all teams) or team admin (that team only).",
    quirks: [
      "Only role that can write user membership (user.write_role) at any scope.",
      "Team admin's write_members requires being admin of every team the target user belongs to; this prevents team-to-team privilege escalation.",
    ],
    inPractice: {
      technical:
        "The Fleet account owner's role. Typically 1–3 people at a customer, including a break-glass backup account.",
      analogies: [
        "At a startup or mid-size customer: the Head of IT or VP of IT — the person who signed the Fleet contract and owns renewal.",
        "At an enterprise: usually split between a Director of IT Operations and a Director of Security, with a service account stored for emergency recovery.",
        "Team admins are common at larger customers: one admin per team (Mac fleet admin, Windows fleet admin) so no one person has keys to everything.",
      ],
    },
  },
  {
    slug: "maintainer",
    label: "Maintainer",
    constant: "fleet.RoleMaintainer",
    apiName: "maintainer",
    premium: false,
    oneLine: "Write access to day-to-day operations; no team / user management.",
    description:
      "The workhorse role for day-to-day Fleet ops. Creates and modifies policies, queries, scripts, MDM profiles, and software installers. Runs live queries without restriction. Executes MDM commands and ad-hoc scripts. Cannot create or modify teams, cannot manage users, cannot modify global app config.",
    quirks: [
      "Team maintainer who can list hosts globally can still fail an instance-level check if the host belongs to a team they don't maintain. Two-stage authz.",
    ],
    inPractice: {
      technical:
        "The daily-driver role for IT engineers who author and ship Fleet's configured state. Typically 3–10 people at a mid-size customer, more at enterprise.",
      analogies: [
        "At most customers: senior IT engineers on the Mac/PC/Linux teams who write policies, upload installers, build MDM profiles, and run live queries.",
        "At security-conscious customers: split into team-scoped maintainers (Mac Maintainer, Windows Maintainer, Linux Maintainer) so each team's blast radius is contained.",
        "Never the help desk — those folks get Technician. Never execs or auditors — those get Observer.",
      ],
    },
  },
  {
    slug: "technician",
    label: "Technician",
    constant: "fleet.RoleTechnician",
    apiName: "technician",
    premium: true,
    oneLine: "Scoped operator: saved scripts, software installs, passcodes. No writes.",
    description:
      "Narrow operational role for a help-desk pattern. Can execute saved scripts (never ad-hoc), install software on hosts, clear iOS/iPadOS passcodes, delete and transfer hosts. Cannot write policies, queries, scripts, or MDM profiles. Cannot execute MDM commands. The capabilities are those a Tier-1 support agent needs; the restrictions prevent them from changing Fleet's configured state.",
    quirks: [
      "Executes saved scripts only, not ad-hoc. Enforced by an explicit script_id != null check in policy.rego.",
      "Can clear macOS/iOS passcodes but cannot execute other MDM commands.",
    ],
    inPractice: {
      technical:
        "The role assigned to Tier-1 help desk, field IT, and deskside support. Dozens at an enterprise customer, usually scoped to a region or office.",
      analogies: [
        "The classic assignment: 'all help-desk techs get Technician scoped to the Employees team.' They get tickets, they run approved scripts, they install approved software, they clear forgotten passcodes.",
        "The runbooks they execute are authored by Maintainers; Technicians are explicitly not script authors — the saved-script-only restriction enforces that boundary in code.",
        "Also used for IT contractors or BPO staff who need to be able to help users without the authority to change Fleet's configured state.",
      ],
    },
  },
  {
    slug: "observer-plus",
    label: "Observer+",
    constant: "fleet.RoleObserverPlus",
    apiName: "observer_plus",
    premium: true,
    oneLine: "Read everything; run any live query. No writes, no commands.",
    description:
      "Observer with the live-query handbrake removed. Can run any live query (not just those marked observer_can_run=true). Still cannot modify anything: no writes to policies, queries, scripts, MDM, software, or config. Cannot execute MDM commands. Cannot delete or transfer hosts. Can see software inventory but not the installer library.",
    quirks: [
      "Naming is historically counterintuitive: Observer+ is less restricted than Observer (the + is 'plus live queries'), not more.",
      "Does not see uploaded software installers (installable_entity read) even though it sees host software inventory.",
    ],
    inPractice: {
      technical:
        "The role assigned to security analysts and investigators who need to ask arbitrary questions of hosts without being able to change anything.",
      analogies: [
        "At most customers: the security team. SOC analysts, incident responders, threat hunters — the people who type 'SELECT * FROM processes' at 2am.",
        "At compliance-heavy customers: internal auditors who run 'is CrowdStrike installed on every laptop?' queries without being blocked by the observer_can_run flag that limits plain Observers.",
        "At larger security orgs: scoped to the teams they cover (e.g. 'Mac fleet only' for the macOS security team) so they can query but not modify.",
      ],
    },
  },
  {
    slug: "observer",
    label: "Observer",
    constant: "fleet.RoleObserver",
    apiName: "observer",
    premium: false,
    oneLine: "Read-only. Live queries only if marked observer_can_run=true.",
    description:
      "Read-only across hosts, policies, queries, software inventory, MDM command history, and global config. Live queries are gated by a query-level flag (observer_can_run=true), so most ad-hoc queries are unavailable. Cannot write anything, cannot execute commands or scripts, cannot install software.",
    quirks: [
      "Live-query permission is a query attribute (observer_can_run) not a role attribute. The query author decides whether observers can run it.",
    ],
    inPractice: {
      technical:
        "The role assigned to people who need visibility but should never accidentally run or change anything. The 'look, don't touch' role.",
      analogies: [
        "At most customers: non-IT managers and executives who glance at Fleet dashboards during QBRs or standups.",
        "At compliance-heavy customers: external auditors doing point-in-time evidence collection — they see policy pass rates, not the policies themselves.",
        "Business stakeholders like Finance or People Ops who need to confirm 'yes the fleet is healthy' without the ability to pull arbitrary data. The observer_can_run flag lets Maintainers curate a safe set of queries for them.",
      ],
    },
  },
  {
    slug: "gitops",
    label: "GitOps",
    constant: "fleet.RoleGitOps",
    apiName: "gitops",
    premium: true,
    oneLine: "Config-as-code via fleetctl. No live queries, no MDM commands.",
    description:
      "The role fleetctl assumes when applying YAML. Writes app config, policies, queries, scripts, MDM profiles, software installers, team definitions, and enroll secrets. Reads very little (selective_list on hosts only; no host details). Never runs live queries. Explicitly blocked from executing MDM commands with a custom error pointing at Fleet 5 migration docs.",
    quirks: [
      "Cannot execute MDM commands at all — a hard block with a custom error directing to the Fleet 5 migration guide.",
      "Can write team definitions but cannot write team membership (that stays admin-only).",
      "Doesn't do interactive reads: selective_list on hosts only, no read on individual hosts, policies, or queries.",
    ],
    inPractice: {
      technical:
        "Never assigned to a human. Always a service account attached to CI (GitHub Actions, GitLab CI, Jenkins) that applies YAML configs from a git repo.",
      analogies: [
        "The canonical setup: a Fleet GitOps user per environment (staging gitops, prod gitops), with its API token stored in CI secrets. fleetctl apply runs in the pipeline on every merge to main.",
        "At customers adopting Fleet GitOps: the platform engineering team owns the token rotation but doesn't impersonate the user; everything is driven by merged PRs.",
        "The MDM-command block is a product-level decision: config-as-code should not push one-off device commands (Lock, Erase). Those are inherently interactive and belong to Admin or Maintainer.",
      ],
    },
  },
];

export function roleBySlug(slug: string): Role | undefined {
  return ROLES.find((r) => r.slug === slug);
}

// 4-state cell: `yes` can do; `no` cannot; `limited` can under a specific
// condition (see note); `blocked` is explicitly blocked by Fleet's authz with
// a custom error message distinct from a generic deny.
export type Permission = "yes" | "no" | "limited" | "blocked";

export type CapabilityRow = {
  slug: string;
  feature: string;
  note?: string;
  // Fleet code anchor for the rule that governs this row.
  anchor?: {
    path: string;
    hint?: string;
  };
  perRole: Record<RoleSlug, Permission>;
};

export type CapabilityCategory = {
  slug: string;
  label: string;
  blurb: string;
  rows: CapabilityRow[];
};

// Code anchors referenced from matrix rows and per-role pages.
export const CODE_ANCHORS = {
  policyRego: {
    path: "server/authz/policy.rego",
    hint: "The OPA/Rego policy. The canonical 'who can do what' ruleset.",
  },
  roleConstants: {
    path: "server/fleet/teams.go",
    hint: "RoleAdmin / RoleMaintainer / RoleObserver / RoleObserverPlus / RoleGitOps / RoleTechnician",
  },
  gitopsMdmErrors: {
    path: "server/authz/gitops_mdm_errors.go",
    hint: "The custom error that blocks GitOps from MDM commands.",
  },
  premiumGate: {
    path: "server/fleet/teams.go",
    hint: "PremiumRolesPresent — license check for observer_plus, technician, gitops.",
  },
  authzCall: {
    path: "server/service/hosts.go",
    hint: "Representative call: svc.authz.Authorize(ctx, &fleet.Host{}, fleet.ActionList).",
  },
};

export const CAPABILITY_MATRIX: CapabilityCategory[] = [
  {
    slug: "hosts",
    label: "Host access",
    blurb:
      "Every role can at least list hosts (except GitOps, which can only selectively list for the GitOps flow). Mutation is where roles diverge.",
    rows: [
      {
        slug: "hosts-list",
        feature: "List hosts",
        anchor: { path: "server/authz/policy.rego", hint: "host.list" },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "yes",
          "observer-plus": "yes",
          observer: "yes",
          gitops: "limited",
        },
        note: "GitOps gets selective_list only — enough for the GitOps flow, not full host browsing.",
      },
      {
        slug: "hosts-read",
        feature: "Read a specific host",
        anchor: { path: "server/authz/policy.rego", hint: "host.read" },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "yes",
          "observer-plus": "yes",
          observer: "yes",
          gitops: "no",
        },
      },
      {
        slug: "hosts-write",
        feature: "Modify a host (labels, team transfer)",
        anchor: { path: "server/authz/policy.rego", hint: "host.write" },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "no",
          "observer-plus": "no",
          observer: "no",
          gitops: "yes",
        },
      },
      {
        slug: "hosts-delete",
        feature: "Delete a host",
        anchor: { path: "server/authz/policy.rego", hint: "host.delete_host" },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "yes",
          "observer-plus": "no",
          observer: "no",
          gitops: "yes",
        },
      },
    ],
  },
  {
    slug: "policies",
    label: "Policies",
    blurb:
      "Policies are the yes/no pass/fail checks run on every host at a cadence. Reads broad; writes narrow.",
    rows: [
      {
        slug: "policy-read",
        feature: "Read policies",
        anchor: { path: "server/authz/policy.rego", hint: "policy.read" },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "yes",
          "observer-plus": "yes",
          observer: "yes",
          gitops: "no",
        },
      },
      {
        slug: "policy-write",
        feature: "Create / modify / delete policies",
        anchor: { path: "server/authz/policy.rego", hint: "policy.write" },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "no",
          "observer-plus": "no",
          observer: "no",
          gitops: "yes",
        },
      },
    ],
  },
  {
    slug: "queries",
    label: "Saved queries",
    blurb:
      "Saved queries are the osquery queries that live in Fleet and show up in the queries UI. Distinct from live-query runs.",
    rows: [
      {
        slug: "query-read",
        feature: "Read saved queries",
        anchor: { path: "server/authz/policy.rego", hint: "query.read" },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "yes",
          "observer-plus": "yes",
          observer: "yes",
          gitops: "no",
        },
      },
      {
        slug: "query-write",
        feature: "Create / modify saved queries",
        anchor: { path: "server/authz/policy.rego", hint: "query.write" },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "no",
          "observer-plus": "no",
          observer: "no",
          gitops: "yes",
        },
      },
    ],
  },
  {
    slug: "live-queries",
    label: "Live queries",
    blurb:
      "Live queries are ad-hoc osquery runs against a live host selection. Separate permission bit from saved queries.",
    rows: [
      {
        slug: "live-query-run",
        feature: "Run live queries",
        anchor: { path: "server/authz/policy.rego", hint: "targeted_query.run" },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "yes",
          "observer-plus": "yes",
          observer: "limited",
          gitops: "no",
        },
        note: "Observer can only run queries whose observer_can_run flag is true; the query author sets this. GitOps never runs live queries.",
      },
    ],
  },
  {
    slug: "scripts",
    label: "Scripts",
    blurb:
      "Scripts are shell/powershell programs run on hosts via fleetd. Saved scripts live in Fleet; ad-hoc scripts are supplied inline.",
    rows: [
      {
        slug: "script-write",
        feature: "Upload / modify saved scripts",
        anchor: { path: "server/authz/policy.rego", hint: "script.write" },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "no",
          "observer-plus": "no",
          observer: "no",
          gitops: "yes",
        },
      },
      {
        slug: "script-run-saved",
        feature: "Execute a saved script on a host",
        anchor: {
          path: "server/authz/policy.rego",
          hint: "host_script_result.write with script_id set",
        },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "yes",
          "observer-plus": "no",
          observer: "no",
          gitops: "no",
        },
      },
      {
        slug: "script-run-ad-hoc",
        feature: "Execute an ad-hoc script on a host",
        anchor: {
          path: "server/authz/policy.rego",
          hint: "host_script_result.write with script_id null",
        },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "no",
          "observer-plus": "no",
          observer: "no",
          gitops: "no",
        },
        note: "Technician is explicitly blocked from ad-hoc scripts by a script_id != null check.",
      },
    ],
  },
  {
    slug: "software",
    label: "Software",
    blurb:
      "Two related surfaces: the inventory (what's installed on each host) and the installer library (what Fleet can install).",
    rows: [
      {
        slug: "software-inventory-read",
        feature: "Read host software inventory",
        anchor: {
          path: "server/authz/policy.rego",
          hint: "software_inventory.read",
        },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "yes",
          "observer-plus": "yes",
          observer: "yes",
          gitops: "yes",
        },
      },
      {
        slug: "software-installer-read",
        feature: "See the installer library",
        anchor: {
          path: "server/authz/policy.rego",
          hint: "installable_entity.read",
        },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "yes",
          "observer-plus": "no",
          observer: "no",
          gitops: "yes",
        },
      },
      {
        slug: "software-installer-write",
        feature: "Upload / modify installers",
        anchor: {
          path: "server/authz/policy.rego",
          hint: "installable_entity.write",
        },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "no",
          "observer-plus": "no",
          observer: "no",
          gitops: "yes",
        },
      },
      {
        slug: "software-install",
        feature: "Install software on a host",
        anchor: {
          path: "server/authz/policy.rego",
          hint: "host_software_installer_result.write",
        },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "yes",
          "observer-plus": "no",
          observer: "no",
          gitops: "no",
        },
      },
    ],
  },
  {
    slug: "mdm",
    label: "MDM",
    blurb:
      "MDM covers device commands (Lock, Erase, ClearPasscode, etc.), config profile distribution, and device enrollment flows.",
    rows: [
      {
        slug: "mdm-command-read",
        feature: "Read MDM command history",
        anchor: { path: "server/authz/policy.rego", hint: "mdm_command.read" },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "yes",
          "observer-plus": "yes",
          observer: "yes",
          gitops: "no",
        },
      },
      {
        slug: "mdm-command-write",
        feature: "Execute an MDM command",
        anchor: { path: "server/authz/policy.rego", hint: "mdm_command.write" },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "no",
          "observer-plus": "no",
          observer: "no",
          gitops: "blocked",
        },
        note: "GitOps is explicitly blocked (custom error pointing at Fleet 5 migration docs), distinct from a plain deny.",
      },
      {
        slug: "mdm-clear-passcode",
        feature: "Clear a device passcode",
        anchor: {
          path: "server/authz/policy.rego",
          hint: "mdm_command.clear_passcode",
        },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "yes",
          "observer-plus": "no",
          observer: "no",
          gitops: "no",
        },
      },
      {
        slug: "mdm-profile-write",
        feature: "Configure MDM profiles",
        anchor: {
          path: "server/authz/policy.rego",
          hint: "mdm_config_profile.write",
        },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "no",
          "observer-plus": "no",
          observer: "no",
          gitops: "yes",
        },
      },
    ],
  },
  {
    slug: "teams",
    label: "Team management",
    blurb:
      "Teams (now 'fleets' in product copy) are Fleet's unit of multi-tenancy. The most restrictive bucket after admin stuff.",
    rows: [
      {
        slug: "team-read",
        feature: "Read teams",
        anchor: { path: "server/authz/policy.rego", hint: "team.read" },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "yes",
          "observer-plus": "yes",
          observer: "yes",
          gitops: "no",
        },
      },
      {
        slug: "team-write",
        feature: "Create / modify a team",
        anchor: { path: "server/authz/policy.rego", hint: "team.write" },
        perRole: {
          admin: "yes",
          maintainer: "no",
          technician: "no",
          "observer-plus": "no",
          observer: "no",
          gitops: "yes",
        },
      },
      {
        slug: "team-members",
        feature: "Manage team membership",
        anchor: {
          path: "server/authz/policy.rego",
          hint: "team.write_members. Team admin needs admin of every target-user team.",
        },
        perRole: {
          admin: "yes",
          maintainer: "no",
          technician: "no",
          "observer-plus": "no",
          observer: "no",
          gitops: "no",
        },
        note: "Team admin can only modify membership if they are admin of every team the target user already belongs to.",
      },
    ],
  },
  {
    slug: "settings",
    label: "Global settings",
    blurb:
      "App config, SSO/SMTP/MDM setup, enroll secrets, users. The global-only stuff.",
    rows: [
      {
        slug: "settings-read",
        feature: "Read app config",
        anchor: { path: "server/authz/policy.rego", hint: "app_config.read" },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "yes",
          "observer-plus": "yes",
          observer: "yes",
          gitops: "yes",
        },
      },
      {
        slug: "settings-write",
        feature: "Modify app config",
        anchor: { path: "server/authz/policy.rego", hint: "app_config.write" },
        perRole: {
          admin: "yes",
          maintainer: "no",
          technician: "no",
          "observer-plus": "no",
          observer: "no",
          gitops: "yes",
        },
      },
      {
        slug: "users-manage",
        feature: "Manage users / change user roles",
        anchor: { path: "server/authz/policy.rego", hint: "user.write_role" },
        perRole: {
          admin: "yes",
          maintainer: "no",
          technician: "no",
          "observer-plus": "no",
          observer: "no",
          gitops: "no",
        },
      },
    ],
  },
  {
    slug: "observability",
    label: "Observability",
    blurb:
      "Activity feed, version, and other transparency surfaces that don't fit the write/read model cleanly.",
    rows: [
      {
        slug: "activity-read",
        feature: "Read the activity feed",
        anchor: { path: "server/authz/policy.rego", hint: "activity.read" },
        perRole: {
          admin: "yes",
          maintainer: "yes",
          technician: "yes",
          "observer-plus": "yes",
          observer: "yes",
          gitops: "yes",
        },
      },
    ],
  },
];

export function capabilitiesForRole(slug: RoleSlug): {
  can: CapabilityRow[];
  cannot: CapabilityRow[];
  limited: CapabilityRow[];
  blocked: CapabilityRow[];
} {
  const can: CapabilityRow[] = [];
  const cannot: CapabilityRow[] = [];
  const limited: CapabilityRow[] = [];
  const blocked: CapabilityRow[] = [];
  for (const cat of CAPABILITY_MATRIX) {
    for (const row of cat.rows) {
      const p = row.perRole[slug];
      if (p === "yes") can.push(row);
      else if (p === "no") cannot.push(row);
      else if (p === "limited") limited.push(row);
      else if (p === "blocked") blocked.push(row);
    }
  }
  return { can, cannot, limited, blocked };
}

export function countRows(): number {
  return CAPABILITY_MATRIX.reduce((n, c) => n + c.rows.length, 0);
}
