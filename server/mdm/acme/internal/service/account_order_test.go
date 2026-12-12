package service

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/mdm/acme/internal/types"
	"github.com/stretchr/testify/require"
)

// releaseStore records the context ReleaseOrderClaim is called with.
type releaseStore struct {
	types.Datastore
	orderID     uint
	ctxErr      error
	deadline    time.Time
	hasDeadline bool
}

func (s *releaseStore) ReleaseOrderClaim(ctx context.Context, orderID uint) error {
	s.orderID = orderID
	s.ctxErr = ctx.Err()
	s.deadline, s.hasDeadline = ctx.Deadline()
	return nil
}

func TestReleaseOrderClaim(t *testing.T) {
	store := &releaseStore{}
	s := &Service{store: store, logger: slog.New(slog.DiscardHandler)}

	// The request is already canceled, as it may be when signing fails.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	start := time.Now()
	s.releaseOrderClaim(ctx, 42)

	require.EqualValues(t, 42, store.orderID)
	require.NoError(t, store.ctxErr, "the release must not be canceled with the request")
	require.True(t, store.hasDeadline, "the release must be bounded")
	require.WithinDuration(t, start.Add(releaseOrderClaimTimeout), store.deadline, time.Second)
}
