package mysql

// Tests for apple_mdm_declarations.go. See that file for what belongs here.

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/service"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestMDMAppleDeclarations(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"MDMAppleDDMDeclarationsToken", testMDMAppleDDMDeclarationsToken},
		{"MDMAppleCustomActivations", testMDMAppleCustomActivations},
		{"MDMAppleActivationKeepLeavesItUntouched", testMDMAppleActivationKeepLeavesItUntouched},
		{"MDMAppleBatchCustomActivations", testMDMAppleBatchCustomActivations},
		{"MDMAppleSetPendingDeclarationsAs", testMDMAppleSetPendingDeclarationsAs},
		{"SetOrUpdateMDMAppleDeclaration", testSetOrUpdateMDMAppleDDMDeclaration},
		{"TestDeleteMDMAppleDeclarationWithPendingInstalls", testDeleteMDMAppleDeclarationWithPendingInstalls},
		{"DeleteMDMAppleDeclarationByNameCancelsInstalls", testDeleteMDMAppleDeclarationByNameCancelsInstalls},
		{"BatchSetMDMAppleDeclarationsCaseChange", testBatchSetMDMAppleDeclarationsCaseChange},
	}

	for _, c := range cases {
		t.Helper()
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			c.fn(t, ds)
		})
	}
}

func testMDMAppleDDMDeclarationsToken(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	SetTestABMAssets(t, ds, "fleet")

	toks, err := ds.MDMAppleDDMDeclarationsToken(ctx, "not-exists", fleet.PayloadScopeSystem)
	require.NoError(t, err)
	require.Empty(t, toks.DeclarationsToken)

	decl, err := ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "decl-1",
		Name:       "decl-1",
		RawJSON:    json.RawMessage(`{"Identifier": "decl-1"}`),
	}, nil)
	require.NoError(t, err)
	commander, _ := createMDMAppleCommanderAndStorage(t, ds)
	require.NoError(t, service.ReconcileAppleDeclarationsBatched(ctx, ds, commander, ds.logger))

	toks, err = ds.MDMAppleDDMDeclarationsToken(ctx, "not-exists", fleet.PayloadScopeSystem)
	require.NoError(t, err)
	require.Empty(t, toks.DeclarationsToken)
	require.NotZero(t, toks.Timestamp)

	host1, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host1-name",
		OsqueryHostID: new("1337"),
		NodeKey:       new("1337"),
		UUID:          "test-uuid-1",
		TeamID:        nil,
		Platform:      "darwin",
	})
	require.NoError(t, err)
	err = ds.SetOrUpdateMDMData(ctx, host1.ID, false, true, "https://example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	nanoEnroll(t, ds, host1, true)

	require.NoError(t, service.ReconcileAppleDeclarationsBatched(ctx, ds, commander, ds.logger))

	toks, err = ds.MDMAppleDDMDeclarationsToken(ctx, host1.UUID, fleet.PayloadScopeSystem)
	require.NoError(t, err)
	require.NotEmpty(t, toks.DeclarationsToken)
	require.NotZero(t, toks.Timestamp)
	oldTok := toks.DeclarationsToken

	_, err = ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "decl-2",
		Name:       "decl-2",
		RawJSON:    json.RawMessage(`{"Identifier": "decl-2"}`),
	}, nil)
	require.NoError(t, err)
	require.NoError(t, service.ReconcileAppleDeclarationsBatched(ctx, ds, commander, ds.logger))

	toks, err = ds.MDMAppleDDMDeclarationsToken(ctx, host1.UUID, fleet.PayloadScopeSystem)
	require.NoError(t, err)
	require.NotEmpty(t, toks.DeclarationsToken)
	require.NotZero(t, toks.Timestamp)
	require.NotEqual(t, oldTok, toks.DeclarationsToken)
	oldTok = toks.DeclarationsToken

	err = ds.DeleteMDMAppleDeclaration(ctx, decl.DeclarationUUID)
	require.NoError(t, err)
	require.NoError(t, service.ReconcileAppleDeclarationsBatched(ctx, ds, commander, ds.logger))

	toks, err = ds.MDMAppleDDMDeclarationsToken(ctx, host1.UUID, fleet.PayloadScopeSystem)
	require.NoError(t, err)
	require.NotEmpty(t, toks.DeclarationsToken)
	require.NotZero(t, toks.Timestamp)
	require.NotEqual(t, oldTok, toks.DeclarationsToken)
}

func testMDMAppleSetPendingDeclarationsAs(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	for i := range 10 {
		_, err := ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
			Identifier: fmt.Sprintf("decl-%d", i),
			Name:       fmt.Sprintf("decl-%d", i),
			RawJSON:    json.RawMessage(fmt.Sprintf(`{"Identifier": "decl-%d"}`, i)),
		}, nil)
		require.NoError(t, err)
	}

	checkStatus := func(declarations []fleet.HostMDMAppleProfile, wantStatus fleet.MDMDeliveryStatus, wantDetail string) {
		for _, d := range declarations {
			require.Equal(t, &wantStatus, d.Status)
			require.Equal(t, wantDetail, d.Detail)
		}
	}

	h, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host1-name",
		OsqueryHostID: new("1337"),
		NodeKey:       new("1337"),
		UUID:          "test-uuid-1",
		TeamID:        nil,
		Platform:      "darwin",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, h, true)

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		for i := range 10 {
			_, err := q.ExecContext(ctx,
				`INSERT INTO host_mdm_apple_declarations (host_uuid, status, operation_type, token, declaration_identifier, declaration_uuid, declaration_name, scope) VALUES (?, ?, ?, UNHEX(REPEAT('00', 16)), ?, ?, ?, ?)`,
				h.UUID, fleet.MDMDeliveryPending, fleet.MDMOperationTypeInstall, fmt.Sprintf("decl-%d", i), uuid.NewString(), fmt.Sprintf("decl-%d", i), "System")
			if err != nil {
				return err
			}
		}
		return err
	})

	profs, err := ds.GetHostMDMAppleProfiles(ctx, h.UUID)
	require.NoError(t, err)
	require.Len(t, profs, 10)
	checkStatus(profs, fleet.MDMDeliveryPending, "")

	err = ds.MDMAppleSetPendingDeclarationsAs(ctx, h.UUID, fleet.PayloadScopeSystem, &fleet.MDMDeliveryFailed, "mock error")
	require.NoError(t, err)
	profs, err = ds.GetHostMDMAppleProfiles(ctx, h.UUID)
	require.NoError(t, err)
	checkStatus(profs, fleet.MDMDeliveryFailed, "mock error")
}

func testSetOrUpdateMDMAppleDDMDeclaration(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	l1, err := ds.NewLabel(ctx, &fleet.Label{Name: "l1", Query: "select 1"})
	require.NoError(t, err)
	l2, err := ds.NewLabel(ctx, &fleet.Label{Name: "l2", Query: "select 2"})
	require.NoError(t, err)
	tm1, err := ds.NewTeam(ctx, &fleet.Team{Name: "tm1"})
	require.NoError(t, err)

	d1, err := ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "i1",
		Name:       "d1",
		RawJSON:    json.RawMessage(`{"Identifier": "i1"}`),
	}, nil)
	require.NoError(t, err)

	// try to create same name, different identifier fails
	_, err = ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "i1b",
		Name:       "d1",
		RawJSON:    json.RawMessage(`{"Identifier": "i1b"}`),
	}, nil)
	require.Error(t, err)
	var existsErr *existsError
	require.ErrorAs(t, err, &existsErr)

	// try to create different name, same identifier fails
	_, err = ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "i1",
		Name:       "d1b",
		RawJSON:    json.RawMessage(`{"Identifier": "i1"}`),
	}, nil)
	require.Error(t, err)
	require.ErrorAs(t, err, &existsErr)

	// create same declaration for a different team works
	d1tm1, err := ds.SetOrUpdateMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "i1",
		Name:       "d1",
		TeamID:     &tm1.ID,
		RawJSON:    json.RawMessage(`{"Identifier": "i1"}`),
	}, nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)
	require.NotEqual(t, d1.DeclarationUUID, d1tm1.DeclarationUUID)

	d1Ori, err := ds.GetMDMAppleDeclaration(ctx, d1.DeclarationUUID)
	require.NoError(t, err)
	require.Empty(t, d1Ori.LabelsIncludeAll)

	// update d1 with different identifier and labels
	d1, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier:       "i1b",
		Name:             "d1",
		RawJSON:          json.RawMessage(`{"Identifier": "i1b"}`),
		LabelsIncludeAll: []fleet.ConfigurationProfileLabel{{LabelName: l1.Name, LabelID: l1.ID}},
	}, nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)
	require.Equal(t, d1.DeclarationUUID, d1Ori.DeclarationUUID)
	require.NotEqual(t, d1.DeclarationUUID, d1tm1.DeclarationUUID)

	d1B, err := ds.GetMDMAppleDeclaration(ctx, d1.DeclarationUUID)
	require.NoError(t, err)
	require.Len(t, d1B.LabelsIncludeAll, 1)
	require.Equal(t, l1.ID, d1B.LabelsIncludeAll[0].LabelID)

	// update d1 with different label
	d1, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier:       "i1b",
		Name:             "d1",
		RawJSON:          json.RawMessage(`{"Identifier": "i1b"}`),
		LabelsIncludeAll: []fleet.ConfigurationProfileLabel{{LabelName: l2.Name, LabelID: l2.ID}},
	}, nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)
	require.Equal(t, d1.DeclarationUUID, d1Ori.DeclarationUUID)

	d1C, err := ds.GetMDMAppleDeclaration(ctx, d1.DeclarationUUID)
	require.NoError(t, err)
	require.Len(t, d1C.LabelsIncludeAll, 1)
	require.Equal(t, l2.ID, d1C.LabelsIncludeAll[0].LabelID)

	// update d1tm1 with different identifier and label
	d1tm1B, err := ds.SetOrUpdateMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier:       "i1b",
		Name:             "d1",
		TeamID:           &tm1.ID,
		RawJSON:          json.RawMessage(`{"Identifier": "i1b"}`),
		LabelsIncludeAll: []fleet.ConfigurationProfileLabel{{LabelName: l1.Name, LabelID: l1.ID}},
	}, nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)
	require.Equal(t, d1tm1B.DeclarationUUID, d1tm1.DeclarationUUID)

	d1tm1B, err = ds.GetMDMAppleDeclaration(ctx, d1tm1B.DeclarationUUID)
	require.NoError(t, err)
	require.Len(t, d1tm1B.LabelsIncludeAll, 1)
	require.Equal(t, l1.ID, d1tm1B.LabelsIncludeAll[0].LabelID)

	// delete no-team d1
	err = ds.DeleteMDMAppleDeclarationByName(ctx, nil, "d1")
	require.NoError(t, err)

	// it does not exist anymore, but the tm1 one still does
	_, err = ds.GetMDMAppleDeclaration(ctx, d1.DeclarationUUID)
	require.Error(t, err)

	d1tm1B, err = ds.GetMDMAppleDeclaration(ctx, d1tm1B.DeclarationUUID)
	require.NoError(t, err)
	require.Equal(t, d1tm1B.DeclarationUUID, d1tm1.DeclarationUUID)

	// the description isn't part of the token, so changing it alone must not
	// bump uploaded_at or the token, which would make hosts re-sync
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE mdm_apple_declarations SET uploaded_at = '2020-01-01 00:00:00' WHERE declaration_uuid = ?`, d1tm1B.DeclarationUUID)
		return err
	})
	before, err := ds.GetMDMAppleDeclaration(ctx, d1tm1B.DeclarationUUID)
	require.NoError(t, err)
	before.Description = "new description"
	_, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, before, nil, fleet.MDMAppleActivationKeep)
	require.NoError(t, err)
	described, err := ds.GetMDMAppleDeclaration(ctx, d1tm1B.DeclarationUUID)
	require.NoError(t, err)
	require.Equal(t, "new description", described.Description)
	require.Equal(t, 2020, described.UploadedAt.Year(), "a description-only edit must not bump uploaded_at")
	require.Equal(t, before.Token, described.Token)
}

func testDeleteMDMAppleDeclarationWithPendingInstalls(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	SetTestABMAssets(t, ds, "fleet")

	decl, err := ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "decl-1",
		Name:       "decl-1",
		RawJSON:    json.RawMessage(`{"Identifier": "decl-1"}`),
	}, nil)
	require.NoError(t, err)

	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host1-name",
		OsqueryHostID: new("1337"),
		NodeKey:       new("1337"),
		UUID:          "test-uuid-1",
		TeamID:        nil,
		Platform:      "darwin",
	})
	require.NoError(t, err)
	err = ds.SetOrUpdateMDMData(ctx, host.ID, false, true, "https://example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	nanoEnroll(t, ds, host, true)

	commander, _ := createMDMAppleCommanderAndStorage(t, ds)
	require.NoError(t, service.ReconcileAppleDeclarationsBatched(ctx, ds, commander, ds.logger))

	// verify the correct state of the declaration for the host
	profs, err := ds.GetHostMDMAppleProfiles(ctx, host.UUID)
	require.NoError(t, err)
	require.Len(t, profs, 1)
	require.Equal(t, decl.DeclarationUUID, profs[0].ProfileUUID)
	require.Equal(t, fleet.MDMDeliveryPending, *profs[0].Status)
	require.Equal(t, fleet.MDMOperationTypeInstall, profs[0].OperationType)

	err = ds.DeleteMDMAppleDeclaration(ctx, decl.DeclarationUUID)
	require.NoError(t, err)

	profs, err = ds.GetHostMDMAppleProfiles(ctx, host.UUID)
	require.NoError(t, err)
	require.Empty(t, profs)
}

func testDeleteMDMAppleDeclarationByNameCancelsInstalls(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	SetTestABMAssets(t, ds, "fleet")

	runTest := func(t *testing.T, teamID *uint) {
		// Create two declarations.
		appleDecls := []*fleet.MDMAppleDeclaration{
			declForTest("D1", "D1", "{}"),
			declForTest("D2", "D2", "{}"),
		}
		_, err := ds.BatchSetMDMProfiles(ctx, teamID, nil, nil, appleDecls, nil, nil)
		require.NoError(t, err)
		declNameToDeclarations := make(map[string]*fleet.MDMConfigProfilePayload)
		profs, _, err := ds.ListMDMConfigProfiles(ctx, teamID, fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
		require.NoError(t, err)
		for _, prof := range profs {
			declNameToDeclarations[prof.Name] = prof
		}

		// Delete declaration D1.
		err = ds.DeleteMDMAppleDeclarationByName(ctx, teamID, "D1")
		require.NoError(t, err)

		// Create two hosts.
		var opts []test.NewHostOption
		if teamID != nil {
			opts = append(opts, test.WithTeamID(*teamID))
		}
		host1 := test.NewHost(t, ds, "host1", "1"+t.Name(), "h1key"+t.Name(), "host1uuid"+t.Name(), time.Now(), opts...)
		host2 := test.NewHost(t, ds, "host2", "2"+t.Name(), "h2key"+t.Name(), "host2uuid"+t.Name(), time.Now(), opts...)
		nanoEnroll(t, ds, host1, false)
		nanoEnroll(t, ds, host2, false)

		for _, h := range []*fleet.Host{host1, host2} {
			err = ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://fleetdm.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
			require.NoError(t, err)
		}

		// Set the D2 declaration as pending install on host1, installed on host2
		forceSetAppleHostDeclarationStatus(t, ds, host1.UUID, test.ToMDMAppleDecl(declNameToDeclarations["D2"]), fleet.MDMOperationTypeInstall, "")
		forceSetAppleHostDeclarationStatus(t, ds, host2.UUID, test.ToMDMAppleDecl(declNameToDeclarations["D2"]), fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerified)
		assertHostProfileOpStatus(t, ds, host1.UUID,
			hostProfileOpStatus{declNameToDeclarations["D2"].ProfileUUID, fleet.MDMDeliveryPending, fleet.MDMOperationTypeInstall})
		assertHostProfileOpStatus(t, ds, host2.UUID,
			hostProfileOpStatus{declNameToDeclarations["D2"].ProfileUUID, fleet.MDMDeliveryVerified, fleet.MDMOperationTypeInstall})

		// Delete declaration D2.
		err = ds.DeleteMDMAppleDeclarationByName(ctx, teamID, "D2")
		require.NoError(t, err)

		assertHostProfileOpStatus(t, ds, host1.UUID)
		assertHostProfileOpStatus(t, ds, host2.UUID,
			hostProfileOpStatus{declNameToDeclarations["D2"].ProfileUUID, fleet.MDMDeliveryPending, fleet.MDMOperationTypeRemove})

		// Deleting unexisting declaration should not fail.
		err = ds.DeleteMDMAppleDeclarationByName(ctx, teamID, "D3")
		require.NoError(t, err)
	}

	t.Run("No team", func(t *testing.T) {
		runTest(t, nil)
	})

	t.Run("Team", func(t *testing.T) {
		team, err := ds.NewTeam(t.Context(), &fleet.Team{
			Name: t.Name(),
		})
		require.NoError(t, err)
		runTest(t, &team.ID)
	})
}

func testBatchSetMDMAppleDeclarationsCaseChange(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	SetTestABMAssets(t, ds, "fleet")

	runTest := func(t *testing.T, teamID *uint) {
		// Create a declaration with mixed-case name.
		appleDecls := []*fleet.MDMAppleDeclaration{
			declForTest("Software Update Settings", "SUS", "{}"),
		}
		_, err := ds.BatchSetMDMProfiles(ctx, teamID, nil, nil, appleDecls, nil, nil)
		require.NoError(t, err)

		// Read back and capture the declaration UUID.
		profs, _, err := ds.ListMDMConfigProfiles(ctx, teamID, fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
		require.NoError(t, err)
		require.Len(t, profs, 1)
		origUUID := profs[0].ProfileUUID
		require.Equal(t, "Software Update Settings", profs[0].Name)
		origIdentifier := profs[0].Identifier

		// Create two hosts and enroll them.
		var opts []test.NewHostOption
		if teamID != nil {
			opts = append(opts, test.WithTeamID(*teamID))
		}
		host1 := test.NewHost(t, ds, "host1", "1"+t.Name(), "h1key"+t.Name(), "host1uuid"+t.Name(), time.Now(), opts...)
		host2 := test.NewHost(t, ds, "host2", "2"+t.Name(), "h2key"+t.Name(), "host2uuid"+t.Name(), time.Now(), opts...)
		nanoEnroll(t, ds, host1, false)
		nanoEnroll(t, ds, host2, false)
		for _, h := range []*fleet.Host{host1, host2} {
			err = ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://fleetdm.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
			require.NoError(t, err)
		}

		// Force host1 to have a verified install, host2 to have a pending install.
		forceSetAppleHostDeclarationStatus(t, ds, host1.UUID, test.ToMDMAppleDecl(profs[0]), fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerified)
		forceSetAppleHostDeclarationStatus(t, ds, host2.UUID, test.ToMDMAppleDecl(profs[0]), fleet.MDMOperationTypeInstall, "")

		// Batch-set again with only the name case changed (lowercase).
		appleDecls = []*fleet.MDMAppleDeclaration{
			declForTest("software update settings", "SUS", "{}"),
		}
		_, err = ds.BatchSetMDMProfiles(ctx, teamID, nil, nil, appleDecls, nil, nil)
		require.NoError(t, err)

		// Sub-test 1: case change preserves declaration UUID and updates name.
		t.Run("preserves declaration UUID", func(t *testing.T) {
			profs, _, err := ds.ListMDMConfigProfiles(ctx, teamID, fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
			require.NoError(t, err)
			require.Len(t, profs, 1, "expected exactly 1 declaration, got %d (duplicate created)", len(profs))
			require.Equal(t, origUUID, profs[0].ProfileUUID, "declaration UUID should not change on name case change")
			require.Equal(t, "software update settings", profs[0].Name, "name should be updated to new case")
			require.Equal(t, origIdentifier, profs[0].Identifier, "identifier should be unchanged")
		})

		// Sub-test 2: verified install is NOT turned into a remove+reinstall.
		t.Run("verified install not disrupted", func(t *testing.T) {
			assertHostProfileOpStatus(t, ds, host1.UUID,
				hostProfileOpStatus{origUUID, fleet.MDMDeliveryVerified, fleet.MDMOperationTypeInstall})
		})

		// Sub-test 3: pending install is NOT turned into a remove.
		t.Run("pending install not disrupted", func(t *testing.T) {
			assertHostProfileOpStatus(t, ds, host2.UUID,
				hostProfileOpStatus{origUUID, fleet.MDMDeliveryPending, fleet.MDMOperationTypeInstall})
		})

		// Sub-test 4: host profile has updated name for the declaration.
		t.Run("host profile reflects name change", func(t *testing.T) {
			profs, err := ds.GetHostMDMAppleProfiles(ctx, host1.UUID)
			require.NoError(t, err)
			require.Len(t, profs, 1)
			require.Equal(t, "software update settings", profs[0].Name, "host profile should reflect declaration name change")
		})
	}

	t.Run("No team", func(t *testing.T) {
		runTest(t, nil)
	})

	t.Run("Team", func(t *testing.T) {
		team, err := ds.NewTeam(t.Context(), &fleet.Team{
			Name: t.Name(),
		})
		require.NoError(t, err)
		runTest(t, &team.ID)
	})
}

func testMDMAppleCustomActivations(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	declRaw := []byte(`{"Type":"com.apple.configuration.passcode.settings","Identifier":"com.fleet.act-test","Payload":{"Echo":"foo"}}`)
	actRaw := []byte(`{"Type":"com.apple.activation.simple","Identifier":"com.fleet.act-test.custom","Payload":{"StandardConfigurations":["com.fleet.act-test"],"Predicate":"@status(os.version.major) >= 15"}}`)

	newDecl := func(activation *fleet.MDMAppleCustomActivation) *fleet.MDMAppleDeclaration {
		return &fleet.MDMAppleDeclaration{
			Identifier: "com.fleet.act-test",
			Name:       "act-test",
			RawJSON:    declRaw,
			Activation: activation,
		}
	}

	// A declaration uploaded with an activation stores it, linked by UUID.
	decl, err := ds.NewMDMAppleDeclaration(ctx, newDecl(&fleet.MDMAppleCustomActivation{
		Identifier:              "com.fleet.act-test.custom",
		RawJSON:                 actRaw,
		ConfigurationIdentifier: "com.fleet.act-test",
	}), nil)
	require.NoError(t, err)

	var stored struct {
		ActivationUUID          string `db:"activation_uuid"`
		Identifier              string `db:"identifier"`
		RawJSON                 []byte `db:"raw_json"`
		DeclarationUUID         string `db:"declaration_uuid"`
		ConfigurationIdentifier string `db:"configuration_identifier"`
	}
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &stored,
		`SELECT activation_uuid, identifier, raw_json, declaration_uuid, configuration_identifier
		 FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`, decl.DeclarationUUID))
	require.Equal(t, "com.fleet.act-test.custom", stored.Identifier)
	require.JSONEq(t, string(actRaw), string(stored.RawJSON))
	require.Equal(t, decl.DeclarationUUID, stored.DeclarationUUID)
	require.Equal(t, "com.fleet.act-test", stored.ConfigurationIdentifier)
	require.NotEmpty(t, stored.ActivationUUID)

	// It comes back on the list endpoint, base64 is applied at the JSON layer.
	profs, _, err := ds.ListMDMConfigProfiles(ctx, nil, fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
	require.NoError(t, err)
	var found bool
	for _, p := range profs {
		if p.ProfileUUID == decl.DeclarationUUID {
			found = true
			require.JSONEq(t, string(actRaw), string(p.Activation))
		}
	}
	require.True(t, found, "declaration missing from list")

	// Editing the activation keeps the same row rather than creating a second.
	editedAct := []byte(`{"Type":"com.apple.activation.simple","Identifier":"com.fleet.act-test.custom","Payload":{"StandardConfigurations":["com.fleet.act-test"],"Predicate":"@status(os.version.major) >= 26"}}`)
	_, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, newDecl(&fleet.MDMAppleCustomActivation{
		Identifier:              "com.fleet.act-test.custom",
		RawJSON:                 editedAct,
		ConfigurationIdentifier: "com.fleet.act-test",
	}), nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)

	var count int
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &count,
		`SELECT COUNT(*) FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`, decl.DeclarationUUID))
	require.Equal(t, 1, count)

	var rawAfterEdit []byte
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &rawAfterEdit,
		`SELECT raw_json FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`, decl.DeclarationUUID))
	require.JSONEq(t, string(editedAct), string(rawAfterEdit))

	// The single-profile read returns it too.
	fetched, err := ds.GetMDMAppleDeclaration(ctx, decl.DeclarationUUID)
	require.NoError(t, err)
	require.NotNil(t, fetched.Activation)
	require.JSONEq(t, string(editedAct), string(fetched.Activation.RawJSON))
	require.Equal(t, "com.fleet.act-test.custom", fetched.Activation.Identifier)

	// Fleet variables in the activation are associated with it, not with the
	// declaration, and satisfy the exactly-one-owner check constraint.
	varAct := []byte(`{"Type":"com.apple.activation.simple","Identifier":"com.fleet.act-test.custom","Payload":{"StandardConfigurations":["com.fleet.act-test"],"Predicate":"$FLEET_VAR_HOST_UUID"}}`)
	_, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, newDecl(&fleet.MDMAppleCustomActivation{
		Identifier:              "com.fleet.act-test.custom",
		RawJSON:                 varAct,
		ConfigurationIdentifier: "com.fleet.act-test",
		FleetVariables:          []fleet.FleetVarName{fleet.FleetVarHostUUID},
	}), nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)

	var activationUUID string
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &activationUUID,
		`SELECT activation_uuid FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`, decl.DeclarationUUID))

	var varCount int
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &varCount,
		`SELECT COUNT(*) FROM mdm_configuration_profile_variables WHERE apple_ddm_activation_uuid = ?`, activationUUID))
	require.Equal(t, 1, varCount)

	// An identifier already used by another declaration's activation is
	// rejected rather than silently overwriting that declaration's row.
	_, err = ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "com.fleet.act-test.other",
		Name:       "act-test-other",
		RawJSON:    []byte(`{"Type":"com.apple.configuration.passcode.settings","Identifier":"com.fleet.act-test.other","Payload":{"Echo":"bar"}}`),
	}, nil)
	require.NoError(t, err)

	_, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "com.fleet.act-test.other",
		Name:       "act-test-other",
		RawJSON:    []byte(`{"Type":"com.apple.configuration.passcode.settings","Identifier":"com.fleet.act-test.other","Payload":{"Echo":"bar"}}`),
		Activation: &fleet.MDMAppleCustomActivation{
			// same identifier as the first declaration's activation
			Identifier:              "com.fleet.act-test.custom",
			RawJSON:                 actRaw,
			ConfigurationIdentifier: "com.fleet.act-test.other",
		},
	}, nil, fleet.MDMAppleActivationApply)
	require.Error(t, err)
	// A conflict rather than an exists error, so callers don't report it as a
	// clash on the configuration profile's identifier.
	var conflictErr *fleet.ConflictError
	require.ErrorAs(t, err, &conflictErr, "expected a conflict error, got %v", err)
	require.ErrorContains(t, err, "An activation with this identifier already exists.")

	// the first declaration's activation is untouched
	var stillOwned string
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &stillOwned,
		`SELECT declaration_uuid FROM mdm_apple_ddm_activations WHERE identifier = 'com.fleet.act-test.custom'`))
	require.Equal(t, decl.DeclarationUUID, stillOwned)

	// Deleting a declaration through the datastore removes its activation.
	// The migration test proves the FK cascade with raw SQL; this proves the
	// path the delete endpoint actually takes.
	otherActDecl, err := ds.SetOrUpdateMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "com.fleet.act-test.other",
		Name:       "act-test-other",
		RawJSON:    []byte(`{"Type":"com.apple.configuration.passcode.settings","Identifier":"com.fleet.act-test.other","Payload":{"Echo":"bar"}}`),
		Activation: &fleet.MDMAppleCustomActivation{
			Identifier:              "com.fleet.act-test.other.custom",
			RawJSON:                 []byte(`{"Type":"com.apple.activation.simple","Identifier":"com.fleet.act-test.other.custom","Payload":{"StandardConfigurations":["com.fleet.act-test.other"]}}`),
			ConfigurationIdentifier: "com.fleet.act-test.other",
		},
	}, nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)

	require.NoError(t, ds.DeleteMDMAppleDeclaration(ctx, otherActDecl.DeclarationUUID))

	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &count,
		`SELECT COUNT(*) FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`, otherActDecl.DeclarationUUID))
	require.Zero(t, count, "deleting a declaration must remove its activation")

	// A write that carries the activation forward without restating its
	// variables must not drop the associations. This is the shape a
	// labels-only edit produces, since the service reuses the activation
	// returned by GetMDMAppleDeclaration, which doesn't load them.
	carried, err := ds.GetMDMAppleDeclaration(ctx, decl.DeclarationUUID)
	require.NoError(t, err)
	require.NotNil(t, carried.Activation)
	require.Empty(t, carried.Activation.FleetVariables, "loaded activation carries no variables")

	carriedAct := *carried.Activation
	carriedAct.FleetVariables = []fleet.FleetVarName{fleet.FleetVarHostUUID}
	_, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, newDecl(&carriedAct), nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)

	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &varCount,
		`SELECT COUNT(*) FROM mdm_configuration_profile_variables WHERE apple_ddm_activation_uuid = ?`, activationUUID))
	require.Equal(t, 1, varCount)

	// Re-uploading the declaration without an activation removes it, and the
	// FK cascade takes the variable association with it.
	_, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, newDecl(nil), nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)

	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &count,
		`SELECT COUNT(*) FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`, decl.DeclarationUUID))
	require.Zero(t, count)

	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &varCount,
		`SELECT COUNT(*) FROM mdm_configuration_profile_variables WHERE apple_ddm_activation_uuid = ?`, activationUUID))
	require.Zero(t, varCount)
}

func testMDMAppleActivationKeepLeavesItUntouched(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	declRaw := []byte(`{"Type":"com.apple.configuration.passcode.settings","Identifier":"com.fleet.leave-test","Payload":{"Echo":"foo"}}`)
	actRaw := []byte(`{"Type":"com.apple.activation.simple","Identifier":"com.fleet.leave-test.custom","Payload":{"StandardConfigurations":["com.fleet.leave-test"],"Predicate":"$FLEET_VAR_HOST_HARDWARE_SERIAL == 'x'"}}`)

	decl, err := ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "com.fleet.leave-test",
		Name:       "leave-test",
		RawJSON:    declRaw,
		Activation: &fleet.MDMAppleCustomActivation{
			Identifier:              "com.fleet.leave-test.custom",
			RawJSON:                 actRaw,
			ConfigurationIdentifier: "com.fleet.leave-test",
			FleetVariables:          []fleet.FleetVarName{fleet.FleetVarHostHardwareSerial},
		},
	}, nil)
	require.NoError(t, err)

	var before struct {
		ActivationUUID string    `db:"activation_uuid"`
		UploadedAt     time.Time `db:"uploaded_at"`
	}
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &before,
		`SELECT activation_uuid, uploaded_at FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`, decl.DeclarationUUID))

	countVars := func() (n int) {
		require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &n,
			`SELECT COUNT(*) FROM mdm_configuration_profile_variables WHERE apple_ddm_activation_uuid = ?`, before.ActivationUUID))
		return n
	}
	require.Equal(t, 1, countVars(), "the activation's variable association should exist")

	// A write that leaves the activation alone must not touch the row or its
	// variable associations, even though the declaration itself is rewritten and
	// the incoming struct carries no activation at all.
	_, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "com.fleet.leave-test",
		Name:       "leave-test",
		RawJSON:    []byte(`{"Type":"com.apple.configuration.passcode.settings","Identifier":"com.fleet.leave-test","Payload":{"Echo":"bar"}}`),
	}, nil, fleet.MDMAppleActivationKeep)
	require.NoError(t, err)

	var after struct {
		ActivationUUID string    `db:"activation_uuid"`
		UploadedAt     time.Time `db:"uploaded_at"`
		RawJSON        []byte    `db:"raw_json"`
	}
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &after,
		`SELECT activation_uuid, uploaded_at, raw_json FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`, decl.DeclarationUUID))
	require.Equal(t, before.ActivationUUID, after.ActivationUUID)
	require.True(t, before.UploadedAt.Equal(after.UploadedAt), "uploaded_at must not move")
	require.JSONEq(t, string(actRaw), string(after.RawJSON))
	require.Equal(t, 1, countVars(), "variable associations must survive")

	// Apply with a nil activation is how removal is expressed.
	_, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "com.fleet.leave-test",
		Name:       "leave-test",
		RawJSON:    declRaw,
	}, nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)

	var remaining int
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &remaining,
		`SELECT COUNT(*) FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`, decl.DeclarationUUID))
	require.Zero(t, remaining)
}

func testMDMAppleBatchCustomActivations(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	declRaw := []byte(`{"Type":"com.apple.configuration.passcode.settings","Identifier":"com.fleet.batch.cfg","Payload":{"Echo":"foo"}}`)
	actRaw := []byte(`{"Type":"com.apple.activation.simple","Identifier":"com.fleet.batch.act","Payload":{"StandardConfigurations":["com.fleet.batch.cfg"],"Predicate":"TRUEPREDICATE"}}`)

	decl := func(activation *fleet.MDMAppleCustomActivation) *fleet.MDMAppleDeclaration {
		return &fleet.MDMAppleDeclaration{
			Identifier: "com.fleet.batch.cfg",
			Name:       "batch-cfg",
			RawJSON:    declRaw,
			Activation: activation,
		}
	}
	withActivation := func(raw []byte) *fleet.MDMAppleCustomActivation {
		return &fleet.MDMAppleCustomActivation{
			Identifier:              "com.fleet.batch.act",
			RawJSON:                 raw,
			ConfigurationIdentifier: "com.fleet.batch.cfg",
		}
	}

	countActivations := func() int {
		var n int
		require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &n, `SELECT COUNT(*) FROM mdm_apple_ddm_activations`))
		return n
	}

	updates, err := ds.BatchSetMDMProfiles(ctx, nil, nil, nil,
		[]*fleet.MDMAppleDeclaration{decl(withActivation(actRaw))}, nil, nil)
	require.NoError(t, err)
	require.True(t, updates.AppleDeclaration)
	require.Equal(t, 1, countActivations())

	var stored []byte
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &stored,
		`SELECT raw_json FROM mdm_apple_ddm_activations WHERE identifier = 'com.fleet.batch.act'`))
	require.JSONEq(t, string(actRaw), string(stored))

	// Changing only the activation must report an update, or the batch path
	// won't emit an edited-declaration activity.
	editedAct := []byte(`{"Type":"com.apple.activation.simple","Identifier":"com.fleet.batch.act","Payload":{"StandardConfigurations":["com.fleet.batch.cfg"],"Predicate":"FALSEPREDICATE"}}`)
	updates, err = ds.BatchSetMDMProfiles(ctx, nil, nil, nil,
		[]*fleet.MDMAppleDeclaration{decl(withActivation(editedAct))}, nil, nil)
	require.NoError(t, err)
	require.True(t, updates.AppleDeclaration, "an activation-only change must count as an update")

	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &stored,
		`SELECT raw_json FROM mdm_apple_ddm_activations WHERE identifier = 'com.fleet.batch.act'`))
	require.JSONEq(t, string(editedAct), string(stored))
	require.Equal(t, 1, countActivations(), "editing must reuse the row, not add one")

	// Re-applying identical content must report no change, or every gitops run
	// would emit an edited-declaration activity.
	updates, err = ds.BatchSetMDMProfiles(ctx, nil, nil, nil,
		[]*fleet.MDMAppleDeclaration{decl(withActivation(editedAct))}, nil, nil)
	require.NoError(t, err)
	require.False(t, updates.AppleDeclaration, "an unchanged re-apply must not count as an update")

	// Dropping the activation key from GitOps YAML removes the stored one.
	updates, err = ds.BatchSetMDMProfiles(ctx, nil, nil, nil,
		[]*fleet.MDMAppleDeclaration{decl(nil)}, nil, nil)
	require.NoError(t, err)
	require.True(t, updates.AppleDeclaration)
	require.Zero(t, countActivations())

	// And removing the declaration entirely cascades.
	_, err = ds.BatchSetMDMProfiles(ctx, nil, nil, nil,
		[]*fleet.MDMAppleDeclaration{decl(withActivation(actRaw))}, nil, nil)
	require.NoError(t, err)
	require.Equal(t, 1, countActivations())

	_, err = ds.BatchSetMDMProfiles(ctx, nil, nil, nil, []*fleet.MDMAppleDeclaration{}, nil, nil)
	require.NoError(t, err)
	require.Zero(t, countActivations())
}
