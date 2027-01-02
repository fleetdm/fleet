package mysql

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/android"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScim(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"ScimUserCreate", testScimUserCreate},
		{"ScimUserCreateValidation", testScimUserCreateValidation},
		{"ScimUserByID", testScimUserByID},
		{"ScimUserByUserName", testScimUserByUserName},
		{"ScimUserFleetUserIDLink", testScimUserFleetUserIDLink},
		{"ScimUserByUserNameOrEmail", testScimUserByUserNameOrEmail},
		{"ScimUserByHostID", testScimUserByHostID},
		{"ScimUserCreateAssociatesAllMatchingHosts", testScimUserCreateAssociatesAllMatchingHosts},
		{"ReplaceScimUser", testReplaceScimUser},
		{"ReplaceScimUserRenameUpdatesHostIdPMapping", testReplaceScimUserRenameUpdatesHostIdPMapping},
		{"ReplaceScimUserRenameResendsIdPUsernameProfiles", testReplaceScimUserRenameResendsIdPUsernameProfiles},
		{"ReplaceScimUserEmails", testReplaceScimUserEmails},
		{"ScimUserCustomAttributes", testScimUserCustomAttributes},
		{"ReplaceScimUserValidation", testScimUserReplaceValidation},
		{"DeleteScimUser", testDeleteScimUser},
		{"ListScimUsers", testListScimUsers},
		{"ScimGroupCreate", testScimGroupCreate},
		{"ScimGroupCreateValidation", testScimGroupCreateValidation},
		{"ScimGroupByID", testScimGroupByID},
		{"ScimGroupByDisplayName", testScimGroupByDisplayName},
		{"ReplaceScimGroup", testReplaceScimGroup},
		{"ApplyScimGroupPatch", testApplyScimGroupPatch},
		{"ApplyScimGroupPatchResendOnRenameWithRemovals", testApplyScimGroupPatchResendOnRenameWithRemovals},
		{"ApplyScimGroupPatchResendSkipsNoOps", testApplyScimGroupPatchResendSkipsNoOps},
		{"ReplaceScimGroupValidation", testScimGroupReplaceValidation},
		{"ScimGroupDisplayNameCollision", testScimGroupDisplayNameCollision},
		{"DeleteScimGroup", testDeleteScimGroup},
		{"ListScimGroups", testListScimGroups},
		{"ScimLastRequest", testScimLastRequest},
		{"ExistingScimUserIDs", testExistingScimUserIDs},
		{"ExistingScimGroupIDs", testExistingScimGroupIDs},
		{"ScimNestedGroups", testScimNestedGroups},
		{"TriggerResendIdPProfiles", testTriggerResendIdPProfiles},
		{"TriggerResendIdPProfilesOnTeam", testTriggerResendIdPProfilesOnTeam},
		{"TriggerResendIdPProfilesOnlyForChangedAttributes", testTriggerResendIdPProfilesOnlyForChangedAttributes},
		{"SetIDPHostDeviceMappingResendsIdPUsernameProfiles", testSetIDPHostDeviceMappingResendsIdPUsernameProfiles},
		{"TriggerResendDigiCertProfiles", testTriggerResendDigiCertProfiles},
		{"TriggerResendCertTemplatesAndAppConfigs", testTriggerResendCertTemplatesAndAppConfigs},
		{"SetOrUpdateHostSCIMUserMapping", testSetOrUpdateHostSCIMUserMapping},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

func testScimUserCreate(t *testing.T, ds *Datastore) {
	usersToCreate := []fleet.ScimUser{
		{
			UserName:   "user1",
			ExternalID: nil,
			GivenName:  nil,
			FamilyName: nil,
			Active:     nil,
			Emails:     []fleet.ScimUserEmail{},
			Department: nil,
		},
		{
			UserName:   "user2",
			ExternalID: ptr.String("ext-123"),
			GivenName:  ptr.String("John"),
			FamilyName: ptr.String("Doe"),
			Active:     ptr.Bool(true),
			Emails: []fleet.ScimUserEmail{
				{
					Email:   "john.doe@example.com",
					Primary: ptr.Bool(true),
					Type:    ptr.String("work"),
				},
			},
			Department: ptr.String(""),
		},
		{
			UserName:   "user3",
			ExternalID: ptr.String("ext-456"),
			GivenName:  ptr.String("Jane"),
			FamilyName: ptr.String("Smith"),
			Active:     ptr.Bool(true),
			Emails: []fleet.ScimUserEmail{
				{
					Email:   "jane.personal@example.com",
					Primary: ptr.Bool(false),
					Type:    ptr.String("home"),
				},
				{
					Email:   "jane.smith@example.com",
					Primary: ptr.Bool(true),
					Type:    ptr.String("work"),
				},
			},
			Department: ptr.String("Development"),
		},
	}

	for _, u := range usersToCreate {
		var err error
		userCopy := u
		userCopy.ID, err = ds.CreateScimUser(t.Context(), &u)
		assert.Nil(t, err)

		verify, err := ds.ScimUserByUserName(t.Context(), u.UserName)
		assert.Nil(t, err)

		assert.Equal(t, userCopy.ID, verify.ID)
		assert.Equal(t, userCopy.UserName, verify.UserName)
		assert.Equal(t, userCopy.ExternalID, verify.ExternalID)
		assert.Equal(t, userCopy.GivenName, verify.GivenName)
		assert.Equal(t, userCopy.FamilyName, verify.FamilyName)
		assert.Equal(t, userCopy.Active, verify.Active)
		assert.Equal(t, userCopy.Department, verify.Department)
		assert.False(t, verify.UpdatedAt.IsZero(), "UpdatedAt should not be zero")

		// Verify emails
		assert.Equal(t, len(userCopy.Emails), len(verify.Emails))
		for i, email := range userCopy.Emails {
			assert.Equal(t, email.Email, verify.Emails[i].Email)
			assert.Equal(t, email.Primary, verify.Emails[i].Primary)
			assert.Equal(t, email.Type, verify.Emails[i].Type)
			assert.Equal(t, u.ID, verify.Emails[i].ScimUserID)
		}
	}
}

// testScimNestedGroups verifies that nested SCIM group membership (as provisioned
// by Entra ID via group-type members) is stored and expanded transitively: a user
// who is a direct member of a child group is an effective member of every ancestor
// group.
func testScimNestedGroups(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Create a user who will be a direct member of the leaf/child group.
	user := fleet.ScimUser{UserName: "nested-user", Emails: []fleet.ScimUserEmail{}}
	userID, err := ds.CreateScimUser(ctx, &user)
	require.NoError(t, err)

	// child group directly contains the user.
	child := &fleet.ScimGroup{DisplayName: "Frontend B", ScimUsers: []uint{userID}}
	childID, err := ds.CreateScimGroup(ctx, child)
	require.NoError(t, err)

	// parent group contains the child group as a nested (group-type) member.
	parent := &fleet.ScimGroup{DisplayName: "Engineering B", ChildGroups: []uint{childID}}
	parentID, err := ds.CreateScimGroup(ctx, parent)
	require.NoError(t, err)

	// ScimGroupByID round-trips the nested child edge and does not confuse it with
	// a user member.
	gotParent, err := ds.ScimGroupByID(ctx, parentID, false)
	require.NoError(t, err)
	require.Empty(t, gotParent.ScimUsers)
	require.Equal(t, []uint{childID}, gotParent.ChildGroups)

	// The user is an effective member of BOTH the child and the parent group.
	gotUser, err := ds.ScimUserByID(ctx, userID)
	require.NoError(t, err)
	groupIDs := make([]uint, 0, len(gotUser.Groups))
	for _, g := range gotUser.Groups {
		groupIDs = append(groupIDs, g.ID)
	}
	require.ElementsMatch(t, []uint{childID, parentID}, groupIDs)

	// Add a third level: grandparent contains parent. The user should now be an
	// effective member of all three.
	grandparent := &fleet.ScimGroup{DisplayName: "Company B", ChildGroups: []uint{parentID}}
	grandparentID, err := ds.CreateScimGroup(ctx, grandparent)
	require.NoError(t, err)

	gotUser, err = ds.ScimUserByID(ctx, userID)
	require.NoError(t, err)
	groupIDs = groupIDs[:0]
	for _, g := range gotUser.Groups {
		groupIDs = append(groupIDs, g.ID)
	}
	require.ElementsMatch(t, []uint{childID, parentID, grandparentID}, groupIDs)

	// Removing the parent -> child edge via ReplaceScimGroup drops the user's
	// effective membership in parent and grandparent, but keeps the child.
	parent.ChildGroups = []uint{}
	require.NoError(t, ds.ReplaceScimGroup(ctx, parent))

	gotUser, err = ds.ScimUserByID(ctx, userID)
	require.NoError(t, err)
	groupIDs = groupIDs[:0]
	for _, g := range gotUser.Groups {
		groupIDs = append(groupIDs, g.ID)
	}
	require.ElementsMatch(t, []uint{childID}, groupIDs)
}

func testScimUserFleetUserIDLink(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	role := fleet.RoleObserver
	fleetUser, err := ds.NewUser(ctx, &fleet.User{
		Password:   []byte("p4ssw0rd.123"),
		Salt:       "salt",
		Name:       "SCIM Linked",
		Email:      "linked@example.com",
		GlobalRole: &role,
		SSOEnabled: true,
	})
	require.NoError(t, err)

	otherRole := fleet.RoleObserver
	otherFleetUser, err := ds.NewUser(ctx, &fleet.User{
		Password:   []byte("p4ssw0rd.123"),
		Salt:       "salt",
		Name:       "SCIM Other",
		Email:      "other@example.com",
		GlobalRole: &otherRole,
		SSOEnabled: true,
	})
	require.NoError(t, err)

	scimID, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "linked@example.com"})
	require.NoError(t, err)

	// Newly created SCIM user is unlinked.
	got, err := ds.ScimUserByID(ctx, scimID)
	require.NoError(t, err)
	require.Nil(t, got.FleetUserID)

	// Set the link; both accessors load it.
	require.NoError(t, ds.SetScimUserFleetUserID(ctx, scimID, fleetUser.ID))

	got, err = ds.ScimUserByID(ctx, scimID)
	require.NoError(t, err)
	require.NotNil(t, got.FleetUserID)
	require.Equal(t, fleetUser.ID, *got.FleetUserID)

	byName, err := ds.ScimUserByUserName(ctx, "linked@example.com")
	require.NoError(t, err)
	require.NotNil(t, byName.FleetUserID)
	require.Equal(t, fleetUser.ID, *byName.FleetUserID)

	// Set-once: an established link cannot be re-pointed.
	require.NoError(t, ds.SetScimUserFleetUserID(ctx, scimID, otherFleetUser.ID))
	got, err = ds.ScimUserByID(ctx, scimID)
	require.NoError(t, err)
	require.NotNil(t, got.FleetUserID)
	require.Equal(t, fleetUser.ID, *got.FleetUserID, "an established link must not be re-pointed")

	// FK ON DELETE SET NULL: deleting the Fleet user clears the link, after
	// which a new link can be established.
	require.NoError(t, ds.DeleteUser(ctx, fleetUser.ID))
	got, err = ds.ScimUserByID(ctx, scimID)
	require.NoError(t, err)
	require.Nil(t, got.FleetUserID, "FK ON DELETE SET NULL should clear the link")

	require.NoError(t, ds.SetScimUserFleetUserID(ctx, scimID, otherFleetUser.ID))
	got, err = ds.ScimUserByID(ctx, scimID)
	require.NoError(t, err)
	require.NotNil(t, got.FleetUserID)
	require.Equal(t, otherFleetUser.ID, *got.FleetUserID)
}

func testScimUserByID(t *testing.T, ds *Datastore) {
	users := createTestScimUsers(t, ds)

	// Create test groups and associate them with users
	groups := createTestScimGroups(t, ds, []uint{users[0].ID, users[1].ID})

	for _, tt := range users {
		returned, err := ds.ScimUserByID(t.Context(), tt.ID)
		assert.Nil(t, err)
		assert.Equal(t, tt.ID, returned.ID)
		assert.Equal(t, tt.UserName, returned.UserName)
		assert.Equal(t, tt.ExternalID, returned.ExternalID)
		assert.Equal(t, tt.GivenName, returned.GivenName)
		assert.Equal(t, tt.FamilyName, returned.FamilyName)
		assert.Equal(t, tt.Active, returned.Active)
		assert.Equal(t, tt.Department, returned.Department)

		// Verify emails
		assert.Equal(t, len(tt.Emails), len(returned.Emails))
		for i, email := range tt.Emails {
			assert.Equal(t, email.Email, returned.Emails[i].Email)
			assert.Equal(t, email.Primary, returned.Emails[i].Primary)
			assert.Equal(t, email.Type, returned.Emails[i].Type)
			assert.Equal(t, tt.ID, returned.Emails[i].ScimUserID)
		}

		// Verify groups
		// User 0 and 1 should be in groups, User 2 should not be in any group
		if tt.ID == users[0].ID || tt.ID == users[1].ID {
			assert.NotEmpty(t, returned.Groups, "User should have groups")

			// Check if the user is in the expected groups
			var foundInGroups bool
			for _, group := range groups {
				for _, userID := range group.ScimUsers {
					if userID == tt.ID {
						foundInGroups = true

						// Verify the group is in the user's Groups field
						var foundGroup bool
						for _, userGroup := range returned.Groups {
							if userGroup.ID == group.ID {
								foundGroup = true
								assert.Equal(t, group.DisplayName, userGroup.DisplayName, "Group display name should match")
								break
							}
						}
						assert.True(t, foundGroup, "User's Groups field should contain the group")
						break
					}
				}
				if foundInGroups {
					break
				}
			}
			assert.True(t, foundInGroups, "User should be found in at least one group")
		} else {
			assert.Empty(t, returned.Groups, "User should not have any groups")
		}
	}

	// test missing user
	_, err := ds.ScimUserByID(t.Context(), 10000000000)
	assert.True(t, fleet.IsNotFound(err))
}

func testScimUserByUserName(t *testing.T, ds *Datastore) {
	users := createTestScimUsers(t, ds)

	// Create test groups and associate them with users
	groups := createTestScimGroups(t, ds, []uint{users[0].ID, users[1].ID})

	for _, tt := range users {
		returned, err := ds.ScimUserByUserName(t.Context(), tt.UserName)
		assert.Nil(t, err)
		assert.Equal(t, tt.ID, returned.ID)
		assert.Equal(t, tt.UserName, returned.UserName)
		assert.Equal(t, tt.ExternalID, returned.ExternalID)
		assert.Equal(t, tt.GivenName, returned.GivenName)
		assert.Equal(t, tt.FamilyName, returned.FamilyName)
		assert.Equal(t, tt.Active, returned.Active)
		assert.Equal(t, tt.Department, returned.Department)
		assert.False(t, returned.UpdatedAt.IsZero(), "UpdatedAt should not be zero")

		// Verify emails
		assert.Equal(t, len(tt.Emails), len(returned.Emails))
		for i, email := range tt.Emails {
			assert.Equal(t, email.Email, returned.Emails[i].Email)
			assert.Equal(t, email.Primary, returned.Emails[i].Primary)
			assert.Equal(t, email.Type, returned.Emails[i].Type)
			assert.Equal(t, tt.ID, returned.Emails[i].ScimUserID)
		}

		// Verify groups
		// User 0 and 1 should be in groups, User 2 should not be in any group
		if tt.ID == users[0].ID || tt.ID == users[1].ID {
			assert.NotEmpty(t, returned.Groups, "User should have groups")

			// Check if the user is in the expected groups
			var foundInGroups bool
			for _, group := range groups {
				for _, userID := range group.ScimUsers {
					if userID == tt.ID {
						foundInGroups = true

						// Verify the group is in the user's Groups field
						var foundGroup bool
						for _, userGroup := range returned.Groups {
							if userGroup.ID == group.ID {
								foundGroup = true
								assert.Equal(t, group.DisplayName, userGroup.DisplayName, "Group display name should match")
								break
							}
						}
						assert.True(t, foundGroup, "User's Groups field should contain the group")
						break
					}
				}
				if foundInGroups {
					break
				}
			}
			assert.True(t, foundInGroups, "User should be found in at least one group")
		} else {
			assert.Empty(t, returned.Groups, "User should not have any groups")
		}
	}

	// test missing user
	_, err := ds.ScimUserByUserName(t.Context(), "nonexistent-user")
	assert.NotNil(t, err)
}

func createTestScimUsers(t *testing.T, ds *Datastore) []*fleet.ScimUser {
	createUsers := []fleet.ScimUser{
		{
			UserName:   "test-user1",
			ExternalID: ptr.String("ext-test-123"),
			GivenName:  ptr.String("Test"),
			FamilyName: ptr.String("User"),
			Active:     ptr.Bool(true),
			Emails: []fleet.ScimUserEmail{
				{
					Email:   "test.user@example.com",
					Primary: ptr.Bool(true),
					Type:    ptr.String("work"),
				},
			},
			Department: nil,
		},
		{
			UserName:   "test-user2",
			ExternalID: ptr.String("ext-test-456"),
			GivenName:  ptr.String("Another"),
			FamilyName: ptr.String("User"),
			Active:     ptr.Bool(true),
			Emails: []fleet.ScimUserEmail{
				{
					Email:   "another.personal@example.com",
					Primary: ptr.Bool(false),
					Type:    ptr.String("home"),
				},
				{
					Email:   "another.user@example.com",
					Primary: ptr.Bool(true),
					Type:    ptr.String("work"),
				},
			},
			Department: ptr.String("QA"),
		},
	}

	var users []*fleet.ScimUser
	for _, u := range createUsers {
		var err error
		u.ID, err = ds.CreateScimUser(t.Context(), &u)
		require.Nil(t, err)
		users = append(users, &u)
	}
	return users
}

func testReplaceScimUser(t *testing.T, ds *Datastore) {
	// Create a test user
	user := fleet.ScimUser{
		UserName:   "replace-test-user",
		ExternalID: ptr.String("ext-replace-123"),
		GivenName:  ptr.String("Original"),
		FamilyName: ptr.String("User"),
		Active:     ptr.Bool(true),
		Emails: []fleet.ScimUserEmail{
			{
				Email:   "original.user@example.com",
				Primary: ptr.Bool(true),
				Type:    ptr.String("work"),
			},
		},
	}

	var err error
	user.ID, err = ds.CreateScimUser(t.Context(), &user)
	require.Nil(t, err)

	// Create a test group and associate it with the user
	group := fleet.ScimGroup{
		DisplayName: "Test Group for User",
		ExternalID:  ptr.String("ext-group-for-user"),
		ScimUsers:   []uint{user.ID},
	}
	group.ID, err = ds.CreateScimGroup(t.Context(), &group)
	require.NoError(t, err)

	// Verify the user was created correctly and has the group
	createdUser, err := ds.ScimUserByID(t.Context(), user.ID)
	require.Nil(t, err)
	assert.Equal(t, user.UserName, createdUser.UserName)
	assert.Equal(t, user.ExternalID, createdUser.ExternalID)
	assert.Equal(t, user.GivenName, createdUser.GivenName)
	assert.Equal(t, user.FamilyName, createdUser.FamilyName)
	assert.Equal(t, user.Active, createdUser.Active)
	assert.Equal(t, 1, len(createdUser.Emails))
	assert.Equal(t, "original.user@example.com", createdUser.Emails[0].Email)

	// Verify the user has the group
	require.Len(t, createdUser.Groups, 1)
	assert.Equal(t, fleet.ScimUserGroup{ID: group.ID, DisplayName: group.DisplayName}, createdUser.Groups[0])

	// Modify the user and attempt to modify the Groups field
	updatedUser := fleet.ScimUser{
		ID:         user.ID,
		UserName:   "replace-test-user",           // Same username
		ExternalID: ptr.String("ext-replace-456"), // Changed external ID
		GivenName:  ptr.String("Updated"),         // Changed given name
		FamilyName: ptr.String("User"),            // Same family name
		Active:     ptr.Bool(false),               // Changed active status
		Emails: []fleet.ScimUserEmail{ // Changed emails
			{
				Email:   "updated.user@example.com",
				Primary: ptr.Bool(true),
				Type:    ptr.String("work"),
			},
			{
				Email:   "personal.user@example.com",
				Primary: ptr.Bool(false),
				Type:    ptr.String("home"),
			},
		},
		Groups: []fleet.ScimUserGroup{{ID: 999, DisplayName: "Ignored Group"}}, // Attempt to modify Groups (should be ignored)
	}

	// Replace the user
	_, err = ds.ReplaceScimUser(t.Context(), &updatedUser)
	require.Nil(t, err)

	// Verify the user was updated correctly
	replacedUser, err := ds.ScimUserByID(t.Context(), user.ID)
	require.Nil(t, err)
	assert.Equal(t, updatedUser.UserName, replacedUser.UserName)
	assert.Equal(t, updatedUser.ExternalID, replacedUser.ExternalID)
	assert.Equal(t, updatedUser.GivenName, replacedUser.GivenName)
	assert.Equal(t, updatedUser.FamilyName, replacedUser.FamilyName)
	assert.Equal(t, updatedUser.Active, replacedUser.Active)

	// Verify emails were replaced
	assert.Equal(t, 2, len(replacedUser.Emails))
	assert.Equal(t, "personal.user@example.com", replacedUser.Emails[0].Email) // Alphabetical order
	assert.Equal(t, "updated.user@example.com", replacedUser.Emails[1].Email)

	// Verify that the Groups field was NOT modified (it should still contain the original group)
	require.Len(t, replacedUser.Groups, 1, "Groups field should not be modified by ReplaceScimUser")
	assert.Equal(t, group.ID, replacedUser.Groups[0].ID, "Groups field should still contain the original group ID")
	assert.Equal(t, group.DisplayName, replacedUser.Groups[0].DisplayName, "Groups field should still contain the original group display name")

	// Now remove the user from the group using the group methods
	updatedGroup := fleet.ScimGroup{
		ID:          group.ID,
		DisplayName: group.DisplayName,
		ExternalID:  group.ExternalID,
		ScimUsers:   []uint{}, // Remove the user
	}
	err = ds.ReplaceScimGroup(t.Context(), &updatedGroup)
	require.Nil(t, err)

	// Verify that the user no longer has the group
	userAfterGroupUpdate, err := ds.ScimUserByID(t.Context(), user.ID)
	require.Nil(t, err)
	assert.Empty(t, userAfterGroupUpdate.Groups, "User should no longer have any groups")

	// Test replacing a non-existent user
	nonExistentUser := fleet.ScimUser{
		ID:         99999, // Non-existent ID
		UserName:   "non-existent",
		ExternalID: ptr.String("ext-non-existent"),
		GivenName:  ptr.String("Non"),
		FamilyName: ptr.String("Existent"),
		Active:     ptr.Bool(true),
	}

	_, err = ds.ReplaceScimUser(t.Context(), &nonExistentUser)
	assert.True(t, fleet.IsNotFound(err))
}

func testReplaceScimUserEmails(t *testing.T, ds *Datastore) {
	// Create a test user
	user := fleet.ScimUser{
		UserName:   "email-test-user",
		ExternalID: ptr.String("ext-email-123"),
		GivenName:  ptr.String("Email"),
		FamilyName: ptr.String("Test"),
		Active:     ptr.Bool(true),
		Emails: []fleet.ScimUserEmail{
			{
				Email:   "original.email@example.com",
				Primary: ptr.Bool(true),
				Type:    ptr.String("work"),
			},
		},
	}

	var err error
	user.ID, err = ds.CreateScimUser(t.Context(), &user)
	require.Nil(t, err)

	// Smoke test email optimization - replacing with the same emails should not update emails
	// First, get the current user to have a reference point
	currentUser, err := ds.ScimUserByID(t.Context(), user.ID)
	require.NoError(t, err)

	// Create a copy of the user with the same emails
	sameEmailsUser := fleet.ScimUser{
		ID:         user.ID,
		UserName:   "multi-update@example.com",
		ExternalID: ptr.String("ext-replace-456"),
		GivenName:  ptr.String("Multiple"),
		FamilyName: ptr.String("Updates"),
		Active:     ptr.Bool(true),
		Emails:     currentUser.Emails, // Same emails as current user
	}

	// Replace the user
	_, err = ds.ReplaceScimUser(t.Context(), &sameEmailsUser)
	require.NoError(t, err)

	// Verify the user was updated correctly but emails remain the same
	sameEmailsResult, err := ds.ScimUserByID(t.Context(), user.ID)
	require.NoError(t, err)
	assert.Equal(t, sameEmailsUser.UserName, sameEmailsResult.UserName)
	assert.Equal(t, sameEmailsUser.ExternalID, sameEmailsResult.ExternalID)
	assert.Equal(t, sameEmailsUser.GivenName, sameEmailsResult.GivenName)
	assert.Equal(t, sameEmailsUser.FamilyName, sameEmailsResult.FamilyName)
	assert.Equal(t, sameEmailsUser.Active, sameEmailsResult.Active)

	// Verify emails are the same as before
	assert.Equal(t, len(currentUser.Emails), len(sameEmailsResult.Emails))
	for i := range currentUser.Emails {
		assert.Equal(t, currentUser.Emails[i].Email, sameEmailsResult.Emails[i].Email)
		assert.Equal(t, currentUser.Emails[i].Type, sameEmailsResult.Emails[i].Type)
		assert.Equal(t, currentUser.Emails[i].Primary, sameEmailsResult.Emails[i].Primary)
	}

	// Test validation for multiple primary emails
	multiPrimaryUser := fleet.ScimUser{
		ID:         user.ID,
		UserName:   "multi-primary@example.com",
		ExternalID: ptr.String("ext-multi-primary"),
		GivenName:  ptr.String("Multi"),
		FamilyName: ptr.String("Primary"),
		Active:     ptr.Bool(true),
		Emails: []fleet.ScimUserEmail{
			{
				Email:   "primary1@example.com",
				Primary: ptr.Bool(true), // First primary
				Type:    ptr.String("work"),
			},
			{
				Email:   "primary2@example.com",
				Primary: ptr.Bool(true), // Second primary - should cause validation error
				Type:    ptr.String("home"),
			},
		},
	}

	// This should fail with a validation error
	_, err = ds.ReplaceScimUser(t.Context(), &multiPrimaryUser)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "only one email can be marked as primary")

	// Test email comparison behavior with different combinations of nil/non-nil fields
	// First, create a user with an email that has all fields set
	userWithAllFields := fleet.ScimUser{
		ID:         user.ID,
		UserName:   "all-fields@example.com",
		ExternalID: ptr.String("ext-all-fields"),
		GivenName:  ptr.String("All"),
		FamilyName: ptr.String("Fields"),
		Active:     ptr.Bool(true),
		Emails: []fleet.ScimUserEmail{
			{
				Email:   "all-fields@example.com",
				Primary: ptr.Bool(true),
				Type:    ptr.String("work"),
			},
		},
	}

	_, err = ds.ReplaceScimUser(t.Context(), &userWithAllFields)
	require.NoError(t, err)

	// Now create a user with the same email but with nil Primary field
	userWithNilPrimary := fleet.ScimUser{
		ID:         user.ID,
		UserName:   "all-fields@example.com",
		ExternalID: ptr.String("ext-all-fields"),
		GivenName:  ptr.String("All"),
		FamilyName: ptr.String("Fields"),
		Active:     ptr.Bool(true),
		Emails: []fleet.ScimUserEmail{
			{
				Email:   "all-fields@example.com",
				Primary: nil, // Changed from true to nil
				Type:    ptr.String("work"),
			},
		},
	}

	// This should update the emails since the Primary field changed
	_, err = ds.ReplaceScimUser(t.Context(), &userWithNilPrimary)
	require.NoError(t, err)

	// Verify the email was updated
	var nilPrimaryUser *fleet.ScimUser
	nilPrimaryUser, err = ds.ScimUserByID(t.Context(), user.ID)
	require.NoError(t, err)
	require.Len(t, nilPrimaryUser.Emails, 1)
	assert.Equal(t, "all-fields@example.com", nilPrimaryUser.Emails[0].Email)
	assert.Nil(t, nilPrimaryUser.Emails[0].Primary, "Primary field should be nil")

	// Now create a user with the same email but with nil Type field
	userWithNilType := fleet.ScimUser{
		ID:         user.ID,
		UserName:   "all-fields@example.com",
		ExternalID: ptr.String("ext-all-fields"),
		GivenName:  ptr.String("All"),
		FamilyName: ptr.String("Fields"),
		Active:     ptr.Bool(true),
		Emails: []fleet.ScimUserEmail{
			{
				Email:   "all-fields@example.com",
				Primary: nil,
				Type:    nil, // Changed from "work" to nil
			},
		},
	}

	// This should update the emails since the Type field changed
	_, err = ds.ReplaceScimUser(t.Context(), &userWithNilType)
	require.NoError(t, err)

	// Verify the email was updated
	var nilTypeUser *fleet.ScimUser
	nilTypeUser, err = ds.ScimUserByID(t.Context(), user.ID)
	require.NoError(t, err)
	require.Len(t, nilTypeUser.Emails, 1)
	assert.Equal(t, "all-fields@example.com", nilTypeUser.Emails[0].Email)
	assert.Nil(t, nilTypeUser.Emails[0].Type, "Type field should be nil")
}

func testDeleteScimUser(t *testing.T, ds *Datastore) {
	// Create a test user
	user := fleet.ScimUser{
		UserName:   "delete-test-user",
		ExternalID: ptr.String("ext-delete-123"),
		GivenName:  ptr.String("Delete"),
		FamilyName: ptr.String("User"),
		Active:     ptr.Bool(true),
		Emails: []fleet.ScimUserEmail{
			{
				Email:   "delete.user@example.com",
				Primary: ptr.Bool(true),
				Type:    ptr.String("work"),
			},
		},
	}

	var err error
	user.ID, err = ds.CreateScimUser(t.Context(), &user)
	require.Nil(t, err)

	// Verify the user was created correctly
	createdUser, err := ds.ScimUserByID(t.Context(), user.ID)
	require.Nil(t, err)
	assert.Equal(t, user.UserName, createdUser.UserName)

	// Delete the user
	_, err = ds.DeleteScimUser(t.Context(), user.ID)
	require.NoError(t, err)

	// Verify the user was deleted
	_, err = ds.ScimUserByID(t.Context(), user.ID)
	assert.True(t, fleet.IsNotFound(err))

	// Test deleting a non-existent user
	_, err = ds.DeleteScimUser(t.Context(), 99999) // Non-existent ID
	assert.True(t, fleet.IsNotFound(err))
}

func testListScimUsers(t *testing.T, ds *Datastore) {
	// Create test users with different attributes and emails
	users := []fleet.ScimUser{
		{
			UserName:   "list-test-user1",
			ExternalID: ptr.String("ext-list-123"),
			GivenName:  ptr.String("List"),
			FamilyName: ptr.String("User1"),
			Active:     ptr.Bool(true),
			Emails: []fleet.ScimUserEmail{
				{
					Email:   "list.user1@example.com",
					Primary: ptr.Bool(true),
					Type:    ptr.String("work"),
				},
			},
		},
		{
			UserName:   "list-test-user2",
			ExternalID: ptr.String("ext-list-456"),
			GivenName:  ptr.String("List"),
			FamilyName: ptr.String("User2"),
			Active:     ptr.Bool(true),
			Emails: []fleet.ScimUserEmail{
				{
					Email:   "list.user2@example.com",
					Primary: ptr.Bool(true),
					Type:    ptr.String("work"),
				},
				{
					Email:   "personal.user2@example.com",
					Primary: ptr.Bool(false),
					Type:    ptr.String("home"),
				},
			},
		},
		{
			UserName:   "different-user3",
			ExternalID: ptr.String("ext-list-789"),
			GivenName:  ptr.String("Different"),
			FamilyName: ptr.String("User3"),
			Active:     ptr.Bool(false),
			Emails: []fleet.ScimUserEmail{
				{
					Email:   "different.user3@example.com",
					Primary: ptr.Bool(true),
					Type:    ptr.String("work"),
				},
			},
		},
	}

	// Create the users
	for i := range users {
		var err error
		users[i].ID, err = ds.CreateScimUser(t.Context(), &users[i])
		require.Nil(t, err)
	}

	// Create a group and associate it with the first user
	group := fleet.ScimGroup{
		DisplayName: "Test Group for ListUsers",
		ExternalID:  ptr.String("ext-group-for-list"),
		ScimUsers:   []uint{users[0].ID},
	}
	var err error
	group.ID, err = ds.CreateScimGroup(t.Context(), &group)
	require.NoError(t, err)

	// Test 1: List all users without filters
	allUsers, totalResults, err := ds.ListScimUsers(t.Context(), fleet.ScimUsersListOptions{
		ScimListOptions: fleet.ScimListOptions{
			StartIndex: 1,
			PerPage:    10,
		},
	})
	require.Nil(t, err)
	assert.Equal(t, 3, len(allUsers))
	assert.Equal(t, uint(3), totalResults)

	// Verify that our test users are in the results
	foundUsers := 0
	for _, u := range allUsers {
		for _, testUser := range users {
			if u.ID == testUser.ID {
				foundUsers++
				assert.False(t, u.UpdatedAt.IsZero(), "UpdatedAt should not be zero")

				// Verify Groups field for the first user
				if testUser.ID == users[0].ID {
					require.Len(t, u.Groups, 1, "First user should have exactly one group")
					assert.Equal(t, group.ID, u.Groups[0].ID, "First user should be in the test group")
					assert.Equal(t, group.DisplayName, u.Groups[0].DisplayName, "Group display name should match")
				} else {
					assert.Empty(t, u.Groups, "Other users should not have groups")
				}

				break
			}
		}
	}
	assert.Equal(t, 3, foundUsers)

	// Test 2: Pagination - first page with 2 items
	page1Users, totalPage1, err := ds.ListScimUsers(t.Context(), fleet.ScimUsersListOptions{
		ScimListOptions: fleet.ScimListOptions{
			StartIndex: 1,
			PerPage:    2,
		},
	})
	require.Nil(t, err)
	assert.Equal(t, 2, len(page1Users))
	assert.Equal(t, uint(3), totalPage1) // Total should still be 3

	// Test 3: Pagination - second page with 2 items
	page2Users, totalPage2, err := ds.ListScimUsers(t.Context(), fleet.ScimUsersListOptions{
		ScimListOptions: fleet.ScimListOptions{
			StartIndex: 3, // StartIndex is 1-based, so for the second page with 2 items per page, we start at index 3
			PerPage:    2,
		},
	})
	require.Nil(t, err)
	assert.Equal(t, 1, len(page2Users))
	assert.Equal(t, uint(3), totalPage2) // Total should still be 3

	// Verify that page1 and page2 contain different users
	for _, p1User := range page1Users {
		for _, p2User := range page2Users {
			assert.NotEqual(t, p1User.ID, p2User.ID, "Users should not appear on multiple pages")
		}
	}

	// Test 4: Filter by username
	listUsers, totalListUsers, err := ds.ListScimUsers(t.Context(), fleet.ScimUsersListOptions{
		ScimListOptions: fleet.ScimListOptions{
			StartIndex: 1,
			PerPage:    10,
		},
		UserNameFilter: ptr.String("list-test-user2"),
	})

	require.Nil(t, err)
	require.Len(t, listUsers, 1)
	assert.Equal(t, uint(1), totalListUsers)
	assert.Equal(t, "list-test-user2", listUsers[0].UserName)
	assert.False(t, listUsers[0].UpdatedAt.IsZero(), "UpdatedAt should not be zero")

	// Test 5: Filter by email type and value
	homeEmailUsers, totalHomeEmailUsers, err := ds.ListScimUsers(t.Context(), fleet.ScimUsersListOptions{
		ScimListOptions: fleet.ScimListOptions{
			StartIndex: 1,
			PerPage:    10,
		},
		EmailTypeFilter:  ptr.String("home"),
		EmailValueFilter: ptr.String("personal.user2@example.com"),
	})
	require.Nil(t, err)
	require.Len(t, homeEmailUsers, 1)
	assert.Equal(t, uint(1), totalHomeEmailUsers)
	assert.Equal(t, users[1].ID, homeEmailUsers[0].ID)
	assert.Equal(t, 2, len(homeEmailUsers[0].Emails))
	assert.False(t, homeEmailUsers[0].UpdatedAt.IsZero(), "UpdatedAt should not be zero")

	// Test 6: Filter by email type and value - work emails
	workEmailUsers, totalWorkEmailUsers, err := ds.ListScimUsers(t.Context(), fleet.ScimUsersListOptions{
		ScimListOptions: fleet.ScimListOptions{
			StartIndex: 1,
			PerPage:    10,
		},
		EmailTypeFilter:  ptr.String("work"),
		EmailValueFilter: ptr.String("different.user3@example.com"),
	})
	require.Nil(t, err)
	assert.Len(t, workEmailUsers, 1)
	assert.Equal(t, uint(1), totalWorkEmailUsers)
	assert.False(t, workEmailUsers[0].UpdatedAt.IsZero(), "UpdatedAt should not be zero")

	// Test 7: No results for non-matching filters
	noUsers, totalNoUsers1, err := ds.ListScimUsers(t.Context(), fleet.ScimUsersListOptions{
		ScimListOptions: fleet.ScimListOptions{
			StartIndex: 1,
			PerPage:    10,
		},
		UserNameFilter: ptr.String("nonexistent"),
	})
	require.Nil(t, err)
	assert.Empty(t, noUsers)
	assert.Equal(t, uint(0), totalNoUsers1)

	noUsers, totalNoUsers2, err := ds.ListScimUsers(t.Context(), fleet.ScimUsersListOptions{
		ScimListOptions: fleet.ScimListOptions{
			StartIndex: 1,
			PerPage:    10,
		},
		EmailTypeFilter:  ptr.String("nonexistent"),
		EmailValueFilter: ptr.String("nonexistent"),
	})
	require.Nil(t, err)
	assert.Empty(t, noUsers)
	assert.Equal(t, uint(0), totalNoUsers2)
}

func testScimGroupCreate(t *testing.T, ds *Datastore) {
	// Create test users first
	users := createTestScimUsers(t, ds)
	userIDs := make([]uint, len(users))
	for i, user := range users {
		userIDs[i] = user.ID
	}

	groupsToCreate := []fleet.ScimGroup{
		{
			DisplayName: "Group1",
			ExternalID:  nil,
			ScimUsers:   []uint{},
		},
		{
			DisplayName: "Group2",
			ExternalID:  ptr.String("ext-group-123"),
			ScimUsers:   []uint{userIDs[0]},
		},
		{
			DisplayName: "Group3",
			ExternalID:  ptr.String("ext-group-456"),
			ScimUsers:   userIDs,
		},
	}

	for _, g := range groupsToCreate {
		var err error
		groupCopy := g
		groupCopy.ID, err = ds.CreateScimGroup(t.Context(), &g)
		require.NoError(t, err)

		verify, err := ds.ScimGroupByID(t.Context(), g.ID, false)
		require.NoError(t, err)

		assert.Equal(t, groupCopy.ID, verify.ID)
		assert.Equal(t, groupCopy.DisplayName, verify.DisplayName)
		assert.Equal(t, groupCopy.ExternalID, verify.ExternalID)

		// Verify users
		assert.Equal(t, len(groupCopy.ScimUsers), len(verify.ScimUsers))
		if len(groupCopy.ScimUsers) > 0 {
			// Sort the user IDs for comparison
			sort.Slice(groupCopy.ScimUsers, func(i, j int) bool {
				return groupCopy.ScimUsers[i] < groupCopy.ScimUsers[j]
			})
			sort.Slice(verify.ScimUsers, func(i, j int) bool {
				return verify.ScimUsers[i] < verify.ScimUsers[j]
			})
			assert.Equal(t, groupCopy.ScimUsers, verify.ScimUsers)
		}
	}
}

func testScimGroupCreateValidation(t *testing.T, ds *Datastore) {
	// Test validation for ExternalID
	longString := strings.Repeat("a", fleet.SCIMMaxFieldLength+1) // String longer than allowed

	// Test ExternalID validation
	groupWithLongExternalID := fleet.ScimGroup{
		DisplayName: "Valid Name",
		ExternalID:  ptr.String(longString),
		ScimUsers:   []uint{},
	}
	_, err := ds.CreateScimGroup(t.Context(), &groupWithLongExternalID)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "external_id exceeds maximum length")

	// Test DisplayName validation
	groupWithLongDisplayName := fleet.ScimGroup{
		DisplayName: longString,
		ExternalID:  ptr.String("valid-external-id"),
		ScimUsers:   []uint{},
	}
	_, err = ds.CreateScimGroup(t.Context(), &groupWithLongDisplayName)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "display_name exceeds maximum length")

	// Test with valid values
	validGroup := fleet.ScimGroup{
		DisplayName: "Valid Name",
		ExternalID:  ptr.String("valid-external-id"),
		ScimUsers:   []uint{},
	}
	_, err = ds.CreateScimGroup(t.Context(), &validGroup)
	assert.NoError(t, err)
}

func testScimGroupByID(t *testing.T, ds *Datastore) {
	// Create test users first
	users := createTestScimUsers(t, ds)
	userIDs := make([]uint, len(users))
	for i, user := range users {
		userIDs[i] = user.ID
	}

	// Create test groups
	groups := createTestScimGroups(t, ds, userIDs)

	// Test retrieving each group
	for _, tt := range groups {
		returned, err := ds.ScimGroupByID(t.Context(), tt.ID, false)
		assert.Nil(t, err)
		assert.Equal(t, tt.ID, returned.ID)
		assert.Equal(t, tt.DisplayName, returned.DisplayName)
		assert.Equal(t, tt.ExternalID, returned.ExternalID)

		// Verify users
		assert.Equal(t, len(tt.ScimUsers), len(returned.ScimUsers))
		if len(tt.ScimUsers) > 0 {
			// Sort the user IDs for comparison
			sort.Slice(tt.ScimUsers, func(i, j int) bool {
				return tt.ScimUsers[i] < tt.ScimUsers[j]
			})
			sort.Slice(returned.ScimUsers, func(i, j int) bool {
				return returned.ScimUsers[i] < returned.ScimUsers[j]
			})
			assert.Equal(t, tt.ScimUsers, returned.ScimUsers)
		}
	}

	// Test missing group
	_, err := ds.ScimGroupByID(t.Context(), 10000000000, false)
	assert.True(t, fleet.IsNotFound(err))

	// Test with excludeUsers=true
	for _, tt := range groups {
		returnedWithoutUsers, err := ds.ScimGroupByID(t.Context(), tt.ID, true)
		assert.Nil(t, err)
		assert.Equal(t, tt.ID, returnedWithoutUsers.ID)
		assert.Equal(t, tt.DisplayName, returnedWithoutUsers.DisplayName)
		assert.Equal(t, tt.ExternalID, returnedWithoutUsers.ExternalID)
		// Verify that users were not fetched
		assert.Empty(t, returnedWithoutUsers.ScimUsers, "ScimUsers should be empty when excludeUsers=true")
	}
}

func testScimGroupByDisplayName(t *testing.T, ds *Datastore) {
	// Create test users first
	users := createTestScimUsers(t, ds)
	userIDs := make([]uint, len(users))
	for i, user := range users {
		userIDs[i] = user.ID
	}

	// Create test groups
	groups := createTestScimGroups(t, ds, userIDs)

	// Test retrieving each group by display name
	for _, tt := range groups {
		returned, err := ds.ScimGroupByDisplayName(t.Context(), tt.DisplayName)
		assert.Nil(t, err)
		assert.Equal(t, tt.ID, returned.ID)
		assert.Equal(t, tt.DisplayName, returned.DisplayName)
		assert.Equal(t, tt.ExternalID, returned.ExternalID)

		// Verify users
		assert.Equal(t, len(tt.ScimUsers), len(returned.ScimUsers))
		if len(tt.ScimUsers) > 0 {
			// Sort the user IDs for comparison
			sort.Slice(tt.ScimUsers, func(i, j int) bool {
				return tt.ScimUsers[i] < tt.ScimUsers[j]
			})
			sort.Slice(returned.ScimUsers, func(i, j int) bool {
				return returned.ScimUsers[i] < returned.ScimUsers[j]
			})
			assert.Equal(t, tt.ScimUsers, returned.ScimUsers)
		}
	}

	// Test missing group
	_, err := ds.ScimGroupByDisplayName(t.Context(), "Nonexistent Group")
	assert.True(t, fleet.IsNotFound(err))
}

// createTestScimGroups creates test SCIM groups for testing
func createTestScimGroups(t *testing.T, ds *Datastore, userIDs []uint) []*fleet.ScimGroup {
	createGroups := []fleet.ScimGroup{
		{
			DisplayName: "Test Group 1",
			ExternalID:  ptr.String("ext-test-group-123"),
			ScimUsers:   []uint{},
		},
		{
			DisplayName: "Test Group 2",
			ExternalID:  ptr.String("ext-test-group-456"),
			ScimUsers:   []uint{userIDs[0]},
		},
		{
			DisplayName: "Test Group 3",
			ExternalID:  ptr.String("ext-test-group-789"),
			ScimUsers:   userIDs,
		},
	}

	var groups []*fleet.ScimGroup
	for _, g := range createGroups {
		var err error
		g.ID, err = ds.CreateScimGroup(t.Context(), &g)
		require.NoError(t, err)
		groups = append(groups, &g)
	}
	return groups
}

func testReplaceScimGroup(t *testing.T, ds *Datastore) {
	// Create test users first
	users := createTestScimUsers(t, ds)
	userIDs := make([]uint, len(users))
	for i, user := range users {
		userIDs[i] = user.ID
	}

	// Create a test group
	group := fleet.ScimGroup{
		DisplayName: "Replace Test Group",
		ExternalID:  ptr.String("ext-replace-group-123"),
		ScimUsers:   []uint{userIDs[0]},
	}

	var err error
	group.ID, err = ds.CreateScimGroup(t.Context(), &group)
	require.NoError(t, err)

	// Verify the group was created correctly
	createdGroup, err := ds.ScimGroupByID(t.Context(), group.ID, false)
	require.NoError(t, err)
	assert.Equal(t, group.DisplayName, createdGroup.DisplayName)
	assert.Equal(t, group.ExternalID, createdGroup.ExternalID)
	assert.Equal(t, 1, len(createdGroup.ScimUsers))
	assert.Equal(t, userIDs[0], createdGroup.ScimUsers[0])

	// Modify the group
	updatedGroup := fleet.ScimGroup{
		ID:          group.ID,
		DisplayName: "Updated Group",
		ExternalID:  ptr.String("ext-replace-group-456"),
		ScimUsers:   userIDs, // Add all users
	}

	// Replace the group
	err = ds.ReplaceScimGroup(t.Context(), &updatedGroup)
	require.Nil(t, err)

	// Verify the group was updated correctly
	replacedGroup, err := ds.ScimGroupByID(t.Context(), group.ID, false)
	require.Nil(t, err)
	assert.Equal(t, updatedGroup.DisplayName, replacedGroup.DisplayName)
	assert.Equal(t, updatedGroup.ExternalID, replacedGroup.ExternalID)

	// Verify users were updated
	assert.Equal(t, len(userIDs), len(replacedGroup.ScimUsers))

	// Sort the user IDs for comparison
	sort.Slice(userIDs, func(i, j int) bool {
		return userIDs[i] < userIDs[j]
	})
	sort.Slice(replacedGroup.ScimUsers, func(i, j int) bool {
		return replacedGroup.ScimUsers[i] < replacedGroup.ScimUsers[j]
	})
	assert.Equal(t, userIDs, replacedGroup.ScimUsers)

	// Test replacing a non-existent group
	nonExistentGroup := fleet.ScimGroup{
		ID:          99999, // Non-existent ID
		DisplayName: "Non-existent",
		ExternalID:  ptr.String("ext-non-existent"),
		ScimUsers:   []uint{},
	}

	err = ds.ReplaceScimGroup(t.Context(), &nonExistentGroup)
	assert.True(t, fleet.IsNotFound(err))
}

func testApplyScimGroupPatch(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	users := createTestScimUsers(t, ds)
	require.Len(t, users, 2)
	keptUserID, removedUserID := users[0].ID, users[1].ID

	addedUser := fleet.ScimUser{UserName: "patch-added-user", Emails: []fleet.ScimUserEmail{}}
	addedUserID, err := ds.CreateScimUser(ctx, &addedUser)
	require.NoError(t, err)

	newChildGroup := func(name string) uint {
		id, err := ds.CreateScimGroup(ctx, &fleet.ScimGroup{DisplayName: name})
		require.NoError(t, err)
		return id
	}
	keptChildID, removedChildID, addedChildID := newChildGroup("Kept Child"), newChildGroup("Removed Child"), newChildGroup("Added Child")

	group := &fleet.ScimGroup{
		DisplayName: "Patch Test Group",
		ExternalID:  new("ext-patch-group-123"),
		ScimUsers:   []uint{keptUserID, removedUserID},
		ChildGroups: []uint{keptChildID, removedChildID},
	}
	group.ID, err = ds.CreateScimGroup(ctx, group)
	require.NoError(t, err)

	const wantExternalID = "ext-patch-group-456"

	// The steps apply in order, each to the state the one before it left behind.
	// Member slices on the group are left empty on purpose: the deltas drive the
	// membership write.
	steps := []struct {
		name        string
		displayName string
		deltas      fleet.ScimGroupMemberDeltas
	}{
		{
			name:        "deltas touch only the members they name",
			displayName: "Patched Test Group",
			deltas: fleet.ScimGroupMemberDeltas{
				AddUsers:          []uint{addedUserID},
				RemoveUsers:       []uint{removedUserID},
				AddChildGroups:    []uint{addedChildID},
				RemoveChildGroups: []uint{removedChildID},
			},
		},
		{
			name:        "empty deltas update the scalars and leave membership alone",
			displayName: "Renamed Test Group",
		},
		{
			name:        "re-adding a member and removing a non-member are no-ops",
			displayName: "Renamed Test Group",
			deltas: fleet.ScimGroupMemberDeltas{
				AddUsers:          []uint{keptUserID},
				RemoveUsers:       []uint{removedUserID},
				AddChildGroups:    []uint{keptChildID},
				RemoveChildGroups: []uint{removedChildID},
			},
		},
	}

	// Whatever the step asks for, the membership it leaves behind is the same.
	wantUsers := []uint{keptUserID, addedUserID}
	wantChildren := []uint{keptChildID, addedChildID}

	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			require.NoError(t, ds.ApplyScimGroupPatch(ctx, &fleet.ScimGroup{
				ID:          group.ID,
				DisplayName: step.displayName,
				ExternalID:  new(wantExternalID),
			}, step.deltas))

			got, err := ds.ScimGroupByID(ctx, group.ID, false)
			require.NoError(t, err)
			require.Equal(t, step.displayName, got.DisplayName)
			require.Equal(t, new(wantExternalID), got.ExternalID)
			require.ElementsMatch(t, wantUsers, got.ScimUsers)
			require.ElementsMatch(t, wantChildren, got.ChildGroups)
		})
	}

	t.Run("a group that does not exist is not found", func(t *testing.T) {
		err := ds.ApplyScimGroupPatch(ctx,
			&fleet.ScimGroup{ID: 99999, DisplayName: "Non-existent"}, fleet.ScimGroupMemberDeltas{})
		require.True(t, fleet.IsNotFound(err))
	})

	t.Run("an over-long display name is rejected", func(t *testing.T) {
		err := ds.ApplyScimGroupPatch(ctx, &fleet.ScimGroup{
			ID:          group.ID,
			DisplayName: strings.Repeat("a", fleet.SCIMMaxFieldLength+1),
		}, fleet.ScimGroupMemberDeltas{})
		validationErr := &fleet.SCIMValidationError{}
		require.ErrorAs(t, err, &validationErr)
		require.Equal(t, "display_name", validationErr.Field)
	})
}

func testApplyScimGroupPatchResendOnRenameWithRemovals(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host1 := test.NewHost(t, ds, "patch-resend-h1", "192.168.1.201", "patch-resend-k1", "patch-resend-uuid1", time.Now())
	host2 := test.NewHost(t, ds, "patch-resend-h2", "192.168.1.202", "patch-resend-k2", "patch-resend-uuid2", time.Now())

	prof, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("patch-resend", "patch-resend", 0),
		[]fleet.FleetVarName{fleet.FleetVarHostEndUserIDPGroups})
	require.NoError(t, err)

	user1, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "patch-resend-1@example.com"})
	require.NoError(t, err)
	user2, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "patch-resend-2@example.com"})
	require.NoError(t, err)
	require.NoError(t, ds.associateHostWithScimUser(ctx, host1.ID, user1))
	require.NoError(t, ds.associateHostWithScimUser(ctx, host2.ID, user2))

	childID, err := ds.CreateScimGroup(ctx, &fleet.ScimGroup{DisplayName: "patch-resend-child", ScimUsers: []uint{user2}})
	require.NoError(t, err)
	groupID, err := ds.CreateScimGroup(ctx, &fleet.ScimGroup{
		DisplayName: "patch-resend-group", ScimUsers: []uint{user1}, ChildGroups: []uint{childID},
	})
	require.NoError(t, err)

	forceSetAppleHostProfileStatus(t, ds, host1.UUID, prof, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host2.UUID, prof, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)

	// A single call that renames the group and removes both the direct member and
	// the child group must resend to the removed members' hosts: their group
	// lists changed even though they are no longer part of the renamed group.
	require.NoError(t, ds.ApplyScimGroupPatch(ctx,
		&fleet.ScimGroup{ID: groupID, DisplayName: "patch-resend-renamed"},
		fleet.ScimGroupMemberDeltas{RemoveUsers: []uint{user1}, RemoveChildGroups: []uint{childID}},
	))
	assertHostProfileStatus(t, ds, host1.UUID, hostProfileStatus{prof.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, host2.UUID, hostProfileStatus{prof.ProfileUUID, fleet.MDMDeliveryPending})
}

func testApplyScimGroupPatchResendSkipsNoOps(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	prof, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("noop-resend", "noop-resend", 0),
		[]fleet.FleetVarName{fleet.FleetVarHostEndUserIDPGroups})
	require.NoError(t, err)

	// Three users: a direct member, a nested-child member, and a stranger.
	hosts := make(map[string]*fleet.Host, 3)
	users := make(map[string]uint, 3)
	for i, key := range []string{"direct", "child", "stranger"} {
		host := test.NewHost(t, ds, "noop-resend-"+key, fmt.Sprintf("192.168.8.%d", i+1),
			"noop-resend-k-"+key, "noop-resend-uuid-"+key, time.Now())
		userID, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: fmt.Sprintf("noop-resend-%s@example.com", key)})
		require.NoError(t, err)
		require.NoError(t, ds.associateHostWithScimUser(ctx, host.ID, userID))
		hosts[key], users[key] = host, userID
	}

	childID, err := ds.CreateScimGroup(ctx, &fleet.ScimGroup{DisplayName: "noop-resend-child", ScimUsers: []uint{users["child"]}})
	require.NoError(t, err)
	strangerGroupID, err := ds.CreateScimGroup(ctx, &fleet.ScimGroup{DisplayName: "noop-resend-stranger", ScimUsers: []uint{users["stranger"]}})
	require.NoError(t, err)
	groupID, err := ds.CreateScimGroup(ctx, &fleet.ScimGroup{
		DisplayName: "noop-resend-group", ScimUsers: []uint{users["direct"]}, ChildGroups: []uint{childID},
	})
	require.NoError(t, err)

	settle := func() {
		for _, host := range hosts {
			forceSetAppleHostProfileStatus(t, ds, host.UUID, prof, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
		}
	}

	// Every delta is a no-op, so no host's group list changes and nothing resends.
	settle()
	require.NoError(t, ds.ApplyScimGroupPatch(ctx,
		&fleet.ScimGroup{ID: groupID, DisplayName: "noop-resend-group"},
		fleet.ScimGroupMemberDeltas{
			AddUsers:          []uint{users["direct"]},
			RemoveUsers:       []uint{users["stranger"]},
			AddChildGroups:    []uint{childID},
			RemoveChildGroups: []uint{strangerGroupID},
		}))
	for _, host := range hosts {
		assertHostProfileStatus(t, ds, host.UUID, hostProfileStatus{prof.ProfileUUID, fleet.MDMDeliveryVerifying})
	}

	// Sanity check that the fixture detects resends: a real change still triggers one.
	settle()
	require.NoError(t, ds.ApplyScimGroupPatch(ctx,
		&fleet.ScimGroup{ID: groupID, DisplayName: "noop-resend-group"},
		fleet.ScimGroupMemberDeltas{AddUsers: []uint{users["stranger"]}}))
	strangerHost, directHost := hosts["stranger"], hosts["direct"]
	require.NotNil(t, strangerHost)
	require.NotNil(t, directHost)
	assertHostProfileStatus(t, ds, strangerHost.UUID, hostProfileStatus{prof.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, directHost.UUID, hostProfileStatus{prof.ProfileUUID, fleet.MDMDeliveryVerifying})
}

func testScimGroupDisplayNameCollision(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	var existsErr fleet.AlreadyExistsError

	foo := &fleet.ScimGroup{ExternalID: new("ext-foo"), DisplayName: "Foo"}
	_, err := ds.CreateScimGroup(ctx, foo)
	require.NoError(t, err)

	// display_name is unique under a case-insensitive collation.
	_, err = ds.CreateScimGroup(ctx, &fleet.ScimGroup{ExternalID: new("ext-foo-lower"), DisplayName: "foo"})
	require.ErrorAs(t, err, &existsErr)

	bar := &fleet.ScimGroup{ExternalID: new("ext-bar"), DisplayName: "Bar"}
	_, err = ds.CreateScimGroup(ctx, bar)
	require.NoError(t, err)
	bar.DisplayName = "FOO"
	require.ErrorAs(t, ds.ReplaceScimGroup(ctx, bar), &existsErr)

	// A case-only rename doesn't collide with the group's own name.
	foo.DisplayName = "FOO"
	require.NoError(t, ds.ReplaceScimGroup(ctx, foo))
	got, err := ds.ScimGroupByID(ctx, foo.ID, true)
	require.NoError(t, err)
	require.Equal(t, "FOO", got.DisplayName)
}

func testScimGroupReplaceValidation(t *testing.T, ds *Datastore) {
	// Create a valid group first
	group := fleet.ScimGroup{
		DisplayName: "Validation Test Group",
		ExternalID:  ptr.String("ext-validation-group"),
		ScimUsers:   []uint{},
	}

	var err error
	group.ID, err = ds.CreateScimGroup(t.Context(), &group)
	require.NoError(t, err)

	// Test validation for ExternalID
	longString := strings.Repeat("a", fleet.SCIMMaxFieldLength+1) // String longer than allowed

	// Test ExternalID validation
	groupWithLongExternalID := fleet.ScimGroup{
		ID:          group.ID,
		DisplayName: "Valid Name",
		ExternalID:  ptr.String(longString),
		ScimUsers:   []uint{},
	}
	err = ds.ReplaceScimGroup(t.Context(), &groupWithLongExternalID)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "external_id exceeds maximum length")

	// Test DisplayName validation
	groupWithLongDisplayName := fleet.ScimGroup{
		ID:          group.ID,
		DisplayName: longString,
		ExternalID:  ptr.String("valid-external-id"),
		ScimUsers:   []uint{},
	}
	err = ds.ReplaceScimGroup(t.Context(), &groupWithLongDisplayName)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "display_name exceeds maximum length")

	// Test with valid values
	validGroup := fleet.ScimGroup{
		ID:          group.ID,
		DisplayName: "Updated Valid Name",
		ExternalID:  ptr.String("updated-valid-external-id"),
		ScimUsers:   []uint{},
	}
	err = ds.ReplaceScimGroup(t.Context(), &validGroup)
	require.NoError(t, err)
}

func testDeleteScimGroup(t *testing.T, ds *Datastore) {
	// Create test users first
	users := createTestScimUsers(t, ds)
	userIDs := make([]uint, len(users))
	for i, user := range users {
		userIDs[i] = user.ID
	}

	// Create a test group
	group := fleet.ScimGroup{
		DisplayName: "Delete Test Group",
		ExternalID:  ptr.String("ext-delete-group"),
		ScimUsers:   userIDs,
	}

	var err error
	group.ID, err = ds.CreateScimGroup(t.Context(), &group)
	require.NoError(t, err)

	// Verify the group was created correctly
	createdGroup, err := ds.ScimGroupByID(t.Context(), group.ID, false)
	require.Nil(t, err)
	assert.Equal(t, group.DisplayName, createdGroup.DisplayName)

	// Delete the group
	err = ds.DeleteScimGroup(t.Context(), group.ID)
	require.Nil(t, err)

	// Verify the group was deleted
	_, err = ds.ScimGroupByID(t.Context(), group.ID, false)
	assert.True(t, fleet.IsNotFound(err))

	// Test deleting a non-existent group
	err = ds.DeleteScimGroup(t.Context(), 99999) // Non-existent ID
	assert.True(t, fleet.IsNotFound(err))
}

func testListScimGroups(t *testing.T, ds *Datastore) {
	// Create test users first
	users := createTestScimUsers(t, ds)
	userIDs := make([]uint, len(users))
	for i, user := range users {
		userIDs[i] = user.ID
	}

	// Create test groups
	groups := []fleet.ScimGroup{
		{
			DisplayName: "List Test Group 1",
			ExternalID:  ptr.String("ext-list-group-123"),
			ScimUsers:   []uint{},
		},
		{
			DisplayName: "List Test Group 2",
			ExternalID:  ptr.String("ext-list-group-456"),
			ScimUsers:   []uint{userIDs[0]},
		},
		{
			DisplayName: "List Test Group 3",
			ExternalID:  ptr.String("ext-list-group-789"),
			ScimUsers:   userIDs,
		},
	}

	// Create the groups
	for i := range groups {
		var err error
		groups[i].ID, err = ds.CreateScimGroup(t.Context(), &groups[i])
		require.NoError(t, err)
	}

	// Test 1: List all groups
	allGroups, totalResults, err := ds.ListScimGroups(t.Context(), fleet.ScimGroupsListOptions{
		ScimListOptions: fleet.ScimListOptions{
			StartIndex: 1,
			PerPage:    10,
		},
	})
	require.Nil(t, err)
	assert.GreaterOrEqual(t, len(allGroups), 3) // There might be other groups from previous tests
	assert.GreaterOrEqual(t, totalResults, uint(3))

	// Verify that our test groups are in the results
	foundGroups := 0
	for _, g := range allGroups {
		for _, testGroup := range groups {
			if g.ID == testGroup.ID {
				foundGroups++
				break
			}
		}
	}
	assert.Equal(t, 3, foundGroups)

	// Test 2: Pagination - first page with 2 items
	page1Groups, totalPage1, err := ds.ListScimGroups(t.Context(), fleet.ScimGroupsListOptions{
		ScimListOptions: fleet.ScimListOptions{
			StartIndex: 1,
			PerPage:    2,
		},
	})
	require.Nil(t, err)
	assert.Equal(t, 2, len(page1Groups))
	assert.GreaterOrEqual(t, totalPage1, uint(3)) // Total should be at least 3

	// Test 3: Pagination - second page with 2 items
	page2Groups, totalPage2, err := ds.ListScimGroups(t.Context(), fleet.ScimGroupsListOptions{
		ScimListOptions: fleet.ScimListOptions{
			StartIndex: 3, // StartIndex is 1-based, so for the second page with 2 items per page, we start at index 3
			PerPage:    2,
		},
	})
	require.Nil(t, err)
	assert.GreaterOrEqual(t, len(page2Groups), 1) // At least 1 item on the second page
	assert.GreaterOrEqual(t, totalPage2, uint(3)) // Total should be at least 3

	// Verify that page1 and page2 contain different groups
	for _, p1Group := range page1Groups {
		for _, p2Group := range page2Groups {
			assert.NotEqual(t, p1Group.ID, p2Group.ID, "Groups should not appear on multiple pages")
		}
	}

	// Test 4: Filter by display name
	displayName := "List Test Group 2"
	filteredGroups, totalFilteredResults, err := ds.ListScimGroups(t.Context(), fleet.ScimGroupsListOptions{
		ScimListOptions: fleet.ScimListOptions{
			StartIndex: 1,
			PerPage:    10,
		},
		DisplayNameFilter: &displayName,
	})
	require.Nil(t, err)
	assert.Equal(t, 1, len(filteredGroups), "Should find exactly one group with the specified display name")
	assert.Equal(t, uint(1), totalFilteredResults)
	assert.Equal(t, displayName, filteredGroups[0].DisplayName)

	// Test 5: Filter by non-existent display name
	nonExistentName := "Non-Existent Group"
	emptyResults, totalEmptyResults, err := ds.ListScimGroups(t.Context(), fleet.ScimGroupsListOptions{
		ScimListOptions: fleet.ScimListOptions{
			StartIndex: 1,
			PerPage:    10,
		},
		DisplayNameFilter: &nonExistentName,
	})
	require.Nil(t, err)
	assert.Empty(t, emptyResults, "Should find no groups with a non-existent display name")
	assert.Equal(t, uint(0), totalEmptyResults)

	// Test 6: List groups with ExcludeUsers=true
	groupsWithoutUsers, totalWithoutUsers, err := ds.ListScimGroups(t.Context(), fleet.ScimGroupsListOptions{
		ScimListOptions: fleet.ScimListOptions{
			StartIndex: 1,
			PerPage:    10,
		},
		ExcludeUsers: true,
	})
	require.Nil(t, err)
	assert.GreaterOrEqual(t, len(groupsWithoutUsers), 3, "Should find at least 3 groups")
	assert.Equal(t, totalResults, totalWithoutUsers, "Total count should be the same with or without users")

	// Verify that users were not fetched
	for _, group := range groupsWithoutUsers {
		assert.Empty(t, group.ScimUsers, "ScimUsers should be empty when ExcludeUsers=true")
	}
}

func testScimUserCreateValidation(t *testing.T, ds *Datastore) {
	// Test validation for ExternalID
	longString := strings.Repeat("a", fleet.SCIMMaxFieldLength+1) // String longer than SCIMMaxFieldLength

	// Test ExternalID validation
	userWithLongExternalID := fleet.ScimUser{
		UserName:   "valid-username",
		ExternalID: ptr.String(longString),
		GivenName:  ptr.String("Valid"),
		FamilyName: ptr.String("Name"),
		Active:     ptr.Bool(true),
	}
	_, err := ds.CreateScimUser(t.Context(), &userWithLongExternalID)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "external_id exceeds maximum length")

	// Test UserName validation
	userWithLongUserName := fleet.ScimUser{
		UserName:   longString,
		ExternalID: ptr.String("valid-external-id"),
		GivenName:  ptr.String("Valid"),
		FamilyName: ptr.String("Name"),
		Active:     ptr.Bool(true),
	}
	_, err = ds.CreateScimUser(t.Context(), &userWithLongUserName)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "user_name exceeds maximum length")

	// Test GivenName validation
	userWithLongGivenName := fleet.ScimUser{
		UserName:   "valid-username",
		ExternalID: ptr.String("valid-external-id"),
		GivenName:  ptr.String(longString),
		FamilyName: ptr.String("Name"),
		Active:     ptr.Bool(true),
	}
	_, err = ds.CreateScimUser(t.Context(), &userWithLongGivenName)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "given_name exceeds maximum length")

	// Test FamilyName validation
	userWithLongFamilyName := fleet.ScimUser{
		UserName:   "valid-username",
		ExternalID: ptr.String("valid-external-id"),
		GivenName:  ptr.String("Valid"),
		FamilyName: ptr.String(longString),
		Active:     ptr.Bool(true),
	}
	_, err = ds.CreateScimUser(t.Context(), &userWithLongFamilyName)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "family_name exceeds maximum length")

	// Test with valid values
	validUser := fleet.ScimUser{
		UserName:   "valid-username",
		ExternalID: ptr.String("valid-external-id"),
		GivenName:  ptr.String("Valid"),
		FamilyName: ptr.String("Name"),
		Active:     ptr.Bool(true),
	}
	_, err = ds.CreateScimUser(t.Context(), &validUser)
	assert.NoError(t, err)
}

func testScimUserByHostID(t *testing.T, ds *Datastore) {
	// Create a test SCIM user with emails
	user1 := fleet.ScimUser{
		UserName:   "host-test-user1",
		ExternalID: ptr.String("ext-host-123"),
		GivenName:  ptr.String("Host"),
		FamilyName: ptr.String("User"),
		Active:     ptr.Bool(true),
		Emails: []fleet.ScimUserEmail{
			{
				Email:   "host.user@example.com",
				Primary: ptr.Bool(true),
				Type:    ptr.String("work"),
			},
		},
		Department: ptr.String("Engineering"),
	}

	var err error
	user1.ID, err = ds.CreateScimUser(t.Context(), &user1)
	require.Nil(t, err)

	// Create a group and associate it with the user
	group := fleet.ScimGroup{
		DisplayName: "Host Test Group",
		ExternalID:  ptr.String("ext-host-group"),
		ScimUsers:   []uint{user1.ID},
	}
	group.ID, err = ds.CreateScimGroup(t.Context(), &group)
	require.NoError(t, err)

	// Create a second test SCIM user without emails, without groups nor department
	user2 := fleet.ScimUser{
		UserName:   "host-test-user2",
		ExternalID: ptr.String("ext-host-456"),
		GivenName:  ptr.String("No"),
		FamilyName: ptr.String("Emails"),
		Active:     ptr.Bool(true),
		Emails:     []fleet.ScimUserEmail{},
		Department: nil,
	}
	user2.ID, err = ds.CreateScimUser(t.Context(), &user2)
	require.Nil(t, err)

	// Create test hosts
	hostID1 := uint(1000001) // Use a dummy host ID for testing
	hostID2 := uint(1000002) // Use a different dummy host ID for testing

	// Associate the hosts with the SCIM users
	_, err = ds.writer(t.Context()).ExecContext(
		t.Context(),
		"INSERT INTO host_scim_user (host_id, scim_user_id) VALUES (?, ?), (?, ?)",
		hostID1, user1.ID,
		hostID2, user2.ID,
	)
	require.Nil(t, err)

	// Test 1: Get SCIM user with emails and groups by host ID
	result1, err := ds.ScimUserByHostID(t.Context(), hostID1)
	assert.Nil(t, err)
	assert.NotNil(t, result1)
	assert.Equal(t, user1.ID, result1.ID)
	assert.Equal(t, user1.UserName, result1.UserName)
	assert.Equal(t, user1.ExternalID, result1.ExternalID)
	assert.Equal(t, user1.GivenName, result1.GivenName)
	assert.Equal(t, user1.FamilyName, result1.FamilyName)
	assert.Equal(t, user1.Active, result1.Active)
	assert.Equal(t, user1.Department, result1.Department)
	assert.False(t, result1.UpdatedAt.IsZero(), "UpdatedAt should not be zero")

	// Verify emails
	require.Equal(t, 1, len(result1.Emails))
	assert.Equal(t, "host.user@example.com", result1.Emails[0].Email)
	assert.Equal(t, true, *result1.Emails[0].Primary)
	assert.Equal(t, "work", *result1.Emails[0].Type)

	// Verify groups
	require.Equal(t, 1, len(result1.Groups))
	assert.Equal(t, group.ID, result1.Groups[0].ID)
	assert.Equal(t, group.DisplayName, result1.Groups[0].DisplayName)

	// Test 2: Get SCIM user without emails and without groups by host ID
	result2, err := ds.ScimUserByHostID(t.Context(), hostID2)
	assert.Nil(t, err)
	assert.NotNil(t, result2)
	assert.Equal(t, user2.ID, result2.ID)
	assert.Equal(t, user2.UserName, result2.UserName)
	assert.Equal(t, user2.ExternalID, result2.ExternalID)
	assert.Equal(t, user2.GivenName, result2.GivenName)
	assert.Equal(t, user2.FamilyName, result2.FamilyName)
	assert.Equal(t, user2.Active, result2.Active)
	assert.Equal(t, user2.Department, result2.Department)
	assert.False(t, result2.UpdatedAt.IsZero(), "UpdatedAt should not be zero")

	// Verify no emails
	assert.Empty(t, result2.Emails)

	// Verify no groups
	assert.Empty(t, result2.Groups)

	// Test 3: Get SCIM user for a host that doesn't have an associated user
	nonExistentHostID := uint(9999999)
	_, err = ds.ScimUserByHostID(t.Context(), nonExistentHostID)
	assert.NotNil(t, err)
	assert.True(t, fleet.IsNotFound(err))
}

// testScimUserCreateAssociatesAllMatchingHosts verifies that creating a SCIM user
// (as the IdP directory sync does) links every host whose MDM IdP account matches
// the user.
func testScimUserCreateAssociatesAllMatchingHosts(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Two hosts belonging to the same person, both carrying the same MDM IdP account.
	host1 := test.NewHost(t, ds, "multi-host-1", "1", "mh1key", "mh1uuid", time.Now())
	host2 := test.NewHost(t, ds, "multi-host-2", "2", "mh2key", "mh2uuid", time.Now())

	const idpUUID = "multi-idp-uuid"
	const idpUserName = "multi.user@example.com"
	_, err := ds.writer(ctx).ExecContext(ctx,
		`INSERT INTO mdm_idp_accounts (uuid, username, fullname, email) VALUES (?, ?, ?, ?)`,
		idpUUID, idpUserName, "Multi User", idpUserName)
	require.NoError(t, err)
	_, err = ds.writer(ctx).ExecContext(ctx,
		`INSERT INTO host_mdm_idp_accounts (host_uuid, account_uuid) VALUES (?, ?), (?, ?)`,
		host1.UUID, idpUUID, host2.UUID, idpUUID)
	require.NoError(t, err)

	user := fleet.ScimUser{
		UserName:   idpUserName,
		ExternalID: new("ext-multi"),
		Active:     new(true),
	}
	user.ID, err = ds.CreateScimUser(ctx, &user)
	require.NoError(t, err)

	// Both hosts must resolve to the newly-created SCIM user.
	for _, h := range []*fleet.Host{host1, host2} {
		got, err := ds.ScimUserByHostID(ctx, h.ID)
		require.NoError(t, err, "host %d should be linked to the scim user", h.ID)
		require.NotNil(t, got)
		assert.Equal(t, user.ID, got.ID, "host %d linked to the wrong scim user", h.ID)
	}
}

func testScimUserByUserNameOrEmail(t *testing.T, ds *Datastore) {
	// Create test users with different attributes and emails
	users := []fleet.ScimUser{
		{
			UserName:   "email-test-user1",
			ExternalID: ptr.String("ext-email-123"),
			GivenName:  ptr.String("Email"),
			FamilyName: ptr.String("User1"),
			Active:     ptr.Bool(true),
			Emails: []fleet.ScimUserEmail{
				{
					Email:   "email.user1@example.com",
					Primary: ptr.Bool(true),
					Type:    ptr.String("work"),
				},
			},
		},
		{
			UserName:   "email-test-user2",
			ExternalID: ptr.String("ext-email-456"),
			GivenName:  ptr.String("Email"),
			FamilyName: ptr.String("User2"),
			Active:     ptr.Bool(true),
			Emails: []fleet.ScimUserEmail{
				{
					Email:   "email.user2@example.com",
					Primary: ptr.Bool(true),
					Type:    ptr.String("work"),
				},
			},
		},
		{
			UserName:   "duplicate-email-user1",
			ExternalID: ptr.String("ext-dup-123"),
			GivenName:  ptr.String("Duplicate"),
			FamilyName: ptr.String("Email1"),
			Active:     ptr.Bool(true),
			Emails: []fleet.ScimUserEmail{
				{
					Email:   "duplicate@example.com", // Duplicate email
					Primary: ptr.Bool(true),
					Type:    ptr.String("work"),
				},
			},
		},
		{
			UserName:   "duplicate-email-user2",
			ExternalID: ptr.String("ext-dup-456"),
			GivenName:  ptr.String("Duplicate"),
			FamilyName: ptr.String("Email2"),
			Active:     ptr.Bool(true),
			Emails: []fleet.ScimUserEmail{
				{
					Email:   "duplicate@example.com", // Duplicate email
					Primary: ptr.Bool(true),
					Type:    ptr.String("work"),
				},
			},
		},
	}

	// Create the users
	for i := range users {
		var err error
		users[i].ID, err = ds.CreateScimUser(t.Context(), &users[i])
		require.Nil(t, err)
	}

	// Test 1: Find user by userName
	email := "email.user1@example.com"
	user, err := ds.ScimUserByUserNameOrEmail(t.Context(), "email-test-user1", email)
	assert.Nil(t, err)
	require.NotNil(t, user)
	assert.Equal(t, "email-test-user1", user.UserName)
	assert.Equal(t, users[0].ID, user.ID)
	assert.False(t, user.UpdatedAt.IsZero(), "UpdatedAt should not be zero")

	// Test 2: Find user by email when userName is empty
	user, err = ds.ScimUserByUserNameOrEmail(t.Context(), "", email)
	assert.Nil(t, err)
	require.NotNil(t, user)
	assert.Equal(t, "email-test-user1", user.UserName)
	assert.Equal(t, users[0].ID, user.ID)

	// Test 3: Find user by email when userName doesn't exist
	email = "email.user2@example.com"
	user, err = ds.ScimUserByUserNameOrEmail(t.Context(), "nonexistent-user", email)
	assert.Nil(t, err)
	require.NotNil(t, user)
	assert.Equal(t, "email-test-user2", user.UserName)
	assert.Equal(t, users[1].ID, user.ID)
	assert.False(t, user.UpdatedAt.IsZero(), "UpdatedAt should not be zero")

	// Test 4: Handle case where multiple users have the same email
	email = "duplicate@example.com"
	user, err = ds.ScimUserByUserNameOrEmail(t.Context(), "nonexistent-user", email)
	assert.Nil(t, err)
	assert.Nil(t, user, "Should return nil when multiple users have the same email")

	// Test 5: Handle case where neither userName nor email match any user
	email = "nonexistent@example.com"
	user, err = ds.ScimUserByUserNameOrEmail(t.Context(), "nonexistent-user", email)
	assert.NotNil(t, err)
	assert.True(t, fleet.IsNotFound(err))
	assert.Nil(t, user)

	// Test 6: Handle case where email is empty
	user, err = ds.ScimUserByUserNameOrEmail(t.Context(), "nonexistent-user", "")
	assert.NotNil(t, err)
	assert.True(t, fleet.IsNotFound(err))
	assert.Nil(t, user)

	// Test 7: Find user when email is used as userName
	// This tests the case where the userName field contains an email address
	user, err = ds.ScimUserByUserNameOrEmail(t.Context(), "nonexistent-username", "email-test-user1")
	require.NoError(t, err)
	assert.Equal(t, "email-test-user1", user.UserName)
	assert.Equal(t, users[0].ID, user.ID)
}

func testScimUserReplaceValidation(t *testing.T, ds *Datastore) {
	// Create a valid user first
	user := fleet.ScimUser{
		UserName:   "replace-validation-user",
		ExternalID: ptr.String("ext-replace-validation"),
		GivenName:  ptr.String("Original"),
		FamilyName: ptr.String("User"),
		Active:     ptr.Bool(true),
		Department: ptr.String("Customer support"),
	}

	var err error
	user.ID, err = ds.CreateScimUser(t.Context(), &user)
	require.NoError(t, err)

	// Test validation for ExternalID
	longString := strings.Repeat("a", fleet.SCIMMaxFieldLength+1) // String longer than SCIMMaxFieldLength

	// Test ExternalID validation
	userWithLongExternalID := fleet.ScimUser{
		ID:         user.ID,
		UserName:   "valid-username",
		ExternalID: ptr.String(longString),
		GivenName:  ptr.String("Valid"),
		FamilyName: ptr.String("Name"),
		Active:     ptr.Bool(true),
		Department: ptr.String("Customer support"),
	}
	_, err = ds.ReplaceScimUser(t.Context(), &userWithLongExternalID)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "external_id exceeds maximum length")

	// Test UserName validation
	userWithLongUserName := fleet.ScimUser{
		ID:         user.ID,
		UserName:   longString,
		ExternalID: ptr.String("valid-external-id"),
		GivenName:  ptr.String("Valid"),
		FamilyName: ptr.String("Name"),
		Active:     ptr.Bool(true),
		Department: ptr.String("Customer support"),
	}
	_, err = ds.ReplaceScimUser(t.Context(), &userWithLongUserName)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "user_name exceeds maximum length")

	// Test GivenName validation
	userWithLongGivenName := fleet.ScimUser{
		ID:         user.ID,
		UserName:   "valid-username",
		ExternalID: ptr.String("valid-external-id"),
		GivenName:  ptr.String(longString),
		FamilyName: ptr.String("Name"),
		Active:     ptr.Bool(true),
		Department: ptr.String("Customer support"),
	}
	_, err = ds.ReplaceScimUser(t.Context(), &userWithLongGivenName)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "given_name exceeds maximum length")

	// Test FamilyName validation
	userWithLongFamilyName := fleet.ScimUser{
		ID:         user.ID,
		UserName:   "valid-username",
		ExternalID: ptr.String("valid-external-id"),
		GivenName:  ptr.String("Valid"),
		FamilyName: ptr.String(longString),
		Active:     ptr.Bool(true),
		Department: ptr.String("Customer support"),
	}
	_, err = ds.ReplaceScimUser(t.Context(), &userWithLongFamilyName)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "family_name exceeds maximum length")

	// Test Department validation
	userWithLongDepartment := fleet.ScimUser{
		ID:         user.ID,
		UserName:   "valid-username",
		ExternalID: ptr.String("valid-external-id"),
		GivenName:  ptr.String("Valid"),
		FamilyName: ptr.String("Valid"),
		Active:     ptr.Bool(true),
		Department: ptr.String(longString),
	}
	_, err = ds.ReplaceScimUser(t.Context(), &userWithLongDepartment)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "department exceeds maximum length")

	// Test with valid values
	validUser := fleet.ScimUser{
		ID:         user.ID,
		UserName:   "updated-username",
		ExternalID: ptr.String("updated-external-id"),
		GivenName:  ptr.String("Updated"),
		FamilyName: ptr.String("Name"),
		Active:     ptr.Bool(true),
		Department: ptr.String("Customer support updated"),
	}
	_, err = ds.ReplaceScimUser(t.Context(), &validUser)
	assert.NoError(t, err)

	updated, err := ds.ScimUserByID(t.Context(), user.ID)
	assert.Nil(t, err)
	assert.NotNil(t, updated)
	assert.Equal(t, updated.ID, user.ID)
	assert.Equal(t, updated.UserName, validUser.UserName)
	assert.Equal(t, updated.ExternalID, validUser.ExternalID)
	assert.Equal(t, updated.GivenName, validUser.GivenName)
	assert.Equal(t, updated.FamilyName, validUser.FamilyName)
	assert.Equal(t, updated.Active, validUser.Active)
	assert.Equal(t, updated.Department, validUser.Department)
	assert.Greater(t, updated.UpdatedAt, user.UpdatedAt)
}

func testScimLastRequest(t *testing.T, ds *Datastore) {
	// Initially, there should be no last request
	initialRequest, err := ds.ScimLastRequest(t.Context())
	assert.NoError(t, err)
	assert.Nil(t, initialRequest)

	// Validation tests for UpdateScimLastRequest
	// Nil request should return nil
	err = ds.UpdateScimLastRequest(t.Context(), nil)
	assert.NoError(t, err)

	// Status exceeding max length should return error
	longStatus := strings.Repeat("a", SCIMMaxStatusLength+1)
	invalidStatusRequest := &fleet.ScimLastRequest{
		Status:  longStatus,
		Details: "Valid details",
	}
	err = ds.UpdateScimLastRequest(t.Context(), invalidStatusRequest)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "status exceeds maximum length")

	// Details exceeding max length should return error
	longDetails := strings.Repeat("b", fleet.SCIMMaxFieldLength+1) // 256 characters
	invalidDetailsRequest := &fleet.ScimLastRequest{
		Status:  "valid",
		Details: longDetails,
	}
	err = ds.UpdateScimLastRequest(t.Context(), invalidDetailsRequest)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "details exceeds maximum length")

	// Create a new last request with valid values
	newRequest := &fleet.ScimLastRequest{
		Status:  "success",
		Details: "Initial SCIM request",
	}
	err = ds.UpdateScimLastRequest(t.Context(), newRequest)
	assert.NoError(t, err)

	// Retrieve the last request and verify it matches
	retrievedRequest, err := ds.ScimLastRequest(t.Context())
	require.NoError(t, err)
	require.NotNil(t, retrievedRequest)
	assert.Equal(t, "success", retrievedRequest.Status)
	assert.Equal(t, "Initial SCIM request", retrievedRequest.Details)
	assert.False(t, retrievedRequest.RequestedAt.IsZero(), "RequestedAt should not be zero")

	// Do and check the same request again -- timestamp should update
	err = ds.UpdateScimLastRequest(t.Context(), newRequest)
	assert.NoError(t, err)
	retrievedSameRequest, err := ds.ScimLastRequest(t.Context())
	require.NoError(t, err)
	require.NotNil(t, retrievedSameRequest)
	assert.Equal(t, retrievedRequest.Status, retrievedSameRequest.Status)
	assert.Equal(t, retrievedRequest.Details, retrievedSameRequest.Details)
	// Verify that the timestamp is newer
	assert.True(t, retrievedSameRequest.RequestedAt.After(retrievedRequest.RequestedAt),
		"Same request timestamp should be after the original timestamp")

	// Update the last request with new valid values
	updatedRequest := &fleet.ScimLastRequest{
		Status:  "error",
		Details: "Updated SCIM request with error",
	}
	err = ds.UpdateScimLastRequest(t.Context(), updatedRequest)
	assert.NoError(t, err)

	// Retrieve the updated last request and verify it matches
	retrievedUpdatedRequest, err := ds.ScimLastRequest(t.Context())
	require.NoError(t, err)
	require.NotNil(t, retrievedUpdatedRequest)
	assert.Equal(t, "error", retrievedUpdatedRequest.Status)
	assert.Equal(t, "Updated SCIM request with error", retrievedUpdatedRequest.Details)
	assert.False(t, retrievedUpdatedRequest.RequestedAt.IsZero(), "RequestedAt should not be zero")

	// Verify that the updated timestamp is newer
	assert.True(t, retrievedUpdatedRequest.RequestedAt.After(retrievedSameRequest.RequestedAt),
		"Updated request timestamp should be after the original timestamp")
}

func testTriggerResendIdPProfiles(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// create some hosts to deploy profiles to
	host1 := test.NewHost(t, ds, "host1", "1", "host1key", "host1uuid", time.Now())
	host2 := test.NewHost(t, ds, "host2", "2", "host2key", "host2uuid", time.Now())
	host3 := test.NewHost(t, ds, "host3", "3", "host3key", "host3uuid", time.Now())
	hostW1 := test.NewHost(t, ds, "hostW1", "4", "hostW1key", "hostW1uuid", time.Now(), test.WithPlatform("windows"))
	hostW2 := test.NewHost(t, ds, "hostW2", "5", "hostW2key", "hostW2uuid", time.Now(), test.WithPlatform("windows"))
	hostW3 := test.NewHost(t, ds, "hostW3", "6", "hostW3key", "hostW3uuid", time.Now(), test.WithPlatform("windows"))

	// create profiles that use the IdP variables, and one that doesn't
	profUsername, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("a", "a", 0), nil)
	require.NoError(t, err)
	profGroup, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("b", "b", 0), nil)
	require.NoError(t, err)
	profAll, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("c", "c", 0), nil)
	require.NoError(t, err)
	profNone, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("d", "d", 0), nil)
	require.NoError(t, err)

	profWUsername, err := ds.NewMDMWindowsConfigProfile(ctx, *generateWindowsCP("w", "w", 0), nil)
	require.NoError(t, err)
	profWGroup, err := ds.NewMDMWindowsConfigProfile(ctx, *generateWindowsCP("x", "x", 0), nil)
	require.NoError(t, err)
	profWAll, err := ds.NewMDMWindowsConfigProfile(ctx, *generateWindowsCP("y", "y", 0), nil)
	require.NoError(t, err)
	profWNone, err := ds.NewMDMWindowsConfigProfile(ctx, *generateWindowsCP("z", "z", 0), nil)
	require.NoError(t, err)

	t.Logf("profUsername=%s, profGroup=%s, profAll=%s, profNone=%s", profUsername.ProfileUUID, profGroup.ProfileUUID, profAll.ProfileUUID, profNone.ProfileUUID)

	// insert the relationship between profile and variables
	varsPerProfile := map[string][]string{
		profUsername.ProfileUUID:  {string(fleet.FleetVarHostEndUserIDPUsername), string(fleet.FleetVarHostEndUserIDPUsernameLocalPart)},
		profWUsername.ProfileUUID: {string(fleet.FleetVarHostEndUserIDPUsername), string(fleet.FleetVarHostEndUserIDPUsernameLocalPart)},
		profGroup.ProfileUUID:     {string(fleet.FleetVarHostEndUserIDPGroups)},
		profWGroup.ProfileUUID:    {string(fleet.FleetVarHostEndUserIDPGroups)},
		profAll.ProfileUUID:       {string(fleet.FleetVarHostEndUserIDPUsername), string(fleet.FleetVarHostEndUserIDPUsernameLocalPart), string(fleet.FleetVarHostEndUserIDPGroups)},
		profWAll.ProfileUUID:      {string(fleet.FleetVarHostEndUserIDPUsername), string(fleet.FleetVarHostEndUserIDPUsernameLocalPart), string(fleet.FleetVarHostEndUserIDPGroups)},
	}
	for profUUID, vars := range varsPerProfile {
		column := "apple_profile_uuid"
		if strings.HasPrefix(profUUID, "w") {
			column = "windows_profile_uuid"
		}
		for _, v := range vars {
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx, fmt.Sprintf(`INSERT INTO mdm_configuration_profile_variables (%s, fleet_variable_id)
					SELECT ?, id FROM fleet_variables WHERE name = ?`, column), profUUID, "FLEET_VAR_"+v)
				return err
			})
		}
	}

	// create some scim users and assign one to hosts 1/4 and 2/5
	scimUser1, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "a@example.com"})
	require.NoError(t, err)
	scimUser2, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "b@example.com"})
	require.NoError(t, err)
	scimUser3, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "c@example.com"})
	require.NoError(t, err)
	err = ds.associateHostWithScimUser(ctx, host1.ID, scimUser1)
	require.NoError(t, err)
	err = ds.associateHostWithScimUser(ctx, hostW1.ID, scimUser1)
	require.NoError(t, err)
	err = ds.associateHostWithScimUser(ctx, host2.ID, scimUser2)
	require.NoError(t, err)
	err = ds.associateHostWithScimUser(ctx, hostW2.ID, scimUser2)
	require.NoError(t, err)

	// no profiles exist yet for any host, so this setup hasn't triggered anything
	assertHostProfileStatus(t, ds, host1.UUID)
	assertHostProfileStatus(t, ds, host2.UUID)
	assertHostProfileStatus(t, ds, host3.UUID)
	assertHostProfileStatus(t, ds, hostW1.UUID)
	assertHostProfileStatus(t, ds, hostW2.UUID)
	assertHostProfileStatus(t, ds, hostW3.UUID)

	// mark all profiles as installed on all hosts
	forceSetAppleHostProfileStatus(t, ds, host1.UUID, profNone, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host2.UUID, profNone, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host3.UUID, profNone, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host1.UUID, profUsername, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host2.UUID, profUsername, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host3.UUID, profUsername, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host1.UUID, profGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host2.UUID, profGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host3.UUID, profGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host1.UUID, profAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host2.UUID, profAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host3.UUID, profAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW1.UUID, profWNone, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW2.UUID, profWNone, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW3.UUID, profWNone, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW1.UUID, profWUsername, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW2.UUID, profWUsername, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW3.UUID, profWUsername, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW1.UUID, profWGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW2.UUID, profWGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW3.UUID, profWGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW1.UUID, profWAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW2.UUID, profWAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW3.UUID, profWAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)

	// Reconcile the status rollup to a known baseline before the resends below.
	require.NoError(t, ds.ReconcileWindowsProfilesStatus(ctx))
	rollup := readWindowsProfilesStatusRollup(t, ds)
	require.Equal(t, string(fleet.MDMDeliveryVerifying), rollup[hostW1.UUID])

	// change username of scim user 1
	_, err = ds.ReplaceScimUser(ctx, &fleet.ScimUser{ID: scimUser1, UserName: "A@example.com"})
	require.NoError(t, err)

	// this triggered a resend of profUsername and profAll on host1 and hostW1
	assertHostProfileStatus(t, ds, host1.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, host2.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, host3.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW1.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, hostW2.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW3.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryVerifying})

	// The resend reset two of hostW1's profiles, so the rollup that backs the OS settings summary and the hosts list filter
	// has to follow it into pending on the same transaction, while the untouched hosts stay verifying.
	rollup = readWindowsProfilesStatusRollup(t, ds)
	require.Equal(t, string(fleet.MDMDeliveryPending), rollup[hostW1.UUID])
	require.Equal(t, string(fleet.MDMDeliveryVerifying), rollup[hostW2.UUID])
	require.Equal(t, string(fleet.MDMDeliveryVerifying), rollup[hostW3.UUID])

	// reset the status for host1
	forceSetAppleHostProfileStatus(t, ds, host1.UUID, profUsername, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host1.UUID, profAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW1.UUID, profWUsername, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW1.UUID, profWAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)

	// create a scim group for user1 and user2
	group1, err := ds.CreateScimGroup(ctx, &fleet.ScimGroup{DisplayName: "g1", ScimUsers: []uint{scimUser1, scimUser2}})
	require.NoError(t, err)

	// this triggered a resend of profGroup and profAll on host1 and host2
	assertHostProfileStatus(t, ds, host1.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, host2.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, host3.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW1.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, hostW2.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, hostW3.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryVerifying})

	// reset the statuses
	forceSetAppleHostProfileStatus(t, ds, host1.UUID, profGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host1.UUID, profAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host2.UUID, profGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host2.UUID, profAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW1.UUID, profWGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW1.UUID, profWAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW2.UUID, profWGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW2.UUID, profWAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)

	// create another scim group with no user and update other properties of
	// user1, does not trigger anything
	group2, err := ds.CreateScimGroup(ctx, &fleet.ScimGroup{DisplayName: "g2"})
	require.NoError(t, err)
	_, err = ds.ReplaceScimUser(ctx, &fleet.ScimUser{ID: scimUser1, UserName: "A@example.com", Active: new(true)})
	require.NoError(t, err)

	assertHostProfileStatus(t, ds, host1.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, host2.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, host3.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW1.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW2.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW3.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryVerifying})

	// change group1's name, affects host1 and host2 (via user1 and user2)
	err = ds.ReplaceScimGroup(ctx, &fleet.ScimGroup{ID: group1, DisplayName: "G1", ScimUsers: []uint{scimUser1, scimUser2}})
	require.NoError(t, err)

	assertHostProfileStatus(t, ds, host1.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, host2.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, host3.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW1.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, hostW2.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, hostW3.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryVerifying})

	// reset the statuses
	forceSetAppleHostProfileStatus(t, ds, host1.UUID, profGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host1.UUID, profAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host2.UUID, profGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host2.UUID, profAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW1.UUID, profWGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW1.UUID, profWAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW2.UUID, profWGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW2.UUID, profWAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)

	// assign user3 as IdP user of host3
	err = ds.associateHostWithScimUser(ctx, host3.ID, scimUser3)
	require.NoError(t, err)
	err = ds.associateHostWithScimUser(ctx, hostW3.ID, scimUser3)
	require.NoError(t, err)

	// affects host3
	assertHostProfileStatus(t, ds, host1.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, host2.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, host3.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, hostW1.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW2.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW3.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryPending})

	// reset the statuses
	forceSetAppleHostProfileStatus(t, ds, host3.UUID, profUsername, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host3.UUID, profGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host3.UUID, profAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW3.UUID, profWUsername, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW3.UUID, profWGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW3.UUID, profWAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)

	// add user3 and remove user2 from the group
	err = ds.ReplaceScimGroup(ctx, &fleet.ScimGroup{ID: group1, DisplayName: "G1", ScimUsers: []uint{scimUser1, scimUser3}})
	require.NoError(t, err)

	// affects host2 and host3, not host1 because user2 is not its IdP user (it
	// is an extra one)
	assertHostProfileStatus(t, ds, host1.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, host2.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, host3.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, hostW1.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW2.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, hostW3.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryPending})

	// reset the statuses
	forceSetAppleHostProfileStatus(t, ds, host2.UUID, profGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host2.UUID, profAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host3.UUID, profGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host3.UUID, profAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW2.UUID, profWGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW2.UUID, profWAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW3.UUID, profWGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW3.UUID, profWAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)

	// delete group2, has no user so no effect
	err = ds.DeleteScimGroup(ctx, group2)
	require.NoError(t, err)

	assertHostProfileStatus(t, ds, host1.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, host2.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, host3.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW1.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW2.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW3.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryVerifying})

	// delete user3, affects only host3 (not the official IdP user for host1)
	_, err = ds.DeleteScimUser(ctx, scimUser3)
	require.NoError(t, err)

	assertHostProfileStatus(t, ds, host1.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, host2.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, host3.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, hostW1.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW2.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW3.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryPending})

	// reset the statuses
	forceSetAppleHostProfileStatus(t, ds, host3.UUID, profUsername, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host3.UUID, profGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host3.UUID, profAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW3.UUID, profWUsername, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW3.UUID, profWGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW3.UUID, profWAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)

	// delete user1
	_, err = ds.DeleteScimUser(ctx, scimUser1)
	require.NoError(t, err)
	// add user2 as new user for host1
	err = ds.associateHostWithScimUser(ctx, host1.ID, scimUser2)
	require.NoError(t, err)
	err = ds.associateHostWithScimUser(ctx, hostW1.ID, scimUser2)
	require.NoError(t, err)

	assertHostProfileStatus(t, ds, host1.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, host2.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, host3.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW1.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, hostW2.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW3.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryVerifying})

	// reset the statuses, but set username operation to remove
	forceSetAppleHostProfileStatus(t, ds, host1.UUID, profUsername, fleet.MDMOperationTypeRemove, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host1.UUID, profGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host1.UUID, profAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW1.UUID, profWUsername, fleet.MDMOperationTypeRemove, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW1.UUID, profWGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW1.UUID, profWAll, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)

	// update name of user2, will affect host1 and host2, but NOT the
	// profUsername of host1 because it is not installed (it is removed)
	_, err = ds.ReplaceScimUser(ctx, &fleet.ScimUser{ID: scimUser2, UserName: "B@example.com", GivenName: new("B")})
	require.NoError(t, err)

	assertHostProfileStatus(t, ds, host1.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, host2.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, host3.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profAll.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW1.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, hostW2.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, hostW3.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWAll.ProfileUUID, fleet.MDMDeliveryVerifying})
}

func testTriggerResendIdPProfilesOnlyForChangedAttributes(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host := test.NewHost(t, ds, "host1", "1", "host1key", "host1uuid", time.Now())
	hostW := test.NewHost(t, ds, "hostW1", "2", "hostW1key", "hostW1uuid", time.Now(), test.WithPlatform("windows"))

	profExternalID, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("a", "a", 0), nil)
	require.NoError(t, err)
	profNone, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("b", "b", 0), nil)
	require.NoError(t, err)
	profUsername, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("c", "c", 0), nil)
	require.NoError(t, err)
	profWExternalID, err := ds.NewMDMWindowsConfigProfile(ctx, *generateWindowsCP("w", "w", 0), nil)
	require.NoError(t, err)

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO mdm_configuration_profile_variables (apple_profile_uuid, fleet_variable_id)
			SELECT ?, id FROM fleet_variables WHERE name = ?`, profExternalID.ProfileUUID, "FLEET_VAR_"+string(fleet.FleetVarHostEndUserIDPExternalID))
		if err != nil {
			return err
		}
		_, err = q.ExecContext(ctx, `INSERT INTO mdm_configuration_profile_variables (apple_profile_uuid, fleet_variable_id)
			SELECT ?, id FROM fleet_variables WHERE name = ?`, profUsername.ProfileUUID, "FLEET_VAR_"+string(fleet.FleetVarHostEndUserIDPUsername))
		if err != nil {
			return err
		}
		_, err = q.ExecContext(ctx, `INSERT INTO mdm_configuration_profile_variables (windows_profile_uuid, fleet_variable_id)
			SELECT ?, id FROM fleet_variables WHERE name = ?`, profWExternalID.ProfileUUID, "FLEET_VAR_"+string(fleet.FleetVarHostEndUserIDPExternalID))
		return err
	})

	scimUser, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "a@example.com", ExternalID: new("ext-1")})
	require.NoError(t, err)
	require.NoError(t, ds.associateHostWithScimUser(ctx, host.ID, scimUser))
	require.NoError(t, ds.associateHostWithScimUser(ctx, hostW.ID, scimUser))

	setAllVerifying := func() {
		forceSetAppleHostProfileStatus(t, ds, host.UUID, profExternalID, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
		forceSetAppleHostProfileStatus(t, ds, host.UUID, profNone, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
		forceSetAppleHostProfileStatus(t, ds, host.UUID, profUsername, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
		forceSetWindowsHostProfileStatus(t, ds, hostW.UUID, profWExternalID, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	}
	setAllVerifying()

	// same external ID, nothing to resend
	_, err = ds.ReplaceScimUser(ctx, &fleet.ScimUser{ID: scimUser, UserName: "a@example.com", ExternalID: new("ext-1")})
	require.NoError(t, err)
	assertHostProfileStatus(t, ds, host.UUID,
		hostProfileStatus{profExternalID.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW.UUID,
		hostProfileStatus{profWExternalID.ProfileUUID, fleet.MDMDeliveryVerifying})

	for _, newExternalID := range []*string{new("ext-2"), nil} {
		_, err = ds.ReplaceScimUser(ctx, &fleet.ScimUser{ID: scimUser, UserName: "a@example.com", ExternalID: newExternalID})
		require.NoError(t, err)
		assertHostProfileStatus(t, ds, host.UUID,
			hostProfileStatus{profExternalID.ProfileUUID, fleet.MDMDeliveryPending},
			hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
			hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying})
		assertHostProfileStatus(t, ds, hostW.UUID,
			hostProfileStatus{profWExternalID.ProfileUUID, fleet.MDMDeliveryPending})
		setAllVerifying()
	}

	// neither profile uses the department
	_, err = ds.ReplaceScimUser(ctx, &fleet.ScimUser{ID: scimUser, UserName: "a@example.com", Department: new("Eng")})
	require.NoError(t, err)
	assertHostProfileStatus(t, ds, host.UUID,
		hostProfileStatus{profExternalID.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW.UUID,
		hostProfileStatus{profWExternalID.ProfileUUID, fleet.MDMDeliveryVerifying})

	_, err = ds.ReplaceScimUser(ctx, &fleet.ScimUser{ID: scimUser, UserName: "b@example.com", Department: new("Eng")})
	require.NoError(t, err)
	assertHostProfileStatus(t, ds, host.UUID,
		hostProfileStatus{profExternalID.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, hostW.UUID,
		hostProfileStatus{profWExternalID.ProfileUUID, fleet.MDMDeliveryVerifying})
}

func testSetIDPHostDeviceMappingResendsIdPUsernameProfiles(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host := test.NewHost(t, ds, "idpmap1", "1", "idpmap1key", "idpmap1uuid", time.Now())
	hostW := test.NewHost(t, ds, "idpmapW1", "2", "idpmapW1key", "idpmapW1uuid", time.Now(), test.WithPlatform("windows"))
	linked := test.NewHost(t, ds, "idpmap2", "3", "idpmap2key", "idpmap2uuid", time.Now())
	sso := test.NewHost(t, ds, "idpmap3", "4", "idpmap3key", "idpmap3uuid", time.Now())
	entra := test.NewHost(t, ds, "idpmap4", "5", "idpmap4key", "idpmap4uuid", time.Now())
	entraLinked := test.NewHost(t, ds, "idpmap5", "6", "idpmap5key", "idpmap5uuid", time.Now())
	android := test.NewHost(t, ds, "idpmapA1", "7", "idpmapA1key", "idpmapA1uuid", time.Now(), test.WithPlatform("android"))

	profUsername, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("a", "a", 0), []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPUsername})
	require.NoError(t, err)
	profLocalPart, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("b", "b", 0), []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPUsernameLocalPart})
	require.NoError(t, err)
	profDepartment, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("c", "c", 0), []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPDepartment})
	require.NoError(t, err)
	profWUsername, err := ds.NewMDMWindowsConfigProfile(ctx, *generateWindowsCP("w", "w", 0), []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPUsername})
	require.NoError(t, err)

	setAllVerifying := func() {
		for _, h := range []*fleet.Host{host, linked, sso, entra, entraLinked} {
			for _, p := range []*fleet.MDMAppleConfigProfile{profUsername, profLocalPart, profDepartment} {
				forceSetAppleHostProfileStatus(t, ds, h.UUID, p, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
			}
		}
		forceSetWindowsHostProfileStatus(t, ds, hostW.UUID, profWUsername, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	}

	// without a SCIM user, the first value and every change resend the profiles using the IdP username
	for _, email := range []string{"manual.one@example.com", "manual.two@example.com"} {
		setAllVerifying()
		_, err = ds.SetOrUpdateIDPHostDeviceMapping(ctx, host.ID, email)
		require.NoError(t, err)
		_, err = ds.SetOrUpdateIDPHostDeviceMapping(ctx, hostW.ID, email)
		require.NoError(t, err)
		assertHostProfileStatus(t, ds, host.UUID,
			hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryPending},
			hostProfileStatus{profLocalPart.ProfileUUID, fleet.MDMDeliveryPending},
			hostProfileStatus{profDepartment.ProfileUUID, fleet.MDMDeliveryVerifying})
		assertHostProfileStatus(t, ds, hostW.UUID,
			hostProfileStatus{profWUsername.ProfileUUID, fleet.MDMDeliveryPending})
		// other hosts are untouched
		assertHostProfileStatus(t, ds, linked.UUID,
			hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
			hostProfileStatus{profLocalPart.ProfileUUID, fleet.MDMDeliveryVerifying},
			hostProfileStatus{profDepartment.ProfileUUID, fleet.MDMDeliveryVerifying})
	}

	// a SCIM user supplies the username, and the caller's link change resends instead
	scimUserID, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "linked@example.com"})
	require.NoError(t, err)
	require.NoError(t, ds.associateHostWithScimUser(ctx, linked.ID, scimUserID))
	setAllVerifying()
	_, err = ds.SetOrUpdateIDPHostDeviceMapping(ctx, linked.ID, "manual.three@example.com")
	require.NoError(t, err)
	assertHostProfileStatus(t, ds, linked.UUID,
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profLocalPart.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profDepartment.ProfileUUID, fleet.MDMDeliveryVerifying})

	// leaves the host with only this mapping
	setHostEmail := func(h *fleet.Host, email, source string) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if _, err := q.ExecContext(ctx, `DELETE FROM host_emails WHERE host_id = ?`, h.ID); err != nil {
				return err
			}
			_, err := q.ExecContext(ctx, `INSERT INTO host_emails (email, host_id, source) VALUES (?, ?, ?)`, email, h.ID, source)
			return err
		})
	}

	// saving the username the host already has from SSO resends nothing, but a change in case alone does. Replacing an
	// Entra join row always resends, because IdP variables never resolved from that unverified user.
	for _, tc := range []struct {
		email       string
		ssoStatus   fleet.MDMDeliveryStatus
		entraStatus fleet.MDMDeliveryStatus
	}{
		{"fallback.user@example.com", fleet.MDMDeliveryVerifying, fleet.MDMDeliveryPending},
		{"Fallback.User@example.com", fleet.MDMDeliveryPending, fleet.MDMDeliveryPending},
	} {
		for h, source := range map[*fleet.Host]string{sso: fleet.DeviceMappingMDMIdpAccounts, entra: fleet.DeviceMappingEntraJoin} {
			status := tc.ssoStatus
			if source == fleet.DeviceMappingEntraJoin {
				status = tc.entraStatus
			}
			setHostEmail(h, "fallback.user@example.com", source)
			setAllVerifying()
			certs, err := ds.SetOrUpdateIDPHostDeviceMapping(ctx, h.ID, tc.email)
			require.NoError(t, err)
			require.Empty(t, certs)
			assertHostProfileStatus(t, ds, h.UUID,
				hostProfileStatus{profUsername.ProfileUUID, status},
				hostProfileStatus{profLocalPart.ProfileUUID, status},
				hostProfileStatus{profDepartment.ProfileUUID, fleet.MDMDeliveryVerifying})
		}
	}

	// replacing an Entra join mapping drops its SCIM link, which resends every IdP variable
	entraScimUserID, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "entra.linked@example.com"})
	require.NoError(t, err)
	setHostEmail(entraLinked, "entra.linked@example.com", fleet.DeviceMappingEntraJoin)
	require.NoError(t, ds.associateHostWithScimUser(ctx, entraLinked.ID, entraScimUserID))
	setAllVerifying()
	_, err = ds.SetOrUpdateIDPHostDeviceMapping(ctx, entraLinked.ID, "manual.four@example.com")
	require.NoError(t, err)
	_, err = ds.ScimUserByHostID(ctx, entraLinked.ID)
	require.True(t, fleet.IsNotFound(err))
	assertHostProfileStatus(t, ds, entraLinked.UUID,
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profLocalPart.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profDepartment.ProfileUUID, fleet.MDMDeliveryPending})

	// certificate templates that use the IdP username are resent and returned
	ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
		Type:      string(fleet.CATypeCustomSCEPProxy),
		Name:      new("idpmap_ca"),
		URL:       new("https://ca.example.com"),
		Challenge: new("challenge"),
	})
	require.NoError(t, err)
	certTemplate, err := ds.CreateCertificateTemplate(ctx, &fleet.CertificateTemplate{
		Name:                   "idpmap-cert",
		CertificateAuthorityID: ca.ID,
		SubjectName:            "CN=$FLEET_VAR_HOST_END_USER_IDP_USERNAME",
	})
	require.NoError(t, err)
	require.NoError(t, ds.SetCertificateTemplateVariables(ctx, certTemplate.ID, []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPUsername}))
	require.NoError(t, ds.BulkInsertHostCertificateTemplates(ctx, []fleet.HostCertificateTemplate{{
		HostUUID:              android.UUID,
		CertificateTemplateID: certTemplate.ID,
		Status:                fleet.CertificateTemplateDelivered,
		OperationType:         fleet.MDMOperationTypeInstall,
		Name:                  certTemplate.Name,
	}}))

	certs, err := ds.SetOrUpdateIDPHostDeviceMapping(ctx, android.ID, "manual.five@example.com")
	require.NoError(t, err)
	require.Len(t, certs, 1)
	require.Equal(t, android.ID, certs[0].HostID)
	require.Equal(t, certTemplate.ID, certs[0].CertificateTemplateID)
	var certStatus string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &certStatus,
			`SELECT status FROM host_certificate_templates WHERE host_uuid = ? AND certificate_template_id = ?`, android.UUID, certTemplate.ID)
	})
	require.Equal(t, string(fleet.CertificateTemplatePending), certStatus)
}

// newDigiCertCA creates a DigiCert CA with the given certificate fields.
func newDigiCertCA(t *testing.T, ds *Datastore, name, commonName, seatID string, upns *[]string) *fleet.CertificateAuthority {
	ca, err := ds.NewCertificateAuthority(t.Context(), &fleet.CertificateAuthority{
		Type: string(fleet.CATypeDigiCert), Name: &name, URL: new("https://example.com"), APIToken: new("token"), ProfileID: new("profile"),
		CertificateCommonName: &commonName, CertificateUserPrincipalNames: upns, CertificateSeatID: &seatID,
	})
	require.NoError(t, err)
	return ca
}

// newDigiCertProfile creates an Apple profile that gets its certificate from the named DigiCert CA.
func newDigiCertProfile(t *testing.T, ds *Datastore, name, caName string, teamID uint) *fleet.MDMAppleConfigProfile {
	return newCAProfile(t, ds, fleet.FleetVarDigiCertDataPrefix, name, caName, teamID)
}

// newCAProfile creates an Apple profile that gets its certificate from the named CA, through its dataVar prefix variable.
func newCAProfile(t *testing.T, ds *Datastore, dataVar fleet.FleetVarName, name, caName string, teamID uint) *fleet.MDMAppleConfigProfile {
	cp := generateAppleCP(name, name, teamID)
	cp.Mobileconfig = []byte("<data>" + dataVar.WithPrefix() + caName + "</data>")
	profile, err := ds.NewMDMAppleConfigProfile(t.Context(), *cp, []fleet.FleetVarName{fleet.FleetVarName(string(dataVar) + caName)})
	require.NoError(t, err)
	return profile
}

func testTriggerResendDigiCertProfiles(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host := test.NewHost(t, ds, "host1", "1", "host1key", "host1uuid", time.Now())
	otherHost := test.NewHost(t, ds, "host2", "2", "host2key", "host2uuid", time.Now())
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "digicert_team"})
	require.NoError(t, err)

	// "ca" is a prefix of "ca_groups", so a resend for "ca" must not match the "ca_groups" profile.
	newDigiCertCA(t, ds, "ca", fleet.FleetVarHostEndUserIDPUsername.WithPrefix(), fleet.FleetVarHostEndUserIDPUsernameLocalPart.WithBraces(), nil)
	newDigiCertCA(t, ds, "ca_groups", "cn", "seat", &[]string{fleet.FleetVarHostEndUserIDPGroups.WithPrefix() + "@example.com"})
	serialCA := newDigiCertCA(t, ds, "ca_serial", fleet.FleetVarHostHardwareSerial.WithPrefix(), "seat", &[]string{"upn"})

	profUsername := newDigiCertProfile(t, ds, "username", "ca", 0)
	profGroups := newDigiCertProfile(t, ds, "groups", "ca_groups", 0)
	profSerial := newDigiCertProfile(t, ds, "serial", "ca_serial", 0)
	profOtherTeam := newDigiCertProfile(t, ds, "other_team", "ca", team.ID) // not the hosts' team, so never resent
	profNone, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("none", "none", 0), nil)
	require.NoError(t, err)
	newEJBCACA(t, ds, "ejbca_ca", fleet.FleetVarHostEndUserIDPDepartment.WithPrefix(), nil, nil)
	newEJBCACA(t, ds, "ejbca_ca_username", "cn", new(fleet.FleetVarHostEndUserIDPExternalID.WithPrefix()), nil)
	profEJBCA := newCAProfile(t, ds, fleet.FleetVarEJBCADataPrefix, "ejbca", "ejbca_ca", 0)
	profEJBCAUsername := newCAProfile(t, ds, fleet.FleetVarEJBCADataPrefix, "ejbca_username", "ejbca_ca_username", 0)
	allProfiles := []*fleet.MDMAppleConfigProfile{
		profUsername, profGroups, profSerial, profOtherTeam, profNone, profEJBCA, profEJBCAUsername,
	}

	checkResend := func(affectedVar fleet.FleetVarName, wantPending ...*fleet.MDMAppleConfigProfile) {
		t.Run(string(affectedVar), func(t *testing.T) {
			for _, p := range allProfiles {
				forceSetAppleHostProfileStatus(t, ds, host.UUID, p, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerified)
				forceSetAppleHostProfileStatus(t, ds, otherHost.UUID, p, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerified)
			}
			ExecAdhocSQL(t, ds, func(tx sqlx.ExtContext) error {
				return triggerResendProfilesUsingVariables(ctx, tx, []uint{host.ID}, []fleet.FleetVarName{affectedVar})
			})
			var want, wantOther []hostProfileStatus
			for _, p := range allProfiles {
				status := fleet.MDMDeliveryVerified
				if slices.Contains(wantPending, p) {
					status = fleet.MDMDeliveryPending
				}
				want = append(want, hostProfileStatus{p.ProfileUUID, status})
				wantOther = append(wantOther, hostProfileStatus{p.ProfileUUID, fleet.MDMDeliveryVerified})
			}
			assertHostProfileStatus(t, ds, host.UUID, want...)
			assertHostProfileStatus(t, ds, otherHost.UUID, wantOther...)
		})
	}

	checkResend(fleet.FleetVarHostEndUserIDPUsername, profUsername)
	checkResend(fleet.FleetVarHostEndUserIDPUsernameLocalPart, profUsername)
	checkResend(fleet.FleetVarHostEndUserIDPGroups, profGroups)
	checkResend(fleet.FleetVarHostEndUserIDPFullname)
	checkResend(fleet.FleetVarHostEndUserIDPDepartment, profEJBCA)
	checkResend(fleet.FleetVarHostEndUserIDPExternalID, profEJBCAUsername)

	// The CA is read at resend time, so an edited CA is picked up without touching the profile.
	require.NoError(t, ds.UpdateCertificateAuthorityByID(ctx, serialCA.ID, &fleet.CertificateAuthority{
		Type: string(fleet.CATypeDigiCert), CertificateCommonName: new(fleet.FleetVarHostEndUserIDPFullname.WithPrefix()),
	}))
	checkResend(fleet.FleetVarHostEndUserIDPFullname, profSerial)
}

// for https://github.com/fleetdm/fleet/issues/28820
func testTriggerResendIdPProfilesOnTeam(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// create a couple hosts to deploy profiles to
	host1 := test.NewHost(t, ds, "host1", "1", "h1key", "host1uuid", time.Now())
	host2 := test.NewHost(t, ds, "host2", "2", "h2key", "host2uuid", time.Now())
	hostW1 := test.NewHost(t, ds, "hostW1", "3", "hw1key", "hostW1uuid", time.Now(), test.WithPlatform("windows"))
	hostW2 := test.NewHost(t, ds, "hostW2", "4", "hw2key", "hostW2uuid", time.Now(), test.WithPlatform("windows"))

	// create a team and make host2 part of that team
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host2.ID, hostW2.ID}))
	require.NoError(t, err)

	// create some profiles with/without vars on the team
	profGroup, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("a", "a", team.ID), []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPGroups})
	require.NoError(t, err)
	profNone, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("b", "b", team.ID), nil)
	require.NoError(t, err)
	profWGroup, err := ds.NewMDMWindowsConfigProfile(ctx, *generateWindowsCP("wa", "wa", team.ID), []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPGroups})
	require.NoError(t, err)
	profWNone, err := ds.NewMDMWindowsConfigProfile(ctx, *generateWindowsCP("wb", "wb", team.ID), nil)
	require.NoError(t, err)

	t.Logf("profGroup=%s, profNone=%s", profGroup.ProfileUUID, profNone.ProfileUUID)
	t.Logf("profWGroup=%s, profWNone=%s", profWGroup.ProfileUUID, profWNone.ProfileUUID)

	// create some scim data
	scimUser1, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "a@example.com"})
	require.NoError(t, err)
	scimUser2, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "b@example.com"})
	require.NoError(t, err)
	err = ds.associateHostWithScimUser(ctx, host2.ID, scimUser1)
	require.NoError(t, err)
	err = ds.associateHostWithScimUser(ctx, hostW2.ID, scimUser1)
	require.NoError(t, err)
	group1, err := ds.CreateScimGroup(ctx, &fleet.ScimGroup{DisplayName: "g1", ScimUsers: []uint{scimUser1, scimUser2}})
	require.NoError(t, err)

	forceSetAppleHostProfileStatus(t, ds, host2.UUID, profGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host2.UUID, profNone, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW2.UUID, profWGroup, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, hostW2.UUID, profWNone, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)

	assertHostProfileStatus(t, ds, host1.UUID)
	assertHostProfileStatus(t, ds, hostW1.UUID)
	assertHostProfileStatus(t, ds, host2.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertHostProfileStatus(t, ds, hostW2.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryVerifying})

	// remove user 1 from group, affects the host2 profile
	err = ds.ReplaceScimGroup(ctx, &fleet.ScimGroup{ID: group1, DisplayName: "g1", ScimUsers: []uint{scimUser2}})
	require.NoError(t, err)

	assertHostProfileStatus(t, ds, host1.UUID)
	assertHostProfileStatus(t, ds, hostW1.UUID)
	// the bug was failing this check, profNone was set to Pending although only
	// profGroup should have changed.
	assertHostProfileStatus(t, ds, host2.UUID,
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profGroup.ProfileUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, hostW2.UUID,
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profWGroup.ProfileUUID, fleet.MDMDeliveryPending})
}

type hostProfileStatus struct {
	ProfileUUID string
	Status      fleet.MDMDeliveryStatus
}

func assertHostProfileStatus(t *testing.T, ds *Datastore, hostUUID string, wantProfiles ...hostProfileStatus) {
	withOpProfiles := make([]hostProfileOpStatus, 0, len(wantProfiles))
	for _, p := range wantProfiles {
		withOpProfiles = append(withOpProfiles, hostProfileOpStatus{
			ProfileUUID: p.ProfileUUID,
			Status:      p.Status,
			OpType:      fleet.MDMOperationTypeInstall,
		})
	}
	assertHostProfileOpStatus(t, ds, hostUUID, withOpProfiles...)
}

type hostProfileOpStatus struct {
	ProfileUUID string
	Status      fleet.MDMDeliveryStatus
	OpType      fleet.MDMOperationType
}

func assertHostProfileOpStatus(t *testing.T, ds *Datastore, hostUUID string, wantProfiles ...hostProfileOpStatus) {
	ctx := t.Context()
	winProfs, err := ds.GetHostMDMWindowsProfiles(ctx, hostUUID)
	require.NoError(t, err)
	appleProfs, err := ds.GetHostMDMAppleProfiles(ctx, hostUUID)
	require.NoError(t, err)
	androidProfs, err := ds.GetHostMDMAndroidProfiles(ctx, hostUUID)
	require.NoError(t, err)

	type commonHostProf struct {
		Status      fleet.MDMDeliveryStatus
		Type        fleet.MDMOperationType
		ProfileUUID string
	}
	profs := make([]commonHostProf, 0, len(appleProfs)+len(winProfs)+len(androidProfs))
	for _, wp := range winProfs {
		var status fleet.MDMDeliveryStatus
		if wp.Status == nil {
			status = fleet.MDMDeliveryPending
		} else {
			status = *wp.Status
		}
		profs = append(profs, commonHostProf{
			ProfileUUID: wp.ProfileUUID,
			Status:      status,
			Type:        wp.OperationType,
		})
	}
	for _, ap := range appleProfs {
		var status fleet.MDMDeliveryStatus
		if ap.Status == nil {
			status = fleet.MDMDeliveryPending
		} else {
			status = *ap.Status
		}
		profs = append(profs, commonHostProf{
			ProfileUUID: ap.ProfileUUID,
			Status:      status,
			Type:        ap.OperationType,
		})
	}
	for _, anp := range androidProfs {
		var status fleet.MDMDeliveryStatus
		if anp.Status == nil {
			status = fleet.MDMDeliveryPending
		} else {
			status = *anp.Status
		}
		profs = append(profs, commonHostProf{
			ProfileUUID: anp.ProfileUUID,
			Status:      status,
			Type:        anp.OperationType,
		})
	}

	require.Len(t, profs, len(wantProfiles))

	// index the status of the actual profiles for quick lookup
	profStatus := make(map[string]fleet.MDMDeliveryStatus, len(profs))
	profOpType := make(map[string]fleet.MDMOperationType, len(profs))
	for _, prof := range profs {
		profStatus[prof.ProfileUUID] = prof.Status
		profOpType[prof.ProfileUUID] = prof.Type
	}
	for _, want := range wantProfiles {
		status, ok := profStatus[want.ProfileUUID]
		require.True(t, ok, "profile %s not found in host %s", want.ProfileUUID, hostUUID)
		assert.Equal(t, want.Status, status, "profile %s", want.ProfileUUID)
		assert.Equal(t, want.OpType, profOpType[want.ProfileUUID], "profile %s", want.ProfileUUID)
	}
}

// helper function to force-set a host profile status
func forceSetAppleHostProfileStatus(t *testing.T, ds *Datastore, hostUUID string, profile *fleet.MDMAppleConfigProfile, operation fleet.MDMOperationType, status fleet.MDMDeliveryStatus) {
	ctx := t.Context()

	// empty status string means set to NULL
	var actualStatus *fleet.MDMDeliveryStatus
	if status != "" {
		actualStatus = &status
	}

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_apple_profiles
				(profile_identifier, host_uuid, status, operation_type, command_uuid, profile_name, checksum, profile_uuid)
			VALUES
				(?, ?, ?, ?, ?, ?, UNHEX(MD5(?)), ?)
			ON DUPLICATE KEY UPDATE
				status = VALUES(status),
				operation_type = VALUES(operation_type)
			`,
			profile.Identifier, hostUUID, actualStatus, operation, uuid.NewString(), profile.Name, profile.Mobileconfig, profile.ProfileUUID)
		return err
	})
}

func testExistingScimUserIDs(t *testing.T, ds *Datastore) {
	users := createTestScimUsers(t, ds)
	userIDs := make([]uint, len(users))
	for i, user := range users {
		userIDs[i] = user.ID
	}

	found, err := ds.ExistingScimUserIDs(t.Context(), nil)
	require.NoError(t, err)
	require.Empty(t, found)

	found, err = ds.ExistingScimUserIDs(t.Context(), append(slices.Clone(userIDs), 99999, 100000))
	require.NoError(t, err)
	require.Equal(t, idSet(userIDs...), found)

	found, err = ds.ExistingScimUserIDs(t.Context(), []uint{99999, 100000})
	require.NoError(t, err)
	require.Empty(t, found)

	// Spans several query batches, with existing IDs in the first and last batch.
	largeIDs := []uint{userIDs[0]}
	for i := range 24990 {
		largeIDs = append(largeIDs, uint(1000000)+uint(i)) // nolint:gosec // dismiss G115 integer overflow
	}
	largeIDs = append(largeIDs, userIDs[1])
	found, err = ds.ExistingScimUserIDs(t.Context(), largeIDs)
	require.NoError(t, err)
	require.Equal(t, idSet(userIDs[0], userIDs[1]), found)
}

func testExistingScimGroupIDs(t *testing.T, ds *Datastore) {
	var groupIDs []uint
	for _, name := range []string{"existing-ids-a", "existing-ids-b"} {
		id, err := ds.CreateScimGroup(t.Context(), &fleet.ScimGroup{DisplayName: name})
		require.NoError(t, err)
		groupIDs = append(groupIDs, id)
	}

	found, err := ds.ExistingScimGroupIDs(t.Context(), nil)
	require.NoError(t, err)
	require.Empty(t, found)

	found, err = ds.ExistingScimGroupIDs(t.Context(), append(slices.Clone(groupIDs), 99999))
	require.NoError(t, err)
	require.Equal(t, idSet(groupIDs...), found)
}

func idSet(ids ...uint) map[uint]struct{} {
	set := make(map[uint]struct{}, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
	}
	return set
}

func testSetOrUpdateHostSCIMUserMapping(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Create test SCIM users
	user1 := fleet.ScimUser{
		UserName:   "mapping-test-user1",
		ExternalID: ptr.String("ext-mapping-123"),
		GivenName:  ptr.String("Test"),
		FamilyName: ptr.String("User1"),
		Active:     ptr.Bool(true),
		Emails: []fleet.ScimUserEmail{
			{
				Email:   "user1@example.com",
				Primary: ptr.Bool(true),
				Type:    ptr.String("work"),
			},
		},
		Department: ptr.String("Engineering"),
	}

	user2 := fleet.ScimUser{
		UserName:   "mapping-test-user2",
		ExternalID: ptr.String("ext-mapping-456"),
		GivenName:  ptr.String("Test"),
		FamilyName: ptr.String("User2"),
		Active:     ptr.Bool(true),
		Emails: []fleet.ScimUserEmail{
			{
				Email:   "user2@example.com",
				Primary: ptr.Bool(true),
				Type:    ptr.String("work"),
			},
		},
		Department: ptr.String("Sales"),
	}

	var err error
	user1.ID, err = ds.CreateScimUser(ctx, &user1)
	require.NoError(t, err)

	user2.ID, err = ds.CreateScimUser(ctx, &user2)
	require.NoError(t, err)

	hostID1 := uint(1)
	hostID2 := uint(2)

	// Create new host-SCIM user mapping
	_, err = ds.SetOrUpdateHostSCIMUserMapping(ctx, hostID1, user1.ID)
	require.NoError(t, err)

	// Verify the mapping was created
	var scimUserID uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &scimUserID,
			"SELECT scim_user_id FROM host_scim_user WHERE host_id = ?", hostID1)
	})
	assert.Equal(t, user1.ID, scimUserID)

	// Test 2: Update existing host-SCIM user mapping
	_, err = ds.SetOrUpdateHostSCIMUserMapping(ctx, hostID1, user2.ID)
	require.NoError(t, err)

	// Verify the mapping was updated (should now point to user2)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &scimUserID,
			"SELECT scim_user_id FROM host_scim_user WHERE host_id = ?", hostID1)
	})
	assert.Equal(t, user2.ID, scimUserID)

	// Verify there's only one mapping for this host
	var count int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &count,
			"SELECT COUNT(*) FROM host_scim_user WHERE host_id = ?", hostID1)
	})
	assert.Equal(t, 1, count)

	// Test 3: Create mapping for a different host
	_, err = ds.SetOrUpdateHostSCIMUserMapping(ctx, hostID2, user1.ID)
	require.NoError(t, err)

	// Verify both hosts have mappings
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &scimUserID,
			"SELECT scim_user_id FROM host_scim_user WHERE host_id = ?", hostID2)
	})
	assert.Equal(t, user1.ID, scimUserID)

	// Verify total mappings
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &count,
			"SELECT COUNT(*) FROM host_scim_user")
	})
	assert.Equal(t, 2, count)

	// Update mapping back to original user for hostID1
	_, err = ds.SetOrUpdateHostSCIMUserMapping(ctx, hostID1, user1.ID)
	require.NoError(t, err)

	// Verify hostID1 now maps to user1
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &scimUserID,
			"SELECT scim_user_id FROM host_scim_user WHERE host_id = ?", hostID1)
	})
	assert.Equal(t, user1.ID, scimUserID)

	// Error case - non-existent SCIM user
	nonExistentUserID := uint(999999)
	_, err = ds.SetOrUpdateHostSCIMUserMapping(ctx, hostID1, nonExistentUserID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "foreign key constraint")

	// Verify that failing update didn't change existing mapping
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &scimUserID,
			"SELECT scim_user_id FROM host_scim_user WHERE host_id = ?", hostID1)
	})
	assert.Equal(t, user1.ID, scimUserID) // Should still be user1

	// Verify the mapping can be queried via ScimUserByHostID
	result, err := ds.ScimUserByHostID(ctx, hostID1)
	require.NoError(t, err)
	assert.Equal(t, user1.ID, result.ID)
	assert.Equal(t, "mapping-test-user1", result.UserName)

	result, err = ds.ScimUserByHostID(ctx, hostID2)
	require.NoError(t, err)
	assert.Equal(t, user1.ID, result.ID)
	assert.Equal(t, "mapping-test-user1", result.UserName)
}

func testTriggerResendCertTemplatesAndAppConfigs(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Create a host.
	host := test.NewHost(t, ds, "android-host", "10", "akey", "androiduuid", time.Now(), test.WithPlatform("android"))

	// --- Certificate template resend ---

	// Create a certificate authority and template.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO certificate_authorities (name, type, url) VALUES ('scim_test_ca', 'custom_scep_proxy', 'https://ca.example.com')`)
		return err
	})
	var caID uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &caID, `SELECT id FROM certificate_authorities WHERE name = 'scim_test_ca'`)
	})

	// Create the cert template.
	certResp, err := ds.CreateCertificateTemplate(ctx, &fleet.CertificateTemplate{
		Name:                   "wifi-cert",
		TeamID:                 0,
		CertificateAuthorityID: caID,
		SubjectName:            "CN=$FLEET_VAR_HOST_END_USER_IDP_USERNAME",
	})
	require.NoError(t, err)

	// Track the variable association.
	err = ds.SetCertificateTemplateVariables(ctx, certResp.ID, []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPUsername})
	require.NoError(t, err)

	// Create a host_certificate_template row in "delivered" status.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO host_certificate_templates (host_uuid, certificate_template_id, status, operation_type, name) VALUES (?, ?, 'delivered', 'install', 'wifi-cert')`,
			host.UUID, certResp.ID)
		return err
	})

	// --- Android configuration profile resend ---

	// Create an Android config profile with a variable.
	androidProfile, err := ds.NewMDMAndroidConfigProfile(ctx, fleet.MDMAndroidConfigProfile{
		TeamID:  new(uint), // team 0
		Name:    "android-var-profile",
		RawJSON: []byte(`{"screenCaptureDisabled": true, "shortSupportMessage": {"defaultMessage": "User $FLEET_VAR_HOST_END_USER_IDP_USERNAME"}}`),
	}, []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPUsername})
	require.NoError(t, err)

	// Create a host_mdm_android_profiles row in "verified" status.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO host_mdm_android_profiles (host_uuid, profile_uuid, profile_name, status, operation_type, checksum) VALUES (?, ?, 'android-var-profile', 'verified', 'install', 'abc123')`,
			host.UUID, androidProfile.ProfileUUID)
		return err
	})

	// --- Managed app config resend ---

	// Insert a VPP app and app config with a variable.
	appID := "com.example.varapp"
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO vpp_apps (adam_id, platform) VALUES (?, 'android')`, appID)
		return err
	})
	var appTeamID int64
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx, `INSERT INTO vpp_apps_teams (adam_id, platform, global_or_team_id, name) VALUES (?, 'android', 0, 'Default version')`, appID)
		if err != nil {
			return err
		}
		appTeamID, err = res.LastInsertId()
		return err
	})

	config := []byte(`{"managedConfiguration":{"user":"$FLEET_VAR_HOST_END_USER_IDP_USERNAME"}}`)
	err = ds.updateAndroidAppConfigurationTx(ctx, ds.writer(ctx), uint(appTeamID), config) //nolint:gosec // dismiss G115
	require.NoError(t, err)

	// Record the app as sent to the host.
	err = ds.BulkUpsertHostAndroidSoftwareInstalls(ctx, []fleet.HostAndroidSoftwareInstall{{
		HostID:        host.ID,
		AdamID:        appID,
		VPPAppTeamID:  new(uint(appTeamID)), //nolint:gosec // dismiss G115
		InstallType:   android.AppStatusAvailable,
		Status:        fleet.AndroidSoftwareInstallStatusVerified,
		PolicyBuiltAt: time.Now(),
	}}, nil)
	require.NoError(t, err)

	// Assign a SCIM user to the host.
	scimUser, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "cert-user@example.com"})
	require.NoError(t, err)
	err = ds.associateHostWithScimUser(ctx, host.ID, scimUser)
	require.NoError(t, err)

	// Change the SCIM user's username — this should trigger resends.
	activities, err := ds.ReplaceScimUser(ctx, &fleet.ScimUser{ID: scimUser, UserName: "new-user@example.com"})
	require.NoError(t, err)

	// Assert that resent_certificate activities were returned.
	require.Len(t, activities, 1)
	assert.Equal(t, host.ID, activities[0].HostID)
	assert.Equal(t, certResp.ID, activities[0].CertificateTemplateID)
	assert.Equal(t, "wifi-cert", activities[0].CertificateName)
	assert.NotEmpty(t, activities[0].HostDisplayName)

	// (1) Assert certificate template was reset to pending.
	var certStatus string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q,
			&certStatus,
			`SELECT status FROM host_certificate_templates WHERE host_uuid = ? AND certificate_template_id = ?`,
			host.UUID, certResp.ID)
	})
	assert.Equal(t, string(fleet.CertificateTemplatePending), certStatus, "cert template should be reset to pending")

	// (2) Assert android config profile was reset to pending (status = NULL).
	var androidProfileStatus *string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q,
			&androidProfileStatus,
			`SELECT status FROM host_mdm_android_profiles WHERE host_uuid = ? AND profile_uuid = ?`,
			host.UUID, androidProfile.ProfileUUID)
	})
	assert.Nil(t, androidProfileStatus, "android profile status should be reset to NULL (pending)")

	// (3) Assert the host's managed app config was flagged for the Android app reconciler.
	installsByHostID, err := ds.ListHostAndroidSoftwareInstalls(ctx, []uint{host.ID})
	require.NoError(t, err)
	require.Len(t, installsByHostID[host.ID], 1)
	require.NotNil(t, installsByHostID[host.ID][appID])
	assert.True(t, installsByHostID[host.ID][appID].NeedsResend, "android app install should be flagged for resend")
}

// scimIdPMappingHost is a host after an IdP-authenticated MDM enrollment and SCIM
// provisioning: linked IdP account, matching device mapping, matched SCIM user.
type scimIdPMappingHost struct {
	host       *fleet.Host
	acct       *fleet.MDMIdPAccount
	scimUserID uint
}

func newScimIdPMappingHost(t *testing.T, ds *Datastore, suffix, acctUsername, acctEmail, scimUserName string) *scimIdPMappingHost {
	t.Helper()
	ctx := t.Context()

	host := newScimIdPMappingHostOnly(t, ds, suffix)
	acct := insertScimIdPAccount(t, ds, acctUsername, acctEmail)
	_, err := ds.AssociateHostMDMIdPAccount(ctx, host.UUID, acct.UUID)
	require.NoError(t, err)

	scimUserID, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: scimUserName})
	require.NoError(t, err)

	scimUser, err := ds.ScimUserByHostID(ctx, host.ID)
	require.NoError(t, err)
	require.Equal(t, scimUserID, scimUser.ID)
	requireHostIdPDeviceMapping(t, ds, host.ID, acctEmail)

	return &scimIdPMappingHost{host: host, acct: acct, scimUserID: scimUserID}
}

func newScimIdPMappingHostOnly(t *testing.T, ds *Datastore, suffix string) *fleet.Host {
	t.Helper()
	return test.NewHost(t, ds, "idpmap-"+suffix, "10.0.0.1", "idpmap-key-"+suffix, "idpmap-uuid-"+suffix, time.Now())
}

func insertScimIdPAccount(t *testing.T, ds *Datastore, username, email string) *fleet.MDMIdPAccount {
	t.Helper()
	ctx := t.Context()

	require.NoError(t, ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{
		Username: username,
		Fullname: "Full " + username,
		Email:    email,
	}))
	// InsertMDMIdPAccount lets MySQL generate the UUID, so read it back
	acct, err := ds.GetMDMIdPAccountByEmail(ctx, email)
	require.NoError(t, err)
	return acct
}

// requireHostIdPDeviceMapping asserts a single IdP device mapping with the wanted
// email and returns its host_emails row ID.
func requireHostIdPDeviceMapping(t *testing.T, ds *Datastore, hostID uint, wantEmail string) uint {
	t.Helper()

	mappings, err := ds.ListHostDeviceMapping(t.Context(), hostID)
	require.NoError(t, err)

	var idpMappings []*fleet.HostDeviceMapping
	for _, m := range mappings {
		if m.Source == fleet.DeviceMappingMDMIdpAccounts {
			idpMappings = append(idpMappings, m)
		}
	}
	require.Len(t, idpMappings, 1)
	require.Equal(t, wantEmail, idpMappings[0].Email)
	return idpMappings[0].ID
}

func hostMDMIdPAccountUUID(t *testing.T, ds *Datastore, hostUUID string) string {
	t.Helper()

	var acctUUIDs []string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(t.Context(), q, &acctUUIDs,
			`SELECT account_uuid FROM host_mdm_idp_accounts WHERE host_uuid = ?`, hostUUID)
	})
	require.Len(t, acctUUIDs, 1)
	return acctUUIDs[0]
}

func testReplaceScimUserRenameUpdatesHostIdPMapping(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	t.Run("rename propagates to the host IdP device mapping", func(t *testing.T) {
		const oldName, newName = "alice@example.com", "alice.smith@example.com"
		fx := newScimIdPMappingHost(t, ds, "propagate", "alice", oldName, oldName)
		rowID := requireHostIdPDeviceMapping(t, ds, fx.host.ID, oldName)

		_, err := ds.ReplaceScimUser(ctx, &fleet.ScimUser{ID: fx.scimUserID, UserName: newName})
		require.NoError(t, err)

		// rewritten in place: same row id, same source
		require.Equal(t, rowID, requireHostIdPDeviceMapping(t, ds, fx.host.ID, newName))

		// a host without a SCIM user takes its IdP username from this source
		emails, err := ds.GetHostEmails(ctx, fx.host.UUID, fleet.DeviceMappingMDMIdpAccounts)
		require.NoError(t, err)
		require.Equal(t, []string{newName}, emails)

		acct, err := ds.GetMDMIdPAccountByUUID(ctx, fx.acct.UUID)
		require.NoError(t, err)
		require.Equal(t, newName, acct.Email)
		require.Equal(t, "alice.smith", acct.Username)

		// the IdP rows stay out of other_emails on host details
		endUsers, err := fleet.GetEndUsers(ctx, ds, fx.host.ID)
		require.NoError(t, err)
		require.Len(t, endUsers, 1)
		require.Empty(t, endUsers[0].OtherEmails)

		// host search no longer matches the pre-rename address
		filter := fleet.TeamFilter{User: test.UserAdmin}
		hosts, err := ds.ListHosts(ctx, filter, fleet.HostListOptions{MatchQuery: oldName})
		require.NoError(t, err)
		require.Empty(t, hosts)
		hosts, err = ds.ListHosts(ctx, filter, fleet.HostListOptions{MatchQuery: newName})
		require.NoError(t, err)
		require.Len(t, hosts, 1)
		require.Equal(t, fx.host.ID, hosts[0].ID)
	})

	t.Run("re-enrollment does not revert the rename", func(t *testing.T) {
		const oldName, newName = "bob@example.com", "bob.jones@example.com"
		fx := newScimIdPMappingHost(t, ds, "reenroll", "bob", oldName, oldName)

		_, err := ds.ReplaceScimUser(ctx, &fleet.ScimUser{ID: fx.scimUserID, UserName: newName})
		require.NoError(t, err)
		requireHostIdPDeviceMapping(t, ds, fx.host.ID, newName)

		// simulates the reconcile that runs on MDM authenticate
		_, err = ds.AssociateHostMDMIdPAccount(ctx, fx.host.UUID, fx.acct.UUID)
		require.NoError(t, err)
		requireHostIdPDeviceMapping(t, ds, fx.host.ID, newName)
	})

	t.Run("collision with an account already holding the new email repoints the host", func(t *testing.T) {
		const oldName, newName = "carol@example.com", "carol.white@example.com"
		fx := newScimIdPMappingHost(t, ds, "collision", "carol", oldName, oldName)

		// the user re-authenticated after the rename
		newAcct := insertScimIdPAccount(t, ds, "carol.white", newName)

		_, err := ds.ReplaceScimUser(ctx, &fleet.ScimUser{ID: fx.scimUserID, UserName: newName})
		require.NoError(t, err)

		require.Equal(t, newAcct.UUID, hostMDMIdPAccountUUID(t, ds, fx.host.UUID))

		// the superseded row is left alone
		oldAcct, err := ds.GetMDMIdPAccountByUUID(ctx, fx.acct.UUID)
		require.NoError(t, err)
		require.Equal(t, oldName, oldAcct.Email)

		requireHostIdPDeviceMapping(t, ds, fx.host.ID, newName)
	})

	t.Run("manually set mapping for another user is preserved", func(t *testing.T) {
		const oldName, newName = "dave@example.com", "dave.brown@example.com"
		const otherName = "other@example.com"
		fx := newScimIdPMappingHost(t, ds, "manual", "dave", oldName, oldName)

		_, err := ds.SetOrUpdateIDPHostDeviceMapping(ctx, fx.host.ID, otherName)
		require.NoError(t, err)
		requireHostIdPDeviceMapping(t, ds, fx.host.ID, otherName)

		_, err = ds.ReplaceScimUser(ctx, &fleet.ScimUser{ID: fx.scimUserID, UserName: newName})
		require.NoError(t, err)

		requireHostIdPDeviceMapping(t, ds, fx.host.ID, otherName)

		// the renamed user's own account row is still updated
		acct, err := ds.GetMDMIdPAccountByUUID(ctx, fx.acct.UUID)
		require.NoError(t, err)
		require.Equal(t, newName, acct.Email)
	})

	t.Run("hosts sharing an account are all updated, other users untouched", func(t *testing.T) {
		// the second host's mapping is only matchable if the shared account's old
		// email was captured before the first host renamed it
		const oldName, newName = "jdoe@example.com", "jane.doe@example.com"
		fx := newScimIdPMappingHost(t, ds, "shared1", "jdoe", oldName, oldName)

		host2 := newScimIdPMappingHostOnly(t, ds, "shared2")
		_, err := ds.AssociateHostMDMIdPAccount(ctx, host2.UUID, fx.acct.UUID)
		require.NoError(t, err)
		requireHostIdPDeviceMapping(t, ds, host2.ID, oldName)
		require.NoError(t, ds.associateHostWithScimUser(ctx, host2.ID, fx.scimUserID))

		const otherName = "frank@example.com"
		other := newScimIdPMappingHost(t, ds, "shared3", "frank", otherName, otherName)

		_, err = ds.ReplaceScimUser(ctx, &fleet.ScimUser{ID: fx.scimUserID, UserName: newName})
		require.NoError(t, err)

		requireHostIdPDeviceMapping(t, ds, fx.host.ID, newName)
		requireHostIdPDeviceMapping(t, ds, host2.ID, newName)
		requireHostIdPDeviceMapping(t, ds, other.host.ID, otherName)

		acct, err := ds.GetMDMIdPAccountByUUID(ctx, fx.acct.UUID)
		require.NoError(t, err)
		require.Equal(t, newName, acct.Email)
		require.Equal(t, "jane.doe", acct.Username)
		otherAcct, err := ds.GetMDMIdPAccountByUUID(ctx, other.acct.UUID)
		require.NoError(t, err)
		require.Equal(t, otherName, otherAcct.Email)
	})

	t.Run("account is renamed despite another user named after its local part", func(t *testing.T) {
		// a bare-login SCIM user collides with the account username, which is the
		// email local part
		const oldName, newName = "wren@example.com", "wren.hale@example.com"
		bareID, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "wren"})
		require.NoError(t, err)

		fx := newScimIdPMappingHost(t, ds, "localpart", "wren", oldName, oldName)
		require.NotEqual(t, bareID, fx.scimUserID)

		_, err = ds.ReplaceScimUser(ctx, &fleet.ScimUser{ID: fx.scimUserID, UserName: newName})
		require.NoError(t, err)

		requireHostIdPDeviceMapping(t, ds, fx.host.ID, newName)
		acct, err := ds.GetMDMIdPAccountByUUID(ctx, fx.acct.UUID)
		require.NoError(t, err)
		require.Equal(t, newName, acct.Email)
		require.Equal(t, "wren.hale", acct.Username)

		bare, err := ds.ScimUserByID(ctx, bareID)
		require.NoError(t, err)
		require.Equal(t, "wren", bare.UserName)
	})

	t.Run("account of another SCIM user behind a reassigned host is left alone", func(t *testing.T) {
		// the host reassigned to Bob still points at Alice's account
		const aliceName = "alice.r@example.com"
		const bobOld, bobNew = "bob@example.com", "robert@example.com"
		alice := newScimIdPMappingHost(t, ds, "reassign1", "alice.r", aliceName, aliceName)
		host2 := newScimIdPMappingHostOnly(t, ds, "reassign2")
		_, err := ds.AssociateHostMDMIdPAccount(ctx, host2.UUID, alice.acct.UUID)
		require.NoError(t, err)
		requireHostIdPDeviceMapping(t, ds, host2.ID, aliceName)

		bobID, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: bobOld})
		require.NoError(t, err)
		_, err = ds.SetOrUpdateIDPHostDeviceMapping(ctx, host2.ID, bobOld)
		require.NoError(t, err)
		_, err = ds.SetOrUpdateHostSCIMUserMapping(ctx, host2.ID, bobID)
		require.NoError(t, err)
		require.Equal(t, alice.acct.UUID, hostMDMIdPAccountUUID(t, ds, host2.UUID))

		_, err = ds.ReplaceScimUser(ctx, &fleet.ScimUser{ID: bobID, UserName: bobNew})
		require.NoError(t, err)

		requireHostIdPDeviceMapping(t, ds, host2.ID, bobNew)
		require.Equal(t, alice.acct.UUID, hostMDMIdPAccountUUID(t, ds, host2.UUID))

		acct, err := ds.GetMDMIdPAccountByUUID(ctx, alice.acct.UUID)
		require.NoError(t, err)
		require.Equal(t, aliceName, acct.Email)
		require.Equal(t, "alice.r", acct.Username)
		requireHostIdPDeviceMapping(t, ds, alice.host.ID, aliceName)
	})

	t.Run("manually set mapping without an IdP account is renamed in place", func(t *testing.T) {
		// IdP username set via the API before the SCIM user existed: manual "idp"
		// row, no account link
		const oldName, newName = "lmoore@example.com", "laura.moore@example.com"
		host := newScimIdPMappingHostOnly(t, ds, "manualonly")
		_, err := ds.SetOrUpdateIDPHostDeviceMapping(ctx, host.ID, oldName)
		require.NoError(t, err)
		scimUserID, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: oldName})
		require.NoError(t, err)
		scimUser, err := ds.ScimUserByHostID(ctx, host.ID)
		require.NoError(t, err)
		require.Equal(t, scimUserID, scimUser.ID)
		rowID := requireHostIdPDeviceMapping(t, ds, host.ID, oldName)

		_, err = ds.ReplaceScimUser(ctx, &fleet.ScimUser{ID: scimUserID, UserName: newName})
		require.NoError(t, err)

		require.Equal(t, rowID, requireHostIdPDeviceMapping(t, ds, host.ID, newName))
		var sources []string
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &sources, `SELECT source FROM host_emails WHERE host_id = ?`, host.ID)
		})
		require.Equal(t, []string{fleet.DeviceMappingIDP}, sources)
	})

	t.Run("changes that leave the IdP mapping alone", func(t *testing.T) {
		// only an email-to-email rename moves the mapping: a login, or anything
		// else that is not a valid address, says nothing about the user's email
		cases := []struct {
			name, suffix, acctUsername, acctEmail, oldName, newName, department string
		}{
			{"not a rename", "noop", "helen", "helen@example.com", "helen@example.com", "helen@example.com", "Sales"},
			{"email to login", "tobare", "mark", "mark@example.com", "mark@example.com", "msmith", ""},
			{"login to login", "barebare", "ndoe", "ndoe@example.com", "ndoe", "nsmith", ""},
			{"login to email", "toemail", "pdoe", "pdoe@example.com", "pdoe", "paula.doe@example.com", ""},
			{"email to malformed address", "tomalformed", "qdoe", "qdoe@example.com", "qdoe@example.com", "qdoe@", ""},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				fx := newScimIdPMappingHost(t, ds, c.suffix, c.acctUsername, c.acctEmail, c.oldName)
				rowID := requireHostIdPDeviceMapping(t, ds, fx.host.ID, c.acctEmail)

				user := &fleet.ScimUser{ID: fx.scimUserID, UserName: c.newName}
				if c.department != "" {
					user.Department = new(c.department)
				}
				_, err := ds.ReplaceScimUser(ctx, user)
				require.NoError(t, err)

				require.Equal(t, rowID, requireHostIdPDeviceMapping(t, ds, fx.host.ID, c.acctEmail))
				acct, err := ds.GetMDMIdPAccountByUUID(ctx, fx.acct.UUID)
				require.NoError(t, err)
				require.Equal(t, c.acctEmail, acct.Email)
				require.Equal(t, c.acctUsername, acct.Username)

				scimUser, err := ds.ScimUserByID(ctx, fx.scimUserID)
				require.NoError(t, err)
				require.Equal(t, c.newName, scimUser.UserName)
			})
		}
	})

	t.Run("pre-existing duplicate manual and authenticated rows collapse to one", func(t *testing.T) {
		// legacy state: a manual row (current userName) alongside an authenticated
		// row (account email) from a re-enrollment on an older version
		const acctEmail, curName, newName = "zoe@example.com", "zoe.mid@example.com", "zoe.day@example.com"
		fx := newScimIdPMappingHost(t, ds, "legacydup", "zoe", acctEmail, acctEmail)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO host_emails (host_id, email, source) VALUES (?, ?, ?)`,
				fx.host.ID, curName, fleet.DeviceMappingIDP)
			return err
		})
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE scim_users SET user_name = ? WHERE id = ?`, curName, fx.scimUserID)
			return err
		})

		_, err := ds.ReplaceScimUser(ctx, &fleet.ScimUser{ID: fx.scimUserID, UserName: newName})
		require.NoError(t, err)

		// both renamed; the authenticated row supersedes the manual duplicate
		var rows []fleet.HostDeviceMapping
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &rows, `SELECT id, host_id, email, source FROM host_emails WHERE host_id = ?`, fx.host.ID)
		})
		require.Len(t, rows, 1)
		require.Equal(t, fleet.DeviceMappingMDMIdpAccounts, rows[0].Source)
		require.Equal(t, newName, rows[0].Email)
		acct, err := ds.GetMDMIdPAccountByUUID(ctx, fx.acct.UUID)
		require.NoError(t, err)
		require.Equal(t, newName, acct.Email)
	})

	t.Run("host without an IdP mapping is left without one", func(t *testing.T) {
		const oldName, newName = "gina@example.com", "gina.hall@example.com"
		host := newScimIdPMappingHostOnly(t, ds, "nomapping")
		scimUserID, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: oldName})
		require.NoError(t, err)
		require.NoError(t, ds.associateHostWithScimUser(ctx, host.ID, scimUserID))

		_, err = ds.ReplaceScimUser(ctx, &fleet.ScimUser{ID: scimUserID, UserName: newName})
		require.NoError(t, err)

		mappings, err := ds.ListHostDeviceMapping(ctx, host.ID)
		require.NoError(t, err)
		require.Empty(t, mappings)
	})
}

func testReplaceScimUserRenameResendsIdPUsernameProfiles(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	profUsername, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("username", "username", 0), nil)
	require.NoError(t, err)
	profNone, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("none", "none", 0), nil)
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO mdm_configuration_profile_variables (apple_profile_uuid, fleet_variable_id)
			SELECT ?, id FROM fleet_variables WHERE name = ?`, profUsername.ProfileUUID, "FLEET_VAR_"+string(fleet.FleetVarHostEndUserIDPUsername))
		return err
	})

	// a host on the IdP account without a SCIM link takes its IdP username from the IdP email, so its profiles are resent
	// when the email moves with the account, along with those of the linked host. A host on the account that another SCIM
	// user is linked to takes its IdP username from that user, so it has nothing to resend.
	const oldName, newName = "mia@example.com", "mia.chen@example.com"
	linked := newScimIdPMappingHost(t, ds, "resendshared", "mia", oldName, oldName)
	unlinked := newScimIdPMappingHostOnly(t, ds, "resendunlinked")
	_, err = ds.AssociateHostMDMIdPAccount(ctx, unlinked.UUID, linked.acct.UUID)
	require.NoError(t, err)
	requireHostIdPDeviceMapping(t, ds, unlinked.ID, oldName)
	_, err = ds.ScimUserByHostID(ctx, unlinked.ID)
	require.True(t, fleet.IsNotFound(err))
	otherUser := newScimIdPMappingHostOnly(t, ds, "resendotheruser")
	_, err = ds.AssociateHostMDMIdPAccount(ctx, otherUser.UUID, linked.acct.UUID)
	require.NoError(t, err)
	otherScimUserID, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "zoe@example.com"})
	require.NoError(t, err)
	require.NoError(t, ds.associateHostWithScimUser(ctx, otherUser.ID, otherScimUserID))
	setVerifying := func() {
		for _, h := range []*fleet.Host{linked.host, unlinked, otherUser} {
			forceSetAppleHostProfileStatus(t, ds, h.UUID, profUsername, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
			forceSetAppleHostProfileStatus(t, ds, h.UUID, profNone, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
		}
	}
	assertUnlinked := func(status fleet.MDMDeliveryStatus) {
		assertHostProfileStatus(t, ds, unlinked.UUID,
			hostProfileStatus{profUsername.ProfileUUID, status},
			hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying})
	}

	// userName unchanged, or renamed to a bare login that leaves the IdP email in place: nothing to resend on the unlinked host
	setVerifying()
	for _, name := range []string{oldName, "mchen", oldName} {
		_, err = ds.ReplaceScimUser(ctx, &fleet.ScimUser{ID: linked.scimUserID, UserName: name, Department: new("Support")})
		require.NoError(t, err)
		assertUnlinked(fleet.MDMDeliveryVerifying)
	}

	setVerifying()
	_, err = ds.ReplaceScimUser(ctx, &fleet.ScimUser{ID: linked.scimUserID, UserName: newName, Department: new("Support")})
	require.NoError(t, err)
	requireHostIdPDeviceMapping(t, ds, linked.host.ID, newName)
	requireHostIdPDeviceMapping(t, ds, unlinked.ID, newName)
	assertHostProfileStatus(t, ds, linked.host.UUID,
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying})
	assertUnlinked(fleet.MDMDeliveryPending)
	requireHostIdPDeviceMapping(t, ds, otherUser.ID, newName)
	assertHostProfileStatus(t, ds, otherUser.UUID,
		hostProfileStatus{profUsername.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying})
	endUsers, err := fleet.GetEndUsers(ctx, ds, unlinked.ID)
	require.NoError(t, err)
	require.Len(t, endUsers, 1)
	require.Equal(t, newName, endUsers[0].IdpUserName)
}

func testScimUserCustomAttributes(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	const enterpriseURN = "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"
	const customURN = "urn:example:params:scim:schemas:extension:custom:2.0:User"
	attr := func(urn, name, value string) fleet.ScimUserCustomAttribute {
		return fleet.ScimUserCustomAttribute{SchemaURN: urn, Name: name, Value: value}
	}
	stored := func(t *testing.T, userID uint) []fleet.ScimUserCustomAttribute {
		user, err := ds.ScimUserByID(ctx, userID)
		require.NoError(t, err)
		for i := range user.CustomAttributes {
			require.Equal(t, userID, user.CustomAttributes[i].ScimUserID)
			user.CustomAttributes[i].ScimUserID = 0
		}
		return user.CustomAttributes
	}
	updatedAt := func(t *testing.T, userID uint, name string) time.Time {
		var ts time.Time
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &ts,
				`SELECT updated_at FROM scim_user_custom_attributes WHERE scim_user_id = ? AND name = ?`, userID, name)
		})
		return ts
	}

	user := &fleet.ScimUser{
		UserName: "custom-attrs@example.com",
		CustomAttributes: []fleet.ScimUserCustomAttribute{
			attr(enterpriseURN, "costCenter", "4410"),
			attr(customURN, "badgeId", "B-1"),
			attr("", "title", "Engineer"),
			// Unset, a duplicate of costCenter, and over the length limits.
			attr(customURN, "empty", ""),
			attr(customURN, "COSTCENTER", "other"),
			attr(customURN, strings.Repeat("n", fleet.SCIMMaxFieldLength+1), "v"),
			attr(customURN, "tooLong", strings.Repeat("v", fleet.SCIMMaxFieldLength+1)),
		},
	}
	var err error
	user.ID, err = ds.CreateScimUser(ctx, user)
	require.NoError(t, err)
	want := []fleet.ScimUserCustomAttribute{
		attr(customURN, "badgeId", "B-1"),
		attr(enterpriseURN, "costCenter", "4410"),
		attr("", "title", "Engineer"),
	}
	require.Equal(t, want, stored(t, user.ID))
	// The caller gets back what was stored.
	require.Len(t, user.CustomAttributes, len(want))

	// A name another user has in different case is listed once.
	names, err := ds.ListScimCustomAttributeNames(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"badgeId", "costCenter", "title"}, names)
	_, err = ds.CreateScimUser(ctx, &fleet.ScimUser{
		UserName:         "custom-attr-names@example.com",
		CustomAttributes: []fleet.ScimUserCustomAttribute{attr(enterpriseURN, "COSTCENTER", "5520"), attr("", "nickName", "x")},
	})
	require.NoError(t, err)
	names, err = ds.ListScimCustomAttributeNames(ctx)
	require.NoError(t, err)
	require.Len(t, names, 4)
	require.True(t, strings.EqualFold("costCenter", names[1]))

	// The other loaders return them too.
	byName, err := ds.ScimUserByUserName(ctx, user.UserName)
	require.NoError(t, err)
	require.Len(t, byName.CustomAttributes, len(want))
	listed, _, err := ds.ListScimUsers(ctx, fleet.ScimUsersListOptions{UserNameFilter: &user.UserName})
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.Equal(t, byName.CustomAttributes, listed[0].CustomAttributes)
	host := test.NewHost(t, ds, "custom-attrs-host", "", "custom-attrs-key", "custom-attrs-uuid", time.Now())
	_, err = ds.SetOrUpdateHostSCIMUserMapping(ctx, host.ID, user.ID)
	require.NoError(t, err)
	byHost, err := ds.ScimUserByHostID(ctx, host.ID)
	require.NoError(t, err)
	require.Equal(t, byName.CustomAttributes, byHost.CustomAttributes)

	// Replacing with the same attributes, in another casing, writes nothing and keeps the first-seen casing.
	before := updatedAt(t, user.ID, "costCenter")
	user.CustomAttributes = []fleet.ScimUserCustomAttribute{
		attr("", "title", "Engineer"),
		attr(enterpriseURN, "CostCenter", "4410"),
		attr(customURN, "badgeId", "B-1"),
	}
	_, err = ds.ReplaceScimUser(ctx, user)
	require.NoError(t, err)
	require.Equal(t, want, stored(t, user.ID))
	require.Equal(t, before, updatedAt(t, user.ID, "costCenter"))

	// Change a value, move one to another schema, remove one, add one.
	user.CustomAttributes = []fleet.ScimUserCustomAttribute{
		attr(enterpriseURN, "COSTCENTER", "5520"),
		attr(customURN, "title", "Engineer"),
		attr(customURN, "site", "Lisbon"),
	}
	_, err = ds.ReplaceScimUser(ctx, user)
	require.NoError(t, err)
	want = []fleet.ScimUserCustomAttribute{
		attr(enterpriseURN, "costCenter", "5520"),
		attr(customURN, "site", "Lisbon"),
		attr(customURN, "title", "Engineer"),
	}
	require.Equal(t, want, stored(t, user.ID))

	// Names the collation treats as equal don't fail the write.
	user.CustomAttributes = []fleet.ScimUserCustomAttribute{attr(customURN, "cafe", "1"), attr(customURN, "café", "2")}
	_, err = ds.ReplaceScimUser(ctx, user)
	require.NoError(t, err)
	require.Equal(t, []fleet.ScimUserCustomAttribute{attr(customURN, "cafe", "2")}, stored(t, user.ID))
	for i := range user.CustomAttributes {
		user.CustomAttributes[i].ScimUserID = 0
	}
	require.Equal(t, stored(t, user.ID), user.CustomAttributes)

	// Over the per-user cap, the first ones are kept and the user is still saved.
	user.CustomAttributes = nil
	for i := range fleet.SCIMMaxCustomAttributes + 5 {
		user.CustomAttributes = append(user.CustomAttributes, attr(customURN, fmt.Sprintf("attr%03d", i), "v"))
	}
	user.Department = new("Engineering")
	_, err = ds.ReplaceScimUser(ctx, user)
	require.NoError(t, err)
	got := stored(t, user.ID)
	require.Len(t, got, fleet.SCIMMaxCustomAttributes)
	require.Equal(t, "attr000", got[0].Name)
	require.Equal(t, "attr099", got[len(got)-1].Name)
	saved, err := ds.ScimUserByID(ctx, user.ID)
	require.NoError(t, err)
	require.Equal(t, "Engineering", *saved.Department)

	// No attributes removes them all.
	user.CustomAttributes = nil
	_, err = ds.ReplaceScimUser(ctx, user)
	require.NoError(t, err)
	require.Empty(t, stored(t, user.ID))

	// Deleting the user deletes its attributes.
	user.CustomAttributes = []fleet.ScimUserCustomAttribute{attr(customURN, "site", "Lisbon")}
	_, err = ds.ReplaceScimUser(ctx, user)
	require.NoError(t, err)
	_, err = ds.DeleteScimUser(ctx, user.ID)
	require.NoError(t, err)
	var count int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &count, `SELECT COUNT(*) FROM scim_user_custom_attributes WHERE scim_user_id = ?`, user.ID)
	})
	require.Zero(t, count)
}
