package tables

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/VividCortex/mysqlerr"
	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"
)

func TestExecOnlineDDL(t *testing.T) {
	const (
		onlineDDL = "ALTER TABLE example ADD INDEX idx_example (name), ALGORITHM=INPLACE, LOCK=NONE"
		sharedDDL = "ALTER TABLE example ADD INDEX idx_example (name), ALGORITHM=INPLACE, LOCK=SHARED"
		pxc       = "Percona XtraDB Cluster (GPL), Release rel8"
	)
	lockErr := &mysql.MySQLError{
		Number:  mysqlerr.ER_ALTER_OPERATION_NOT_SUPPORTED,
		Message: "LOCK=NONE is not supported for this operation. Try LOCK=SHARED.",
	}
	otherErr := errors.New("unrelated DDL error")
	testCases := []struct {
		name           string
		firstErr       error
		versionComment string
		retryErr       error
		wantErr        error
	}{
		{name: "successful nonblocking DDL"},
		{name: "unrelated error", firstErr: otherErr, wantErr: otherErr},
		{name: "same error on upstream MySQL", firstErr: lockErr, versionComment: "MySQL Community Server - GPL", wantErr: lockErr},
		{name: "shared lock on PXC", firstErr: lockErr, versionComment: pxc},
		{name: "failed retry", firstErr: lockErr, versionComment: pxc, retryErr: otherErr, wantErr: otherErr},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			defer db.Close()

			mock.ExpectBegin()
			first := mock.ExpectExec(onlineDDL)
			if tc.firstErr != nil {
				first.WillReturnError(tc.firstErr)
			} else {
				first.WillReturnResult(sqlmock.NewResult(0, 0))
			}
			if tc.versionComment != "" {
				mock.ExpectQuery("SELECT @@version_comment").
					WillReturnRows(sqlmock.NewRows([]string{"version_comment"}).AddRow(tc.versionComment))
			}
			if tc.versionComment == pxc {
				retry := mock.ExpectExec(sharedDDL)
				if tc.retryErr != nil {
					retry.WillReturnError(tc.retryErr)
				} else {
					retry.WillReturnResult(sqlmock.NewResult(0, 0))
				}
			}
			mock.ExpectRollback()

			tx, err := db.Begin()
			require.NoError(t, err)
			require.ErrorIs(t, execOnlineDDL(tx, onlineDDL), tc.wantErr)
			require.NoError(t, tx.Rollback())
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
