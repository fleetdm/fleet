package multi

import (
	"context"
	"testing"

	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/service"
	"github.com/micromdm/nanolib/log"
	"github.com/stretchr/testify/require"
)

type ctxKey struct{}

type recordingService struct {
	service.CheckinAndCommandService
	gotCtx context.Context
}

func (s *recordingService) CommandAndReportResults(r *mdm.Request, _ *mdm.CommandResults) (*mdm.Command, error) {
	s.gotCtx = r.Context
	return nil, nil
}

func TestSubServicesKeepRequestValuesWithoutCancel(t *testing.T) {
	first, second := &recordingService{}, &recordingService{}
	ms := New(log.NopLogger, first, second)

	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), ctxKey{}, "value"))
	_, err := ms.CommandAndReportResults(&mdm.Request{Context: ctx}, &mdm.CommandResults{})
	require.NoError(t, err)
	cancel()

	require.Equal(t, "value", second.gotCtx.Value(ctxKey{}))
	require.NoError(t, second.gotCtx.Err(), "sub-service context must not be canceled with the request")
	require.Equal(t, ctx, first.gotCtx, "first service gets the request context unchanged")
}
