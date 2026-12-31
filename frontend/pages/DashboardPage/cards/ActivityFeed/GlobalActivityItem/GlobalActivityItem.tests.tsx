import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import React from "react";

import { createMockActivity } from "__mocks__/activityMock";
import createMockQuery from "__mocks__/queryMock";
import { createMockTeamSummary } from "__mocks__/teamMock";
import { ActivityType, IActivityDetails } from "interfaces/activity";

import GlobalActivityItem from ".";

describe("Activity Feed", () => {
  it("renders avatar, actor name, timestamp", async () => {
    const currentDate = new Date();
    currentDate.setDate(currentDate.getDate() - 2);

    const activity = createMockActivity({
      created_at: currentDate.toISOString(),
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    // waiting for the activity data to render
    await screen.findByText("Test User");

    expect(screen.getByRole("img")).toHaveAttribute("alt", "User avatar");
    expect(screen.getByText("Test User")).toBeInTheDocument();
    expect(screen.getByText("2 days ago")).toBeInTheDocument();
  });

  it("renders a policy-wide reset_policy activity", () => {
    const activity = createMockActivity({
      type: ActivityType.ResetPolicy,
      details: { policy_name: "Test policy", fleet_id: -1 },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText(/reset the policy/i, { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("Test policy")).toBeInTheDocument();
    expect(
      screen.getByText(/globally\./i, { exact: false })
    ).toBeInTheDocument();
    expect(screen.queryByText(/for host/i)).not.toBeInTheDocument();
  });

  it("renders a host-scoped reset_policy activity with the host name and no fleet scope", () => {
    const activity = createMockActivity({
      type: ActivityType.ResetPolicy,
      details: {
        policy_name: "Test policy",
        fleet_id: 1,
        fleet_name: "Workstations",
        host_id: 42,
        host_display_name: "Anna's MacBook",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText(/for host/i, { exact: false })).toBeInTheDocument();
    expect(screen.getByText("Anna's MacBook")).toBeInTheDocument();
    expect(screen.queryByText("Workstations")).not.toBeInTheDocument();
    expect(screen.queryByText(/globally/i)).not.toBeInTheDocument();
  });

  it("renders a default activity for activities without a specific message", () => {
    const activity = createMockActivity({
      type: ActivityType.CreatedPack,
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("created pack.")).toBeInTheDocument();
  });

  it("renders a default activity for activities with a named property", () => {
    const activity = createMockActivity({
      type: ActivityType.CreatedPack,
      details: { pack_name: "Test pack" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("created pack .")).toBeInTheDocument();
    expect(screen.getByText("Test pack")).toBeInTheDocument();
  });

  it("renders a live_query type activity", () => {
    const activity = createMockActivity({ type: ActivityType.LiveQuery });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("ran a live report .")).toBeInTheDocument();
  });

  it("renders a live_query type activity with host count details", () => {
    const activity = createMockActivity({
      type: ActivityType.LiveQuery,
      details: {
        targets_count: 10,
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("ran a live report on 10 hosts.")
    ).toBeInTheDocument();
  });

  it("renders a live_query type activity for a saved live query with targets", () => {
    const activity = createMockActivity({
      type: ActivityType.LiveQuery,
      details: {
        report_name: "Test Query",
        query: "SELECT * FROM users",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText(/ran the/)).toBeInTheDocument();
    expect(screen.getByText("Test Query")).toBeInTheDocument();
  });
  it("renders a live_query type activity for a saved live query with targets and performance impact", () => {
    const activity = createMockActivity({
      type: ActivityType.LiveQuery,
      details: {
        report_name: "Test Query",
        query: "SELECT * FROM users",
        targets_count: 10,
        stats: {
          system_time_p50: 0,
          system_time_p95: 50.4923,
          total_executions: 345,
        },
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText(/ran the/)).toBeInTheDocument();
    expect(screen.getByText("Test Query")).toBeInTheDocument();
    expect(
      screen.getByText(/with excessive performance impact on 10 hosts\./)
    ).toBeInTheDocument();
  });

  it("renders a live_query type activity for a saved live query with targets and no performance impact", () => {
    const activity = createMockActivity({
      type: ActivityType.LiveQuery,
      details: {
        report_name: "Test Query",
        query: "SELECT * FROM users",
        targets_count: 10,
        stats: {
          system_time_p50: 0,
          system_time_p95: 0,
          total_executions: 0,
        },
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText(/ran the/)).toBeInTheDocument();
    expect(screen.getByText("Test Query")).toBeInTheDocument();
    expect(screen.queryByText(/Undetermined/)).toBeNull();
  });

  it("renders an applied_spec_pack type activity", () => {
    const activity = createMockActivity({
      type: ActivityType.AppliedSpecPack,
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("edited a pack using fleetctl.")
    ).toBeInTheDocument();
  });

  it("renders an applied_spec_policy type activity", () => {
    const activity = createMockActivity({
      type: ActivityType.AppliedSpecPolicy,
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("edited policies using fleetctl.")
    ).toBeInTheDocument();
  });

  it("renders an applied_spec_saved_query type activity", () => {
    const activity = createMockActivity({
      type: ActivityType.AppliedSpecSavedQuery,
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("edited a report using fleetctl.")
    ).toBeInTheDocument();
  });

  it("renders an applied_spec_saved_query type activity when run on multiple queries", () => {
    const activity = createMockActivity({
      type: ActivityType.AppliedSpecSavedQuery,
      details: { specs: [createMockQuery(), createMockQuery()] },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("edited reports using fleetctl.")
    ).toBeInTheDocument();
  });

  it("renders an applied_spec_software type activity", () => {
    const activity = createMockActivity({
      type: ActivityType.AppliedSpecSoftware,
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("edited software using fleetctl.")
    ).toBeInTheDocument();
  });

  it("renders an applied_spec_fleet type activity for a single team", () => {
    const activity = createMockActivity({
      type: ActivityType.AppliedSpecFleet,
      details: { fleets: [createMockTeamSummary()] },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("edited the fleet using fleetctl.")
    ).toBeInTheDocument();
    expect(screen.getByText("Team 1")).toBeInTheDocument();
  });

  it("renders an applied_spec_fleet type activity for multiple team", () => {
    const activity = createMockActivity({
      type: ActivityType.AppliedSpecFleet,
      details: {
        fleets: [createMockTeamSummary(), createMockTeamSummary()],
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("edited multiple fleets using fleetctl.")
    ).toBeInTheDocument();
  });

  it("renders an user_added_by_sso type activity", () => {
    const activity = createMockActivity({
      type: ActivityType.UserAddedBySSO,
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("was added to Fleet by SSO.")).toBeInTheDocument();
  });

  it("renders an edited_macos_min_version activity for a specific version", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedMacosMinVersion,
      details: {
        fleet_id: 1,
        fleet_name: "Workstations",
        minimum_version: "14.6.1",
        deadline: "2026-09-01",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText(/updated the minimum macOS version/)
    ).toBeInTheDocument();
    expect(screen.getByText("14.6.1")).toBeInTheDocument();
    expect(screen.getByText(/deadline: 2026-09-01/)).toBeInTheDocument();
  });

  it("renders an edited_tvos_min_version activity", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedTvosMinVersion,
      details: {
        fleet_id: 1,
        fleet_name: "Conference rooms",
        minimum_version: "26.4",
        deadline: "2026-12-01",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText(/updated the minimum tvOS version/)
    ).toBeInTheDocument();
    expect(screen.getByText("26.4")).toBeInTheDocument();
  });

  it("renders an edited_macos_min_version activity for the latest target", () => {
    // "latest" is a mode rather than a version, so the sentence must not call it
    // a minimum, and there's no deadline to report.
    const activity = createMockActivity({
      type: ActivityType.EditedMacosMinVersion,
      details: {
        fleet_id: 1,
        fleet_name: "Workstations",
        minimum_version: "latest",
        deadline: "",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText(/updated macOS version to/)).toBeInTheDocument();
    expect(screen.getByText("latest")).toBeInTheDocument();
    expect(screen.getByText("Workstations")).toBeInTheDocument();
    expect(screen.queryByText(/minimum/)).not.toBeInTheDocument();
    expect(screen.queryByText(/deadline/)).not.toBeInTheDocument();
  });

  it("renders an edited_agent_options type activity for a team", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedAgentOptions,
      details: { fleet_name: "Test Team 1" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("edited agent options on fleet.")
    ).toBeInTheDocument();
    expect(screen.getByText("Test Team 1")).toBeInTheDocument();
  });

  it("renders an edited_agent_options type activity globally", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedAgentOptions,
      details: { global: true },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("edited agent options.")).toBeInTheDocument();
  });

  it("renders a user_logged_in type activity globally", () => {
    const activity = createMockActivity({
      type: ActivityType.UserLoggedIn,
      details: { public_ip: "192.168.0.1" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("successfully logged in from public IP 192.168.0.1.")
    ).toBeInTheDocument();
  });
  it("renders a user_logged_in type activity without public IP", () => {
    const activity = createMockActivity({
      type: ActivityType.UserLoggedIn,
      details: {},
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("successfully logged in.")).toBeInTheDocument();
  });

  it("renders a user_failed_login type activity globally", () => {
    const activity = createMockActivity({
      type: ActivityType.UserFailedLogin,
      details: { email: "foo@example.com", public_ip: "192.168.0.1" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText(" failed to log in from public IP 192.168.0.1.", {
        exact: false,
      })
    ).toBeInTheDocument();
    expect(
      screen.getByText("foo@example.com", {
        exact: false,
      })
    ).toBeInTheDocument();
  });

  it("renders a user_failed_login without an email", () => {
    const activity = createMockActivity({
      type: ActivityType.UserFailedLogin,
      details: { email: "", public_ip: "192.168.0.1" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("Somebody failed", { exact: false })
    ).toBeInTheDocument();
  });

  it("renders a user_mfa_requested type activity globally", () => {
    const activity = createMockActivity({
      type: ActivityType.UserMFARequested,
      details: { email: "foo@example.com", public_ip: "192.168.0.1" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText(
        "submitted valid credentials for an MFA-enabled account and was sent a verification email from public IP 192.168.0.1.",
        { exact: false }
      )
    ).toBeInTheDocument();
    expect(
      screen.getByText("foo@example.com", {
        exact: false,
      })
    ).toBeInTheDocument();
  });

  it("renders a user_mfa_requested without an email", () => {
    const activity = createMockActivity({
      type: ActivityType.UserMFARequested,
      details: { email: "", public_ip: "192.168.0.1" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("Somebody submitted valid credentials", { exact: false })
    ).toBeInTheDocument();
    expect(
      screen.getByText("from public IP 192.168.0.1.", { exact: false })
    ).toBeInTheDocument();
  });

  // // // // // // // // // // // //
  // created_user tests
  // // // // // //// // // // // //

  it("renders a created_user type activity globally", () => {
    const activity = createMockActivity({
      type: ActivityType.UserCreated,
      details: { user_email: "newuser@example.com" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("created a user", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("newuser@example.com")).toBeInTheDocument();
  });

  it("correctly renders a created_user type activity for a premium SSO user created by JIT provisioning", () => {
    const activity = createMockActivity({
      actor_full_name: "Jit Sso",
      actor_id: 3,
      type: ActivityType.UserCreated,
      details: {
        user_id: 3,
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    //  If actor_id is the same as user_id:
    // "<name> activated their account."
    expect(screen.getByText("Jit Sso")).toBeInTheDocument();
    expect(screen.getByText(/activated their account\./)).toBeInTheDocument();
  });
  // // // // // //// // // // // //

  it("renders a deleted_user type activity globally", () => {
    const activity = createMockActivity({
      type: ActivityType.UserDeleted,
      details: { user_email: "newuser@example.com" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("deleted a user", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("newuser@example.com")).toBeInTheDocument();
  });

  // // // // // // // // // // // //
  // changed_user_global_role  tests
  // // // // // //// // // // // //

  it("renders a changed_user_global_role type activity globally for premium users", () => {
    const activity = createMockActivity({
      type: ActivityType.UserChangedGlobalRole,
      details: { user_email: "newuser@example.com", role: "maintainer" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("changed", { exact: false })).toBeInTheDocument();
    expect(screen.getByText("newuser@example.com")).toBeInTheDocument();
    expect(screen.getByText("maintainer")).toBeInTheDocument();
    expect(
      screen.getByText("for all fleets.", { exact: false })
    ).toBeInTheDocument();
  });

  it("renders a changed_user_global_role type activity globally for free users", () => {
    const activity = createMockActivity({
      type: ActivityType.UserChangedGlobalRole,
      details: { user_email: "newuser@example.com", role: "maintainer" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier={false} />);

    expect(screen.getByText("changed", { exact: false })).toBeInTheDocument();
    expect(screen.getByText("newuser@example.com")).toBeInTheDocument();
    expect(screen.getByText("maintainer")).toBeInTheDocument();
    const forAllTeams = screen.queryByText("for all fleets.");
    expect(forAllTeams).toBeNull();
  });

  it("correctly renders a changed_user_global_role type activity for a premium SSO user created by JIT provisioning", () => {
    const activity = createMockActivity({
      type: ActivityType.UserChangedGlobalRole,
      details: {
        user_email: "jit@sso.com",
        role: "observer",
        jit: true,
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    // "<user_email> was assigned the <role> role for all fleets via just-in-time (JIT) provisioning."
    expect(screen.getByText("jit@sso.com")).toBeInTheDocument();
    expect(screen.getByText(/was assigned the/)).toBeInTheDocument();
    expect(screen.getByText("observer")).toBeInTheDocument();
    expect(
      screen.getByText(/via just-in-time \(JIT\) provisioning\./)
    ).toBeInTheDocument();
  });

  it("correctly renders a changed_user_global_role type activity when changing an existing user's global role, premium", () => {
    const activity = createMockActivity({
      actor_id: 1,
      actor_full_name: "Ally Admin",
      type: ActivityType.UserChangedGlobalRole,
      details: {
        user_id: 3,
        user_email: "user@example.com",
        role: "maintainer",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    //  If actor_id is different from user_id on premium:
    // "<actor_full_name> changed <user_email> to <role> for all fleets."
    expect(screen.getByText("Ally Admin")).toBeInTheDocument();
    expect(screen.getByText(/changed/)).toBeInTheDocument();
    expect(screen.getByText("user@example.com")).toBeInTheDocument();
    expect(screen.getByText(/to/)).toBeInTheDocument();
    expect(screen.getByText("maintainer")).toBeInTheDocument();
    expect(screen.getByText(/for all fleets/)).toBeInTheDocument();
  });

  it("correctly renders a changed_user_global_role type activity when changing an existing user's global role, free", () => {
    const activity = createMockActivity({
      actor_id: 1,
      actor_full_name: "Ally Admin",
      type: ActivityType.UserChangedGlobalRole,
      details: {
        user_id: 3,
        user_email: "user@example.com",
        role: "maintainer",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier={false} />);

    //  If actor_id is different from user_id on free:
    // "<actor_full_name> changed <user_email> to <role>."
    expect(screen.getByText("Ally Admin")).toBeInTheDocument();
    expect(screen.getByText("changed", { exact: false })).toBeInTheDocument();
    expect(screen.getByText("user@example.com")).toBeInTheDocument();
    expect(screen.getByText("to", { exact: false })).toBeInTheDocument();
    expect(screen.getByText("maintainer")).toBeInTheDocument();
    const forAllTeams = screen.queryByText("for all fleets.");
    expect(forAllTeams).toBeNull();
  });

  // // // // // // // // // // // //
  // changed_user_fleet_role  tests
  // // // // // //// // // // // //

  it("renders a changed_user_fleet_role type activity", () => {
    const activity = createMockActivity({
      type: ActivityType.UserChangedFleetRole,
      details: {
        user_email: "newuser@example.com",
        role: "maintainer",
        fleet_name: "Test Team",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("changed", { exact: false })).toBeInTheDocument();
    expect(screen.getByText("newuser@example.com")).toBeInTheDocument();
    expect(screen.getByText("maintainer")).toBeInTheDocument();
    expect(screen.getByText("Test Team")).toBeInTheDocument();
  });

  it("correctly renders a changed_user_fleet_role type activity when a new SSO team user is created via JIT provisioning", () => {
    const activity = createMockActivity({
      actor_full_name: "Ally Admin",
      type: ActivityType.UserChangedFleetRole,
      details: {
        user_email: "jit@sso.com",
        role: "maintainer",
        fleet_name: "Test Team",
        jit: true,
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    // "<user_email> was assigned the <role> role for the <fleet_name> fleet via just-in-time (JIT) provisioning."
    expect(screen.getByText("jit@sso.com")).toBeInTheDocument();
    expect(screen.getByText(/was assigned the/)).toBeInTheDocument();
    expect(screen.getByText("maintainer")).toBeInTheDocument();
    expect(screen.getByText(/Test Team/)).toBeInTheDocument();
    expect(
      screen.getByText(/via just-in-time \(JIT\) provisioning\./)
    ).toBeInTheDocument();

    expect(screen.queryByText("Ally Admin")).toBeNull();
    const forAllTeams = screen.queryByText("for all fleets.");
    expect(forAllTeams).toBeNull();
  });

  it("renders passive voice without JIT suffix for changed_user_fleet_role when actor_id === user_id (invite flow)", () => {
    const activity = createMockActivity({
      actor_id: 5,
      type: ActivityType.UserChangedFleetRole,
      details: {
        user_id: 5,
        user_email: "invited@example.com",
        role: "observer",
        fleet_name: "Test Team",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("invited@example.com")).toBeInTheDocument();
    expect(screen.getByText(/was assigned the/)).toBeInTheDocument();
    expect(screen.getByText("observer")).toBeInTheDocument();
    expect(screen.getByText("Test Team")).toBeInTheDocument();
    expect(screen.queryByText(/via just-in-time/)).toBeNull();
  });

  it("correctly renders a changed_user_fleet_role type activity when changing an existing user's team role", () => {
    const activity = createMockActivity({
      actor_id: 1,
      actor_full_name: "Ally Admin",
      type: ActivityType.UserChangedFleetRole,
      details: {
        user_id: 3,
        user_email: "user@example.com",
        role: "maintainer",
        fleet_name: "Test Team",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    //  If actor_id is different from user_id:
    // "<actor_full_name> changed <user_email> to <role> for the <fleet_name> fleet."
    expect(screen.getByText("Ally Admin")).toBeInTheDocument();
    expect(screen.getByText(/changed/)).toBeInTheDocument();
    expect(screen.getByText("user@example.com")).toBeInTheDocument();
    expect(screen.getByText(/to/)).toBeInTheDocument();
    expect(screen.getByText("maintainer")).toBeInTheDocument();
    expect(screen.getByText(/for the/)).toBeInTheDocument();
    expect(screen.getByText(/Test Team/)).toBeInTheDocument();
    expect(screen.getByText(/fleet\./)).toBeInTheDocument();
    expect(screen.queryByText("for all fleets.")).toBeNull();
  });

  // // // // // // // // // // // //

  it("renders a deleted_user_fleet_role type activity globally", () => {
    const activity = createMockActivity({
      type: ActivityType.UserDeletedFleetRole,
      details: {
        user_email: "newuser@example.com",
        fleet_name: "Test Team",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("removed", { exact: false })).toBeInTheDocument();
    expect(screen.getByText("newuser@example.com")).toBeInTheDocument();
    expect(screen.getByText("Test Team")).toBeInTheDocument();
  });

  it("renders a deleted_user_fleet_role via JIT provisioning", () => {
    const activity = createMockActivity({
      actor_full_name: "Jit User",
      type: ActivityType.UserDeletedFleetRole,
      details: {
        user_email: "jit@sso.com",
        fleet_name: "Test Team",
        jit: true,
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    // "<user_email> was removed from the <fleet_name> fleet via just-in-time (JIT) provisioning."
    expect(screen.getByText("jit@sso.com")).toBeInTheDocument();
    expect(screen.getByText(/was removed from the/)).toBeInTheDocument();
    expect(screen.getByText("Test Team")).toBeInTheDocument();
    expect(
      screen.getByText(/via just-in-time \(JIT\) provisioning\./)
    ).toBeInTheDocument();
    expect(screen.queryByText("Jit User")).toBeNull();
  });

  it("renders a deleted_user_global_role type activity globally for premium users", () => {
    const activity = createMockActivity({
      type: ActivityType.UserDeletedGlobalRole,
      details: { user_email: "newuser@example.com", role: "maintainer" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("removed", { exact: false })).toBeInTheDocument();
    expect(screen.getByText("newuser@example.com")).toBeInTheDocument();
    expect(screen.getByText("maintainer")).toBeInTheDocument();
    expect(
      screen.getByText("for all fleets.", { exact: false })
    ).toBeInTheDocument();
  });

  it("renders a deleted_user_global_role type activity globally for free users", () => {
    const activity = createMockActivity({
      type: ActivityType.UserDeletedGlobalRole,
      details: { user_email: "newuser@example.com", role: "maintainer" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier={false} />);

    expect(screen.getByText("removed", { exact: false })).toBeInTheDocument();
    expect(screen.getByText("newuser@example.com")).toBeInTheDocument();
    expect(screen.getByText("maintainer")).toBeInTheDocument();
    const forAllTeams = screen.queryByText("for all fleets.");
    expect(forAllTeams).toBeNull();
  });

  it("renders a deleted_user_global_role via JIT provisioning for premium users", () => {
    const activity = createMockActivity({
      actor_full_name: "Jit User",
      type: ActivityType.UserDeletedGlobalRole,
      details: {
        user_email: "jit@sso.com",
        role: "maintainer",
        jit: true,
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    // "<user_email> was removed as <role> for all fleets via just-in-time (JIT) provisioning."
    expect(screen.getByText("jit@sso.com")).toBeInTheDocument();
    expect(screen.getByText(/was removed as/)).toBeInTheDocument();
    expect(screen.getByText("maintainer")).toBeInTheDocument();
    expect(
      screen.getByText(/via just-in-time \(JIT\) provisioning\./)
    ).toBeInTheDocument();
    expect(screen.queryByText("Jit User")).toBeNull();
  });

  it("renders an 'edited_disk_encryption_settings' type activity for a fleet", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedDiskEncryptionSettings,
      details: { fleet_name: "Alphas", platform: "windows" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText(
        "edited disk encryption settings for Windows hosts assigned to the",
        { exact: false }
      )
    ).toBeInTheDocument();
    expect(screen.getByText("Alphas")).toBeInTheDocument();
    expect(screen.getByText(" fleet.", { exact: false })).toBeInTheDocument();
  });

  it("renders an 'edited_disk_encryption_settings' type activity for hosts that are unassigned.", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedDiskEncryptionSettings,
      details: { platform: "linux" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText(
        "edited disk encryption settings for Linux hosts that are unassigned."
      )
    ).toBeInTheDocument();
    expect(screen.queryByText("assigned to the")).toBeNull();
  });

  describe("'edited_disk_encryption_settings' platform", () => {
    // The API sends platform values outside the Platform type for this activity.
    const diskEncryptionDetails = (details: {
      fleet_name?: string | null;
      platform?: string | null;
    }) => (details as unknown) as IActivityDetails;

    it("renders macos as macOS", () => {
      const activity = createMockActivity({
        type: ActivityType.EditedDiskEncryptionSettings,
        details: diskEncryptionDetails({ platform: "macos" }),
      });
      render(<GlobalActivityItem activity={activity} isPremiumTier />);

      expect(
        screen.getByText(
          "edited disk encryption settings for macOS hosts that are unassigned."
        )
      ).toBeInTheDocument();
    });

    it("renders an unexpected platform as-is", () => {
      const activity = createMockActivity({
        type: ActivityType.EditedDiskEncryptionSettings,
        details: diskEncryptionDetails({ platform: "plan9" }),
      });
      render(<GlobalActivityItem activity={activity} isPremiumTier />);

      expect(
        screen.getByText(
          "edited disk encryption settings for plan9 hosts that are unassigned."
        )
      ).toBeInTheDocument();
    });

    // Activities recorded before Fleet 4.92 were migrated with a null platform.
    it("renders a null platform for a fleet as all hosts", () => {
      const activity = createMockActivity({
        type: ActivityType.EditedDiskEncryptionSettings,
        details: diskEncryptionDetails({
          fleet_name: "Alphas",
          platform: null,
        }),
      });
      render(<GlobalActivityItem activity={activity} isPremiumTier />);

      expect(
        screen.getByText(
          "edited disk encryption settings for all hosts assigned to the",
          { exact: false }
        )
      ).toBeInTheDocument();
      expect(screen.getByText("Alphas")).toBeInTheDocument();
      expect(screen.getByText(" fleet.", { exact: false })).toBeInTheDocument();
    });

    it("renders a null platform for unassigned hosts as all hosts", () => {
      const activity = createMockActivity({
        type: ActivityType.EditedDiskEncryptionSettings,
        details: diskEncryptionDetails({ fleet_name: null, platform: null }),
      });
      render(<GlobalActivityItem activity={activity} isPremiumTier />);

      expect(
        screen.getByText(
          "edited disk encryption settings for all hosts that are unassigned."
        )
      ).toBeInTheDocument();
      expect(screen.queryByText("assigned to the")).toBeNull();
    });

    it("renders a missing platform the same as a null one", () => {
      const activity = createMockActivity({
        type: ActivityType.EditedDiskEncryptionSettings,
        details: { fleet_name: "Alphas" },
      });
      render(<GlobalActivityItem activity={activity} isPremiumTier />);

      expect(
        screen.getByText(
          "edited disk encryption settings for all hosts assigned to the",
          { exact: false }
        )
      ).toBeInTheDocument();
    });
  });

  it("renders a 'read_host_recovery_lock_password' type activity", () => {
    const activity = createMockActivity({
      type: ActivityType.ReadHostRecoveryLockPassword,
      details: { host_display_name: "Anna's MacBook Pro" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("viewed the Recovery Lock password for", {
        exact: false,
      })
    ).toBeInTheDocument();
    expect(screen.getByText("Anna's MacBook Pro")).toBeInTheDocument();
  });

  it("renders a 'set_host_google_device_id' type activity", () => {
    const activity = createMockActivity({
      type: ActivityType.SetHostGoogleDeviceId,
      details: {
        host_display_name: "Anna's iPhone",
        google_device_id: "c3d1a9e2-7b4f-4e8a-9f1d-2a6b8c0e4f12",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("marked", { exact: false })).toBeInTheDocument();
    expect(screen.getByText("Anna's iPhone")).toBeInTheDocument();
    expect(
      screen.getByText("as company-owned in Google.", { exact: false })
    ).toBeInTheDocument();
    expect(screen.queryByText(/unmarked/)).not.toBeInTheDocument();
  });

  it.each([
    [
      ActivityType.EditedMSEntraConditionalAccess,
      "edited Microsoft Entra conditional access settings.",
    ],
    [
      ActivityType.AddedConditionalAccessGoogle,
      "configured Google conditional access.",
    ],
    [
      ActivityType.EditedConditionalAccessGoogle,
      "edited Google conditional access configuration.",
    ],
    [
      ActivityType.DeletedConditionalAccessGoogle,
      "deleted Google conditional access configuration.",
    ],
  ])("renders a '%s' activity", (type, text) => {
    const activity = createMockActivity({ type });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText(text, { exact: false })).toBeInTheDocument();
  });

  it("renders a 'set_host_google_device_id' activity from a Google sign-in as Fleet with the account", () => {
    const activity = createMockActivity({
      type: ActivityType.SetHostGoogleDeviceId,
      actor_full_name: undefined,
      fleet_initiated: true,
      details: {
        host_display_name: "Anna's iPhone",
        google_device_id: "c3d1a9e2-7b4f-4e8a-9f1d-2a6b8c0e4f12",
        google_email: "anna@example.com",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("Fleet")).toBeInTheDocument();
    expect(screen.getByText("Anna's iPhone")).toBeInTheDocument();
    expect(screen.getByText("anna@example.com")).toBeInTheDocument();
    expect(
      screen.getByText("signed in.", { exact: false })
    ).toBeInTheDocument();
  });

  it("renders a 'deleted_host_google_device_id' type activity", () => {
    const activity = createMockActivity({
      type: ActivityType.DeletedHostGoogleDeviceId,
      details: {
        host_display_name: "Anna's iPhone",
        google_device_id: "c3d1a9e2-7b4f-4e8a-9f1d-2a6b8c0e4f12",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("unmarked", { exact: false })).toBeInTheDocument();
    expect(screen.getByText("Anna's iPhone")).toBeInTheDocument();
    expect(
      screen.getByText("as company-owned in Google.", { exact: false })
    ).toBeInTheDocument();
  });

  it("renders a 'set_host_recovery_lock_password' type activity", () => {
    const activity = createMockActivity({
      type: ActivityType.SetHostRecoveryLockPassword,
      details: { host_display_name: "Anna's MacBook Pro" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("set a Recovery Lock password for", {
        exact: false,
      })
    ).toBeInTheDocument();
    expect(screen.getByText("Anna's MacBook Pro")).toBeInTheDocument();
  });

  it("renders a 'rotated_host_recovery_lock_password' type activity", () => {
    const activity = createMockActivity({
      type: ActivityType.RotatedHostRecoveryLockPassword,
      details: { host_display_name: "Alex's Macbook Air" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("triggered rotation of the Recovery Lock password for", {
        exact: false,
      })
    ).toBeInTheDocument();
    expect(screen.getByText("Alex's Macbook Air")).toBeInTheDocument();
  });

  it("renders an 'enabled_managed_local_account' activity with the platform, defaulting to macOS", () => {
    const windowsActivity = createMockActivity({
      type: ActivityType.EnabledManagedLocalAccount,
      details: { fleet_name: "Workstations", platform: "windows" },
    });
    const { unmount } = render(
      <GlobalActivityItem activity={windowsActivity} isPremiumTier />
    );
    expect(
      screen.getByText("Windows hosts assigned to the", { exact: false })
    ).toBeInTheDocument();
    unmount();

    // activities created before the platform detail existed omit it, which means macOS
    const legacyActivity = createMockActivity({
      type: ActivityType.DisabledManagedLocalAccount,
      details: {},
    });
    render(<GlobalActivityItem activity={legacyActivity} isPremiumTier />);
    expect(
      screen.getByText("unassigned macOS hosts.", { exact: false })
    ).toBeInTheDocument();
  });

  it("renders a 'rotated_managed_local_account_password' type activity", () => {
    const activity = createMockActivity({
      type: ActivityType.RotatedManagedLocalAccountPassword,
      details: { host_display_name: "Marsh's Macbook Air" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText(
        "triggered rotation of the managed local account password for",
        { exact: false }
      )
    ).toBeInTheDocument();
    expect(screen.getByText("Marsh's Macbook Air")).toBeInTheDocument();
  });

  it("renders a Fleet-initiated 'rotated_managed_local_account_password' type activity", () => {
    const activity = createMockActivity({
      type: ActivityType.RotatedManagedLocalAccountPassword,
      fleet_initiated: true,
      details: { host_display_name: "Marsh's Macbook Air" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("Fleet")).toBeInTheDocument();
    expect(
      screen.getByText(
        "triggered rotation of the managed local account password for",
        { exact: false }
      )
    ).toBeInTheDocument();
    expect(screen.getByText("Marsh's Macbook Air")).toBeInTheDocument();
  });

  it("renders a 'failed_to_rotate_managed_local_account_password' type activity", () => {
    const activity = createMockActivity({
      type: ActivityType.FailedToRotateManagedLocalAccountPassword,
      fleet_initiated: true,
      details: { host_display_name: "Marsh's Macbook Air" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("Fleet")).toBeInTheDocument();
    expect(
      screen.getByText(
        "failed to rotate the managed local account password for",
        { exact: false }
      )
    ).toBeInTheDocument();
    expect(screen.getByText("Marsh's Macbook Air")).toBeInTheDocument();
  });

  it("renders a 'rotated_disk_encryption_key' type activity", () => {
    const activity = createMockActivity({
      type: ActivityType.RotatedDiskEncryptionKey,
      details: { host_display_name: "Alex's Macbook Air" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("triggered rotation of the disk encryption key for", {
        exact: false,
      })
    ).toBeInTheDocument();
    expect(screen.getByText("Alex's Macbook Air")).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /show info/i })
    ).not.toBeInTheDocument();
  });

  it("renders a 'failed_to_rotate_disk_encryption_key' activity from Fleet with details", async () => {
    const onDetailsClick = jest.fn();
    const activity = createMockActivity({
      type: ActivityType.FailedToRotateDiskEncryptionKey,
      fleet_initiated: true,
      created_at: "2026-01-01T00:00:00Z",
      details: {
        host_display_name: "Marsh's Macbook Air",
        detail: "MDMErrorDomain (12): The password is incorrect.",
      },
    });
    render(
      <GlobalActivityItem
        activity={activity}
        isPremiumTier
        onDetailsClick={onDetailsClick}
      />
    );

    expect(screen.getByText("Fleet")).toBeInTheDocument();
    expect(
      screen.getByText("failed to rotate the disk encryption key for", {
        exact: false,
      })
    ).toBeInTheDocument();
    expect(screen.getByText("Marsh's Macbook Air")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /show info/i }));
    expect(onDetailsClick).toHaveBeenCalledWith(
      expect.objectContaining({
        type: ActivityType.FailedToRotateDiskEncryptionKey,
        created_at: "2026-01-01T00:00:00Z",
        details: expect.objectContaining({
          detail: "MDMErrorDomain (12): The password is incorrect.",
        }),
      })
    );
  });

  it("renders an 'enabled_recovery_lock_passwords' type activity for a team", () => {
    const activity = createMockActivity({
      type: ActivityType.EnabledRecoveryLockPasswords,
      details: { fleet_name: "Alphas" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText(
        "enforced Recovery Lock passwords for hosts assigned to the",
        {
          exact: false,
        }
      )
    ).toBeInTheDocument();
    expect(screen.getByText("Alphas")).toBeInTheDocument();
    expect(screen.getByText(" fleet.", { exact: false })).toBeInTheDocument();
  });

  it("renders an 'enabled_recovery_lock_passwords' type activity for unassigned hosts", () => {
    const activity = createMockActivity({
      type: ActivityType.EnabledRecoveryLockPasswords,
      details: {},
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText(
        "enforced Recovery Lock passwords for hosts that are unassigned."
      )
    ).toBeInTheDocument();
    expect(screen.queryByText("assigned to the")).toBeNull();
  });

  it("renders a 'disabled_recovery_lock_passwords' type activity for a team", () => {
    const activity = createMockActivity({
      type: ActivityType.DisabledRecoveryLockPasswords,
      details: { fleet_name: "Alphas" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText(
        "removed Recovery Lock password enforcement for hosts assigned to the",
        {
          exact: false,
        }
      )
    ).toBeInTheDocument();
    expect(screen.getByText("Alphas")).toBeInTheDocument();
    expect(screen.getByText(" fleet.", { exact: false })).toBeInTheDocument();
  });

  it("renders a 'disabled_recovery_lock_passwords' type activity for unassigned hosts", () => {
    const activity = createMockActivity({
      type: ActivityType.DisabledRecoveryLockPasswords,
      details: {},
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText(
        "removed Recovery Lock password enforcement for hosts that are unassigned.",
        {
          exact: false,
        }
      )
    ).toBeInTheDocument();
    expect(screen.queryByText("assigned to the")).toBeNull();
  });

  it("renders a 'changed_macos_setup_assistant' type activity for no team", () => {
    const activity = createMockActivity({
      type: ActivityType.ChangedMacOSSetupAssistant,
      details: { name: "dep-profile.json" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((content, node) => {
        return (
          node?.innerHTML ===
          "<b>Test User </b> changed the macOS Setup Assistant (added <b>dep-profile.json</b>) for hosts that automatically enroll to unassigned."
        );
      })
    ).toBeInTheDocument();
  });

  it("renders a 'changed_macos_setup_assistant' type activity for a team", () => {
    const activity = createMockActivity({
      type: ActivityType.ChangedMacOSSetupAssistant,
      details: { name: "dep-profile.json", fleet_name: "Workstations" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((content, node) => {
        return (
          node?.innerHTML ===
          "<b>Test User </b> changed the macOS Setup Assistant (added <b>dep-profile.json</b>) for hosts  that automatically enroll to the <b>Workstations</b> fleet."
        );
      })
    ).toBeInTheDocument();
  });

  it("renders a 'deleted_macos_setup_assistant' type activity for no team", () => {
    const activity = createMockActivity({
      type: ActivityType.DeletedMacOSSetupAssistant,
      details: { name: "dep-profile.json" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((content, node) => {
        return (
          node?.innerHTML ===
          "<b>Test User </b> changed the macOS Setup Assistant (deleted <b>dep-profile.json</b>) for hosts that automatically enroll to unassigned."
        );
      })
    ).toBeInTheDocument();
  });

  it("renders a 'deleted_macos_setup_assistant' type activity for a team", () => {
    const activity = createMockActivity({
      type: ActivityType.DeletedMacOSSetupAssistant,
      details: { name: "dep-profile.json", fleet_name: "Workstations" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((content, node) => {
        return (
          node?.innerHTML ===
          "<b>Test User </b> changed the macOS Setup Assistant (deleted <b>dep-profile.json</b>) for hosts  that automatically enroll to the <b>Workstations</b> fleet."
        );
      })
    ).toBeInTheDocument();
  });

  it("renders an 'edited_macos_profile' single-profile edit for a team", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedAppleOSProfile,
      details: {
        profile_name: "Test Profile",
        profile_identifier: "com.example.test",
        fleet_name: "Workstations",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((content, node) => {
        return (
          node?.innerHTML ===
          "<b>Test User </b> edited the configuration profile <b>Test Profile</b> for macOS, iOS, iPadOS, and tvOS hosts assigned to the <b>Workstations</b> fleet."
        );
      })
    ).toBeInTheDocument();
  });

  it("renders an 'edited_macos_profile' batch edit when no profile_name is set", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedAppleOSProfile,
      details: {
        fleet_name: "Workstations",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((content, node) => {
        return (
          node?.innerHTML ===
          "<b>Test User </b> edited configuration profiles for macOS, iOS, iPadOS, and tvOS hosts assigned to the <b>Workstations</b> fleet via fleetctl."
        );
      })
    ).toBeInTheDocument();
  });

  it("renders an 'edited_windows_profile' single-profile edit on free tier", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedWindowsProfile,
      details: {
        profile_name: "Test Profile",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier={false} />);

    expect(
      screen.getByText((content, node) => {
        return (
          node?.innerHTML ===
          "<b>Test User </b> edited the configuration profile <b>Test Profile</b> for all Windows hosts."
        );
      })
    ).toBeInTheDocument();
  });

  it("renders an 'edited_android_profile' single-profile edit for a team", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedAndroidProfile,
      details: {
        profile_name: "Test Profile",
        fleet_name: "Mobile",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((content, node) => {
        return (
          node?.innerHTML ===
          "<b>Test User </b> edited the configuration profile <b>Test Profile</b> for Android hosts assigned to the <b>Mobile</b> fleet."
        );
      })
    ).toBeInTheDocument();
  });

  it("renders an 'edited_declaration_profile' single-declaration edit for a team", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedDeclarationProfile,
      details: {
        profile_name: "Test Declaration",
        profile_identifier: "com.example.decl",
        fleet_name: "Workstations",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((content, node) => {
        return (
          node?.innerHTML ===
          "<b>Test User </b> edited the declaration (DDM) profile <b>Test Declaration</b> for macOS, iOS, iPadOS, and tvOS hosts assigned to the <b>Workstations</b> fleet."
        );
      })
    ).toBeInTheDocument();
  });

  it("renders a 'added_bootstrap_package' type activity for a team", () => {
    const activity = createMockActivity({
      type: ActivityType.AddedBootstrapPackage,
      details: { bootstrap_package_name: "foo.pkg", fleet_name: "Alphas" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("added a bootstrap package (", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("foo.pkg", { exact: false })).toBeInTheDocument();
    expect(
      screen.getByText(") for macOS hosts that automatically enroll to the ", {
        exact: false,
      })
    ).toBeInTheDocument();
    expect(screen.getByText("Alphas")).toBeInTheDocument();
    expect(screen.getByText(" fleet.", { exact: false })).toBeInTheDocument();
    const withNoTeams = screen.queryByText("automatically enroll to no team");
    expect(withNoTeams).toBeNull();
  });

  it.each<[ActivityType, "darwin" | "windows" | undefined, string]>([
    [
      ActivityType.AddedEndUserAgreement,
      "darwin",
      "added an end user agreement (EULA) for macOS hosts.",
    ],
    [
      ActivityType.AddedEndUserAgreement,
      undefined,
      "added an end user agreement (EULA).",
    ],
    [
      ActivityType.AddedEndUserAgreement,
      "windows",
      "added an end user agreement (EULA) for Windows hosts.",
    ],
    [
      ActivityType.DeletedEndUserAgreement,
      "darwin",
      "deleted an end user agreement (EULA) for macOS hosts.",
    ],
    [
      ActivityType.DeletedEndUserAgreement,
      "windows",
      "deleted an end user agreement (EULA) for Windows hosts.",
    ],
  ])("renders a '%s' activity for platform %s", (type, platform, expected) => {
    const activity = createMockActivity({ type, details: { platform } });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText(expected, { exact: false })).toBeInTheDocument();
  });

  it("renders a 'deleted_bootstrap_package' type activity for a team", () => {
    const activity = createMockActivity({
      type: ActivityType.DeletedBootstrapPackage,
      details: { bootstrap_package_name: "foo.pkg", fleet_name: "Alphas" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("deleted a bootstrap package (", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("foo.pkg", { exact: false })).toBeInTheDocument();
    expect(
      screen.getByText(") for macOS hosts that automatically enroll to the ", {
        exact: false,
      })
    ).toBeInTheDocument();
    expect(screen.getByText("Alphas")).toBeInTheDocument();
    expect(screen.getByText(" fleet.", { exact: false })).toBeInTheDocument();
    const withNoTeams = screen.queryByText("automatically enroll to no team");
    expect(withNoTeams).toBeNull();
  });

  it("renders a 'added_bootstrap_package' type activity for hosts that are unassigned.", () => {
    const activity = createMockActivity({
      type: ActivityType.AddedBootstrapPackage,
      details: { bootstrap_package_name: "foo.pkg" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("added a bootstrap package (", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("foo.pkg", { exact: false })).toBeInTheDocument();
    expect(
      screen.getByText(
        ") for macOS hosts that automatically enroll to unassigned.",
        { exact: false }
      )
    ).toBeInTheDocument();
  });

  it("renders a 'deleted_bootstrap_package' type activity for hosts that are unassigned.", () => {
    const activity = createMockActivity({
      type: ActivityType.DeletedBootstrapPackage,
      details: { bootstrap_package_name: "foo.pkg" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("deleted a bootstrap package (", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("foo.pkg", { exact: false })).toBeInTheDocument();
    expect(
      screen.getByText(
        ") for macOS hosts that automatically enroll to unassigned.",
        { exact: false }
      )
    ).toBeInTheDocument();
  });

  it("renders a 'enabled_macos_setup_end_user_auth' type activity for a team", () => {
    const activity = createMockActivity({
      type: ActivityType.EnabledMacOSSetupEndUserAuth,
      details: { fleet_name: "Alphas" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText(
        "required end user authentication for hosts that automatically enroll to",
        { exact: false }
      )
    ).toBeInTheDocument();
    expect(screen.getByText("Alphas")).toBeInTheDocument();
    const withNoTeams = screen.queryByText("no team");
    expect(withNoTeams).toBeNull();
  });

  it("renders a 'enabled_macos_setup_end_user_auth' type activity for hosts that are unassigned.", () => {
    const activity = createMockActivity({
      type: ActivityType.EnabledMacOSSetupEndUserAuth,
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText(
        "required end user authentication for hosts that automatically enroll to unassigned.",
        { exact: false }
      )
    ).toBeInTheDocument();
  });

  it("renders a 'disabled_macos_setup_end_user_auth' type activity for a team", () => {
    const activity = createMockActivity({
      type: ActivityType.DisabledMacOSSetupEndUserAuth,
      details: { fleet_name: "Alphas" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText(
        "removed end user authentication requirement for hosts that automatically enroll to",
        { exact: false }
      )
    ).toBeInTheDocument();
    expect(screen.getByText("Alphas")).toBeInTheDocument();
    const withNoTeams = screen.queryByText("no team");
    expect(withNoTeams).toBeNull();
  });

  it("renders a 'disabled_macos_setup_end_user_auth' type activity for hosts that are unassigned.", () => {
    const activity = createMockActivity({
      type: ActivityType.DisabledMacOSSetupEndUserAuth,
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText(
        "removed end user authentication requirement for hosts that automatically enroll to unassigned.",
        { exact: false }
      )
    ).toBeInTheDocument();
  });

  it("renders a global 'enabled_historical_dataset' activity with the dataset label", () => {
    const activity = createMockActivity({
      type: ActivityType.EnabledHistoricalDataset,
      details: { dataset: "uptime", fleet_id: null, fleet_name: null },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("enabled data collection for", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("Hosts online")).toBeInTheDocument();
    expect(screen.queryByText(/for the /)).toBeNull();
  });

  it("renders a global 'disabled_historical_dataset' activity with the dataset label", () => {
    const activity = createMockActivity({
      type: ActivityType.DisabledHistoricalDataset,
      details: { dataset: "vulnerabilities", fleet_id: null, fleet_name: null },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("disabled data collection for", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("Vulnerability exposure")).toBeInTheDocument();
    expect(screen.queryByText(/for the /)).toBeNull();
  });

  it("renders a fleet-scoped 'enabled_historical_dataset' activity with the fleet suffix", () => {
    const activity = createMockActivity({
      type: ActivityType.EnabledHistoricalDataset,
      details: { dataset: "uptime", fleet_id: 7, fleet_name: "Engineering" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("enabled data collection for", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("Hosts online")).toBeInTheDocument();
    expect(screen.getByText("Engineering")).toBeInTheDocument();
    expect(screen.getByText(/for the/)).toBeInTheDocument();
  });

  it("renders a fleet-scoped 'disabled_historical_dataset' activity with the fleet suffix", () => {
    const activity = createMockActivity({
      type: ActivityType.DisabledHistoricalDataset,
      details: {
        dataset: "vulnerabilities",
        fleet_id: 7,
        fleet_name: "Engineering",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("disabled data collection for", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("Vulnerability exposure")).toBeInTheDocument();
    expect(screen.getByText("Engineering")).toBeInTheDocument();
    expect(screen.getByText(/for the/)).toBeInTheDocument();
  });

  it("renders an unknown historical dataset key in sentence case", () => {
    const activity = createMockActivity({
      type: ActivityType.DisabledHistoricalDataset,
      details: {
        dataset: "policy_compliance",
        fleet_id: null,
        fleet_name: null,
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("disabled data collection for", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("Policy compliance")).toBeInTheDocument();
  });

  it("renders a 'transferred_hosts' type activity for one host transferred to Unassigned.", () => {
    const activity = createMockActivity({
      type: ActivityType.TransferredHosts,
      details: {
        host_ids: [1],
        host_display_names: ["foo"],
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("transferred host", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("foo", { exact: false })).toBeInTheDocument();
    expect(
      screen.getByText("unassigned", { exact: false })
    ).toBeInTheDocument();
  });

  it("renders a 'transferred_hosts' type activity for one host transferred to a fleet.", () => {
    const activity = createMockActivity({
      type: ActivityType.TransferredHosts,
      details: {
        host_ids: [1],
        host_display_names: ["foo"],
        fleet_name: "Alphas",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("transferred host", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("foo", { exact: false })).toBeInTheDocument();
    expect(screen.getByText("Alphas", { exact: false })).toBeInTheDocument();
  });

  it("renders a 'transferred_hosts' type activity for multiple hosts transferred to Unassigned.", () => {
    const activity = createMockActivity({
      type: ActivityType.TransferredHosts,
      details: {
        host_ids: [1, 2, 3],
        host_display_names: ["foo", "bar", "baz"],
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("transferred 3 hosts", { exact: false })
    ).toBeInTheDocument();
    expect(screen.queryByText("foo")).toBeNull();
    expect(screen.queryByText("bar")).toBeNull();
    expect(screen.queryByText("baz")).toBeNull();
    expect(
      screen.getByText("unassigned", { exact: false })
    ).toBeInTheDocument();
  });

  it("renders a 'transferred_hosts' type activity for multiple hosts transferred to a fleet.", () => {
    const activity = createMockActivity({
      type: ActivityType.TransferredHosts,
      details: {
        host_ids: [1, 2, 3],
        host_display_names: ["foo", "bar", "baz"],
        fleet_name: "Alphas",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("transferred 3 hosts", { exact: false })
    ).toBeInTheDocument();
    expect(screen.queryByText("foo")).toBeNull();
    expect(screen.queryByText("bar")).toBeNull();
    expect(screen.queryByText("baz")).toBeNull();
    expect(screen.getByText("Alphas", { exact: false })).toBeInTheDocument();
  });

  describe("host_enrollment_rejected", () => {
    const renderRejected = (
      details: Partial<IActivityDetails>,
      onDetailsClick = jest.fn()
    ) =>
      render(
        <GlobalActivityItem
          activity={createMockActivity({
            type: ActivityType.HostEnrollmentRejected,
            actor_full_name: "",
            actor_id: 0,
            fleet_initiated: true,
            created_at: "2026-01-01T00:00:00Z",
            details,
          })}
          isPremiumTier
          onDetailsClick={onDetailsClick}
        />
      );

    it("renders Fleet as the actor and names the host", () => {
      renderRejected({
        reason: "one_time_secret_spent",
        host_display_name: "Anna's MacBook Pro",
        host_serial: "C02ABC",
      });
      expect(screen.getByText("Fleet")).toBeInTheDocument();
      expect(
        screen.getByText(/rejected an enrollment for/i)
      ).toBeInTheDocument();
      expect(screen.getByText("Anna's MacBook Pro")).toBeInTheDocument();
    });

    it("falls back to the serial number when there is no display name", () => {
      renderRejected({
        reason: "one_time_secret_spent",
        host_serial: "C02ABC",
      });
      expect(screen.getByText("C02ABC")).toBeInTheDocument();
      expect(
        screen.getByText(/a host with serial number/i)
      ).toBeInTheDocument();
    });

    it("falls back to 'a host' when there is no display name or serial", () => {
      renderRejected({ reason: "something_new" });
      expect(
        screen.getByText(/rejected an enrollment for a host\./i)
      ).toBeInTheDocument();
    });

    describe("end_user_authentication_required", () => {
      const reason = "end_user_authentication_required";

      it("names the host by display name", () => {
        renderRejected({
          reason,
          host_display_name: "Anna's MacBook Pro",
          host_serial: "C02ABC",
        });
        expect(screen.getByText("Fleet")).toBeInTheDocument();
        expect(
          screen.getByText(
            /rejected an automatic enrollment for.*because IdP authentication is required\./i
          )
        ).toBeInTheDocument();
        expect(screen.getByText("Anna's MacBook Pro")).toBeInTheDocument();
        expect(screen.queryByText("C02ABC")).not.toBeInTheDocument();
      });

      it("falls back to the serial number when there is no display name", () => {
        renderRejected({ reason, host_serial: "C02ABC" });
        expect(screen.getByText("C02ABC")).toBeInTheDocument();
        expect(
          screen.getByText(
            /rejected an automatic enrollment for a host with serial number.*because IdP authentication is required\./i
          )
        ).toBeInTheDocument();
      });

      it("falls back to 'a host' when there is no display name or serial", () => {
        renderRejected({ reason });
        expect(
          screen.getByText(
            /rejected an automatic enrollment for a host because IdP authentication is required\./i
          )
        ).toBeInTheDocument();
      });

      it("has no learn more link in the global feed", () => {
        renderRejected({ reason, host_display_name: "X" });
        expect(
          screen.queryByRole("link", { name: /learn more/i })
        ).not.toBeInTheDocument();
      });
    });

    it("offers details and passes the reason and time to the handler", async () => {
      const onDetailsClick = jest.fn();
      renderRejected(
        { reason: "one_time_secret_spent", host_display_name: "X" },
        onDetailsClick
      );

      await userEvent.click(screen.getByRole("button", { name: /show info/i }));

      expect(onDetailsClick).toHaveBeenCalledWith(
        expect.objectContaining({
          type: ActivityType.HostEnrollmentRejected,
          created_at: "2026-01-01T00:00:00Z",
          details: expect.objectContaining({
            reason: "one_time_secret_spent",
            host_display_name: "X",
          }),
        })
      );
    });
  });

  it("renders a 'fleet_enrolled' type activity with display name and serial", () => {
    const activity = createMockActivity({
      type: ActivityType.FleetEnrolled,
      details: {
        host_display_name: "Foobar's Mac",
        host_serial: "ABCD",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((_, node) => {
        return (
          node?.innerHTML === "<b>Foobar's Mac (ABCD)</b> enrolled in Fleet."
        );
      })
    ).toBeInTheDocument();
  });

  it("renders a 'fleet_enrolled' type activity with display name only", () => {
    const activity = createMockActivity({
      type: ActivityType.FleetEnrolled,
      details: {
        host_display_name: "Foobar's Mac",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((_, node) => {
        return node?.innerHTML === "<b>Foobar's Mac</b> enrolled in Fleet.";
      })
    ).toBeInTheDocument();
  });

  it("renders a 'fleet_enrolled' type activity with serial only", () => {
    const activity = createMockActivity({
      type: ActivityType.FleetEnrolled,
      details: {
        host_serial: "ABCD",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((_, node) => {
        return (
          node?.innerHTML ===
          "A host with serial number <b>ABCD</b> enrolled in Fleet."
        );
      })
    ).toBeInTheDocument();
  });

  it("renders a 'fleet_enrolled' type activity with no display name and no serial", () => {
    const activity = createMockActivity({
      type: ActivityType.FleetEnrolled,
      details: {},
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((_, node) => {
        return node?.innerHTML === "A host enrolled in Fleet.";
      })
    ).toBeInTheDocument();
  });

  it("renders a 'fleet_enrolled' type activity without duplicating serial when display name already contains it", () => {
    const activity = createMockActivity({
      type: ActivityType.FleetEnrolled,
      details: {
        host_display_name: "MacBookPro18,1 (ABCD)",
        host_serial: "ABCD",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((_, node) => {
        return (
          node?.innerHTML === "<b>MacBookPro18,1 (ABCD)</b> enrolled in Fleet."
        );
      })
    ).toBeInTheDocument();
  });

  it("renders a 'mdm_enrolled' type for apple if mdm_platform is not provided", () => {
    const activity = createMockActivity({
      type: ActivityType.MdmEnrolled,
      details: {
        host_serial: "ABCD",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((_, node) => {
        return !!node?.innerHTML.endsWith(
          "An end user turned on MDM features for a host with serial number <b>ABCD (manual)</b>."
        );
      })
    ).toBeInTheDocument();
  });

  it("renders a 'mdm_enrolled' type for apple with host serial provided and automatic enrollment provided", () => {
    const activity = createMockActivity({
      type: ActivityType.MdmEnrolled,
      details: {
        host_serial: "ABCD",
        installed_from_dep: true,
        mdm_platform: "apple",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((_, node) => {
        return !!node?.innerHTML.endsWith(
          "An end user turned on MDM features for a host with serial number <b>ABCD (automatic)</b>."
        );
      })
    ).toBeInTheDocument();
  });

  it("renders a 'mdm_enrolled' type for apple with display name and serial", () => {
    const activity = createMockActivity({
      type: ActivityType.MdmEnrolled,
      details: {
        host_display_name: "Foobar's Mac",
        host_serial: "ABCD",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((_, node) => {
        return !!node?.innerHTML.endsWith(
          "An end user turned on MDM features for <b>Foobar's Mac (ABCD) (manual)</b>."
        );
      })
    ).toBeInTheDocument();
  });

  it("renders a 'mdm_enrolled' type for apple without duplicating serial when display name already contains it", () => {
    const activity = createMockActivity({
      type: ActivityType.MdmEnrolled,
      details: {
        host_display_name: "MacBookPro18,1 (ABCD)",
        host_serial: "ABCD",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((_, node) => {
        return !!node?.innerHTML.endsWith(
          "An end user turned on MDM features for <b>MacBookPro18,1 (ABCD) (manual)</b>."
        );
      })
    ).toBeInTheDocument();
  });

  it("renders a 'mdm_enrolled' type for android or apple personal devices with actor full name provided", () => {
    const activity = createMockActivity({
      type: ActivityType.MdmEnrolled,
      details: {
        host_display_name: "Test Host",
        enrollment_id: "test-enrollment-id",
        platform: "android",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((content, node) => {
        return node?.innerHTML === "<b>Test Host</b> enrolled to Fleet.";
      })
    ).toBeInTheDocument();
  });

  it("renders a 'mdm_enrolled' type activity for windows hosts.", () => {
    const activity = createMockActivity({
      type: ActivityType.MdmEnrolled,
      details: {
        mdm_platform: "microsoft",
        host_display_name: "ABCD",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((_, node) => {
        return !!node?.innerHTML.endsWith(
          "Mobile device management (MDM) was turned on for <b>ABCD (manual)</b>."
        );
      })
    ).toBeInTheDocument();
  });

  it("renders a 'mdm_enrolled' type for windows with display name and serial", () => {
    const activity = createMockActivity({
      type: ActivityType.MdmEnrolled,
      details: {
        mdm_platform: "microsoft",
        host_display_name: "DESKTOP-ABC",
        host_serial: "SERIAL123",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((_, node) => {
        return !!node?.innerHTML.endsWith(
          "Mobile device management (MDM) was turned on for <b>DESKTOP-ABC (SERIAL123) (manual)</b>."
        );
      })
    ).toBeInTheDocument();
  });

  it("renders a 'mdm_enrolled' type for windows autopilot enrollment as automatic", () => {
    const activity = createMockActivity({
      type: ActivityType.MdmEnrolled,
      details: {
        mdm_platform: "microsoft",
        host_display_name: "DESKTOP-ABC",
        host_serial: "SERIAL123",
        installed_from_dep: true,
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((_, node) => {
        return !!node?.innerHTML.endsWith(
          "Mobile device management (MDM) was turned on for <b>DESKTOP-ABC (SERIAL123) (automatic)</b>."
        );
      })
    ).toBeInTheDocument();
  });

  it("renders a 'mdm_enrolled' type for windows without duplicating serial when display name already contains it", () => {
    const activity = createMockActivity({
      type: ActivityType.MdmEnrolled,
      details: {
        mdm_platform: "microsoft",
        host_display_name: "DESKTOP-ABC (SERIAL123)",
        host_serial: "SERIAL123",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText((_, node) => {
        return !!node?.innerHTML.endsWith(
          "Mobile device management (MDM) was turned on for <b>DESKTOP-ABC (SERIAL123) (manual)</b>."
        );
      })
    ).toBeInTheDocument();
  });

  it("renders an 'added_script' type activity for a team", () => {
    const activity = createMockActivity({
      type: ActivityType.AddedScript,
      details: { script_name: "foo.sh", fleet_name: "Alphas" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("added script ", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("foo.sh", { exact: false })).toBeInTheDocument();
    expect(
      screen.getByText(" to the ", {
        exact: false,
      })
    ).toBeInTheDocument();
    expect(screen.getByText("Alphas")).toBeInTheDocument();
    expect(screen.getByText(" fleet.", { exact: false })).toBeInTheDocument();
    const withNoTeams = screen.queryByText("no team");
    expect(withNoTeams).toBeNull();
  });

  it("renders an 'edited_script' type activity for a team", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedScript,
      details: { fleet_name: "Alphas" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("edited scripts", { exact: false })
    ).toBeInTheDocument();
    expect(
      screen.getByText(" for the ", {
        exact: false,
      })
    ).toBeInTheDocument();
    expect(screen.getByText("Alphas")).toBeInTheDocument();
    expect(
      screen.getByText(" fleet via fleetctl.", { exact: false })
    ).toBeInTheDocument();
    const withNoTeams = screen.queryByText("no team");
    expect(withNoTeams).toBeNull();
  });

  it("renders a 'deleted_script' type activity for a team", () => {
    const activity = createMockActivity({
      type: ActivityType.DeletedScript,
      details: { script_name: "foo.sh", fleet_name: "Alphas" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("deleted script ", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("foo.sh", { exact: false })).toBeInTheDocument();
    expect(
      screen.getByText(" from the ", {
        exact: false,
      })
    ).toBeInTheDocument();
    expect(screen.getByText("Alphas")).toBeInTheDocument();
    expect(screen.getByText(" fleet.", { exact: false })).toBeInTheDocument();
    const withNoTeams = screen.queryByText("no team");
    expect(withNoTeams).toBeNull();
  });

  it("renders an 'added_script' type activity for hosts that are unassigned.", () => {
    const activity = createMockActivity({
      type: ActivityType.AddedScript,
      details: { script_name: "foo.sh" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("added script ", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("foo.sh", { exact: false })).toBeInTheDocument();
    expect(
      screen.getByText("to unassigned.", { exact: false })
    ).toBeInTheDocument();
  });

  it("renders an 'edited_script' type activity for hosts that are unassigned.", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedScript,
      details: {},
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("edited scripts", { exact: false })
    ).toBeInTheDocument();
    expect(
      screen.getByText("for unassigned via fleetctl.", { exact: false })
    ).toBeInTheDocument();
  });

  it("renders a 'deleted_script' type activity for hosts that are unassigned.", () => {
    const activity = createMockActivity({
      type: ActivityType.DeletedScript,
      details: { script_name: "foo.sh" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("deleted script ", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("foo.sh", { exact: false })).toBeInTheDocument();
    expect(
      screen.getByText("from unassigned.", { exact: false })
    ).toBeInTheDocument();
  });

  it("renders an 'added_software' type activity for a team, preferring the display-name override over the title", () => {
    const activity = createMockActivity({
      type: ActivityType.AddedSoftware,
      details: {
        software_title: "Foo bar",
        software_display_name: "Foo (renamed)",
        software_package: "foobar.pkg",
        fleet_name: "Alphas",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("added", { exact: false })).toBeInTheDocument();
    expect(screen.getByText("Foo (renamed)")).toBeInTheDocument();
    expect(screen.queryByText("foobar.pkg")).toBeNull();
    expect(
      screen.getByText(" to the ", {
        exact: false,
      })
    ).toBeInTheDocument();
    expect(screen.getByText("Alphas")).toBeInTheDocument();
    expect(screen.getByText(" fleet.", { exact: false })).toBeInTheDocument();
    const withNoTeams = screen.queryByText("no team");
    expect(withNoTeams).toBeNull();
  });

  it("renders an 'added_software' type activity for a team, falling back to the raw title when no display-name override is set", () => {
    const activity = createMockActivity({
      type: ActivityType.AddedSoftware,
      details: {
        software_title: "Foo bar",
        software_display_name: "",
        software_package: "foobar.pkg",
        fleet_name: "Alphas",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("Foo bar")).toBeInTheDocument();
    expect(screen.queryByText("foobar.pkg")).toBeNull();
  });

  it("renders an 'edited_software' type activity for a team, preferring the display-name override over the title", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedSoftware,
      details: {
        software_title: "Foo bar",
        software_display_name: "Foo (renamed)",
        software_package: "foobar.pkg",
        fleet_name: "Alphas",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("edited", { exact: false })).toBeInTheDocument();
    expect(screen.getByText("Foo (renamed)")).toBeInTheDocument();
    expect(screen.queryByText("foobar.pkg")).toBeNull();
    expect(
      screen.getByText(" on the ", {
        exact: false,
      })
    ).toBeInTheDocument();
    expect(screen.getByText("Alphas")).toBeInTheDocument();
    expect(screen.getByText(" fleet.", { exact: false })).toBeInTheDocument();
    const withNoTeams = screen.queryByText("no team");
    expect(withNoTeams).toBeNull();
  });

  it("renders a 'deleted_software' type activity for a team, preferring the display-name override over the title", () => {
    const activity = createMockActivity({
      type: ActivityType.DeletedSoftware,
      details: {
        software_title: "Foo bar",
        software_display_name: "Foo (renamed)",
        software_package: "foobar.pkg",
        fleet_name: "Alphas",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("deleted", { exact: false })).toBeInTheDocument();
    expect(screen.getByText("Foo (renamed)")).toBeInTheDocument();
    expect(screen.queryByText("foobar.pkg")).toBeNull();
    expect(
      screen.getByText(" from the ", {
        exact: false,
      })
    ).toBeInTheDocument();
    expect(screen.getByText("Alphas")).toBeInTheDocument();
    expect(screen.getByText(" fleet.", { exact: false })).toBeInTheDocument();
    const withNoTeams = screen.queryByText("no team");
    expect(withNoTeams).toBeNull();
  });

  it("renders an 'added_software' type activity for hosts that are unassigned.", () => {
    const activity = createMockActivity({
      type: ActivityType.AddedSoftware,
      details: {
        software_title: "Foo bar",
        software_display_name: "",
        software_package: "foobar.pkg",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("added", { exact: false })).toBeInTheDocument();
    expect(screen.getByText("Foo bar")).toBeInTheDocument();
    expect(
      screen.getByText("to unassigned.", { exact: false })
    ).toBeInTheDocument();
  });

  it("renders an 'edited_software' type activity for hosts that are unassigned.", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedSoftware,
      details: {
        software_title: "Foo bar",
        software_display_name: "",
        software_package: "foobar.pkg",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("edited", { exact: false })).toBeInTheDocument();
    expect(screen.getByText("Foo bar")).toBeInTheDocument();
    expect(
      screen.getByText("on unassigned", { exact: false })
    ).toBeInTheDocument();
  });

  it("renders a 'deleted_software' type activity for hosts that are unassigned.", () => {
    const activity = createMockActivity({
      type: ActivityType.DeletedSoftware,
      details: {
        software_title: "Foo bar",
        software_display_name: "",
        software_package: "foobar.pkg",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("deleted", { exact: false })).toBeInTheDocument();
    expect(screen.getByText("Foo bar")).toBeInTheDocument();
    expect(
      screen.getByText("from unassigned.", { exact: false })
    ).toBeInTheDocument();
  });

  it("renders a pluralized 'deleted_multiple_saved_query' type activity when deleting multiple queries.", () => {
    const activity = createMockActivity({
      type: ActivityType.DeletedMultipleSavedQuery,
      details: {
        report_ids: [1, 2, 3],
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("deleted multiple reports", { exact: false })
    ).toBeInTheDocument();
  });
  it.each([
    [ActivityType.WipedHost, "wiped"],
    [ActivityType.ResetHost, "reset"],
    [ActivityType.FailedReset, "Reset failed on"],
  ])("renders a '%s' type activity", (type, verb) => {
    const activity = createMockActivity({
      type,
      details: {
        host_display_name: "Foo Host",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText(verb, { exact: false })).toBeInTheDocument();
    expect(screen.getByText("Foo Host", { exact: false })).toBeInTheDocument();
  });

  it.each([ActivityType.FailedWipe, ActivityType.FailedReset])(
    "renders a '%s' type activity without the Fleet actor",
    (type) => {
      const activity = createMockActivity({
        type,
        fleet_initiated: true,
        details: {
          host_display_name: "Foo Host",
        },
      });
      render(<GlobalActivityItem activity={activity} isPremiumTier />);

      expect(screen.queryByText("Fleet")).not.toBeInTheDocument();
      expect(
        screen.getByText("failed on", { exact: false })
      ).toBeInTheDocument();
    }
  );

  it("renders a 'deleted_host' type activity for manual deletion", () => {
    const activity = createMockActivity({
      type: ActivityType.HostDeleted,
      details: {
        host_display_name: "My Host",
        triggered_by: "manual",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("deleted host", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("My Host", { exact: false })).toBeInTheDocument();
    expect(
      screen.queryByText("automatically", { exact: false })
    ).not.toBeInTheDocument();
  });

  it("renders a 'deleted_host' type activity for automatic deletion due to expiration", () => {
    const activity = createMockActivity({
      type: ActivityType.HostDeleted,
      details: {
        host_display_name: "Expired Host",
        triggered_by: "expiration",
        host_expiry_window: 30,
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("automatically deleted host", { exact: false })
    ).toBeInTheDocument();
    expect(
      screen.getByText("Expired Host", { exact: false })
    ).toBeInTheDocument();

    // Check for "30 days" and "of inactivity" separately since they're in different DOM elements
    expect(screen.getByText("30 days", { exact: false })).toBeInTheDocument();
    expect(
      screen.getByText("of inactivity", { exact: false })
    ).toBeInTheDocument();

    // Verify tooltip wrapper is present with correct data attributes
    const tooltipElement = screen
      .getByText("30 days", { exact: false })
      .closest("[data-tip]");
    expect(tooltipElement).toBeInTheDocument();
    expect(tooltipElement).toHaveAttribute("data-tip", "true");
  });

  it("renders the correct actor for a installed_software activity without self_service", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledSoftware,
      actor_id: 1,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Foo Software",
        host_display_name: "Foo Host",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText("Test Admin")).toBeInTheDocument();
  });

  it("renders self_service installed_software in passive voice without an actor", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledSoftware,
      actor_id: 1,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Foo Software",
        self_service: true,
        host_display_name: "Foo Host",
        status: "installed",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.queryByText("An end user")).toBeNull();
    expect(screen.queryByText("Test Admin")).toBeNull();
    expect(screen.getByText(/was installed on/)).toBeInTheDocument();
    expect(screen.getByText(/\(self service\)\./)).toBeInTheDocument();
  });

  it("renders the correct actor for a installed_app_store_app activity without self_service", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledAppStoreApp,
      actor_id: 1,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Foo Software",
        host_display_name: "Foo Host",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText("Test Admin")).toBeInTheDocument();
  });

  it("renders self_service installed_app_store_app in passive voice without an actor", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledAppStoreApp,
      actor_id: 1,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Foo Software",
        self_service: true,
        host_display_name: "Foo Host",
        status: "installed",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.queryByText("An end user")).toBeNull();
    expect(screen.queryByText("Test Admin")).toBeNull();
    expect(screen.getByText(/was installed on/)).toBeInTheDocument();
    expect(screen.getByText(/\(self service\)\./)).toBeInTheDocument();
  });

  it("attributes VPP auto-update installs to Fleet even when the payload carries a stale actor", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledAppStoreApp,
      actor_id: 1,
      actor_full_name: "Some Admin",
      fleet_initiated: false,
      details: {
        software_title: "Google Meet",
        host_display_name: "iPad",
        status: "installed",
        from_auto_update: true,
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText("Fleet")).toBeInTheDocument();
    expect(screen.queryByText("Some Admin")).toBeNull();
  });

  it("renders Fleet as actor for a failed VPP install whose initiating admin has been deleted", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledAppStoreApp,
      actor_full_name: undefined,
      fleet_initiated: false,
      details: {
        software_title: "Google Meet",
        host_display_name: "iPad",
        status: "failed_install",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText("Fleet")).toBeInTheDocument();
    expect(screen.getByText(/failed to install/)).toBeInTheDocument();
  });

  // BE sends version_name on macOS activities too ("Default version"), but
  // #53641 keeps macOS UI unchanged. The suffix should only render for mobile
  // host_platforms.
  it("appends the version name on an iOS install_app_store_app activity", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledAppStoreApp,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Zoom Workplace",
        host_display_name: "iPhone",
        host_platform: "ios",
        version_name: "Production",
        status: "installed",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText(/\(Production\)/)).toBeInTheDocument();
  });

  it("omits the version name on a macOS install_app_store_app activity", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledAppStoreApp,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Zoom Workplace",
        host_display_name: "MacBook",
        host_platform: "darwin",
        version_name: "Default version",
        status: "installed",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.queryByText(/\(Default version\)/)).toBeNull();
  });

  // Microsoft Store (Windows) app_store_app activities opt into the version
  // suffix. Windows custom-package installs share host_platform=windows but
  // ride a different activity type and must stay suffix-free.
  it.each([
    [ActivityType.InstalledAppStoreApp, "installed"],
    [ActivityType.UninstalledAppStoreApp, "uninstalled"],
    [ActivityType.CanceledInstallAppStoreApp, "canceled install"],
    [ActivityType.CanceledUninstallAppStoreApp, "canceled uninstall"],
  ])("appends the version name on a Windows %s activity", (activityType) => {
    const activity = createMockActivity({
      type: activityType,
      actor_full_name: "Test Admin",
      details: {
        software_title: "ChatGPT",
        host_display_name: "PC-01",
        host_platform: "windows",
        version_name: "v1.2.3",
        status: "installed",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText(/\(v1\.2\.3\)/)).toBeInTheDocument();
  });

  it("omits the version name on a Windows custom-package install activity", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledSoftware,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Firefox",
        host_display_name: "PC-01",
        host_platform: "windows",
        version_name: "Default version",
        status: "installed",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.queryByText(/\(Default version\)/)).toBeNull();
  });

  // The self-service and skipped-install branches of installedSoftware both
  // weave in versionSuffix. Pin both so a future refactor can't drop the suffix
  // on either path silently.
  it("appends the version name on a self-service iOS install_app_store_app activity", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledAppStoreApp,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Zoom Workplace",
        host_display_name: "iPhone",
        host_platform: "ios",
        version_name: "Production",
        self_service: true,
        status: "installed",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText(/\(Production\)/)).toBeInTheDocument();
  });

  it("appends the version name on a skipped-install iOS install_app_store_app activity", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledAppStoreApp,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Zoom Workplace",
        host_display_name: "iPhone",
        host_platform: "ios",
        version_name: "Production",
        skipped_install: true,
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText(/\(Production\)/)).toBeInTheDocument();
  });

  // Parallel suffix logic for add / edit / delete routes through the same
  // helper; one iOS positive + one macOS negative per activity type covers it.
  it.each([
    [ActivityType.AddedAppStoreApp, /added/i],
    [ActivityType.EditedAppStoreApp, /edited/i],
    [ActivityType.DeletedAppStoreApp, /deleted/i],
  ])(
    "appends the version name on an iOS %s activity",
    (activityType, verbRe) => {
      const activity = createMockActivity({
        type: activityType,
        actor_full_name: "Test Admin",
        details: {
          software_title: "Zoom Workplace",
          platform: "ios",
          version_name: "Production",
        },
      });

      render(<GlobalActivityItem activity={activity} isPremiumTier />);
      expect(screen.getByText(verbRe)).toBeInTheDocument();
      expect(screen.getByText(/\(Production\)/)).toBeInTheDocument();
    }
  );

  it.each([
    ActivityType.AddedAppStoreApp,
    ActivityType.EditedAppStoreApp,
    ActivityType.DeletedAppStoreApp,
  ])("omits the version name on a macOS %s activity", (activityType) => {
    const activity = createMockActivity({
      type: activityType,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Zoom Workplace",
        platform: "darwin",
        version_name: "Default version",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.queryByText(/\(Default version\)/)).toBeNull();
  });

  it.each([
    ActivityType.AddedAppStoreApp,
    ActivityType.EditedAppStoreApp,
    ActivityType.DeletedAppStoreApp,
  ])("appends the version name on a Windows %s activity", (activityType) => {
    const activity = createMockActivity({
      type: activityType,
      actor_full_name: "Test Admin",
      details: {
        software_title: "ChatGPT",
        platform: "windows",
        version_name: "Pilot",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText(/\(Pilot\)/)).toBeInTheDocument();
  });

  it("shows software_display_name over software_title for installed_software", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledSoftware,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Firefox",
        software_display_name: "Mozilla Firefox (managed)",
        host_display_name: "Foo Host",
        status: "installed",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText("Mozilla Firefox (managed)")).toBeInTheDocument();
    expect(screen.queryByText("Firefox")).toBeNull();
  });

  it("shows software_display_name over software_title for uninstalled_software", () => {
    const activity = createMockActivity({
      type: ActivityType.UninstalledSoftware,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Firefox",
        software_display_name: "Mozilla Firefox (managed)",
        host_display_name: "Foo Host",
        status: "uninstalled",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText("Mozilla Firefox (managed)")).toBeInTheDocument();
    expect(screen.queryByText("Firefox")).toBeNull();
  });

  it("falls back to software_title when software_display_name is absent", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledSoftware,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Firefox",
        host_display_name: "Foo Host",
        status: "installed",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText("Firefox")).toBeInTheDocument();
  });

  it("shows software_display_name over software_title for installed_app_store_app", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledAppStoreApp,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Logic Pro",
        software_display_name: "Logic Pro (approved)",
        host_display_name: "Foo Host",
        status: "installed",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText("Logic Pro (approved)")).toBeInTheDocument();
    expect(screen.queryByText("Logic Pro")).toBeNull();
  });

  it("shows software_display_name over software_title for added_app_store_app", () => {
    const activity = createMockActivity({
      type: ActivityType.AddedAppStoreApp,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Logic Pro",
        software_display_name: "Logic Pro (approved)",
        platform: "darwin",
        fleet_name: "Workstations",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText("Logic Pro (approved)")).toBeInTheDocument();
    expect(screen.queryByText("Logic Pro")).toBeNull();
  });

  it("shows software_display_name over software_title for canceled_install_software", () => {
    const activity = createMockActivity({
      type: ActivityType.CanceledInstallSoftware,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Firefox",
        software_display_name: "Mozilla Firefox (managed)",
        host_display_name: "Foo Host",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText("Mozilla Firefox (managed)")).toBeInTheDocument();
    expect(screen.queryByText("Firefox")).toBeNull();
  });

  it("shows software_display_name over software_title for canceled_uninstall_software", () => {
    const activity = createMockActivity({
      type: ActivityType.CanceledUninstallSoftware,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Firefox",
        software_display_name: "Mozilla Firefox (managed)",
        host_display_name: "Foo Host",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText("Mozilla Firefox (managed)")).toBeInTheDocument();
    expect(screen.queryByText("Firefox")).toBeNull();
  });

  it("shows software_display_name over software_title for canceled_install_app_store_app", () => {
    const activity = createMockActivity({
      type: ActivityType.CanceledInstallAppStoreApp,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Logic Pro",
        software_display_name: "Logic Pro (approved)",
        host_display_name: "Foo Host",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText("Logic Pro (approved)")).toBeInTheDocument();
    expect(screen.queryByText("Logic Pro")).toBeNull();
  });

  it("shows software_display_name over software_title for edited_app_store_app", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedAppStoreApp,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Logic Pro",
        software_display_name: "Logic Pro (approved)",
        platform: "darwin",
        fleet_name: "Workstations",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText("Logic Pro (approved)")).toBeInTheDocument();
    expect(screen.queryByText("Logic Pro")).toBeNull();
  });

  it("shows software_display_name over software_title for deleted_app_store_app", () => {
    const activity = createMockActivity({
      type: ActivityType.DeletedAppStoreApp,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Logic Pro",
        software_display_name: "Logic Pro (approved)",
        platform: "darwin",
        fleet_name: "Workstations",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText("Logic Pro (approved)")).toBeInTheDocument();
    expect(screen.queryByText("Logic Pro")).toBeNull();
  });

  it("shows software_display_name over software_title for canceled_setup_experience", () => {
    const activity = createMockActivity({
      type: ActivityType.CanceledSetupExperience,
      actor_full_name: "Test Admin",
      details: {
        software_title: "Firefox",
        software_display_name: "Mozilla Firefox (managed)",
        host_display_name: "Foo Host",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText("Mozilla Firefox (managed)")).toBeInTheDocument();
    expect(screen.queryByText("Firefox")).toBeNull();
  });

  it("renders script package ran status in InstalledSoftware activity", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledSoftware,
      actor_full_name: "Script Admin",
      details: {
        software_title: "Script-only Software",
        source: "sh_packages",
        status: "installed",
        software_package: "myscript.sh",
        host_display_name: "Example Host",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText(/ran/i)).toBeInTheDocument(); // For status: "installed"
    expect(screen.getByText("Script-only Software")).toBeInTheDocument();
  });

  it("renders script package pending run status in InstalledSoftware activity", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledSoftware,
      actor_full_name: "Script Admin",
      details: {
        software_title: "Script-only Software",
        source: "sh_packages",
        status: "pending_install",
        software_package: "myscript.sh",
        host_display_name: "Example Host",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText(/told Fleet to run/i)).toBeInTheDocument(); // For status: "pending_install"
    expect(screen.getByText("Script-only Software")).toBeInTheDocument();
  });

  it("renders script package failed run status in InstalledSoftware activity", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledSoftware,
      actor_full_name: "Script Admin",
      details: {
        software_title: "Script-only Software",
        source: "ps1_packages", // Other script package source
        status: "failed_install",
        software_package: "myscript.ps1",
        host_display_name: "Example Host",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText(/failed to run/i)).toBeInTheDocument(); // For status: "failed_install"
    expect(screen.getByText("Script-only Software")).toBeInTheDocument();
  });

  it("renders skipped copy when the app was open", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledSoftware,
      actor_full_name: "Fleet",
      fleet_initiated: true,
      details: {
        software_title: "Firefox",
        software_package: "Firefox.pkg",
        host_display_name: "Work Mac",
        source: "apps",
        status: "failed_install",
        skipped_install: true,
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText(/skipped install of/)).toBeInTheDocument();
    expect(screen.getByText("Firefox")).toBeInTheDocument();
    expect(screen.getByText("Work Mac")).toBeInTheDocument();
    expect(screen.queryByText(/failed to install/)).not.toBeInTheDocument();
  });

  it("keeps generic failed-install copy when the app-open flag is absent", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledSoftware,
      actor_full_name: "Fleet",
      fleet_initiated: true,
      details: {
        software_title: "Firefox",
        software_package: "Firefox.pkg",
        host_display_name: "Work Mac",
        source: "apps",
        status: "failed_install",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText(/failed to install/)).toBeInTheDocument();
    expect(screen.queryByText(/skipped install/)).not.toBeInTheDocument();
  });

  it("renders py script package ran status in InstalledSoftware activity", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledSoftware,
      actor_full_name: "Script Admin",
      details: {
        software_title: "Python Script Software",
        source: "py_packages",
        status: "installed",
        software_package: "install.py",
        host_display_name: "Example Host",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText(/ran/i)).toBeInTheDocument();
    expect(screen.getByText("Python Script Software")).toBeInTheDocument();
  });

  it("renders py script package pending run status in InstalledSoftware activity", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledSoftware,
      actor_full_name: "Script Admin",
      details: {
        software_title: "Python Script Software",
        source: "py_packages",
        status: "pending_install",
        software_package: "install.py",
        host_display_name: "Example Host",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText(/told Fleet to run/i)).toBeInTheDocument();
    expect(screen.getByText("Python Script Software")).toBeInTheDocument();
  });

  it("renders py script package failed run status in InstalledSoftware activity", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledSoftware,
      actor_full_name: "Script Admin",
      details: {
        software_title: "Python Script Software",
        source: "py_packages",
        status: "failed_install",
        software_package: "install.py",
        host_display_name: "Example Host",
      },
    });

    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText(/failed to run/i)).toBeInTheDocument();
    expect(screen.getByText("Python Script Software")).toBeInTheDocument();
  });

  it("renders addedNdesScepProxy activity correctly", () => {
    const activity = createMockActivity({
      type: ActivityType.AddedNdesScepProxy,
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier={false} />);

    expect(screen.getByText(/Test User/)).toBeInTheDocument();
    expect(
      screen.getByText(/added a certificate authority/)
    ).toBeInTheDocument();
    expect(screen.getByText(/NDES/)).toBeInTheDocument();
  });

  it("renders editedNdesScepProxy activity correctly", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedNdesScepProxy,
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier={false} />);

    expect(screen.getByText(/Test User/)).toBeInTheDocument();
    expect(
      screen.getByText(/edited a certificate authority/)
    ).toBeInTheDocument();
    expect(screen.getByText(/NDES/)).toBeInTheDocument();
  });

  it("renders deletedNdesScepProxy activity correctly", () => {
    const activity = createMockActivity({
      type: ActivityType.DeletedNdesScepProxy,
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier={false} />);

    expect(screen.getByText(/Test User/)).toBeInTheDocument();
    expect(
      screen.getByText(/deleted a certificate authority/)
    ).toBeInTheDocument();
    expect(screen.getByText(/NDES/)).toBeInTheDocument();
  });

  it.each([
    [ActivityType.AddedGoogleCAS, /added a certificate authority/],
    [ActivityType.EditedGoogleCAS, /edited a certificate authority/],
    [ActivityType.DeletedGoogleCAS, /deleted a certificate authority/],
  ])("renders %s activity with the CA's name", (type, text) => {
    const activity = createMockActivity({
      type,
      details: { name: "GOOGLE_WIFI" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText(text)).toBeInTheDocument();
    expect(screen.getByText("GOOGLE_WIFI")).toBeInTheDocument();
  });

  it("renders addedCustomScepProxy activity correctly", () => {
    const activity = createMockActivity({
      type: ActivityType.AddedCustomScepProxy,
      details: {
        name: "CUSTOM_SCEP_TEST",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier={false} />);

    expect(screen.getByText(/Test User/)).toBeInTheDocument();
    expect(
      screen.getByText(/added a certificate authority/)
    ).toBeInTheDocument();
    expect(screen.getByText(/CUSTOM_SCEP_TEST/)).toBeInTheDocument();
  });

  it("renders editedCustomScepProxy activity correctly", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedCustomScepProxy,
      details: {
        name: "CUSTOM_SCEP_TEST",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier={false} />);

    expect(screen.getByText(/Test User/)).toBeInTheDocument();
    expect(
      screen.getByText(/edited a certificate authority/)
    ).toBeInTheDocument();
    expect(screen.getByText(/CUSTOM_SCEP_TEST/)).toBeInTheDocument();
  });

  it("renders deletedCustomScepProxy activity correctly", () => {
    const activity = createMockActivity({
      type: ActivityType.DeletedCustomScepProxy,
      details: {
        name: "CUSTOM_SCEP_TEST",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier={false} />);

    expect(screen.getByText(/Test User/)).toBeInTheDocument();
    expect(
      screen.getByText(/deleted a certificate authority/)
    ).toBeInTheDocument();
    expect(screen.getByText(/CUSTOM_SCEP_TEST/)).toBeInTheDocument();
  });

  it("renders addedDigicert activity correctly", () => {
    const activity = createMockActivity({
      type: ActivityType.AddedDigicert,
      details: {
        name: "DIGICERT_TEST",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier={false} />);

    expect(screen.getByText(/Test User/)).toBeInTheDocument();
    expect(
      screen.getByText(/added a certificate authority/)
    ).toBeInTheDocument();
    expect(screen.getByText(/DIGICERT_TEST/)).toBeInTheDocument();
  });

  it("renders editedDigicert activity correctly", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedDigicert,
      details: {
        name: "DIGICERT_TEST",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier={false} />);

    expect(screen.getByText(/Test User/)).toBeInTheDocument();
    expect(
      screen.getByText(/edited a certificate authority/)
    ).toBeInTheDocument();
    expect(screen.getByText(/DIGICERT_TEST/)).toBeInTheDocument();
  });

  it("renders deletedDigicert activity correctly", () => {
    const activity = createMockActivity({
      type: ActivityType.DeletedDigicert,
      details: {
        name: "DIGICERT_TEST",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier={false} />);

    expect(screen.getByText(/Test User/)).toBeInTheDocument();
    expect(
      screen.getByText(/deleted a certificate authority/)
    ).toBeInTheDocument();
    expect(screen.getByText(/DIGICERT_TEST/)).toBeInTheDocument();
  });

  it.each([
    [ActivityType.AddedEJBCA, /added a certificate authority/],
    [ActivityType.EditedEJBCA, /edited a certificate authority/],
    [ActivityType.DeletedEJBCA, /deleted a certificate authority/],
  ])("renders %s activity correctly", (type, text) => {
    const activity = createMockActivity({
      type,
      details: { name: "EJBCA_TEST" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier={false} />);

    expect(screen.getByText(/Test User/)).toBeInTheDocument();
    expect(screen.getByText(text)).toBeInTheDocument();
    expect(screen.getByText(/EJBCA_TEST/)).toBeInTheDocument();
  });

  it("renders addedHydrant activity correctly", () => {
    const activity = createMockActivity({
      type: ActivityType.AddedHydrant,
      details: {
        name: "HYDRANT_TEST",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier={false} />);

    expect(screen.getByText(/Test User/)).toBeInTheDocument();
    expect(
      screen.getByText(/added a certificate authority/)
    ).toBeInTheDocument();
    expect(screen.getByText(/HYDRANT_TEST/)).toBeInTheDocument();
  });

  it("renders editedHydrant activity correctly", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedHydrant,
      details: {
        name: "HYDRANT_TEST",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier={false} />);

    expect(screen.getByText(/Test User/)).toBeInTheDocument();
    expect(
      screen.getByText(/edited a certificate authority/)
    ).toBeInTheDocument();
    expect(screen.getByText(/HYDRANT_TEST/)).toBeInTheDocument();
  });

  it("renders deletedHydrant activity correctly", () => {
    const activity = createMockActivity({
      type: ActivityType.DeletedHydrant,
      details: {
        name: "HYDRANT_TEST",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier={false} />);

    expect(screen.getByText(/Test User/)).toBeInTheDocument();
    expect(
      screen.getByText(/deleted a certificate authority/)
    ).toBeInTheDocument();
    expect(screen.getByText(/HYDRANT_TEST/)).toBeInTheDocument();
  });

  it("renders an mdm unenroll activity with an actor name for ios, ipados, and android devices", () => {
    const activity = createMockActivity({
      type: ActivityType.MdmUnenrolled,
      actor_full_name: "Test User",
      details: {
        platform: "ios",
        host_display_name: "Test Host",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText(/Test User/)).toBeInTheDocument();
    expect(screen.getByText(/told Fleet to unenroll/)).toBeInTheDocument();
    expect(screen.getByText(/Test Host/)).toBeInTheDocument();
  });

  it("renders an mdm unenroll activity with no actor name for ios, ipados, and android devices", () => {
    const activity = createMockActivity({
      type: ActivityType.MdmUnenrolled,
      actor_full_name: undefined,
      details: {
        platform: "ios",
        host_display_name: "Test Host",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText(/Test Host/)).toBeInTheDocument();
    expect(screen.getByText(/is unenrolled from Fleet/)).toBeInTheDocument();
  });
  it("renders an editedSetupExperienceSoftware type activity for a team", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedSetupExperienceSoftware,
      details: {
        platform: "darwin", // macOS
        fleet_name: "Bears",
        fleet_id: 1,
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(
      screen.getByText(
        /edited setup experience software for macOS hosts that enroll to the/i
      )
    ).toBeInTheDocument();
    expect(screen.getByText(/Bears/i)).toBeInTheDocument();
    expect(screen.getByText(/fleet/i)).toBeInTheDocument();
  });
  it("renders a createdSetupExperienceScript type activity for a fleet", () => {
    const activity = createMockActivity({
      type: ActivityType.CreatedSetupExperienceScript,
      details: {
        script_name: "set-timezones.sh",
        fleet_name: "Bears",
        fleet_id: 1,
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(
      screen.getByText(/added setup experience script/i)
    ).toBeInTheDocument();
    expect(screen.getByText(/set-timezones.sh/i)).toBeInTheDocument();
    expect(screen.getByText(/Bears/i)).toBeInTheDocument();
  });
  it("renders a deletedSetupExperienceScript type activity for unassigned hosts", () => {
    const activity = createMockActivity({
      type: ActivityType.DeletedSetupExperienceScript,
      details: {
        script_name: "set-timezones.sh",
        fleet_name: null,
        fleet_id: null,
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(
      screen.getByText(/deleted setup experience script/i)
    ).toBeInTheDocument();
    expect(screen.getByText(/set-timezones.sh/i)).toBeInTheDocument();
    expect(screen.getByText(/unassigned/i)).toBeInTheDocument();
  });
  it("renders an enabledMacosUpdateNewHosts activity for a team", () => {
    const activity = createMockActivity({
      type: ActivityType.EnabledMacosUpdateNewHosts,
      details: {
        fleet_name: "Lions",
        fleet_id: 1,
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(
      screen.getByText(/enabled OS updates for all new/i)
    ).toBeInTheDocument();
    expect(screen.getByText(/macOS/i)).toBeInTheDocument();
    expect(screen.getByText(/Lions/i)).toBeInTheDocument();
    expect(screen.getByText(/fleet/i)).toBeInTheDocument();
  });
  it("renders a disabledMacosUpdateNewHosts activity for a team", () => {
    const activity = createMockActivity({
      type: ActivityType.DisabledMacosUpdateNewHosts,
      details: {
        fleet_name: "Lions",
        fleet_id: 1,
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(
      screen.getByText(/disabled updates for all new/i)
    ).toBeInTheDocument();
    expect(screen.getByText(/macOS/i)).toBeInTheDocument();
    expect(screen.getByText(/Lions/i)).toBeInTheDocument();
    expect(screen.getByText(/fleet/i)).toBeInTheDocument();
  });

  it("renders an enabled_gitops_exception activity", () => {
    const activity = createMockActivity({
      type: ActivityType.EnabledGitOpsException,
      details: { exception: "labels" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(
      screen.getByText("enabled the labels exception for GitOps.")
    ).toBeInTheDocument();
  });

  it("renders a disabled_gitops_exception activity", () => {
    const activity = createMockActivity({
      type: ActivityType.DisabledGitOpsException,
      details: { exception: "software" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(
      screen.getByText("disabled the software exception for GitOps.")
    ).toBeInTheDocument();
  });

  it("renders a created_label activity for a global label", () => {
    const activity = createMockActivity({
      type: ActivityType.CreatedLabel,
      details: { label_id: 1, label_name: "Workstations" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText("created a label .")).toBeInTheDocument();
    expect(screen.getByText("Workstations")).toBeInTheDocument();
  });

  it("renders an edited_label activity scoped to a fleet", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedLabel,
      details: {
        label_id: 1,
        label_name: "Workstations",
        fleet_id: 5,
        fleet_name: "Engineering",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(
      screen.getByText("edited the label on the fleet.")
    ).toBeInTheDocument();
    expect(screen.getByText("Workstations")).toBeInTheDocument();
    expect(screen.getByText("Engineering")).toBeInTheDocument();
  });

  it("renders a deleted_label activity for a global label", () => {
    const activity = createMockActivity({
      type: ActivityType.DeletedLabel,
      details: { label_id: 1, label_name: "Workstations" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText("deleted the label .")).toBeInTheDocument();
    expect(screen.getByText("Workstations")).toBeInTheDocument();
  });

  it("renders an added_label_to_host activity", () => {
    const activity = createMockActivity({
      type: ActivityType.AddedLabelToHost,
      details: {
        host_id: 1,
        host_display_name: "Anna's MacBook Pro",
        label_id: 2,
        label_name: "Workstations",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText("added the label to .")).toBeInTheDocument();
    expect(screen.getByText("Workstations")).toBeInTheDocument();
    expect(screen.getByText("Anna's MacBook Pro")).toBeInTheDocument();
  });

  it("renders a removed_label_from_host activity", () => {
    const activity = createMockActivity({
      type: ActivityType.RemovedLabelFromHost,
      details: {
        host_id: 1,
        host_display_name: "Anna's MacBook Pro",
        label_id: 2,
        label_name: "Workstations",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);
    expect(screen.getByText("removed the label from .")).toBeInTheDocument();
    expect(screen.getByText("Workstations")).toBeInTheDocument();
    expect(screen.getByText("Anna's MacBook Pro")).toBeInTheDocument();
  });

  it.each([
    [ActivityType.AddedSelfServiceCategory, "added", "to"],
    [ActivityType.EditedSelfServiceCategory, "edited", "in"],
    [ActivityType.DeletedSelfServiceCategory, "deleted", "from"],
  ] as const)(
    "renders a %s activity with the category and fleet names",
    (type, action, preposition) => {
      const activity = createMockActivity({
        type,
        actor_full_name: "E2E",
        details: {
          self_service_category_name: "🛠️ Utilities",
          fleet_name: "qa-fma-gitops-1028",
        },
      });
      const { container } = render(
        <GlobalActivityItem activity={activity} isPremiumTier />
      );

      expect(container).toHaveTextContent(
        `E2E ${action} 🛠️ Utilities self-service category ${preposition} the qa-fma-gitops-1028 fleet.`
      );
    }
  );

  it("renders an un-scoped installed_all_self_service_software activity", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledAllSelfServiceSoftware,
      actor_full_name: "Test User",
      details: {},
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("End user")).toBeInTheDocument();
    expect(
      screen.getByText(/installed all the software in self service/i)
    ).toBeInTheDocument();
    // The actor is dropped in favor of "End user".
    expect(screen.queryByText("Test User")).not.toBeInTheDocument();
  });

  it("renders a category-scoped installed_all_self_service_software activity", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledAllSelfServiceSoftware,
      details: { self_service_category_name: "Productivity" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText("End user")).toBeInTheDocument();
    expect(screen.getByText("Install all")).toBeInTheDocument();
    expect(screen.getByText("Productivity")).toBeInTheDocument();
    expect(screen.getByText(/in the self-service/i)).toBeInTheDocument();
  });

  it("treats a null category the same as un-scoped (installed_all_self_service_software)", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledAllSelfServiceSoftware,
      details: { self_service_category_name: null },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText(/installed all the software in self service/i)
    ).toBeInTheDocument();
  });

  it("renders a ran_custom_mdm_command activity with a command name", () => {
    const activity = createMockActivity({
      type: ActivityType.RanCustomMdmCommand,
      details: {
        request_type: "./Device/Vendor/MSFT/DMClient/Provider/DEMO/EntDMID",
        host_display_name: "Huck's MacBook Pro",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText(".../EntDMID")).toBeInTheDocument();
    expect(screen.getByText("Huck's MacBook Pro")).toBeInTheDocument();
  });

  it("renders a ran_custom_mdm_command activity without a command name", () => {
    const activity = createMockActivity({
      type: ActivityType.RanCustomMdmCommand,
      details: { host_display_name: "Huck's MacBook Pro" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText(/a custom MDM command/i)).toBeInTheDocument();
    expect(screen.getByText("Huck's MacBook Pro")).toBeInTheDocument();
  });

  it("renders a created_custom_host_vital activity", () => {
    const activity = createMockActivity({
      type: ActivityType.CreatedCustomHostVital,
      details: { custom_host_vital_id: 1, custom_host_vital_name: "Function" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("created a custom host vital", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("Function")).toBeInTheDocument();
  });

  it("renders an edited_custom_host_vital activity", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedCustomHostVital,
      details: { custom_host_vital_id: 1, custom_host_vital_name: "Asset tag" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("edited custom host vital", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("Asset tag")).toBeInTheDocument();
  });

  it.each([
    ["fleet", "changed the AI provider to Fleet's built-in AI."],
    ["anthropic", "changed the AI provider to Anthropic."],
    ["openai", "changed the AI provider to OpenAI."],
  ])("renders a changed_ai_provider activity for %s", (provider, want) => {
    const activity = createMockActivity({
      type: ActivityType.ChangedAIProvider,
      details: { provider },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(screen.getByText(want, { exact: false })).toBeInTheDocument();
  });

  it("renders an edited_custom_ai_provider activity", () => {
    const activity = createMockActivity({
      type: ActivityType.EditedCustomAIProvider,
      details: { provider: "anthropic" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("edited custom AI settings.", { exact: false })
    ).toBeInTheDocument();
  });

  it("renders a deleted_custom_host_vital activity", () => {
    const activity = createMockActivity({
      type: ActivityType.DeletedCustomHostVital,
      details: { custom_host_vital_id: 1, custom_host_vital_name: "Asset tag" },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("deleted custom host vital", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("Asset tag")).toBeInTheDocument();
  });

  describe("notified_end_user_before_patching activity", () => {
    it("renders a single-app success sentence with 1 hour and a bold host + title", () => {
      const activity = createMockActivity({
        type: ActivityType.NotifiedEndUserBeforePatching,
        fleet_initiated: true,
        details: {
          host_display_name: "John's MacBook Pro",
          software_titles: ["1Password"],
          status: "success",
          time_before: 3600,
        },
      });
      const { container } = render(
        <GlobalActivityItem activity={activity} isPremiumTier />
      );

      expect(container.textContent).toContain(
        "notified end user 1 hour before patching 1Password on John's MacBook Pro."
      );
      // Bold: software title + host name.
      const bolds = Array.from(container.querySelectorAll("strong")).map(
        (el) => el.textContent
      );
      expect(bolds).toEqual(
        expect.arrayContaining(["1Password", "John's MacBook Pro"])
      );
    });

    it("renders three apps with Oxford comma", () => {
      const activity = createMockActivity({
        type: ActivityType.NotifiedEndUserBeforePatching,
        fleet_initiated: true,
        details: {
          host_display_name: "John's MacBook Pro",
          software_titles: ["1Password", "Slack", "Docker Desktop"],
          status: "success",
          time_before: 3600,
        },
      });
      const { container } = render(
        <GlobalActivityItem activity={activity} isPremiumTier />
      );

      expect(container.textContent).toContain(
        "1Password, Slack, and Docker Desktop on John's MacBook Pro."
      );
    });

    it("truncates past four apps with ', and N more apps'", () => {
      const activity = createMockActivity({
        type: ActivityType.NotifiedEndUserBeforePatching,
        fleet_initiated: true,
        details: {
          host_display_name: "John's MacBook Pro",
          software_titles: [
            "1Password",
            "Slack",
            "Docker Desktop",
            "Zoom",
            "Chrome",
          ],
          status: "success",
          time_before: 3600,
        },
      });
      const { container } = render(
        <GlobalActivityItem activity={activity} isPremiumTier />
      );

      expect(container.textContent).toContain(
        "1Password, Slack, Docker Desktop, and 2 more apps"
      );
    });

    it("lists the fourth app inline instead of using '1 more app'", () => {
      const activity = createMockActivity({
        type: ActivityType.NotifiedEndUserBeforePatching,
        fleet_initiated: true,
        details: {
          host_display_name: "John's MacBook Pro",
          software_titles: ["1Password", "Slack", "Docker Desktop", "Zoom"],
          status: "success",
          time_before: 3600,
        },
      });
      const { container } = render(
        <GlobalActivityItem activity={activity} isPremiumTier />
      );

      expect(container.textContent).toContain(
        "1Password, Slack, Docker Desktop, and Zoom"
      );
      expect(container.textContent).not.toMatch(/more app/);
    });

    it("renders 5 minutes for the reminder (time_before: 300)", () => {
      const activity = createMockActivity({
        type: ActivityType.NotifiedEndUserBeforePatching,
        fleet_initiated: true,
        details: {
          host_display_name: "John's MacBook Pro",
          software_titles: ["1Password"],
          status: "success",
          time_before: 300,
        },
      });
      const { container } = render(
        <GlobalActivityItem activity={activity} isPremiumTier />
      );

      expect(container.textContent).toContain(
        "notified end user 5 minutes before patching"
      );
    });

    it("renders the failed-to-notify sentence when status is failed", () => {
      const activity = createMockActivity({
        type: ActivityType.NotifiedEndUserBeforePatching,
        fleet_initiated: true,
        details: {
          host_display_name: "Josh's MacBook Pro",
          software_titles: ["1Password"],
          status: "failed",
          time_before: 3600,
        },
      });
      const { container } = render(
        <GlobalActivityItem activity={activity} isPremiumTier />
      );

      expect(container.textContent).toContain(
        "failed to notify end user 1 hour before patching 1Password on Josh's MacBook Pro."
      );
    });

    it("prefers `software` override over the legacy `software_titles` fallback", () => {
      const activity = createMockActivity({
        type: ActivityType.NotifiedEndUserBeforePatching,
        fleet_initiated: true,
        details: {
          host_display_name: "John's MacBook Pro",
          // Legacy flat list — would be used only if `software` were absent.
          // A regression that swapped the field-selection order would render
          // "1Password" instead of the override "1Password 8".
          software_titles: ["1Password"],
          software: [
            { title: "1Password", title_id: 42, display_name: "1Password 8" },
          ],
          status: "success",
          time_before: 3600,
        },
      });
      const { container } = render(
        <GlobalActivityItem activity={activity} isPremiumTier />
      );

      expect(container.textContent).toContain(
        "notified end user 1 hour before patching 1Password 8 on John's MacBook Pro."
      );
      expect(container.textContent).not.toMatch(/patching 1Password on/);
      const bolds = Array.from(container.querySelectorAll("strong")).map(
        (el) => el.textContent
      );
      expect(bolds).toContain("1Password 8");
      expect(bolds).not.toContain("1Password");
    });

    it("renders a mix of overridden and raw titles when truncating overflow", () => {
      const activity = createMockActivity({
        type: ActivityType.NotifiedEndUserBeforePatching,
        fleet_initiated: true,
        details: {
          host_display_name: "John's MacBook Pro",
          software: [
            { title: "1Password", title_id: 1, display_name: "1Password 8" },
            { title: "Slack", title_id: 2 },
            { title: "Docker Desktop", title_id: 3 },
            { title: "Zoom", title_id: 4 },
            { title: "Chrome", title_id: 5 },
          ],
          status: "success",
          time_before: 3600,
        },
      });
      const { container } = render(
        <GlobalActivityItem activity={activity} isPremiumTier />
      );

      // First inline slot renders the override, not the raw title.
      expect(container.textContent).toContain(
        "1Password 8, Slack, Docker Desktop, and 2 more apps"
      );
      expect(container.textContent).not.toMatch(/1Password,/);
    });
  });

  it("renders a canceled_mdm_command activity", () => {
    const activity = createMockActivity({
      type: ActivityType.CanceledMdmCommand,
      details: {
        command_type: "DeviceLock",
        host_display_name: "Anna's MacBook Pro",
      },
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("canceled the pending", { exact: false })
    ).toBeInTheDocument();
    expect(screen.getByText("DeviceLock")).toBeInTheDocument();
    expect(screen.getByText("Anna's MacBook Pro")).toBeInTheDocument();
  });

  it("renders enabled apple business enrollment activity", () => {
    const activity = createMockActivity({
      type: ActivityType.EnabledAppleBusinessOnlyEnrollment,
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("enabled Apple Business only enrollment", {
        exact: false,
      })
    ).toBeInTheDocument();
  });

  it("renders disabled apple business enrollment activity", () => {
    const activity = createMockActivity({
      type: ActivityType.DisabledAppleBusinessOnlyEnrollment,
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText("disabled Apple Business only enrollment", {
        exact: false,
      })
    ).toBeInTheDocument();
  });

  it("renders enabled android zero-touch only enrollment activity", () => {
    const activity = createMockActivity({
      type: ActivityType.EnabledAndroidZeroTouchOnlyEnrollment,
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText(
        "enabled zero-touch only enrollment for Android hosts.",
        {
          exact: false,
        }
      )
    ).toBeInTheDocument();
  });

  it("renders disabled android zero-touch only enrollment activity", () => {
    const activity = createMockActivity({
      type: ActivityType.DisabledAndroidZeroTouchOnlyEnrollment,
    });
    render(<GlobalActivityItem activity={activity} isPremiumTier />);

    expect(
      screen.getByText(
        "disabled zero-touch only enrollment for Android hosts.",
        { exact: false }
      )
    ).toBeInTheDocument();
  });

  it("renders an 'unbound_host_from_idp_account' type activity", () => {
    const activity = createMockActivity({
      type: ActivityType.UnboundHostFromIdpAccount,
      fleet_initiated: true,
      details: { host_uuid: "host-uuid-1", idp_email: "anna@example.com" },
    });
    const { container } = render(
      <GlobalActivityItem activity={activity} isPremiumTier />
    );

    expect(container).toHaveTextContent(
      "Fleet unlinked host-uuid-1 from the identity provider account anna@example.com."
    );
  });

  describe.each([
    ActivityType.InstalledSoftware,
    ActivityType.UninstalledSoftware,
    ActivityType.InstalledAppStoreApp,
  ])("premium-only install-details gating for %s", (type) => {
    it("hides Show details on Fleet Free", () => {
      const activity = createMockActivity({
        type,
        details: {
          software_title: "Foo Software",
          host_display_name: "Foo Host",
        },
      });
      render(<GlobalActivityItem activity={activity} isPremiumTier={false} />);

      expect(
        screen.queryByRole("button", { name: /show info/i })
      ).not.toBeInTheDocument();
    });

    it("shows Show details on Fleet Premium", () => {
      const activity = createMockActivity({
        type,
        details: {
          software_title: "Foo Software",
          host_display_name: "Foo Host",
        },
      });
      render(<GlobalActivityItem activity={activity} isPremiumTier />);

      expect(
        screen.getByRole("button", { name: /show info/i })
      ).toBeInTheDocument();
    });
  });
});

describe("opt-in configuration profile activities", () => {
  const details = {
    profile_name: "Wi-Fi",
    host_display_name: "Foo Host",
  };

  it("renders an admin install with the actor", () => {
    const activity = createMockActivity({
      type: ActivityType.InstalledOptInConfigurationProfile,
      details: { ...details, self_service: false },
    });
    const { container } = render(
      <GlobalActivityItem activity={activity} isPremiumTier />
    );
    expect(screen.getByText("Test User")).toBeInTheDocument();
    expect(container).toHaveTextContent(
      "Test User installed the opt-in Wi-Fi profile on Foo Host."
    );
  });

  it("renders a self-service uninstall as the end user", () => {
    const activity = createMockActivity({
      type: ActivityType.UninstalledOptInConfigurationProfile,
      details: { ...details, self_service: true },
    });
    const { container } = render(
      <GlobalActivityItem activity={activity} isPremiumTier />
    );
    expect(screen.queryByText("Test User")).not.toBeInTheDocument();
    expect(container).toHaveTextContent(
      "End user uninstalled the opt-in Wi-Fi profile on Foo Host."
    );
  });

  describe("edited_patch_deadline_settings activity", () => {
    it("renders fleet name, Oxford-comma'd day list, and time", () => {
      const activity = createMockActivity({
        type: ActivityType.EditedPatchDeadlineSettings,
        details: {
          fleet_name: "Workstations",
          days: ["monday", "wednesday", "friday"],
          time: "17:00",
        },
      });
      const { container } = render(
        <GlobalActivityItem activity={activity} isPremiumTier />
      );
      expect(container).toHaveTextContent(
        "edited patch deadline for Workstations fleet to Monday, Wednesday, and Friday at 17:00."
      );
    });

    it("falls back to 'Unassigned' when fleet_name is null", () => {
      const activity = createMockActivity({
        type: ActivityType.EditedPatchDeadlineSettings,
        details: {
          fleet_name: null,
          days: ["tuesday"],
          time: "17:00",
        },
      });
      const { container } = render(
        <GlobalActivityItem activity={activity} isPremiumTier />
      );
      expect(container).toHaveTextContent(
        "edited patch deadline for Unassigned to Tuesday at 17:00."
      );
    });

    it("joins two days with 'and' (no Oxford comma)", () => {
      const activity = createMockActivity({
        type: ActivityType.EditedPatchDeadlineSettings,
        details: {
          fleet_name: "Workstations",
          days: ["friday", "tuesday"],
          time: "09:30",
        },
      });
      const { container } = render(
        <GlobalActivityItem activity={activity} isPremiumTier />
      );
      // Sorted Mon-first regardless of input order.
      expect(container).toHaveTextContent("to Tuesday and Friday at 09:30.");
    });

    it("drops unknown weekdays rather than splicing them into the copy", () => {
      // A malformed BE row (should never happen) must not leak "Fooday" into
      // the activity feed. Known days render normally; unknowns are filtered.
      const activity = createMockActivity({
        type: ActivityType.EditedPatchDeadlineSettings,
        details: {
          fleet_name: "Workstations",
          days: ["monday", "fooday", "friday"],
          time: "17:00",
        },
      });
      const { container } = render(
        <GlobalActivityItem activity={activity} isPremiumTier />
      );
      expect(container).toHaveTextContent("to Monday and Friday at 17:00.");
      expect(container).not.toHaveTextContent("Fooday");
    });
  });
});

describe("viewed_host_unlock_pin activity", () => {
  it("renders the actor and the host display name", () => {
    const activity = createMockActivity({
      type: ActivityType.ViewedHostUnlockPin,
      actor_full_name: "Test User",
      details: { host_display_name: "Test Samsung" },
    });
    const { container } = render(
      <GlobalActivityItem activity={activity} isPremiumTier />
    );

    expect(container).toHaveTextContent(
      "Test User viewed the unlock PIN for Test Samsung."
    );
  });
});

describe("ServiceNow integration activities", () => {
  it.each([
    [ActivityType.AddedServiceNowIntegration, "added"],
    [ActivityType.EditedServiceNowIntegration, "edited"],
    [ActivityType.DeletedServiceNowIntegration, "deleted"],
  ])("renders %s with the instance URL without its scheme", (type, verb) => {
    const activity = createMockActivity({
      type,
      actor_full_name: "Test User",
      details: { url: "https://example.service-now.com" },
    });
    const { container } = render(
      <GlobalActivityItem activity={activity} isPremiumTier />
    );

    expect(container).toHaveTextContent(
      `Test User ${verb} the ServiceNow integration (example.service-now.com).`
    );
  });

  it("renders without the URL when the activity has none", () => {
    const activity = createMockActivity({
      type: ActivityType.DeletedServiceNowIntegration,
      actor_full_name: "Test User",
      details: {},
    });
    const { container } = render(
      <GlobalActivityItem activity={activity} isPremiumTier />
    );

    expect(container).toHaveTextContent(
      "Test User deleted the ServiceNow integration."
    );
  });

  it("renders a failed sync from Fleet with details", async () => {
    const error =
      "ServiceNow rejected the API key. Check the key, and that the Table API has an access policy that allows API keys";
    const onDetailsClick = jest.fn();
    const activity = createMockActivity({
      type: ActivityType.FailedServiceNowSync,
      fleet_initiated: true,
      created_at: "2026-01-01T00:00:00Z",
      details: { error },
    });
    const { container } = render(
      <GlobalActivityItem
        activity={activity}
        isPremiumTier
        onDetailsClick={onDetailsClick}
      />
    );

    expect(container).toHaveTextContent(
      "Fleet failed to sync hosts to ServiceNow."
    );
    expect(screen.queryByText(error)).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /show info/i }));
    expect(onDetailsClick).toHaveBeenCalledWith(
      expect.objectContaining({
        type: ActivityType.FailedServiceNowSync,
        created_at: "2026-01-01T00:00:00Z",
        details: expect.objectContaining({ error }),
      })
    );
  });
});
