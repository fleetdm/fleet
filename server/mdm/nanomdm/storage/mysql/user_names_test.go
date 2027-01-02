package mysql

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	"github.com/stretchr/testify/require"
)

func TestStoreUserNames(t *testing.T) {
	testDSN := os.Getenv("NANOMDM_MYSQL_STORAGE_TEST_DSN")
	if testDSN == "" {
		t.Skip("NANOMDM_MYSQL_STORAGE_TEST_DSN not set")
	}

	s, err := New(WithDSN(testDSN))
	require.NoError(t, err)

	ctx := context.Background()
	const deviceID = "TEST-USER-NAMES-DEVICE"
	t.Cleanup(func() {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM nano_devices WHERE id = ?`, deviceID)
	})
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO nano_devices (id, authenticate, authenticate_at) VALUES (?, 'auth', CURRENT_TIMESTAMP)`,
		deviceID)
	require.NoError(t, err)

	writers := map[string]func(r *mdm.Request, shortName, longName string) error{
		"TokenUpdate": func(r *mdm.Request, shortName, longName string) error {
			return s.storeUserTokenUpdate(r, &mdm.TokenUpdate{
				UserShortName: shortName,
				UserLongName:  longName,
				Raw:           []byte("raw"),
			})
		},
		"UserAuthenticate": func(r *mdm.Request, shortName, longName string) error {
			return s.StoreUserAuthenticate(r, &mdm.UserAuthenticate{
				UserShortName: shortName,
				UserLongName:  longName,
				Raw:           []byte("raw"),
			})
		},
	}

	null := sql.NullString{}
	stored := func(name string) sql.NullString { return sql.NullString{String: name, Valid: true} }
	maxLengthName := strings.Repeat("é", 255)

	cases := []struct {
		name                string
		shortName, longName string
		wantShort, wantLong sql.NullString
	}{
		{"empty", "", "", null, null},
		{"space long name", "jane", " ", stored("jane"), null},
		{"space short name", " ", "Jane Doe", null, stored("Jane Doe")},
		{"no-break space", "jane", "\u00a0", stored("jane"), null},
		{"zero-width space", "jane", "\u200b", stored("jane"), null},
		{"surrounding spaces kept", " jane ", " Jane Doe ", stored(" jane "), stored(" Jane Doe ")},
		{"emoji", "jane", "😀", stored("jane"), stored("😀")},
		{"max length", maxLengthName, maxLengthName, stored(maxLengthName), stored(maxLengthName)},
	}

	for writerName, write := range writers {
		for _, tc := range cases {
			t.Run(writerName+"/"+tc.name, func(t *testing.T) {
				userID := t.Name()
				r := &mdm.Request{
					Context:  ctx,
					EnrollID: &mdm.EnrollID{Type: mdm.User, ID: userID, ParentID: deviceID},
				}
				requireNames := func(wantShort, wantLong sql.NullString) {
					var gotShort, gotLong sql.NullString
					err := s.db.QueryRowContext(ctx,
						`SELECT user_short_name, user_long_name FROM nano_users WHERE id = ? AND device_id = ?`,
						userID, deviceID).Scan(&gotShort, &gotLong)
					require.NoError(t, err)
					require.Equal(t, wantShort, gotShort)
					require.Equal(t, wantLong, gotLong)
				}

				require.NoError(t, write(r, tc.shortName, tc.longName))
				requireNames(tc.wantShort, tc.wantLong)

				require.NoError(t, write(r, "before", "Before"))
				requireNames(stored("before"), stored("Before"))

				require.NoError(t, write(r, tc.shortName, tc.longName))
				requireNames(tc.wantShort, tc.wantLong)
			})
		}
	}
}
