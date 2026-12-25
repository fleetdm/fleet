package goose

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/VividCortex/mysqlerr"
	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"
)

func TestRunAgain(t *testing.T) {
	deadlock := &mysql.MySQLError{Number: mysqlerr.ER_LOCK_DEADLOCK}
	client := New("migration_status_tables", MySqlDialect{})

	for _, tc := range []struct {
		name          string
		err           error
		firstDeadlock time.Time
		expected      bool
	}{
		{"first deadlock", fmt.Errorf("merge rows: %w", deadlock), time.Time{}, true},
		{"deadlock within the limit", deadlock, time.Now().Add(-lockWait / 2), true},
		{"deadlock after the limit", deadlock, time.Now().Add(-lockWait), false},
		{"lock wait timeout", &mysql.MySQLError{Number: mysqlerr.ER_LOCK_WAIT_TIMEOUT}, time.Time{}, false},
		{"not a database error", errors.New("bad data"), time.Time{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, client.runAgain(tc.err, tc.firstDeadlock))
		})
	}
}
