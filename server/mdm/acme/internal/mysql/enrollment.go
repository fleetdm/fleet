package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/mdm/acme/internal/types"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

// NewEnrollment creates a new row in the acme_enrollments table with the given
// host_identifier, purpose, enrollment_id, allow_unattested and not_valid_after. It generates a new
// path_identifier for the row and returns it.
func (ds *Datastore) NewEnrollment(ctx context.Context, hostIdentifier, purpose string, enrollmentID *string, allowUnattested bool, notValidAfter *time.Time) (string, error) {
	ctx, span := tracer.Start(ctx, "acme.mysql.NewEnrollment")
	defer span.End()

	pathIdentifier := uuid.NewString()

	_, err := ds.writer(ctx).ExecContext(ctx, `
INSERT INTO acme_enrollments (path_identifier, host_identifier, purpose, enrollment_id, allow_unattested, not_valid_after)
VALUES (?, ?, ?, ?, ?, ?)
`, pathIdentifier, hostIdentifier, purpose, enrollmentID, allowUnattested, notValidAfter)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "inserting ACME enrollment")
	}

	return pathIdentifier, nil
}

func (ds *Datastore) GetEnrollmentByIssuedCertificate(ctx context.Context, serial int64, certPEM string) (*types.Enrollment, error) {
	ctx, span := tracer.Start(ctx, "acme.mysql.GetEnrollmentByIssuedCertificate")
	defer span.End()

	// The primary: the certificate may have been issued a moment ago.
	const stmt = `
SELECT
	ae.id,
	ae.path_identifier,
	ae.host_identifier,
	ae.not_valid_after,
	ae.revoked,
	ae.purpose,
	ae.enrollment_id,
	ae.allow_unattested
FROM
	acme_orders o
	JOIN acme_accounts aa ON aa.id = o.acme_account_id
	JOIN acme_enrollments ae ON ae.id = aa.acme_enrollment_id
	JOIN identity_certificates ic ON ic.serial = o.issued_certificate_serial
WHERE
	o.issued_certificate_serial = ? AND ic.certificate_pem = ? AND ic.revoked = 0
`
	var enrollment types.Enrollment
	if err := sqlx.GetContext(ctx, ds.writer(ctx), &enrollment, stmt, serial, certPEM); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, types.EnrollmentNotFoundError(fmt.Sprintf("no ACME enrollment issued the certificate with serial %d", serial)))
		}
		return nil, ctxerr.Wrap(ctx, err, "selecting ACME enrollment by issued certificate")
	}
	return &enrollment, nil
}
