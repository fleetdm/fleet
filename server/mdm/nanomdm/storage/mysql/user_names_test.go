package mysql

import (
	"context"
	"database/sql"
	"os"
	"testing"

	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	"github.com/stretchr/testify/require"
)

func TestNullBlankString(t *testing.T) {
	for _, tc := range []struct {
		in    string
		valid bool
	}{
		{"", false},
		{" ", false},
		{"  \t\n", false},
		{"Jane Doe", true},
		{" Jane ", true},
	} {
		got := nullBlankString(tc.in)
		require.Equal(t, sql.NullString{String: tc.in, Valid: tc.valid}, got, "input %q", tc.in)
	}
}

// TestUserTokenUpdateWithBlankNames checks that a user-channel TokenUpdate
// from a macOS account whose full name is only whitespace is stored with NULL
// names instead of violating the nano_users check constraints.
func TestUserTokenUpdateWithBlankNames(t *testing.T) {
	testDSN := os.Getenv("NANOMDM_MYSQL_STORAGE_TEST_DSN")
	if testDSN == "" {
		t.Skip("NANOMDM_MYSQL_STORAGE_TEST_DSN not set")
	}

	s, err := New(WithDSN(testDSN))
	require.NoError(t, err)

	ctx := context.Background()
	const deviceID = "TEST-BLANK-NAMES-DEVICE"
	const userID = "TEST-BLANK-NAMES-USER"
	t.Cleanup(func() {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM nano_devices WHERE id = ?`, deviceID)
	})
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO nano_devices (id, authenticate, authenticate_at) VALUES (?, 'auth', CURRENT_TIMESTAMP)`,
		deviceID)
	require.NoError(t, err)

	r := &mdm.Request{
		Context:  ctx,
		EnrollID: &mdm.EnrollID{Type: mdm.User, ID: userID, ParentID: deviceID},
	}
	err = s.storeUserTokenUpdate(r, &mdm.TokenUpdate{
		TokenUpdateEnrollment: mdm.TokenUpdateEnrollment{
			Enrollment: mdm.Enrollment{UserShortName: " ", UserLongName: " "},
		},
		Raw: []byte("raw-token-update"),
	})
	require.NoError(t, err)

	var shortName, longName sql.NullString
	err = s.db.QueryRowContext(ctx,
		`SELECT user_short_name, user_long_name FROM nano_users WHERE id = ? AND device_id = ?`,
		userID, deviceID).Scan(&shortName, &longName)
	require.NoError(t, err)
	require.False(t, shortName.Valid)
	require.False(t, longName.Valid)
}
