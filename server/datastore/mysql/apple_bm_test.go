package mysql

// Tests for apple_bm.go. See that file for what belongs here.

import (
	"sort"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAppleBM(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"SetABMTokenDefault", testSetABMTokenDefault},
		{"ClearABMTokenDefault", testClearABMTokenDefault},
		{"SetABMTokenServerUUID", testSetABMTokenServerUUID},
		{"GetABMTokenByUniqueToken", testGetABMTokenByUniqueToken},
		{"GetABMOrganizationNamesAssociatedByDefaultTeams", testGetABMOrganizationNamesAssociatedByDefaultTeams},
		{"ABMTokenTvOSDefaultTeam", testABMTokenTvOSDefaultTeam},
		{"GetAndUpdateABMToken", testMDMAppleGetAndUpdateABMToken},
		{"ABMTokensTermsExpired", testMDMAppleABMTokensTermsExpired},
		{"ABMTokensTokenInvalid", testMDMAppleABMTokensTokenInvalid},
		{"TestMDMGetABMTokenOrgNamesAssociatedWithTeam", testMDMGetABMTokenOrgNamesAssociatedWithTeam},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			c.fn(t, ds)
		})
	}
}

func insertTestABMToken(t *testing.T, ds *Datastore, orgName string) *fleet.ABMToken {
	tok, err := ds.InsertABMToken(t.Context(), &fleet.ABMToken{
		OrganizationName: orgName,
		EncryptedToken:   []byte(uuid.NewString()),
		RenewAt:          time.Now().Add(365 * 24 * time.Hour),
	})
	require.NoError(t, err)
	return tok
}

// getTestABMTokenRow reads the raw columns of an ABM token, so that tests can
// distinguish a NULL server_uuid from an empty string.
func getTestABMTokenRow(t *testing.T, ds *Datastore, tokenID uint) (isDefault bool, serverUUID *string) {
	var row struct {
		IsDefault  bool    `db:"is_default"`
		ServerUUID *string `db:"server_uuid"`
	}
	err := sqlx.GetContext(t.Context(), ds.writer(t.Context()), &row,
		"SELECT is_default, server_uuid FROM abm_tokens WHERE id = ?", tokenID)
	require.NoError(t, err)
	return row.IsDefault, row.ServerUUID
}

func testSetABMTokenDefault(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// no such token
	err := ds.SetABMTokenDefault(ctx, 999)
	require.Error(t, err)
	var nfe fleet.NotFoundError
	require.ErrorAs(t, err, &nfe)

	// the first token inserted is default on insert
	tok1 := insertTestABMToken(t, ds, "org1")
	require.True(t, tok1.IsDefault)
	isDefault, _ := getTestABMTokenRow(t, ds, tok1.ID)
	require.True(t, isDefault)

	// a second token is not default
	tok2 := insertTestABMToken(t, ds, "org2")
	require.False(t, tok2.IsDefault)
	isDefault, _ = getTestABMTokenRow(t, ds, tok2.ID)
	require.False(t, isDefault)

	// setting the default is exclusive: tok1 gets cleared
	require.NoError(t, ds.SetABMTokenDefault(ctx, tok2.ID))
	isDefault, _ = getTestABMTokenRow(t, ds, tok1.ID)
	require.False(t, isDefault)
	isDefault, _ = getTestABMTokenRow(t, ds, tok2.ID)
	require.True(t, isDefault)

	// setting the same token again is a no-op
	require.NoError(t, ds.SetABMTokenDefault(ctx, tok2.ID))
	isDefault, _ = getTestABMTokenRow(t, ds, tok2.ID)
	require.True(t, isDefault)
	isDefault, _ = getTestABMTokenRow(t, ds, tok1.ID)
	require.False(t, isDefault)

	// a not-found token leaves the existing default untouched
	err = ds.SetABMTokenDefault(ctx, tok2.ID+1000)
	require.Error(t, err)
	require.ErrorAs(t, err, &nfe)
	isDefault, _ = getTestABMTokenRow(t, ds, tok2.ID)
	require.True(t, isDefault)
}

func testClearABMTokenDefault(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// no tokens at all
	require.NoError(t, ds.ClearABMTokenDefault(ctx))

	// a sole token stays default
	tok1 := insertTestABMToken(t, ds, "org1")
	require.NoError(t, ds.ClearABMTokenDefault(ctx))
	isDefault, _ := getTestABMTokenRow(t, ds, tok1.ID)
	require.True(t, isDefault)

	// with two tokens, the default is cleared
	tok2 := insertTestABMToken(t, ds, "org2")
	require.NoError(t, ds.ClearABMTokenDefault(ctx))
	isDefault, _ = getTestABMTokenRow(t, ds, tok1.ID)
	require.False(t, isDefault)
	isDefault, _ = getTestABMTokenRow(t, ds, tok2.ID)
	require.False(t, isDefault)

	// clearing again is a no-op
	require.NoError(t, ds.ClearABMTokenDefault(ctx))
	tokens, err := ds.ListABMTokens(ctx)
	require.NoError(t, err)
	require.Len(t, tokens, 2)
	for _, tok := range tokens {
		require.False(t, tok.IsDefault, tok.OrganizationName)
	}

	// clearing works when the default was set explicitly
	require.NoError(t, ds.SetABMTokenDefault(ctx, tok2.ID))
	require.NoError(t, ds.ClearABMTokenDefault(ctx))
	isDefault, _ = getTestABMTokenRow(t, ds, tok2.ID)
	require.False(t, isDefault)
}

func testSetABMTokenServerUUID(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// no such token
	err := ds.SetABMTokenServerUUID(ctx, 999, "some-uuid")
	require.Error(t, err)
	var nfe fleet.NotFoundError
	require.ErrorAs(t, err, &nfe)

	tok1 := insertTestABMToken(t, ds, "org1")
	tok2 := insertTestABMToken(t, ds, "org2")

	// server_uuid is NULL until set
	_, serverUUID := getTestABMTokenRow(t, ds, tok1.ID)
	require.Nil(t, serverUUID)

	// setting it only affects the requested token
	require.NoError(t, ds.SetABMTokenServerUUID(ctx, tok1.ID, "server-uuid-1"))
	_, serverUUID = getTestABMTokenRow(t, ds, tok1.ID)
	require.NotNil(t, serverUUID)
	require.Equal(t, "server-uuid-1", *serverUUID)
	_, serverUUID = getTestABMTokenRow(t, ds, tok2.ID)
	require.Nil(t, serverUUID)

	// overwriting an existing value
	require.NoError(t, ds.SetABMTokenServerUUID(ctx, tok1.ID, "server-uuid-1-updated"))
	_, serverUUID = getTestABMTokenRow(t, ds, tok1.ID)
	require.NotNil(t, serverUUID)
	require.Equal(t, "server-uuid-1-updated", *serverUUID)

	// an empty value is nulled
	require.NoError(t, ds.SetABMTokenServerUUID(ctx, tok1.ID, ""))
	_, serverUUID = getTestABMTokenRow(t, ds, tok1.ID)
	require.Nil(t, serverUUID)

	// setting the default flag is unaffected by the server UUID update
	isDefault, _ := getTestABMTokenRow(t, ds, tok1.ID)
	require.True(t, isDefault)

	// values are surfaced through ListABMTokens, with NULL coalesced to ""
	require.NoError(t, ds.SetABMTokenServerUUID(ctx, tok1.ID, "server-uuid-1"))
	tokens, err := ds.ListABMTokens(ctx)
	require.NoError(t, err)
	require.Len(t, tokens, 2)
	byOrg := make(map[string]string, len(tokens))
	for _, tok := range tokens {
		byOrg[tok.OrganizationName] = tok.ServerUUID
	}
	require.Equal(t, map[string]string{"org1": "server-uuid-1", "org2": ""}, byOrg)
}

func TestInsertABMTokenDuplicateOrg(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()

	_, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "Acme", EncryptedToken: []byte(uuid.NewString()), RenewAt: time.Now().Add(24 * time.Hour)})
	require.NoError(t, err)

	// a duplicate org surfaces as a typed conflict, not the raw driver error
	_, err = ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "Acme", EncryptedToken: []byte(uuid.NewString()), RenewAt: time.Now().Add(24 * time.Hour)})
	require.Error(t, err)
	var conflict *fleet.ConflictError
	require.ErrorAs(t, err, &conflict)
	require.Contains(t, err.Error(), "Acme")
	require.NotContains(t, err.Error(), "Duplicate entry")

	var mysqlErr *mysql.MySQLError
	require.NotErrorAs(t, err, &mysqlErr, "raw driver error must not reach the caller")
}

func testABMTokenTvOSDefaultTeam(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "Apple TVs"})
	require.NoError(t, err)

	encTok := uuid.NewString()
	tok, err := ds.InsertABMToken(ctx, &fleet.ABMToken{
		OrganizationName:  "org",
		EncryptedToken:    []byte(encTok),
		RenewAt:           time.Now().Add(365 * 24 * time.Hour),
		TvOSDefaultTeamID: &team.ID,
	})
	require.NoError(t, err)

	// Round-trips through both read paths, including the composed team object
	// the API returns.
	byID, err := ds.GetABMTokenByID(ctx, tok.ID)
	require.NoError(t, err)
	require.NotNil(t, byID.TvOSDefaultTeamID)
	require.Equal(t, team.ID, *byID.TvOSDefaultTeamID)
	require.Equal(t, team.Name, byID.TvOSTeam.Name)
	require.Equal(t, team.ID, byID.TvOSTeam.ID)

	listed, err := ds.ListABMTokens(ctx)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.NotNil(t, listed[0].TvOSDefaultTeamID)
	require.Equal(t, team.ID, *listed[0].TvOSDefaultTeamID)
	require.Equal(t, team.Name, listed[0].TvOSTeam.Name)

	// The token shows up when looking for tokens tied to the team.
	orgNames, err := ds.GetABMTokenOrgNamesAssociatedWithTeam(ctx, &team.ID)
	require.NoError(t, err)
	require.Contains(t, orgNames, "org")

	// Clearing it back to "Unassigned" persists and reads back as such.
	byID.TvOSDefaultTeamID = nil
	require.NoError(t, ds.SaveABMToken(ctx, byID))

	cleared, err := ds.GetABMTokenByID(ctx, tok.ID)
	require.NoError(t, err)
	require.Nil(t, cleared.TvOSDefaultTeamID)
	require.Equal(t, fleet.DisplayNameNoTeam, cleared.TvOSTeam.Name)
	require.Zero(t, cleared.TvOSTeam.ID)
}

func testMDMAppleGetAndUpdateABMToken(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// get a non-existing token
	tok, err := ds.GetABMTokenByOrgName(ctx, "no-such-token")
	var nfe fleet.NotFoundError
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, tok)

	// create some teams
	tm1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	tm2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)
	tm3, err := ds.NewTeam(ctx, &fleet.Team{Name: "team3"})
	require.NoError(t, err)
	tm4, err := ds.NewTeam(ctx, &fleet.Team{Name: "team4"})
	require.NoError(t, err)

	toks, err := ds.ListABMTokens(ctx)
	require.NoError(t, err)
	require.Empty(t, toks)

	tokCount, err := ds.GetABMTokenCount(ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, tokCount)

	// create a token with an empty name and no team set, and another that will be unused
	encTok := uuid.NewString()

	t1, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, t1.ID)
	t2, err := ds.InsertABMToken(ctx, &fleet.ABMToken{EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, t2.ID)

	toks, err = ds.ListABMTokens(ctx)
	require.NoError(t, err)
	require.Len(t, toks, 2)

	tokCount, err = ds.GetABMTokenCount(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, tokCount)

	// get that token
	tok, err = ds.GetABMTokenByOrgName(ctx, "")
	require.NoError(t, err)
	require.NotZero(t, tok.ID)
	require.Equal(t, encTok, string(tok.EncryptedToken))
	require.Empty(t, tok.OrganizationName)
	require.Empty(t, tok.AppleID)
	require.Equal(t, fleet.DisplayNameNoTeam, tok.MacOSTeamName)
	require.Equal(t, fleet.DisplayNameNoTeam, tok.IOSTeamName)
	require.Equal(t, fleet.DisplayNameNoTeam, tok.IPadOSTeamName)
	require.Equal(t, fleet.DisplayNameNoTeam, tok.BYODTeamName)

	// update the token with a name and teams
	tok.OrganizationName = "org-name"
	tok.AppleID = "name@example.com"
	tok.MacOSDefaultTeamID = &tm1.ID
	tok.IOSDefaultTeamID = &tm2.ID
	tok.BYODDefaultTeamID = &tm4.ID
	err = ds.SaveABMToken(ctx, tok)
	require.NoError(t, err)

	// reload that token
	tokReload, err := ds.GetABMTokenByOrgName(ctx, "org-name")
	require.NoError(t, err)
	require.Equal(t, tok.ID, tokReload.ID)
	require.Equal(t, encTok, string(tokReload.EncryptedToken))
	require.Equal(t, "org-name", tokReload.OrganizationName)
	require.Equal(t, "name@example.com", tokReload.AppleID)
	require.Equal(t, tm1.Name, tokReload.MacOSTeamName)
	require.Equal(t, tm1.Name, tokReload.MacOSTeam.Name)
	require.Equal(t, tm1.ID, tokReload.MacOSTeam.ID)
	require.Equal(t, tm2.Name, tokReload.IOSTeamName)
	require.Equal(t, tm2.Name, tokReload.IOSTeam.Name)
	require.Equal(t, tm2.ID, tokReload.IOSTeam.ID)
	require.Equal(t, fleet.DisplayNameNoTeam, tokReload.IPadOSTeamName)
	require.Equal(t, fleet.DisplayNameNoTeam, tokReload.IPadOSTeam.Name)
	require.Equal(t, uint(0), tokReload.IPadOSTeam.ID)
	require.Equal(t, tm4.Name, tokReload.BYODTeamName)
	require.Equal(t, tm4.Name, tokReload.BYODTeam.Name)
	require.Equal(t, tm4.ID, tokReload.BYODTeam.ID)

	// empty name token now doesn't exist
	_, err = ds.GetABMTokenByOrgName(ctx, "")
	require.ErrorAs(t, err, &nfe)

	// update some teams
	tok.MacOSDefaultTeamID = nil
	tok.IPadOSDefaultTeamID = &tm3.ID
	err = ds.SaveABMToken(ctx, tok)
	require.NoError(t, err)

	// reload that token
	tokReload, err = ds.GetABMTokenByOrgName(ctx, "org-name")
	require.NoError(t, err)
	require.Equal(t, tok.ID, tokReload.ID)
	require.Equal(t, encTok, string(tokReload.EncryptedToken))
	require.Equal(t, "org-name", tokReload.OrganizationName)
	require.Equal(t, "name@example.com", tokReload.AppleID)
	require.Equal(t, fleet.DisplayNameNoTeam, tokReload.MacOSTeamName)
	require.Equal(t, fleet.DisplayNameNoTeam, tokReload.MacOSTeam.Name)
	require.Equal(t, uint(0), tokReload.MacOSTeam.ID)
	require.Equal(t, tm2.Name, tokReload.IOSTeamName)
	require.Equal(t, tm3.Name, tokReload.IPadOSTeamName)
	require.Equal(t, tm4.Name, tokReload.BYODTeamName)

	// change just the encrypted token
	encTok2 := uuid.NewString()
	tok.EncryptedToken = []byte(encTok2)
	err = ds.SaveABMToken(ctx, tok)
	require.NoError(t, err)

	tokReload, err = ds.GetABMTokenByOrgName(ctx, "org-name")
	require.NoError(t, err)
	require.Equal(t, tok.ID, tokReload.ID)
	require.Equal(t, encTok2, string(tokReload.EncryptedToken))
	require.Equal(t, "org-name", tokReload.OrganizationName)
	require.Equal(t, "name@example.com", tokReload.AppleID)
	require.Equal(t, fleet.DisplayNameNoTeam, tokReload.MacOSTeamName)
	require.Equal(t, fleet.DisplayNameNoTeam, tokReload.MacOSTeam.Name)
	require.Equal(t, uint(0), tokReload.MacOSTeam.ID)
	require.Equal(t, tm2.Name, tokReload.IOSTeamName)
	require.Equal(t, tm2.Name, tokReload.IOSTeam.Name)
	require.Equal(t, tm2.ID, tokReload.IOSTeam.ID)
	require.Equal(t, tm3.Name, tokReload.IPadOSTeamName)
	require.Equal(t, tm3.Name, tokReload.IPadOSTeam.Name)
	require.Equal(t, tm3.ID, tokReload.IPadOSTeam.ID)
	require.Equal(t, tm4.Name, tokReload.BYODTeamName)
	require.Equal(t, tm4.Name, tokReload.BYODTeam.Name)
	require.Equal(t, tm4.ID, tokReload.BYODTeam.ID)

	// Remove unused token
	require.NoError(t, ds.DeleteABMToken(ctx, t1.ID))

	toks, err = ds.ListABMTokens(ctx)
	require.NoError(t, err)
	require.Len(t, toks, 1)
	expTok := toks[0]
	require.Equal(t, "org-name", expTok.OrganizationName)
	require.Equal(t, "name@example.com", expTok.AppleID)
	require.Equal(t, fleet.DisplayNameNoTeam, expTok.MacOSTeamName)
	require.Equal(t, fleet.DisplayNameNoTeam, expTok.MacOSTeam.Name)
	require.Equal(t, uint(0), expTok.MacOSTeam.ID)
	require.Equal(t, tm2.Name, expTok.IOSTeamName)    // nolint:testifylint // tm2 is the expected value.
	require.Equal(t, tm3.Name, expTok.IPadOSTeamName) // nolint:testifylint // tm3 is the expected value.
	require.Equal(t, tm4.Name, expTok.BYODTeamName)   // nolint:testifylint // tm4 is the expected value.

	tokCount, err = ds.GetABMTokenCount(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, tokCount)
}

func testMDMAppleABMTokensTermsExpired(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// count works with no token
	count, err := ds.CountABMTokensWithTermsExpired(ctx)
	require.NoError(t, err)
	require.Zero(t, count)

	// create a few tokens
	encTok1 := uuid.NewString()
	t1, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "abm1", EncryptedToken: []byte(encTok1), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, t1.ID)
	encTok2 := uuid.NewString()
	t2, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "abm2", EncryptedToken: []byte(encTok2), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, t2.ID)
	// this one simulates a mirated token - empty name
	encTok3 := uuid.NewString()
	t3, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "", EncryptedToken: []byte(encTok3), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, t3.ID)

	// none have terms expired yet
	count, err = ds.CountABMTokensWithTermsExpired(ctx)
	require.NoError(t, err)
	require.Zero(t, count)

	// set t1 terms expired
	was, err := ds.SetABMTokenTermsExpiredForOrgName(ctx, t1.OrganizationName, true)
	require.NoError(t, err)
	require.False(t, was)

	// set t2 terms not expired, no-op
	was, err = ds.SetABMTokenTermsExpiredForOrgName(ctx, t2.OrganizationName, false)
	require.NoError(t, err)
	require.False(t, was)

	// set t3 terms expired
	was, err = ds.SetABMTokenTermsExpiredForOrgName(ctx, t3.OrganizationName, true)
	require.NoError(t, err)
	require.False(t, was)

	// count is now 2
	count, err = ds.CountABMTokensWithTermsExpired(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, count)

	// set t1 terms not expired
	was, err = ds.SetABMTokenTermsExpiredForOrgName(ctx, t1.OrganizationName, false)
	require.NoError(t, err)
	require.True(t, was)

	// set t3 terms still expired
	was, err = ds.SetABMTokenTermsExpiredForOrgName(ctx, t3.OrganizationName, true)
	require.NoError(t, err)
	require.True(t, was)

	// count is now 1
	count, err = ds.CountABMTokensWithTermsExpired(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	// setting the expired flag of a non-existing token always returns as if it
	// did not update (which is fine, it will only be called after a DEP API call
	// that used this token, so if the token does not exist it would fail the
	// call).
	was, err = ds.SetABMTokenTermsExpiredForOrgName(ctx, "no-such-token", false)
	require.NoError(t, err)
	require.False(t, was)
	was, err = ds.SetABMTokenTermsExpiredForOrgName(ctx, "no-such-token", true)
	require.NoError(t, err)
	require.True(t, was)

	// count is unaffected
	count, err = ds.CountABMTokensWithTermsExpired(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, count)
}

func testMDMAppleABMTokensTokenInvalid(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// create a couple of tokens
	encTok1 := uuid.NewString()
	t1, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "abm1", EncryptedToken: []byte(encTok1), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, t1.ID)
	encTok2 := uuid.NewString()
	t2, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "abm2", EncryptedToken: []byte(encTok2), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, t2.ID)

	// neither token is invalid yet
	got, err := ds.GetABMTokenByOrgName(ctx, t1.OrganizationName)
	require.NoError(t, err)
	require.False(t, got.TokenInvalid)

	invalid, err := ds.IsABMTokenInvalidForOrgName(ctx, t1.OrganizationName)
	require.NoError(t, err)
	require.False(t, invalid)

	// set t1 invalid
	was, err := ds.SetABMTokenInvalidForOrgName(ctx, t1.OrganizationName, true)
	require.NoError(t, err)
	require.False(t, was) // previous value was false

	got, err = ds.GetABMTokenByOrgName(ctx, t1.OrganizationName)
	require.NoError(t, err)
	require.True(t, got.TokenInvalid)

	invalid, err = ds.IsABMTokenInvalidForOrgName(ctx, t1.OrganizationName)
	require.NoError(t, err)
	require.True(t, invalid)

	// t2 is unaffected
	got, err = ds.GetABMTokenByOrgName(ctx, t2.OrganizationName)
	require.NoError(t, err)
	require.False(t, got.TokenInvalid)

	invalid, err = ds.IsABMTokenInvalidForOrgName(ctx, t2.OrganizationName)
	require.NoError(t, err)
	require.False(t, invalid)

	// setting t1 invalid again is a no-op, previous value was already true
	was, err = ds.SetABMTokenInvalidForOrgName(ctx, t1.OrganizationName, true)
	require.NoError(t, err)
	require.True(t, was)

	// clear t1
	was, err = ds.SetABMTokenInvalidForOrgName(ctx, t1.OrganizationName, false)
	require.NoError(t, err)
	require.True(t, was) // previous value was true

	got, err = ds.GetABMTokenByOrgName(ctx, t1.OrganizationName)
	require.NoError(t, err)
	require.False(t, got.TokenInvalid)

	invalid, err = ds.IsABMTokenInvalidForOrgName(ctx, t1.OrganizationName)
	require.NoError(t, err)
	require.False(t, invalid)

	// setting the invalid flag of a non-existing token always returns as if it
	// did not update (which is fine, it will only be called after a DEP API
	// call that used this token, so if the token does not exist it would fail
	// the call).
	was, err = ds.SetABMTokenInvalidForOrgName(ctx, "no-such-token", false)
	require.NoError(t, err)
	require.False(t, was)
	was, err = ds.SetABMTokenInvalidForOrgName(ctx, "no-such-token", true)
	require.NoError(t, err)
	require.True(t, was)

	// reading the invalid flag of a non-existing token is a not-found error
	_, err = ds.IsABMTokenInvalidForOrgName(ctx, "no-such-token")
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))
}

func testMDMGetABMTokenOrgNamesAssociatedWithTeam(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Create some teams
	tm1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	tm2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	encTok := uuid.NewString()

	tok1, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "org1", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, tok1.ID)

	tok2, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "org2", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, tok1.ID)

	tok3, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "org3", EncryptedToken: []byte(encTok), MacOSDefaultTeamID: &tm2.ID, RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, tok1.ID)

	// Create some hosts and add to teams (and one for no team)
	h1, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host1-name",
		OsqueryHostID: new("1"),
		NodeKey:       new("1"),
		UUID:          "test-uuid-1",
		TeamID:        &tm1.ID,
		Platform:      "darwin",
	})
	require.NoError(t, err)

	h2, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host2-name",
		OsqueryHostID: new("2"),
		NodeKey:       new("2"),
		UUID:          "test-uuid-2",
		TeamID:        &tm1.ID,
		Platform:      "darwin",
	})
	require.NoError(t, err)

	h3, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host3-name",
		OsqueryHostID: new("3"),
		NodeKey:       new("3"),
		UUID:          "test-uuid-3",
		TeamID:        nil,
		Platform:      "darwin",
	})
	require.NoError(t, err)

	h4, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host4-name",
		OsqueryHostID: new("4"),
		NodeKey:       new("4"),
		UUID:          "test-uuid-4",
		TeamID:        &tm1.ID,
		Platform:      "darwin",
	})
	require.NoError(t, err)

	// Insert host DEP assignment
	require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h1, *h4}, tok1.ID, make(map[uint]time.Time)))
	require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h2}, tok3.ID, make(map[uint]time.Time)))
	require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h3}, tok2.ID, make(map[uint]time.Time)))

	// Should return the 2 unique org names [org1, org3]
	orgNames, err := ds.GetABMTokenOrgNamesAssociatedWithTeam(ctx, &tm1.ID)
	require.NoError(t, err)
	sort.Strings(orgNames)
	require.Len(t, orgNames, 2)
	require.Equal(t, "org1", orgNames[0])
	require.Equal(t, "org3", orgNames[1])

	// all tokens default to no team in one way or another
	orgNames, err = ds.GetABMTokenOrgNamesAssociatedWithTeam(ctx, nil)
	require.NoError(t, err)
	sort.Strings(orgNames)
	require.Len(t, orgNames, 3)
	require.Equal(t, "org1", orgNames[0])
	require.Equal(t, "org2", orgNames[1])
	require.Equal(t, "org3", orgNames[2])

	// No orgs for this team except org3 which uses it as a default team
	orgNames, err = ds.GetABMTokenOrgNamesAssociatedWithTeam(ctx, &tm2.ID)
	require.NoError(t, err)
	sort.Strings(orgNames)
	require.Len(t, orgNames, 1)
	require.Equal(t, "org3", orgNames[0])
}

func testGetABMTokenByUniqueToken(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Insert an ABM token.
	encTok := uuid.NewString()
	inserted, err := ds.InsertABMToken(ctx, &fleet.ABMToken{
		OrganizationName: "unique-token-org",
		EncryptedToken:   []byte(encTok),
		RenewAt:          time.Now().Add(365 * 24 * time.Hour),
	})
	require.NoError(t, err)
	require.NotZero(t, inserted.ID)

	// Fetch the enrollment_url_token that was generated during insert.
	var urlToken string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &urlToken, `SELECT enrollment_url_token FROM abm_tokens WHERE id = ?`, inserted.ID)
	})
	require.NotEmpty(t, urlToken)

	// Fetch by the unique token – should succeed and return the correct token.
	tok, err := ds.GetABMTokenByUniqueToken(ctx, urlToken)
	require.NoError(t, err)
	require.NotNil(t, tok)
	require.Equal(t, inserted.ID, tok.ID)
	require.Equal(t, "unique-token-org", tok.OrganizationName)

	// Fetch with a non-existent unique token – should return a not-found error.
	_, err = ds.GetABMTokenByUniqueToken(ctx, "no-such-token")
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))
}

func testGetABMOrganizationNamesAssociatedByDefaultTeams(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newTeam := func(name string) uint {
		t.Helper()
		tm, err := ds.NewTeam(ctx, &fleet.Team{Name: name})
		require.NoError(t, err)
		return tm.ID
	}
	insertToken := func(org string, teamSetter func(*fleet.ABMToken)) {
		t.Helper()
		tok := &fleet.ABMToken{
			OrganizationName: org,
			EncryptedToken:   []byte(uuid.NewString()),
			RenewAt:          time.Now().Add(365 * 24 * time.Hour),
		}
		if teamSetter != nil {
			teamSetter(tok)
		}
		_, err := ds.InsertABMToken(ctx, tok)
		require.NoError(t, err)
	}
	assertOrgNames := func(teamID *uint, want []string) {
		t.Helper()
		got, err := ds.GetABMTokenOrgNamesAssociatedByDefaultTeams(ctx, teamID)
		require.NoError(t, err)
		sort.Strings(got)
		require.Equal(t, want, got)
	}

	tm1 := newTeam("abm-default-team-1")
	tm2 := newTeam("abm-default-team-2")
	tm3 := newTeam("abm-default-team-3")

	insertToken("org-macos", func(tok *fleet.ABMToken) { tok.MacOSDefaultTeamID = &tm1 })
	insertToken("org-ios", func(tok *fleet.ABMToken) { tok.IOSDefaultTeamID = &tm1 })
	insertToken("org-ipados", func(tok *fleet.ABMToken) { tok.IPadOSDefaultTeamID = &tm2 })
	insertToken("org-byod", func(tok *fleet.ABMToken) { tok.BYODDefaultTeamID = &tm1 })
	insertToken("org-unassigned", nil)

	assertOrgNames(&tm1, []string{"org-byod", "org-ios", "org-macos"})
	assertOrgNames(&tm2, []string{"org-ipados"})
	assertOrgNames(&tm3, nil)

	_, err := ds.GetABMTokenOrgNamesAssociatedByDefaultTeams(ctx, nil)
	require.Error(t, err)
}
