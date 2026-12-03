package tests

import (
	"context"
	"strconv"
	"strings"

	"github.com/fleetdm/fleet/v4/server/activity"
	authz_ctx "github.com/fleetdm/fleet/v4/server/contexts/authz"
	platform_authz "github.com/fleetdm/fleet/v4/server/platform/authz"
	platform_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
)

// Mock implementations for dependencies outside the bounded context

type mockAuthorizer struct{}

func (m *mockAuthorizer) Authorize(ctx context.Context, subject platform_authz.AuthzTyper, action platform_authz.Action) error {
	// Mark authorization as checked (like the real authorizer does)
	if authzCtx, ok := authz_ctx.FromContext(ctx); ok {
		authzCtx.SetChecked()
	}
	return nil // Allow all for integration tests
}

type mockUserProvider struct {
	users       map[uint]*activity.User
	globalAdmin bool
}

func (m *mockUserProvider) ViewerIsGlobalAdmin(ctx context.Context) bool {
	return m.globalAdmin
}

func newMockUserProvider() *mockUserProvider {
	return &mockUserProvider{users: make(map[uint]*activity.User)}
}

func (m *mockUserProvider) AddUser(u *activity.User) {
	m.users[u.ID] = u
}

func (m *mockUserProvider) UsersByIDs(ctx context.Context, ids []uint) ([]*activity.User, error) {
	var result []*activity.User
	for _, id := range ids {
		if u, ok := m.users[id]; ok {
			result = append(result, u)
		}
	}
	return result, nil
}

func (m *mockUserProvider) FindUserIDs(ctx context.Context, query string) ([]uint, error) {
	query = strings.ToLower(query)
	var ids []uint
	for _, u := range m.users {
		if strings.Contains(strings.ToLower(u.Name), query) ||
			strings.Contains(strings.ToLower(u.Email), query) {
			ids = append(ids, u.ID)
		}
	}
	return ids, nil
}

type mockHostProvider struct {
	hosts map[uint]*activity.Host
}

func newMockHostProvider() *mockHostProvider {
	return &mockHostProvider{hosts: make(map[uint]*activity.Host)}
}

func (m *mockHostProvider) AddHost(h *activity.Host) {
	m.hosts[h.ID] = h
}

func (m *mockHostProvider) HostIDByIDOrIdentifier(ctx context.Context, identifier string) (uint, error) {
	if id, err := strconv.ParseUint(identifier, 10, 0); err == nil {
		if _, ok := m.hosts[uint(id)]; ok {
			return uint(id), nil
		}
	}
	return 0, platform_mysql.NotFound("Host").WithName(identifier)
}

func (m *mockHostProvider) GetHostLite(ctx context.Context, hostID uint) (*activity.Host, error) {
	if h, ok := m.hosts[hostID]; ok {
		return h, nil
	}
	return nil, platform_mysql.NotFound("Host").WithID(hostID)
}

// mockDataProviders combines all provider interfaces for testing.
type mockDataProviders struct {
	*mockUserProvider
	*mockHostProvider
}

func newMockDataProviders() *mockDataProviders {
	return &mockDataProviders{
		mockUserProvider: newMockUserProvider(),
		mockHostProvider: newMockHostProvider(),
	}
}

func (m *mockDataProviders) GetActivitiesWebhookConfig(ctx context.Context) (*activity.ActivitiesWebhookSettings, error) {
	return &activity.ActivitiesWebhookSettings{Enable: false}, nil
}

func (m *mockDataProviders) GetHostActivitiesWebhooks(ctx context.Context, hostIDs []uint) ([]activity.HostActivitiesWebhook, error) {
	return nil, nil
}

func (m *mockDataProviders) ActivateNextUpcomingActivity(ctx context.Context, hostID uint, fromCompletedExecID string) error {
	return nil
}
