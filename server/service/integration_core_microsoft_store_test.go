package service

import (
	"net/http"

	"github.com/fleetdm/fleet/v4/server/fleet"
)

func (s *integrationTestSuite) TestMicrosoftStoreAppsRequirePremium() {
	// A12: Fleet Free rejects add and edit.
	res := s.Do("POST", "/api/latest/fleet/software/app_store_apps",
		&addAppStoreAppRequest{AppStoreID: "9PLM9XGG6VKS", Platform: fleet.WindowsPlatform, InstallScript: new("echo hi")},
		http.StatusPaymentRequired)
	defer res.Body.Close()
	s.Require().Contains(extractServerErrorText(res.Body), "Requires Fleet Premium license")

	s.DoJSON("PATCH", "/api/latest/fleet/software/titles/123/app_store_apps/1",
		&updateAppStoreAppRequest{InstallScript: new("echo hi")}, http.StatusPaymentRequired, &updateAppStoreAppResponse{})
}
