package service

// Activity feed and automation-config tests for the core (no-license) suite.
//
// Belongs here: the activities listing endpoint, and the webhook/automation
// configuration for activities, host status, vulnerabilities and failing policies.
//
// Does not belong here: a single host's own past and upcoming activities
// (integration_core_hosts_reports_test.go).

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"time"

	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (s *integrationTestSuite) TestListActivities() {
	t := s.T()

	ctx := context.Background()
	u := s.users["admin1@example.com"]

	prevActivities := s.listActivities()

	activitySvc := mysqltest.NewTestActivityService(t, s.ds)
	apiUser := &activity_api.User{ID: u.ID, Name: u.Name, Email: u.Email}
	err := activitySvc.NewActivity(ctx, apiUser, fleet.ActivityTypeAppliedSpecPack{})
	require.NoError(t, err)

	err = activitySvc.NewActivity(ctx, apiUser, fleet.ActivityTypeDeletedPack{})
	require.NoError(t, err)

	err = activitySvc.NewActivity(ctx, apiUser, fleet.ActivityTypeEditedPack{})
	require.NoError(t, err)

	lenPage := len(prevActivities) + 2

	var listResp listActivitiesResponse
	s.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &listResp, "per_page", strconv.Itoa(lenPage), "order_key", "id")
	require.Len(t, listResp.Activities, lenPage)
	require.NotNil(t, listResp.Meta)
	assert.Equal(t, fleet.ActivityTypeAppliedSpecPack{}.ActivityName(), listResp.Activities[lenPage-2].Type)
	assert.Equal(t, fleet.ActivityTypeDeletedPack{}.ActivityName(), listResp.Activities[lenPage-1].Type)

	s.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &listResp, "per_page", strconv.Itoa(lenPage), "order_key", "id", "page", "1")
	require.Len(t, listResp.Activities, 1)
	assert.Equal(t, fleet.ActivityTypeEditedPack{}.ActivityName(), listResp.Activities[0].Type)

	s.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &listResp, "per_page", "1", "order_key", "id", "order_direction", "desc")
	require.Len(t, listResp.Activities, 1)
	assert.Equal(t, fleet.ActivityTypeEditedPack{}.ActivityName(), listResp.Activities[0].Type)

	listResp = listActivitiesResponse{}
	s.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &listResp, "per_page", "1", "order_key", "id", "after", "0")
	require.Len(t, listResp.Activities, 1)
	require.Nil(t, listResp.Meta)
}

func (s *integrationTestSuite) TestGlobalPoliciesAutomationConfig() {
	t := s.T()

	gpParams := fleet.CreatePolicyRequest{
		Name:           "policy1",
		Query:          "select 41;",
		AutomationType: new(fleet.PolicyAutomationWebhookOrTicket),
	}
	gpResp := fleet.CreatePolicyResponse{}
	s.DoJSON("POST", "/api/latest/fleet/policies", gpParams, http.StatusOK, &gpResp)
	require.NotNil(t, gpResp.Policy)

	s.DoRaw("PATCH", "/api/latest/fleet/config", []byte(`{
		"webhook_settings": {
    		"failing_policies_webhook": {
     	 		"enable_failing_policies_webhook": true,
     	 		"destination_url": "http://some/url",
				"host_batch_size": 1000
    		},
    		"interval": "1h"
  		}
	}`), http.StatusOK)

	config := s.getConfig()
	require.True(t, config.WebhookSettings.FailingPoliciesWebhook.Enable)
	require.Equal(t, "http://some/url", config.WebhookSettings.FailingPoliciesWebhook.DestinationURL)
	require.Equal(t, 1*time.Hour, config.WebhookSettings.Interval.Duration)
	require.Equal(t, 1000, config.WebhookSettings.FailingPoliciesWebhook.HostBatchSize)

	var getPolicyResp fleet.GetPolicyByIDResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/policies/%d", gpResp.Policy.ID), nil, http.StatusOK, &getPolicyResp)
	require.NotNil(t, getPolicyResp.Policy.AutomationType)
	require.Equal(t, fleet.PolicyAutomationWebhookOrTicket, *getPolicyResp.Policy.AutomationType)

	// policy_ids no longer turns the automation on per policy.
	res := s.DoRaw("PATCH", "/api/latest/fleet/config", []byte(fmt.Sprintf(`{
		"webhook_settings": {"failing_policies_webhook": {"policy_ids": [%d]}}
	}`, gpResp.Policy.ID)), http.StatusUnprocessableEntity)
	require.Contains(t, extractServerErrorText(res.Body), `The "policy_ids" parameter is not available anymore`)

	deletePolicyParams := fleet.DeletePoliciesRequest{IDs: []uint{gpResp.Policy.ID}}
	deletePolicyResp := fleet.DeletePoliciesResponse{}
	s.DoJSON("POST", "/api/latest/fleet/policies/delete", deletePolicyParams, http.StatusOK, &deletePolicyResp)

	var listResp fleet.ListPoliciesResponse
	s.DoJSON("GET", "/api/latest/fleet/policies", nil, http.StatusOK, &listResp, "automation_type", string(fleet.PolicyAutomationWebhookOrTicket))
	require.Empty(t, listResp.Policies)
}

func (s *integrationTestSuite) TestActivitiesWebhookConfig() {
	t := s.T()

	s.DoRaw(
		"PATCH", "/api/latest/fleet/config", []byte(
			`{
		"webhook_settings": {
			"activities_webhook": {
				"enable_activities_webhook": true,
				"destination_url": "http://some/url"
    		}
  		}
	}`,
		), http.StatusOK,
	)

	s.lastActivityOfTypeMatches(
		fleet.ActivityTypeEnabledActivityAutomations{}.ActivityName(),
		`{"webhook_url": "http://some/url"}`,
		0,
	)

	appConfig := s.getConfig()
	require.True(t, appConfig.WebhookSettings.ActivitiesWebhook.Enable)
	require.Equal(t, "http://some/url", appConfig.WebhookSettings.ActivitiesWebhook.DestinationURL)

	s.DoRaw(
		"PATCH", "/api/latest/fleet/config", []byte(
			`{
		"webhook_settings": {
			"activities_webhook": {
				"enable_activities_webhook": true,
				"destination_url": "http://some/other/url"
    		}
  		}
	}`,
		), http.StatusOK,
	)

	s.lastActivityOfTypeMatches(
		fleet.ActivityTypeEditedActivityAutomations{}.ActivityName(),
		`{"webhook_url": "http://some/other/url"}`,
		0,
	)

	s.DoRaw(
		"PATCH", "/api/latest/fleet/config", []byte(
			`{
		"webhook_settings": {
			"activities_webhook": {
				"enable_activities_webhook": true,
				"destination_url": "invalid-url"
    		}
  		}
	}`,
		), http.StatusUnprocessableEntity,
	)

	s.lastActivityOfTypeMatches(
		fleet.ActivityTypeEditedActivityAutomations{}.ActivityName(),
		`{"webhook_url": "http://some/other/url"}`,
		0,
	)

	s.DoRaw(
		"PATCH", "/api/latest/fleet/config", []byte(
			`{
		"webhook_settings": {
			"activities_webhook": {
				"enable_activities_webhook": false
    		}
  		}
	}`,
		), http.StatusOK,
	)

	s.lastActivityOfTypeMatches(
		fleet.ActivityTypeDisabledActivityAutomations{}.ActivityName(),
		``,
		0,
	)

	s.DoRaw(
		"PATCH", "/api/latest/fleet/config", []byte(
			`{
		"webhook_settings": {
			"activities_webhook": {
				"enable_activities_webhook": true,
				"destination_url": "foo.baz"
    		}
  		}
	}`,
		), http.StatusUnprocessableEntity,
	)

	s.lastActivityOfTypeMatches(
		fleet.ActivityTypeEnabledActivityAutomations{}.ActivityName(),
		`{"webhook_url": "http://some/url"}`,
		0,
	)
}

func (s *integrationTestSuite) TestWebhookDestinationURLsByRole() {
	t := s.T()
	ctx := t.Context()

	const fullURL = "https://user:pass@hooks.example.com:8443/services/T000/B000/abc?token=xyz" //nolint:gosec // G101: test value, not a real credential
	const originURL = "https://hooks.example.com:8443"
	setWebhookURLs := func(destinationURL string) {
		s.DoRaw("PATCH", "/api/latest/fleet/config", fmt.Appendf(nil, `{"webhook_settings": {
			"activities_webhook": {"destination_url": %[1]q},
			"host_status_webhook": {"destination_url": %[1]q},
			"failing_policies_webhook": {"destination_url": %[1]q},
			"vulnerabilities_webhook": {"destination_url": %[1]q}
		}}`, destinationURL), http.StatusOK)
	}
	original := s.getConfig().WebhookSettings
	setWebhookURLs(fullURL)
	t.Cleanup(func() {
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{"webhook_settings": original}, http.StatusOK, &appConfigResponse{})
	})

	team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
	require.NoError(t, err)

	newUser := func(email string, globalRole *string, teams []fleet.UserTeam) string {
		u := &fleet.User{Name: email, Email: email, GlobalRole: globalRole, Teams: teams}
		require.NoError(t, u.SetPassword(test.GoodPassword, 10, 10))
		_, err := s.ds.NewUser(ctx, u)
		require.NoError(t, err)
		return email
	}
	gitOpsEmail := newUser("webhook-urls-gitops@example.com", new(fleet.RoleGitOps), nil)
	teamAdminEmail := newUser("webhook-urls-team-admin@example.com", nil, []fleet.UserTeam{{Team: *team, Role: fleet.RoleAdmin}})

	cases := []struct {
		name     string
		email    string
		expected string
	}{
		{"global admin", TestAdminUserEmail, fullURL},
		{"global gitops", gitOpsEmail, originURL},
		{"global maintainer", TestMaintainerUserEmail, originURL},
		{"global observer", TestObserverUserEmail, originURL},
		{"fleet admin", teamAdminEmail, originURL},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s.setTokenForTest(t, c.email, test.GoodPassword)
			webhooks := s.getConfig().WebhookSettings
			assert.Equal(t, c.expected, webhooks.ActivitiesWebhook.DestinationURL)
			assert.Equal(t, c.expected, webhooks.HostStatusWebhook.DestinationURL)
			assert.Equal(t, c.expected, webhooks.FailingPoliciesWebhook.DestinationURL)
			assert.Equal(t, c.expected, webhooks.VulnerabilitiesWebhook.DestinationURL)
		})
	}

	t.Run("unrelated config update keeps the stored URLs", func(t *testing.T) {
		s.DoRaw("PATCH", "/api/latest/fleet/config", []byte(`{"org_info": {"org_name": "FleetTest"}}`), http.StatusOK)
		stored, err := s.ds.AppConfig(ctx)
		require.NoError(t, err)
		assert.Equal(t, fullURL, stored.WebhookSettings.ActivitiesWebhook.DestinationURL)
		assert.Equal(t, fullURL, stored.WebhookSettings.HostStatusWebhook.DestinationURL)
		assert.Equal(t, fullURL, stored.WebhookSettings.FailingPoliciesWebhook.DestinationURL)
		assert.Equal(t, fullURL, stored.WebhookSettings.VulnerabilitiesWebhook.DestinationURL)
	})

	for _, c := range []struct {
		name     string
		email    string
		expected string
	}{
		{"config update response as global admin", TestAdminUserEmail, fullURL},
		{"config update response as global gitops", gitOpsEmail, originURL},
	} {
		t.Run(c.name, func(t *testing.T) {
			s.setTokenForTest(t, c.email, test.GoodPassword)
			for _, dryRun := range []string{"false", "true"} {
				var resp appConfigResponse
				s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{}`), http.StatusOK, &resp, "dry_run", dryRun)
				webhooks := resp.WebhookSettings
				assert.Equal(t, c.expected, webhooks.ActivitiesWebhook.DestinationURL, "dry_run=%s", dryRun)
				assert.Equal(t, c.expected, webhooks.HostStatusWebhook.DestinationURL, "dry_run=%s", dryRun)
				assert.Equal(t, c.expected, webhooks.FailingPoliciesWebhook.DestinationURL, "dry_run=%s", dryRun)
				assert.Equal(t, c.expected, webhooks.VulnerabilitiesWebhook.DestinationURL, "dry_run=%s", dryRun)
			}
		})
	}

	const editedURL = fullURL + "&edited=1"
	disableActivitiesWebhook := []byte(`{"webhook_settings": {"activities_webhook": {"enable_activities_webhook": false}}}`)
	// Enabling only records an activity when the webhook was disabled before.
	s.DoRaw("PATCH", "/api/latest/fleet/config", disableActivitiesWebhook, http.StatusOK)
	s.DoRaw("PATCH", "/api/latest/fleet/config", fmt.Appendf(nil,
		`{"webhook_settings": {"activities_webhook": {"enable_activities_webhook": true, "destination_url": %q}}}`, fullURL), http.StatusOK)
	s.DoRaw("PATCH", "/api/latest/fleet/config", fmt.Appendf(nil,
		`{"webhook_settings": {"activities_webhook": {"enable_activities_webhook": true, "destination_url": %q}}}`, editedURL), http.StatusOK)
	s.DoRaw("PATCH", "/api/latest/fleet/config", disableActivitiesWebhook, http.StatusOK)
	for _, c := range []struct {
		name       string
		email      string
		editedURL  string
		enabledURL string
	}{
		{"activity feed as global admin", TestAdminUserEmail, editedURL, fullURL},
		{"activity feed as global observer", TestObserverUserEmail, originURL, originURL},
	} {
		t.Run(c.name, func(t *testing.T) {
			s.setTokenForTest(t, c.email, test.GoodPassword)
			var listResp listActivitiesResponse
			s.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &listResp, "order_key", "id", "order_direction", "desc", "per_page", "20")
			latestURL := func(activityType string) string {
				for _, a := range listResp.Activities {
					if a.Type == activityType {
						var details struct {
							WebhookURL string `json:"webhook_url"`
						}
						require.NoError(t, json.Unmarshal(*a.Details, &details))
						return details.WebhookURL
					}
				}
				t.Fatalf("no %s activity", activityType)
				return ""
			}
			assert.Equal(t, c.editedURL, latestURL(fleet.ActivityTypeEditedActivityAutomations{}.ActivityName()))
			assert.Equal(t, c.enabledURL, latestURL(fleet.ActivityTypeEnabledActivityAutomations{}.ActivityName()))
		})
	}
}

func (s *integrationTestSuite) TestHostStatusWebhookConfig() {
	t := s.T()

	// enable with valid config
	s.DoRaw("PATCH", "/api/latest/fleet/config", []byte(`{
		"webhook_settings": {
    		"host_status_webhook": {
     	 		"enable_host_status_webhook": true,
     	 		"destination_url": "http://some/url",
				  "host_percentage": 2,
					"days_count": 1
    		},
    		"interval": "1h"
  		}
	}`), http.StatusOK)

	config := s.getConfig()
	require.True(t, config.WebhookSettings.HostStatusWebhook.Enable)
	require.Equal(t, "http://some/url", config.WebhookSettings.HostStatusWebhook.DestinationURL)
	require.InDelta(t, 2.0, config.WebhookSettings.HostStatusWebhook.HostPercentage, 0.001)
	require.Equal(t, 1, config.WebhookSettings.HostStatusWebhook.DaysCount)

	// update without a destination url
	s.DoRaw("PATCH", "/api/latest/fleet/config", []byte(`{
		"webhook_settings": {
    		"host_status_webhook": {
     	 		"enable_host_status_webhook": true,
     	 		"destination_url": "",
				  "host_percentage": 2,
					"days_count": 1
    		},
    		"interval": "1h"
  		}
	}`), http.StatusUnprocessableEntity)

	// update without a negative days count
	s.DoRaw("PATCH", "/api/latest/fleet/config", []byte(`{
		"webhook_settings": {
    		"host_status_webhook": {
     	 		"enable_host_status_webhook": true,
					"destination_url": "http://other/url",
				  "host_percentage": 2,
					"days_count": -123
    		},
    		"interval": "1h"
  		}
	}`), http.StatusUnprocessableEntity)

	// update with 0%
	s.DoRaw("PATCH", "/api/latest/fleet/config", []byte(`{
		"webhook_settings": {
    		"host_status_webhook": {
     	 		"enable_host_status_webhook": true,
					"destination_url": "http://other/url",
				  "host_percentage": 0,
					"days_count": 12
    		},
    		"interval": "1h"
  		}
	}`), http.StatusUnprocessableEntity)

	// config left unmodified since last successful call
	config = s.getConfig()
	require.True(t, config.WebhookSettings.HostStatusWebhook.Enable)
	require.Equal(t, "http://some/url", config.WebhookSettings.HostStatusWebhook.DestinationURL)
	require.InDelta(t, 2.0, config.WebhookSettings.HostStatusWebhook.HostPercentage, 0.001)
	require.Equal(t, 1, config.WebhookSettings.HostStatusWebhook.DaysCount)

	// disabling ignores the invalid parameters
	s.DoRaw("PATCH", "/api/latest/fleet/config", []byte(`{
		"webhook_settings": {
    		"host_status_webhook": {
     	 		"enable_host_status_webhook": false,
     	 		"destination_url": "",
				  "host_percentage": 0
    		},
    		"interval": "1h"
  		}
	}`), http.StatusOK)

	config = s.getConfig()
	require.False(t, config.WebhookSettings.HostStatusWebhook.Enable)
}

func (s *integrationTestSuite) TestVulnerabilitiesWebhookConfig() {
	t := s.T()

	s.DoRaw("PATCH", "/api/latest/fleet/config", []byte(`{
		"integrations": {"jira": [], "zendesk": []},
		"webhook_settings": {
    		"vulnerabilities_webhook": {
     	 		"enable_vulnerabilities_webhook": true,
     	 		"destination_url": "http://some/url",
     	 		"host_batch_size": 1234
    		},
    		"interval": "1h"
  		}
	}`), http.StatusOK)

	config := s.getConfig()
	require.True(t, config.WebhookSettings.VulnerabilitiesWebhook.Enable)
	require.Equal(t, "http://some/url", config.WebhookSettings.VulnerabilitiesWebhook.DestinationURL)
	require.Equal(t, 1234, config.WebhookSettings.VulnerabilitiesWebhook.HostBatchSize)
	require.Equal(t, 1*time.Hour, config.WebhookSettings.Interval.Duration)
}
