package service

import (
	"net/http"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/stretchr/testify/assert"
)

// A16: Fleet Free returns the license error for a Microsoft Store batch apply and both dry runs.
func (s *integrationTestSuite) TestMicrosoftStoreAppsBatchRequiresPremium() {
	t := s.T()
	apps := []fleet.VPPBatchPayload{{
		AppStoreID: "9PLM9XGG6VKS", Platform: fleet.WindowsPlatform,
		InstallScript: new("install"), PostInstallScript: new("post"),
	}}
	for _, params := range [][]string{
		{"fleet_name", "any-fleet"},
		{"fleet_name", "any-fleet", "dry_run", "true"},
		{"dry_run", "true"},
	} {
		res := s.Do("POST", "/api/latest/fleet/software/app_store_apps/batch",
			batchAssociateAppStoreAppsRequest{Apps: apps}, http.StatusPaymentRequired, params...)
		assert.Contains(t, extractServerErrorText(res.Body), "Requires Fleet Premium license", params)
		res.Body.Close()
	}
}
